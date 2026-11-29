package agents

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/filebrowser/filebrowser/v2/agents/hubpb"
)

// fakeHub is an in-process fbhub control API. fail, when set, is returned
// by every call.
type fakeHub struct {
	hubpb.UnimplementedHubServer
	fail error
	got  []string
}

func (f *fakeHub) Status(context.Context, *hubpb.StatusRequest) (*hubpb.StatusResponse, error) {
	if f.fail != nil {
		return nil, f.fail
	}
	return &hubpb.StatusResponse{HubPin: "sha256:hub", Version: "1.2.3", Sessions: 1}, nil
}

func (f *fakeHub) ListAgents(context.Context, *hubpb.ListAgentsRequest) (*hubpb.ListAgentsResponse, error) {
	if f.fail != nil {
		return nil, f.fail
	}
	return &hubpb.ListAgentsResponse{Agents: []*hubpb.AgentInfo{{
		AgentId: "a1", Pin: "p1", RemoteAddr: "10.8.0.7:4000", AgentVersion: "0.1.0",
		Os: "linux", Arch: "x86_64", Hostname: "web-1", ConnectedUnixMs: 10, LastHeartbeatUnixMs: 20,
		Policy: &hubpb.Policy{
			Roots:      []*hubpb.RootInfo{{Name: "logs", Path: "/var/log/app", Mode: "ro"}},
			MaxStreams: 4, MaxBandwidthBps: 100, RpcTimeoutSecs: 120, DenyGlobs: []string{"**/*.pem"},
		},
	}}}, nil
}

func (f *fakeHub) ListEnrollments(context.Context, *hubpb.ListEnrollmentsRequest) (*hubpb.ListEnrollmentsResponse, error) {
	if f.fail != nil {
		return nil, f.fail
	}
	return &hubpb.ListEnrollmentsResponse{
		Agents: []*hubpb.Enrollment{
			{AgentId: "a1", Pin: "p1", Name: "web-1", State: hubpb.AgentState_AGENT_STATE_ACTIVE, Connected: true},
			{AgentId: "a2", Pin: "p2", Name: "db-1", State: hubpb.AgentState_AGENT_STATE_PENDING},
			{AgentId: "a3", Pin: "p3", Name: "old", State: hubpb.AgentState_AGENT_STATE_REVOKED},
			{AgentId: "a4", Name: "odd", State: hubpb.AgentState_AGENT_STATE_UNSPECIFIED},
		},
		Tokens: []*hubpb.TokenInfo{{TokenId: "t1", Name: "next", ExpiresUnixMs: 99}},
	}, nil
}

func (f *fakeHub) Disconnect(_ context.Context, r *hubpb.DisconnectRequest) (*hubpb.DisconnectResponse, error) {
	f.got = append(f.got, "disconnect:"+r.GetAgentId())
	if f.fail != nil {
		return nil, f.fail
	}
	return &hubpb.DisconnectResponse{WasConnected: true}, nil
}

func (f *fakeHub) IssueToken(_ context.Context, r *hubpb.IssueTokenRequest) (*hubpb.IssueTokenResponse, error) {
	f.got = append(f.got, "issue:"+r.GetName()+"/"+r.GetExpectedHost())
	if f.fail != nil {
		return nil, f.fail
	}
	return &hubpb.IssueTokenResponse{TokenId: "t2", Enrollment: "fbe1.secret", ExpiresUnixMs: 5}, nil
}

func (f *fakeHub) CancelToken(_ context.Context, r *hubpb.CancelTokenRequest) (*hubpb.CancelTokenResponse, error) {
	f.got = append(f.got, "cancel:"+r.GetTokenId())
	if f.fail != nil {
		return nil, f.fail
	}
	return &hubpb.CancelTokenResponse{WasOutstanding: true}, nil
}

func (f *fakeHub) Approve(_ context.Context, r *hubpb.ApproveRequest) (*hubpb.ApproveResponse, error) {
	f.got = append(f.got, "approve:"+r.GetAgentId()+"/"+r.GetPin())
	if f.fail != nil {
		return nil, f.fail
	}
	return &hubpb.ApproveResponse{Agent: &hubpb.Enrollment{AgentId: r.GetAgentId(), State: hubpb.AgentState_AGENT_STATE_ACTIVE}}, nil
}

