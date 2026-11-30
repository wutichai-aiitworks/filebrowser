package fbhttp

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/filebrowser/filebrowser/v2/agents"
	"github.com/filebrowser/filebrowser/v2/remote"
	"github.com/filebrowser/filebrowser/v2/settings"
)

const (
	testAgentID = "abcdefghijklmnopqrstuvwxyz"
	testTokenID = "abcdefgh23456723"
	testPin     = "sha256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
)

// stubHub records calls; err, when set, fails every call. readErr makes
// an opened file fail after its first two bytes.
type stubHub struct {
	err     error
	readErr error
	calls   []string
}

func (s *stubHub) Status(context.Context) (*agents.Status, error) {
	if s.err != nil {
		return nil, s.err
	}
	return &agents.Status{HubPin: "sha256:hub", Version: "0.1.0", Sessions: 1}, nil
}

func (s *stubHub) Sessions(context.Context) ([]agents.Session, error) {
	return []agents.Session{{AgentID: testAgentID, Hostname: "web-1", LastHeartbeatUnixMs: 7}}, s.err
}

func (s *stubHub) Enrollments(context.Context) ([]agents.Enrollment, []agents.Token, error) {
	return []agents.Enrollment{
		{AgentID: testAgentID, Pin: "sha256:active", Name: "web-1", State: agents.StateActive, Connected: true},
		{AgentID: "zyxwvutsrqponmlkjihgfedcba", Pin: "sha256:pending-secret-ish", Name: "db-1", State: agents.StatePending},
	}, []agents.Token{{TokenID: testTokenID, Name: "next"}}, s.err
}

func (s *stubHub) Disconnect(_ context.Context, id string) (bool, error) {
	s.calls = append(s.calls, "disconnect:"+id)
	return true, s.err
}

func (s *stubHub) IssueToken(_ context.Context, name, host string, _ uint32) (*agents.Issued, error) {
	s.calls = append(s.calls, "issue:"+name+"/"+host)
	if s.err != nil {
		return nil, s.err
	}
	return &agents.Issued{TokenID: testTokenID, Enrollment: "fbe1.x.y.z@h:1", ExpiresUnixMs: 9}, nil
}

func (s *stubHub) CancelToken(_ context.Context, id string) (bool, error) {
	s.calls = append(s.calls, "cancel:"+id)
	return true, s.err
}

func (s *stubHub) Approve(_ context.Context, id, pin string) (*agents.Enrollment, error) {
	s.calls = append(s.calls, "approve:"+id+"/"+pin)
	if s.err != nil {
		return nil, s.err
	}
	return &agents.Enrollment{AgentID: id, Name: "db-1", State: agents.StateActive}, nil
}

func (s *stubHub) Revoke(_ context.Context, id string) (*agents.Enrollment, bool, error) {
	s.calls = append(s.calls, "revoke:"+id)
	if s.err != nil {
		return nil, false, s.err
	}
	return &agents.Enrollment{AgentID: id, State: agents.StateRevoked}, true, nil
}

func (s *stubHub) Close() error { return nil }

func (s *stubHub) BeginApproval(_ context.Context, _ string, op agents.ApprovalOp) (*agents.Challenge, error) {
	if op.Op == agents.OpRename {
		s.calls = append(s.calls, fmt.Sprintf("rename-begin:%s->%s:%t", op.From, op.To, op.Replace))
	} else {
		s.calls = append(s.calls, fmt.Sprintf("%s-begin:%s:%t", op.Op, op.Path, op.Recursive))
	}
	if s.err != nil {
		return nil, s.err
	}
	return &agents.Challenge{Nonce: "bm9uY2U", Challenge: "Y2hhbGxlbmdl", ExpiresUnixMs: 9,
		Allow: []agents.AllowedCredential{{RPID: "localhost", CredentialID: "Y3JlZA"}}}, nil
}

// approvedTag shows an approval in a recorded call ("" for none).
func approvedTag(a *agents.Approved) string {
	if a == nil {
		return ""
	}
	return "+approved:" + a.Nonce + ":" + a.Approval.Signature
}

func (s *stubHub) Delete(_ context.Context, _, p string, rec bool, a agents.Approved) (string, error) {
	s.calls = append(s.calls, fmt.Sprintf("delete:%s:%t:%s:%s", p, rec, a.Nonce, a.Approval.Signature))
	if s.err != nil {
		return "", s.err
	}
	return "alice", nil
}

