package fbhttp

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gorilla/mux"

	"github.com/filebrowser/filebrowser/v2/scm"
	"github.com/filebrowser/filebrowser/v2/settings"
)

func newSCMFixture(t *testing.T, enabled bool) *remotesFixture {
	t.Helper()
	f := newRemotesFixture(t, enabledConfig(t))
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not installed")
	}
	cfg := scm.Disabled()
	if enabled {
		if cfg, err = scm.NewConfig([]string{"github.com"}, make([]byte, 32), gitBin); err != nil {
			t.Fatal(err)
		}
	}
	// Rebuild the router so the fixture serves /api/scm and /api/resources.
	st := f.st
	server := &settings.Server{Root: f.root}
	r := mux.NewRouter()
	api := r.PathPrefix("/api").Subrouter()
	monkey := func(fn handleFunc, prefix string) http.Handler { return handle(fn, prefix, st, server) }
	newSCMAPIWith(cfg, nil, st, f.root).register(api, monkey)
	api.PathPrefix("/resources").Handler(monkey(resourceGetHandler, "/api/resources")).Methods("GET")
	f.router = r
	t.Cleanup(func() { scm.Protect(nil) })
	return f
}

func TestSCMDisabledRegistersOnlyStatus(t *testing.T) {
	f := newSCMFixture(t, false)
	code, obj, _ := f.do(f.admin, "GET", "/api/scm/status", "")
	if code != 200 || obj["enabled"] != false {
		t.Fatalf("status: %d %v", code, obj)
	}
	if code, _, _ := f.do(f.admin, "GET", "/api/scm/repos", ""); code != http.StatusNotFound && code != http.StatusMethodNotAllowed {
		t.Fatalf("repos routed while disabled: %d", code)
	}
}

func TestSCMAdminOnly(t *testing.T) {
	f := newSCMFixture(t, true)
	for _, c := range []struct{ m, p string }{
		{"GET", "/api/scm/status"}, {"GET", "/api/scm/repos"}, {"POST", "/api/scm/repos"},
		{"GET", "/api/scm/tokens"}, {"POST", "/api/scm/repos/1/commit"}, {"POST", "/api/scm/repos/1/push"},
	} {
		if code, _, _ := f.do(f.user, c.m, c.p, "{}"); code != http.StatusForbidden {
			t.Errorf("%s %s as non-admin: %d", c.m, c.p, code)
		}
	}
}

