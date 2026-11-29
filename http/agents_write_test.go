package fbhttp

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/filebrowser/filebrowser/v2/agents"
)

func wURL(op string) string { return "/api/agents/" + testAgentID + "/fs/" + op }

func TestAgentsWritesAdminOnlyAndValidated(t *testing.T) {
	hub := &stubHub{}
	f := agentsFixture(t, true, hub)
	for _, op := range []string{"upload?path=%2Fr%2Fx", "mkdir", "create", "rename", "chmod"} {
		if code, _, _ := f.do(f.user, "POST", wURL(op), `{}`); code != http.StatusForbidden {
			t.Errorf("%s as non-admin = %d", op, code)
		}
		if code, _, _ := f.do("", "POST", wURL(op), `{}`); code != http.StatusUnauthorized {
			t.Errorf("%s anonymous = %d", op, code)
		}
	}
	for _, c := range []struct{ op, body string }{
		{"upload?path=%2F", ""},
		{"upload?path=%2Fr", ""},
		{"upload?path=%2Fr%2F..%2Fx", ""},
		{"upload?path=%2Fr%2Fx&mtime=-1", ""},
		{"mkdir", `{"path":"/r"}`},
		{"mkdir", `{"path":"/r/../x"}`},
		{"mkdir", `{"path":"/r/x","extra":1}`},
		{"create", `{"path":"r/x"}`},
		{"rename", `{"from":"/r/a","to":"/other/a"}`},
		{"rename", `{"from":"/r/a","to":"/r"}`},
		{"chmod", `{"path":"/r/x","mode":2541}`},
	} {
		if code, _, _ := f.do(f.admin, "POST", wURL(c.op), c.body); code != http.StatusBadRequest {
			t.Errorf("%s %s = %d", c.op, c.body, code)
		}
	}
	if code, _, _ := f.do(f.admin, "DELETE", "/api/agents/"+testAgentID+"/fs?path=%2Fr%2Fx", ""); code == http.StatusOK {
		t.Error("a delete route exists")
	}
	if len(hub.calls) != 0 {
		t.Fatalf("hub called for refused requests: %v", hub.calls)
	}
}

func TestAgentsWritesReachTheHub(t *testing.T) {
	hub := &stubHub{}
	f := agentsFixture(t, true, hub)
	req := httptest.NewRequest("POST", wURL("upload?path="+url.QueryEscape("/r/dir/a b.txt")+"&replace=true&mtime=1234"), strings.NewReader("payload"))
	req.Header.Set("X-Auth", f.admin)
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"path":"/r/dir/a b.txt"`) || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("upload = %d %s", rec.Code, rec.Body.String())
	}
	for _, c := range []struct{ op, body string }{
		{"mkdir", `{"path":"/r/new/dir"}`},
		{"create", `{"path":"/r/empty"}`},
		{"rename", `{"from":"/r/a","to":"/r/b","replace":true}`},
		{"chmod", `{"path":"/r/b","mode":420}`},
	} {
		if code, body, _ := f.do(f.admin, "POST", wURL(c.op), c.body); code != 200 || body["name"] == "" {
			t.Errorf("%s = %d %v", c.op, code, body)
		}
	}
	want := []string{
		"put(true,0,1234,payload):/r/dir/a b.txt", "mkdir:/r/new/dir", "create:/r/empty",
		"rename(/r/a,true):/r/b", "chmod(644):/r/b",
	}
	if strings.Join(hub.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %v", hub.calls)
	}
}

func TestAgentsWritesMapErrors(t *testing.T) {
	for kind, want := range map[agents.Kind]int{
		agents.KindExists:    http.StatusConflict,
		agents.KindTooLarge:  http.StatusRequestEntityTooLarge,
		agents.KindDenied:    http.StatusForbidden,
		agents.KindIntegrity: http.StatusBadGateway,
	} {
		f := agentsFixture(t, true, &stubHub{err: &agents.Error{Kind: kind, Msg: "agent: no"}})
		for _, c := range []struct{ op, body string }{
			{"upload?path=%2Fr%2Fx", "data"},
			{"mkdir", `{"path":"/r/x"}`},
			{"rename", `{"from":"/r/a","to":"/r/b"}`},
		} {
			if code, body, _ := f.do(f.admin, "POST", wURL(c.op), c.body); code != want || body["error"] != "agent: no" {
				t.Errorf("kind %d %s = %d %v", kind, c.op, code, body)
			}
		}
	}
	f := agentsFixture(t, true, &stubHub{err: agents.ErrTooLarge})
	if code, _, _ := f.do(f.admin, "POST", wURL("upload?path=%2Fr%2Fx"), "x"); code != http.StatusRequestEntityTooLarge {
		t.Errorf("ErrTooLarge = %d", code)
	}
}

func TestAgentsPasskeyDelete(t *testing.T) {
	hub := &stubHub{}
	f := agentsFixture(t, true, hub)
	for _, op := range []string{"delete/begin", "delete"} {
		if code, _, _ := f.do(f.user, "POST", wURL(op), `{"path":"/r/x"}`); code != http.StatusForbidden {
			t.Errorf("%s as non-admin = %d", op, code)
		}
		for _, body := range []string{`{"path":"/r"}`, `{"path":"/r/../x"}`, `{"path":"/"}`, `{"path":"/r/x","bogus":1}`} {
			if code, _, _ := f.do(f.admin, "POST", wURL(op), body); code != http.StatusBadRequest {
				t.Errorf("%s %s = %d", op, body, code)
			}
		}
	}
	if code, body, _ := f.do(f.admin, "POST", wURL("delete"), `{"path":"/r/x"}`); code != http.StatusBadRequest || !strings.Contains(body["error"].(string), "passkey") {
		t.Errorf("delete without an approval = %d %v", code, body)
	}
	failIf(t, len(hub.calls) != 0, "hub called for refused requests: %v", hub.calls)
	code, body, _ := f.do(f.admin, "POST", wURL("delete/begin"), `{"path":"/r/dir","recursive":true}`)
	failIf(t, code != 200 || body["nonce"] != "bm9uY2U" || body["allow"].([]any)[0].(map[string]any)["rpId"] != "localhost", "begin = %d %v", code, body)
	code, body, _ = f.do(f.admin, "POST", wURL("delete"), `{"path":"/r/dir","recursive":true,"nonce":"bm9uY2U","approval":{"credentialId":"Y3JlZA","authenticatorData":"YQ","clientDataJSON":"Yg","signature":"c2ln"}}`)
	failIf(t, code != 200 || body["approvedBy"] != "alice", "delete = %d %v", code, body)
	failIf(t, strings.Join(hub.calls, "|") != "delete-begin:/r/dir:true|delete:/r/dir:true:bm9uY2U:c2ln", "calls = %v", hub.calls)
	g := agentsFixture(t, true, &stubHub{err: &agents.Error{Kind: agents.KindDenied, Msg: "agent: passkey approval rejected"}})
	if code, _, _ := g.do(g.admin, "POST", wURL("delete"), `{"path":"/r/x","nonce":"n","approval":{"signature":"x"}}`); code != http.StatusForbidden {
		t.Errorf("rejected approval = %d", code)
	}
}