func (s *stubHub) RotateKey(_ context.Context, id string) (*agents.Rotated, error) {
	s.calls = append(s.calls, "rotate:"+id)
	if s.err != nil {
		return nil, s.err
	}
	return &agents.Rotated{NewAgentID: "zzzzzzzzzzzzzzzzzzzzzzzzzz", NewPin: testPin, Completed: true}, nil
}

func (s *stubHub) BeginHubRotation(context.Context) (*agents.HubRotation, error) {
	s.calls = append(s.calls, "hub-rotate")
	if s.err != nil {
		return nil, s.err
	}
	return &agents.HubRotation{HubPin: "sha256:hub", NextHubPin: testPin, Unacked: []string{"db-1"}}, nil
}

func (s *stubHub) FinishHubRotation(_ context.Context, force bool) (*agents.HubRotation, error) {
	s.calls = append(s.calls, fmt.Sprintf("hub-finish:%t", force))
	if s.err != nil {
		return nil, s.err
	}
	return &agents.HubRotation{HubPin: testPin, Unacked: []string{}}, nil
}

func (s *stubHub) Stat(_ context.Context, id, p string) (*agents.FileInfo, error) {
	s.calls = append(s.calls, "stat:"+id+":"+p)
	if s.err != nil {
		return nil, s.err
	}
	return &agents.FileInfo{Name: agents.BaseName(p), Kind: agents.KindDir}, nil
}

func (s *stubHub) Lstat(ctx context.Context, id, p string) (*agents.FileInfo, error) {
	return s.Stat(ctx, id, p)
}

func (s *stubHub) RealPath(_ context.Context, _, p string) (string, error) { return p, s.err }

func (s *stubHub) ReadDir(_ context.Context, id, p string) (*agents.Listing, error) {
	s.calls = append(s.calls, "readdir:"+id+":"+p)
	if s.err != nil {
		return nil, s.err
	}
	return &agents.Listing{Entries: []agents.FileInfo{
		{Name: "z.txt", Kind: agents.KindFile, Size: 3},
		{Name: "b", Kind: agents.KindDir},
		{Name: "a.log", Kind: agents.KindFile, Size: 1},
		{Name: "a", Kind: agents.KindDir},
	}, Skipped: 1}, nil
}

// stubStream serves data, then fails with err if set.
type stubStream struct {
	info agents.FileInfo
	data []byte
	err  error
}

func (r *stubStream) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		if r.err != nil {
			return 0, r.err
		}
		return 0, io.EOF
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}
func (r *stubStream) Close() error          { return nil }
func (r *stubStream) Meta() agents.FileInfo { return r.info }
func (r *stubStream) Len() int64            { return 5 }

func (s *stubHub) write(op, p string, kind agents.FileKind) (*agents.FileInfo, error) {
	s.calls = append(s.calls, op+":"+p)
	if s.err != nil {
		return nil, s.err
	}
	return &agents.FileInfo{Name: agents.BaseName(p), Kind: kind}, nil
}

func (s *stubHub) Put(_ context.Context, _, p string, r io.Reader, o agents.PutOptions) (*agents.FileInfo, error) {
	b, _ := io.ReadAll(r)
	fi, err := s.write(fmt.Sprintf("put(%t,%d,%d,%s)%s", o.Replace, o.Limit, o.Mtime.UnixMilli(), b, approvedTag(o.Approved)), p, agents.KindFile)
	if fi != nil {
		fi.Size = int64(len(b))
	}
	return fi, err
}

func (s *stubHub) CreateExcl(_ context.Context, _, p string) (*agents.FileInfo, error) {
	return s.write("create", p, agents.KindFile)
}

func (s *stubHub) MkdirAll(_ context.Context, _, p string) (*agents.FileInfo, error) {
	return s.write("mkdir", p, agents.KindDir)
}

func (s *stubHub) Rename(_ context.Context, _, from, to string, replace bool, a *agents.Approved) (*agents.FileInfo, error) {
	return s.write(fmt.Sprintf("rename(%s,%t)%s", from, replace, approvedTag(a)), to, agents.KindFile)
}

func (s *stubHub) Chmod(_ context.Context, _, p string, mode uint32) (*agents.FileInfo, error) {
	fi, err := s.write(fmt.Sprintf("chmod(%o)", mode), p, agents.KindFile)
	if fi != nil {
		fi.Mode = mode
	}
	return fi, err
}