func (f *fakeHub) RotateKey(_ context.Context, r *hubpb.RotateKeyRequest) (*hubpb.RotateKeyResponse, error) {
	f.got = append(f.got, "rotate:"+r.GetAgentId())
	if f.fail != nil {
		return nil, f.fail
	}
	if r.GetAgentId() == "bad-answer" {
		return &hubpb.RotateKeyResponse{NewAgentId: "x", NewPin: "y"}, nil
	}
	return &hubpb.RotateKeyResponse{NewAgentId: "bbbbbbbbbbbbbbbbbbbbbbbbbb", NewPin: "sha256:" + strings.Repeat("A", 43), Completed: true}, nil
}

func (f *fakeHub) BeginHubRotation(context.Context, *hubpb.BeginHubRotationRequest) (*hubpb.HubRotationResponse, error) {
	f.got = append(f.got, "hub-rotate")
	if f.fail != nil {
		return nil, f.fail
	}
	return &hubpb.HubRotationResponse{HubPin: "sha256:" + strings.Repeat("A", 43), NextHubPin: "sha256:" + strings.Repeat("B", 43), UnackedAgents: []string{"db-1"}}, nil
}

func (f *fakeHub) FinishHubRotation(_ context.Context, r *hubpb.FinishHubRotationRequest) (*hubpb.HubRotationResponse, error) {
	f.got = append(f.got, "hub-finish")
	if !r.GetForce() {
		return nil, status.Error(codes.FailedPrecondition, "1 active agent(s) haven't recorded the new hub key yet")
	}
	// A finish must not report a next key: a malformed answer.
	return &hubpb.HubRotationResponse{HubPin: "sha256:" + strings.Repeat("B", 43), NextHubPin: "sha256:" + strings.Repeat("C", 43)}, nil
}

func (f *fakeHub) Revoke(_ context.Context, r *hubpb.RevokeRequest) (*hubpb.RevokeResponse, error) {
	f.got = append(f.got, "revoke:"+r.GetAgentId())
	if f.fail != nil {
		return nil, f.fail
	}
	return &hubpb.RevokeResponse{Agent: &hubpb.Enrollment{AgentId: r.GetAgentId(), State: hubpb.AgentState_AGENT_STATE_REVOKED}, WasConnected: true}, nil
}

// serve starts f on a fresh Unix socket (short path: macOS limits sun_path
// to 104 bytes) and returns a client for it.
func serve(t *testing.T, f *fakeHub) *Client {
	t.Helper()
	return serveImpl(t, f)
}

