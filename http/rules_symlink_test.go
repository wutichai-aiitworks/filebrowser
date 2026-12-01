package fbhttp

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/filebrowser/filebrowser/v2/diskcache"
	"github.com/filebrowser/filebrowser/v2/settings"
	"github.com/filebrowser/filebrowser/v2/users"
)

// Regression for GHSA-7w29-q235-57m9: rules are evaluated on the path a
// request names, so a symlink at an allowed path aliased a rule-denied one:
// /allowed/link -> /denied gave read and write access to /denied.
func TestGHSA_7w29_SymlinkCannotAliasDeniedPath(t *testing.T) {
	for _, followExternal := range []bool{false, true} {
		name := "scoped"
		if followExternal {
			name = "followExternalSymlinks"
		}
		t.Run(name, func(t *testing.T) { testSymlinkAlias(t, followExternal) })
	}
}

func testSymlinkAlias(t *testing.T, followExternal bool) {
	key := []byte("test-signing-key")
	perm := users.Permissions{Create: true, Modify: true, Download: true}
	scope := t.TempDir()

	secret := filepath.Join(scope, "denied", "secret.txt")
	mustWrite(t, secret, "SECRET")
	mustWrite(t, filepath.Join(scope, "public", "ok.txt"), "public")
	if err := os.MkdirAll(filepath.Join(scope, "allowed"), 0o755); err != nil {
		t.Fatal(err)
	}
	links := map[string]string{
		"dir-link":  filepath.Join("..", "denied"),
		"file-link": filepath.Join("..", "denied", "secret.txt"),
		"ok-link":   filepath.Join("..", "public", "ok.txt"),
	}
	for link, target := range links {
		if err := os.Symlink(target, filepath.Join(scope, "allowed", link)); err != nil {
			t.Skipf("cannot create symlink: %v", err)
		}
	}

	st := denyRuleStorage(t, scope, "/denied", perm, key)
	st.Users.(*customFSUser).followExternal = followExternal
	server := &settings.Server{}
	token := signToken(t, perm, key)

	do := func(h handleFunc, method, target, body string) *httptest.ResponseRecorder {
		t.Helper()
		req, _ := http.NewRequest(method, target, strings.NewReader(body))
		req.Header.Set("X-Auth", token)
		rec := httptest.NewRecorder()
		handle(h, "", st, server).ServeHTTP(rec, req)
		return rec
	}

	for _, target := range []string{"/allowed/file-link", "/allowed/dir-link/secret.txt"} {
		if rec := do(rawHandler, http.MethodGet, target, ""); strings.Contains(rec.Body.String(), "SECRET") {
			t.Errorf("VULNERABLE: read denied file through %s (status %d)", target, rec.Code)
		}
		if rec := do(resourceGetHandler, http.MethodGet, target, ""); strings.Contains(rec.Body.String(), "SECRET") {
			t.Errorf("VULNERABLE: resource GET of %s leaked the denied file", target)
		}
	}

	do(resourcePutHandler, http.MethodPut, "/allowed/file-link", "pwned")
	do(resourcePostHandler(diskcache.NewNoOp()), http.MethodPost, "/allowed/file-link?override=true", "pwned")
	if got, _ := os.ReadFile(secret); string(got) != "SECRET" {
		t.Errorf("VULNERABLE: denied file overwritten through a symlink: %q", got)
	}

	do(resourcePostHandler(diskcache.NewNoOp()), http.MethodPost, "/allowed/dir-link/planted.txt", "x")
	if _, err := os.Stat(filepath.Join(scope, "denied", "planted.txt")); err == nil {
		t.Error("VULNERABLE: created a file inside the denied directory through a symlink")
	}

	listing := do(resourceGetHandler, http.MethodGet, "/allowed/", "").Body.String()
	for _, hidden := range []string{"dir-link", "file-link"} {
		if strings.Contains(listing, `"`+hidden+`"`) {
			t.Errorf("listing shows %s, whose target is denied: %s", hidden, listing)
		}
	}

	// A link to an allowed target keeps working.
	if rec := do(rawHandler, http.MethodGet, "/allowed/ok-link", ""); rec.Code != http.StatusOK || rec.Body.String() != "public" {
		t.Errorf("allowed symlink broke: status %d body %q", rec.Code, rec.Body.String())
	}
	if !strings.Contains(listing, `"ok-link"`) {
		t.Errorf("listing hides ok-link: %s", listing)
	}
}

// On a case-insensitive filesystem a link to ../DENIED/secret.txt reaches
// /denied/secret.txt; the resolved path must be matched case-insensitively.
func TestGHSA_7w29_SymlinkCaseVariant(t *testing.T) {
	key := []byte("test-signing-key")
	perm := users.Permissions{Download: true}
	scope := t.TempDir()
	mustWrite(t, filepath.Join(scope, "denied", "secret.txt"), "SECRET")
	if _, err := os.Stat(filepath.Join(scope, "DENIED", "secret.txt")); err != nil {
		t.Skip("filesystem is case-sensitive")
	}
	if err := os.Symlink(filepath.Join("DENIED", "secret.txt"), filepath.Join(scope, "link")); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}

	st := denyRuleStorage(t, scope, "/denied", perm, key)
	req, _ := http.NewRequest(http.MethodGet, "/link", http.NoBody)
	req.Header.Set("X-Auth", signToken(t, perm, key))
	rec := httptest.NewRecorder()
	handle(rawHandler, "", st, &settings.Server{CaseInsensitiveFs: true}).ServeHTTP(rec, req)
	if strings.Contains(rec.Body.String(), "SECRET") {
		t.Fatalf("VULNERABLE: case-variant symlink read the denied file (status %d)", rec.Code)
	}
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