func (s *stubHub) Open(_ context.Context, id, p string, _, _ int64) (agents.FileStream, error) {
	s.calls = append(s.calls, "open:"+id+":"+p)
	if s.err != nil {
		return nil, s.err
	}
	info := agents.FileInfo{Name: agents.BaseName(p), Kind: agents.KindFile, Size: 5}
	if s.readErr != nil {
		return &stubStream{info: info, data: []byte("he"), err: s.readErr}, nil
	}
	return &stubStream{info: info, data: []byte("hello")}, nil
}

// agentsFixture reuses the remotes fixture's store, users and tokens, and
// mounts the agents API on its router.
func agentsFixture(t *testing.T, enabled bool, hub agents.Hub) *remotesFixture {
	t.Helper()
	f := newRemotesFixture(t, remote.Disabled())
	api := f.router.PathPrefix("/api").Subrouter()
	server := &settings.Server{Root: f.root}
	monkey := func(fn handleFunc, prefix string) http.Handler {
		return handle(fn, prefix, f.st, server)
	}
	cfg := &agents.Config{Enabled: enabled, Socket: "/run/fbhub/control.sock"}
	newAgentsAPIWith(cfg, "", hub).register(api, monkey)
	return f
}

func TestAgentsDisabledRegistersOnlyStatus(t *testing.T) {
	f := agentsFixture(t, false, nil)
	code, body, _ := f.do(f.admin, "GET", "/api/agents/status", "")
	if code != 200 || body["enabled"] != false || body["socket"] != nil {
		t.Fatalf("status = %d %v", code, body)
	}
	for _, p := range []string{"/api/agents", "/api/agents/tokens"} {
		if code, _, _ := f.do(f.admin, "GET", p, ""); code == 200 {
			t.Errorf("%s served while disabled", p)
		}
	}
	// A configured hub alone doesn't enable the feature: no client, no routes.
	g := agentsFixture(t, true, nil)
	if code, body, _ := g.do(g.admin, "GET", "/api/agents/status", ""); code != 200 || body["enabled"] != false {
		t.Fatalf("enabled without a hub client: %v", body)
	}
}

func TestAgentsAdminOnly(t *testing.T) {
	f := agentsFixture(t, true, &stubHub{})
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/agents/status"},
		{"GET", "/api/agents"},
		{"POST", "/api/agents/tokens"},
		{"DELETE", "/api/agents/tokens/" + testTokenID},
		{"POST", "/api/agents/" + testAgentID + "/approve"},
		{"POST", "/api/agents/" + testAgentID + "/revoke"},
		{"POST", "/api/agents/" + testAgentID + "/disconnect"},
		{"POST", "/api/agents/" + testAgentID + "/rotate"},
		{"POST", "/api/agents/hub/rotate"},
		{"POST", "/api/agents/hub/rotate/finish"},
	} {
		if code, _, _ := f.do(f.user, c.method, c.path, "{}"); code != http.StatusForbidden {
			t.Errorf("%s %s as non-admin = %d", c.method, c.path, code)
		}
		if code, _, _ := f.do("", c.method, c.path, "{}"); code != http.StatusUnauthorized {
			t.Errorf("%s %s anonymous = %d", c.method, c.path, code)
		}
	}
}

func TestAgentsListWithholdsPendingFingerprint(t *testing.T) {
	f := agentsFixture(t, true, &stubHub{})
	code, body, _ := f.do(f.admin, "GET", "/api/agents", "")
	if code != 200 {
		t.Fatalf("list = %d %v", code, body)
	}
	list := body["agents"].([]any)
	active, pending := list[0].(map[string]any), list[1].(map[string]any)
	if active["pin"] != "sha256:active" || active["session"].(map[string]any)["hostname"] != "web-1" {
		t.Errorf("active = %v", active)
	}
	if _, ok := pending["pin"]; ok {
		t.Errorf("pending fingerprint leaked to the UI: %v", pending)
	}
	if _, ok := pending["session"]; ok {
		t.Errorf("pending agent has a session: %v", pending)
	}
	if body["hub"].(map[string]any)["hubPin"] != "sha256:hub" || len(body["tokens"].([]any)) != 1 {
		t.Errorf("hub/tokens = %v", body)
	}
	code, body, _ = f.do(f.admin, "GET", "/api/agents/status", "")
	if code != 200 || body["enabled"] != true || body["hub"] == nil {
		t.Errorf("status = %d %v", code, body)
	}
}