// serveImpl serves any Hub implementation the same way.
func serveImpl(t *testing.T, f hubpb.HubServer) *Client {
	t.Helper()
	dir, err := os.MkdirTemp("", "fbh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "c.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	hubpb.RegisterHubServer(srv, f)
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(srv.Stop)
	c, err := Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestClientCallsEveryRPC(t *testing.T) {
	f := &fakeHub{}
	c := serve(t, f)
	ctx := context.Background()

	st, err := c.Status(ctx)
	failIf(t, err != nil || st.HubPin != "sha256:hub" || st.Version != "1.2.3" || st.Sessions != 1, "Status = %+v, %v", st, err)
	ss, err := c.Sessions(ctx)
	failIf(t, err != nil || len(ss) != 1 || ss[0].Hostname != "web-1" || ss[0].LastHeartbeatUnixMs != 20, "Sessions = %+v, %v", ss, err)
	if p := ss[0].Policy; p == nil || len(p.Roots) != 1 || p.Roots[0].Path != "/var/log/app" || p.MaxStreams != 4 || p.DenyGlobs[0] != "**/*.pem" {
		t.Fatalf("Policy = %+v", ss[0].Policy)
	}
	recs, toks, err := c.Enrollments(ctx)
	failIf(t, err != nil || len(recs) != 4 || len(toks) != 1 || toks[0].TokenID != "t1", "Enrollments = %+v %+v, %v", recs, toks, err)
	want := []State{StateActive, StatePending, StateRevoked, StateUnknown}
	for i, s := range want {
		errIf(t, recs[i].State != s, "record %d state = %s, want %s", i, recs[i].State, s)
	}
	if !recs[0].Connected {
		t.Error("connected flag lost")
	}
	if was, err := c.Disconnect(ctx, "a1"); err != nil || !was {
		t.Fatalf("Disconnect = %t, %v", was, err)
	}
	iss, err := c.IssueToken(ctx, "web-2", "web-2.example", 60)
	failIf(t, err != nil || iss.Enrollment != "fbe1.secret" || iss.TokenID != "t2", "IssueToken = %+v, %v", iss, err)
	if was, err := c.CancelToken(ctx, "t2"); err != nil || !was {
		t.Fatalf("CancelToken = %t, %v", was, err)
	}
	rec, err := c.Approve(ctx, "a2", "sha256:x")
	failIf(t, err != nil || rec.State != StateActive, "Approve = %+v, %v", rec, err)
	rec, was, err := c.Revoke(ctx, "a1")
	failIf(t, err != nil || rec.State != StateRevoked || !was, "Revoke = %+v %t, %v", rec, was, err)
	rot, err := c.RotateKey(ctx, "a1")
	failIf(t, err != nil || rot.NewAgentID != "bbbbbbbbbbbbbbbbbbbbbbbbbb" || !rot.Completed, "RotateKey = %+v, %v", rot, err)
	if _, err := c.RotateKey(ctx, "bad-answer"); err == nil {
		t.Fatal("malformed rotation answer accepted")
	}
	hr, err := c.BeginHubRotation(ctx)
	failIf(t, err != nil || hr.NextHubPin != "sha256:"+strings.Repeat("B", 43) || len(hr.Unacked) != 1, "BeginHubRotation = %+v, %v", hr, err)
	if _, err := c.FinishHubRotation(ctx, false); err == nil {
		t.Fatal("finish with unacked agents accepted")
	} else if e, ok := AsError(err); !ok || e.Kind != KindConflict {
		t.Fatalf("finish error = %v", err)
	}
	if _, err := c.FinishHubRotation(ctx, true); err == nil {
		t.Fatal("finish answer with a next key accepted")
	}
	wantCalls := []string{"disconnect:a1", "issue:web-2/web-2.example", "cancel:t2", "approve:a2/sha256:x", "revoke:a1", "rotate:a1", "rotate:bad-answer", "hub-rotate", "hub-finish", "hub-finish"}
	failIf(t, len(f.got) != len(wantCalls), "calls = %v", f.got)
	for i := range wantCalls {
		errIf(t, f.got[i] != wantCalls[i], "call %d = %s, want %s", i, f.got[i], wantCalls[i])
	}
}

func TestClientMapsErrors(t *testing.T) {
	cases := []struct {
		code codes.Code
		msg  string
		kind Kind
		show string
	}{
		{codes.InvalidArgument, "name must be 1-64", KindInvalid, "name must be 1-64"},
		{codes.NotFound, "no agent x", KindNotFound, "no agent x"},
		{codes.AlreadyExists, "name taken", KindExists, "name taken"},
		{codes.OutOfRange, "too big", KindTooLarge, "too big"},
		{codes.FailedPrecondition, "fingerprint does not match", KindConflict, "fingerprint does not match"},
		{codes.ResourceExhausted, "too many tokens", KindExhausted, "too many tokens"},
		{codes.Unavailable, "the agent listener is not serving yet", KindUnavailable, "the agent listener is not serving yet"},
		{codes.Internal, "registry failure", KindInternal, "fbhub error: registry failure"},
	}
	for _, c := range cases {
		cl := serve(t, &fakeHub{fail: status.Error(c.code, c.msg)})
		ctx := context.Background()
		calls := []func() error{
			func() error { _, err := cl.Status(ctx); return err },
			func() error { _, err := cl.Sessions(ctx); return err },
			func() error { _, _, err := cl.Enrollments(ctx); return err },
			func() error { _, err := cl.Disconnect(ctx, "a"); return err },
			func() error { _, err := cl.IssueToken(ctx, "n", "", 0); return err },
			func() error { _, err := cl.CancelToken(ctx, "t"); return err },
			func() error { _, err := cl.Approve(ctx, "a", "p"); return err },
			func() error { _, _, err := cl.Revoke(ctx, "a"); return err },
			func() error { _, err := cl.RotateKey(ctx, "a"); return err },
		}
		for i, call := range calls {
			e, ok := AsError(call())
			if !ok || e.Kind != c.kind || e.Msg != c.show {
				t.Errorf("%v call %d: got %+v", c.code, i, e)
			}
		}
	}
}

func TestClientUnreachableSocket(t *testing.T) {
	c, err := Dial(filepath.Join(t.TempDir(), "nothing.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, err = c.Status(context.Background())
	e, ok := AsError(err)
	if !ok || e.Kind != KindUnavailable {
		t.Fatalf("got %v", err)
	}
	if e.Msg == "" || len(e.Msg) > 200 {
		t.Fatalf("message %q", e.Msg)
	}
	if _, ok := AsError(nil); ok {
		t.Fatal("AsError(nil)")
	}
	if classify(nil) != nil {
		t.Fatal("classify(nil)")
	}
	if e, _ := AsError(classify(os.ErrClosed)); e.Kind != KindInternal {
		t.Fatal("non-status error")
	}
}

// must stops the test on err.
func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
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
