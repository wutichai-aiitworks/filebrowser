package fbhttp

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/filebrowser/filebrowser/v2/agents"
)

func fsURL(op, p string) string {
	base := "/api/agents/" + testAgentID + "/fs"
	if op != "" {
		base += "/" + op
	}
	return base + "?path=" + url.QueryEscape(p)
}

func TestAgentsFSAdminOnlyAndValidated(t *testing.T) {
	hub := &stubHub{}
	f := agentsFixture(t, true, hub)
	for _, op := range []string{"", "stat", "download"} {
		if code, _, _ := f.do(f.user, "GET", fsURL(op, "/r/a"), ""); code != http.StatusForbidden {
			t.Errorf("%s as non-admin = %d", op, code)
		}
		if code, _, _ := f.do("", "GET", fsURL(op, "/r/a"), ""); code != http.StatusUnauthorized {
			t.Errorf("%s anonymous = %d", op, code)
		}
		for _, bad := range []string{"/r/../etc", "r", "/r//a", "/r/a/", "/r/a\x00", "/bad root"} {
			if code, _, _ := f.do(f.admin, "GET", fsURL(op, bad), ""); code != http.StatusBadRequest {
				t.Errorf("%s %q = %d", op, bad, code)
			}
		}
	}
	if code, _, _ := f.do(f.admin, "GET", fsURL("download", "/"), ""); code != http.StatusBadRequest {
		t.Errorf("download of / = %d", code)
	}
	if len(hub.calls) != 0 {
		t.Fatalf("hub called for refused requests: %v", hub.calls)
	}
	if code, _, _ := f.do(f.admin, "GET", "/api/agents/NOT-AN-ID/fs?path=/", ""); code == http.StatusOK {
		t.Error("bad agent id routed")
	}
	g := agentsFixture(t, false, nil)
	if code, _, _ := g.do(g.admin, "GET", fsURL("", "/"), ""); code == http.StatusOK {
		t.Error("fs served while disabled")
	}
}

func TestAgentsFSListSortsAndBuildsPaths(t *testing.T) {
	f := agentsFixture(t, true, &stubHub{})
	code, body, _ := f.do(f.admin, "GET", fsURL("", "/r/sub"), "")
	if code != http.StatusOK || body["path"] != "/r/sub" || body["skipped"] != float64(1) {
		t.Fatalf("list = %d %v", code, body)
	}
	var got []string
	for _, e := range body["entries"].([]any) {
		got = append(got, e.(map[string]any)["path"].(string))
	}
	want := []string{"/r/sub/a", "/r/sub/b", "/r/sub/a.log", "/r/sub/z.txt"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("entries = %v, want %v", got, want)
		}
	}
	code, body, _ = f.do(f.admin, "GET", "/api/agents/"+testAgentID+"/fs", "")
	if code != http.StatusOK || body["path"] != "/" || body["entries"].([]any)[0].(map[string]any)["path"] != "/a" {
		t.Fatalf("default path / = %d %v", code, body)
	}
	code, body, _ = f.do(f.admin, "GET", fsURL("stat", "/r/sub"), "")
	if code != http.StatusOK || body["kind"] != "dir" || body["path"] != "/r/sub" {
		t.Fatalf("stat = %d %v", code, body)
	}
}

func TestAgentsFSMapsErrors(t *testing.T) {
	for kind, want := range map[agents.Kind]int{
		agents.KindNotFound:    http.StatusNotFound,
		agents.KindDenied:      http.StatusForbidden,
		agents.KindIntegrity:   http.StatusBadGateway,
		agents.KindUnavailable: http.StatusBadGateway,
		agents.KindConflict:    http.StatusConflict,
		agents.KindExhausted:   http.StatusTooManyRequests,
	} {
		f := agentsFixture(t, true, &stubHub{err: &agents.Error{Kind: kind, Msg: "agent: nope"}})
		for _, op := range []string{"", "stat", "download"} {
			code, body, _ := f.do(f.admin, "GET", fsURL(op, "/r/a"), "")
			if code != want || body["error"] != "agent: nope" {
				t.Errorf("kind %d op %q = %d %v", kind, op, code, body)
			}
		}
	}
}

func TestAgentsFSDownload(t *testing.T) {
	f := agentsFixture(t, true, &stubHub{})
	req := httptest.NewRequest("GET", fsURL("download", "/r/ré port.txt"), nil)
	req.Header.Set("X-Auth", f.admin)
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	h := rec.Header()
	if rec.Code != 200 || rec.Body.String() != "hello" {
		t.Fatalf("download = %d %q", rec.Code, rec.Body.String())
	}
	for k, v := range map[string]string{
		"Content-Type":            "application/octet-stream",
		"Content-Length":          "5",
		"X-Content-Type-Options":  "nosniff",
		"Content-Security-Policy": "default-src 'none'; sandbox",
		"Cache-Control":           "no-store",
		"Content-Disposition":     "attachment; filename*=utf-8''r%C3%A9%20port.txt",
	} {
		if h.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, h.Get(k), v)
		}
	}
}

// A stream that fails after the headers must abort the connection, so the
// browser can't save a cut file as complete.
func TestAgentsFSDownloadAbortsOnMidStreamFailure(t *testing.T) {
	hub := &stubHub{readErr: &agents.Error{Kind: agents.KindIntegrity, Msg: "agent file checksum mismatch"}}
	f := agentsFixture(t, true, hub)
	srv := httptest.NewServer(f.router)
	defer srv.Close()
	req, _ := http.NewRequest("GET", srv.URL+fsURL("download", "/r/a.bin"), nil)
	req.Header.Set("X-Auth", f.admin)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return // aborted before the (still buffered) headers went out
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err == nil {
		t.Fatalf("cut stream read cleanly as %q", b)
	}
}