func TestAgentsSensitiveActionsNeedPassword(t *testing.T) {
	hub := &stubHub{}
	f := agentsFixture(t, true, hub)
	for _, c := range []struct{ path, body string }{
		{"/api/agents/tokens", `{"name":"web-2"}`},
		{"/api/agents/tokens", `{"name":"web-2","currentPassword":"wrong"}`},
		{"/api/agents/" + testAgentID + "/approve", `{"pin":"` + testPin + `"}`},
		{"/api/agents/" + testAgentID + "/approve", `{"pin":"` + testPin + `","currentPassword":"wrong"}`},
		{"/api/agents/" + testAgentID + "/revoke", `{}`},
		{"/api/agents/" + testAgentID + "/revoke", `{"currentPassword":"wrong"}`},
		{"/api/agents/" + testAgentID + "/rotate", `{}`},
		{"/api/agents/" + testAgentID + "/rotate", `{"currentPassword":"wrong"}`},
		{"/api/agents/hub/rotate", `{}`},
		{"/api/agents/hub/rotate/finish", `{"force":true,"currentPassword":"wrong"}`},
	} {
		code, body, _ := f.do(f.admin, "POST", c.path, c.body)
		errIf(t, code != http.StatusForbidden || !strings.Contains(body["error"].(string), "password"), "%s %s = %d %v", c.path, c.body, code, body)
	}
	failIf(t, len(hub.calls) != 0, "hub called without re-auth: %v", hub.calls)

	pw := `"currentPassword":"` + remotesTestPassword + `"`
	req := httptest.NewRequest("POST", "/api/agents/tokens", strings.NewReader(`{"name":" web-2 ","expectedHost":"web-2.example","ttlSecs":300,`+pw+`}`))
	req.Header.Set("X-Auth", f.admin)
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	failIf(t, rec.Code != 200 || !strings.Contains(rec.Body.String(), `"enrollment":"fbe1.x.y.z@h:1"`), "issue = %d %s", rec.Code, rec.Body)
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("token response may be cached")
	}
	if code, body, _ := f.do(f.admin, "POST", "/api/agents/"+testAgentID+"/approve", `{"pin":" `+testPin+` ",`+pw+`}`); code != 200 || body["state"] != "active" {
		t.Fatalf("approve = %d %v", code, body)
	}
	if code, body, _ := f.do(f.admin, "POST", "/api/agents/"+testAgentID+"/revoke", `{`+pw+`}`); code != 200 || body["wasConnected"] != true {
		t.Fatalf("revoke = %d %v", code, body)
	}
	if code, body, _ := f.do(f.admin, "POST", "/api/agents/"+testAgentID+"/rotate", `{`+pw+`}`); code != 200 || body["newAgentId"] != "zzzzzzzzzzzzzzzzzzzzzzzzzz" || body["completed"] != true {
		t.Fatalf("rotate = %d %v", code, body)
	}
	if code, body, _ := f.do(f.admin, "POST", "/api/agents/hub/rotate", `{`+pw+`}`); code != 200 || body["nextHubPin"] != testPin || len(body["unackedAgents"].([]any)) != 1 {
		t.Fatalf("hub rotate = %d %v", code, body)
	}
	if code, body, _ := f.do(f.admin, "POST", "/api/agents/hub/rotate/finish", `{"force":true,`+pw+`}`); code != 200 || body["hubPin"] != testPin {
		t.Fatalf("hub finish = %d %v", code, body)
	}
	// Cancel and disconnect reduce exposure or are recoverable: no re-auth.
	if code, body, _ := f.do(f.admin, "DELETE", "/api/agents/tokens/"+testTokenID, ""); code != 200 || body["wasOutstanding"] != true {
		t.Fatalf("cancel = %d %v", code, body)
	}
	if code, body, _ := f.do(f.admin, "POST", "/api/agents/"+testAgentID+"/disconnect", ""); code != 200 || body["wasConnected"] != true {
		t.Fatalf("disconnect = %d %v", code, body)
	}
	want := []string{"issue:web-2/web-2.example", "approve:" + testAgentID + "/" + testPin, "revoke:" + testAgentID, "rotate:" + testAgentID,
		"hub-rotate", "hub-finish:true", "cancel:" + testTokenID, "disconnect:" + testAgentID}
	failIf(t, strings.Join(hub.calls, ",") != strings.Join(want, ","), "calls = %v", hub.calls)
}

