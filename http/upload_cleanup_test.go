package fbhttp

import (
	"errors"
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

// Regression for GHSA-c4fr-5f24-4wrj: POST ?override=true at a directory made
// the write fail, and the failure cleanup then ran RemoveAll on the directory.
// A user without Perm.Delete could wipe a whole tree, including children that
// a rule denies them.
func TestGHSA_c4fr_UploadToDirRejected(t *testing.T) {
	key := []byte("test-signing-key")
	perm := users.Permissions{Create: true, Modify: true} // no Delete
	userScope := t.TempDir()
	secret := filepath.Join(userScope, "src", "secret", "marker.txt")
	if err := os.MkdirAll(filepath.Dir(secret), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	st := denyRuleStorage(t, userScope, "/src/secret", perm, key)

	for _, target := range []string{"/src?override=true", "/src"} {
		req, _ := http.NewRequest(http.MethodPost, target, strings.NewReader("x"))
		req.Header.Set("X-Auth", signToken(t, perm, key))
		rec := httptest.NewRecorder()
		handle(resourcePostHandler(diskcache.NewNoOp()), "", st, &settings.Server{}).ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Errorf("POST %s: status = %d, want 400", target, rec.Code)
		}
		if _, err := os.Stat(secret); err != nil {
			t.Fatalf("VULNERABLE: POST %s removed the directory tree: %v", target, err)
		}
	}
}

// A failed overwrite must not delete the file that was there before, and a
// failed new upload must not leave a partial file behind.
func TestUploadFailureCleanupOnlyRemovesNewFiles(t *testing.T) {
	key := []byte("test-signing-key")
	perm := users.Permissions{Create: true, Modify: true}
	userScope := t.TempDir()
	existing := filepath.Join(userScope, "keep.txt")
	if err := os.WriteFile(existing, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	st := scopedUserStorage(t, userScope, perm, key)

	post := func(target string) int {
		req, _ := http.NewRequest(http.MethodPost, target, failingReader{})
		req.Header.Set("X-Auth", signToken(t, perm, key))
		rec := httptest.NewRecorder()
		handle(resourcePostHandler(diskcache.NewNoOp()), "", st, &settings.Server{}).ServeHTTP(rec, req)
		return rec.Code
	}

	if code := post("/new.txt"); code < 400 {
		t.Fatalf("failed upload returned %d", code)
	}
	if _, err := os.Stat(filepath.Join(userScope, "new.txt")); !os.IsNotExist(err) {
		t.Errorf("partial new file left behind (stat err = %v)", err)
	}

	if code := post("/keep.txt?override=true"); code < 400 {
		t.Fatalf("failed overwrite returned %d", code)
	}
	if _, err := os.Stat(existing); err != nil {
		t.Errorf("failed overwrite deleted the existing file: %v", err)
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("client went away") }