func TestSCMRepositoryFlow(t *testing.T) {
	f := newSCMFixture(t, true)

	// init a new repository in a folder that does not exist yet
	code, obj, _ := f.do(f.admin, "POST", "/api/scm/repos", `{"path":"/proj","mode":"init","authorName":"Ada","authorEmail":"ada@example.com"}`)
	if code != 200 {
		t.Fatalf("init: %d %v", code, obj)
	}
	id := int(obj["repo"].(map[string]any)["id"].(float64))
	base := "/api/scm/repos/" + itoa(id)

	if err := os.WriteFile(filepath.Join(f.root, "proj", "a.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, obj, _ = f.do(f.admin, "GET", base+"/status", "")
	st := obj["status"].(map[string]any)
	if code != 200 || len(st["untracked"].([]any)) != 1 || st["branch"] != "main" {
		t.Fatalf("status: %d %v", code, obj)
	}
	if code, obj, _ = f.do(f.admin, "POST", base+"/commit", `{"message":"first","stageAll":true}`); code != 200 || obj["sha"] == "" {
		t.Fatalf("commit: %d %v", code, obj)
	}
	code, obj, _ = f.do(f.admin, "GET", base+"/log", "")
	commits := obj["commits"].([]any)
	if code != 200 || len(commits) != 1 || commits[0].(map[string]any)["author"] != "Ada" {
		t.Fatalf("log: %d %v", code, obj)
	}

	// branch create+switch and list
	if code, obj, _ = f.do(f.admin, "POST", base+"/branches", `{"name":"feature","switch":true}`); code != 204 {
		t.Fatalf("branch: %d %v", code, obj)
	}
	if code, _, arr := f.do(f.admin, "GET", base+"/branches", ""); code != 200 || len(arr) != 2 {
		t.Fatalf("branches: %d %v", code, arr)
	}
	if code, _, _ := f.do(f.admin, "POST", base+"/branches", `{"name":"--upload-pack=x"}`); code != 400 {
		t.Fatalf("option-like branch name: %d", code)
	}

	// discard needs confirm
	if code, _, _ := f.do(f.admin, "POST", base+"/discard", `{"paths":["a.txt"]}`); code != 400 {
		t.Fatalf("discard without confirm: %d", code)
	}

	// .git is unreachable through the file API — even for an admin
	if code, _, _ := f.do(f.admin, "GET", "/api/resources/proj/.git/config", ""); code != http.StatusForbidden && code != http.StatusNotFound {
		t.Fatalf(".git via resources: %d", code)
	}
	if code, _, _ := f.do(f.admin, "GET", "/api/resources/proj/a.txt", ""); code != 200 {
		t.Fatalf("regular file via resources: %d", code)
	}

	// lookup from the file view
	code, obj, _ = f.do(f.admin, "GET", "/api/scm/lookup?path=/proj/sub/x", "")
	if code != 200 || obj["branch"] != "feature" {
		t.Fatalf("lookup: %d %v", code, obj)
	}

	// remote URL policy: https + allowed host only
	if code, _, _ := f.do(f.admin, "PUT", base, `{"remoteUrl":"file:///etc"}`); code != 400 {
		t.Fatalf("file:// remote: %d", code)
	}
	if code, _, _ := f.do(f.admin, "PUT", base, `{"remoteUrl":"https://evil.example/x/y"}`); code != 403 {
		t.Fatalf("disallowed host: %d", code)
	}
	if code, obj, _ := f.do(f.admin, "PUT", base, `{"remoteUrl":"https://github.com/o/r.git","pullMode":"rebase"}`); code != 200 || obj["pullMode"] != "rebase" {
		t.Fatalf("update: %d %v", code, obj)
	}

	// a hostile config makes the repository refused
	cmd := exec.Command("git", "config", "--local", "core.fsmonitor", "touch /tmp/pwned")
	cmd.Dir = filepath.Join(f.root, "proj")
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if code, obj, _ := f.do(f.admin, "GET", base+"/status", ""); code != http.StatusConflict || !strings.Contains(obj["error"].(string), "core.fsmonitor") {
		t.Fatalf("unsafe repo: %d %v", code, obj)
	}

	// unregister never deletes files, and lifts the .git protection
	if code, _, _ := f.do(f.admin, "DELETE", base, ""); code != 204 {
		t.Fatalf("unregister: %d", code)
	}
	if _, err := os.Stat(filepath.Join(f.root, "proj", ".git")); err != nil {
		t.Fatal("unregister deleted files")
	}
}

func TestSCMTokens(t *testing.T) {
	f := newSCMFixture(t, true)
	secret := "github_pat_1234567890abcdef"
	if code, _, _ := f.do(f.admin, "POST", "/api/scm/tokens", `{"name":"gh","token":"`+secret+`","currentPassword":"wrong"}`); code != 403 {
		t.Fatalf("create without reauth: %d", code)
	}
	code, obj, _ := f.do(f.admin, "POST", "/api/scm/tokens", `{"name":"gh","token":"`+secret+`","currentPassword":"`+remotesTestPassword+`"}`)
	if code != 200 || obj["hint"] != "gith…cdef" || obj["host"] != "github.com" {
		t.Fatalf("create: %d %v", code, obj)
	}
	code, _, arr := f.do(f.admin, "GET", "/api/scm/tokens", "")
	if code != 200 || len(arr) != 1 {
		t.Fatalf("list: %d %v", code, arr)
	}
	for _, v := range arr[0].(map[string]any) {
		if s, ok := v.(string); ok && strings.Contains(s, "1234567890") {
			t.Fatal("token secret leaked in API")
		}
	}
	if _, ok := arr[0].(map[string]any)["tokenBox"]; ok {
		t.Fatal("sealed box exposed")
	}
	// in use → cannot delete
	tid := int(arr[0].(map[string]any)["id"].(float64))
	if code, obj, _ := f.do(f.admin, "POST", "/api/scm/repos", `{"path":"/r","mode":"init","tokenId":`+itoa(tid)+`}`); code != 200 {
		t.Fatalf("init with token: %d %v", code, obj)
	}
	if code, _, _ := f.do(f.admin, "DELETE", "/api/scm/tokens/"+itoa(tid), `{"currentPassword":"`+remotesTestPassword+`"}`); code != http.StatusConflict {
		t.Fatalf("delete in-use token: %d", code)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