func TestAgentsRejectsBadInput(t *testing.T) {
	hub := &stubHub{}
	f := agentsFixture(t, true, hub)
	pw := `"currentPassword":"` + remotesTestPassword + `"`
	for _, c := range []struct {
		method, path, body string
		want               int
	}{
		{"POST", "/api/agents/tokens", ``, http.StatusBadRequest},
		{"POST", "/api/agents/tokens", `not json`, http.StatusBadRequest},
		{"POST", "/api/agents/tokens", `{"name":"a","extra":1,` + pw + `}`, http.StatusBadRequest},
		{"POST", "/api/agents/tokens", `{"name":"` + strings.Repeat("a", 20<<10) + `"}`, http.StatusBadRequest},
		{"POST", "/api/agents/" + testAgentID + "/approve", `{"pin":"not-a-pin",` + pw + `}`, http.StatusBadRequest},
		{"POST", "/api/agents/" + testAgentID + "/revoke", `[]`, http.StatusBadRequest},
		{"POST", "/api/agents/NOT-AN-ID/revoke", `{` + pw + `}`, http.StatusNotFound},
		{"POST", "/api/agents/" + testAgentID[:25] + "/revoke", `{` + pw + `}`, http.StatusNotFound},
		{"DELETE", "/api/agents/tokens/short", ``, http.StatusNotFound},
		{"GET", "/api/agents/" + testAgentID + "/approve", ``, http.StatusMethodNotAllowed},
	} {
		code, _, _ := f.do(f.admin, c.method, c.path, c.body)
		if code != c.want && (c.want != http.StatusMethodNotAllowed || code != http.StatusNotFound) {
			t.Errorf("%s %s %.40q = %d, want %d", c.method, c.path, c.body, code, c.want)
		}
	}
	if len(hub.calls) != 0 {
		t.Fatalf("hub called for bad input: %v", hub.calls)
	}
}

func TestAgentsMapsHubErrors(t *testing.T) {
	pw := `"currentPassword":"` + remotesTestPassword + `"`
	for _, c := range []struct {
		kind agents.Kind
		want int
	}{
		{agents.KindInvalid, http.StatusBadRequest},
		{agents.KindNotFound, http.StatusNotFound},
		{agents.KindConflict, http.StatusConflict},
		{agents.KindExhausted, http.StatusTooManyRequests},
		{agents.KindUnavailable, http.StatusBadGateway},
		{agents.KindInternal, http.StatusInternalServerError},
	} {
		f := agentsFixture(t, true, &stubHub{err: &agents.Error{Kind: c.kind, Msg: "hub says no"}})
		for _, r := range []struct{ method, path, body string }{
			{"GET", "/api/agents", ""},
			{"POST", "/api/agents/tokens", `{"name":"a",` + pw + `}`},
			{"DELETE", "/api/agents/tokens/" + testTokenID, ""},
			{"POST", "/api/agents/" + testAgentID + "/approve", `{"pin":"` + testPin + `",` + pw + `}`},
			{"POST", "/api/agents/" + testAgentID + "/revoke", `{` + pw + `}`},
			{"POST", "/api/agents/" + testAgentID + "/disconnect", ""},
		} {
			code, body, _ := f.do(f.admin, r.method, r.path, r.body)
			if code != c.want || body["error"] != "hub says no" {
				t.Errorf("kind %d %s %s = %d %v", c.kind, r.method, r.path, code, body)
			}
		}
		code, body, _ := f.do(f.admin, "GET", "/api/agents/status", "")
		if code != 200 || body["hubError"] != "hub says no" || body["hub"] != nil {
			t.Errorf("status with hub error = %d %v", code, body)
		}
	}
	if hubMessage(context.Canceled) != "request cancelled" || hubMessage(http.ErrBodyNotAllowed) != "fbhub call failed" {
		t.Error("hubMessage fallbacks")
	}
}

// failIf stops the test when bad holds.
func failIf(t *testing.T, bad bool, format string, args ...any) {
	t.Helper()
	if bad {
		t.Fatalf(format, args...)
	}
}

// errIf reports a failure when bad holds and goes on.
func errIf(t *testing.T, bad bool, format string, args ...any) {
	t.Helper()
	if bad {
		t.Errorf(format, args...)
	}
}
