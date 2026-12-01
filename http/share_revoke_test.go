package fbhttp

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/filebrowser/filebrowser/v2/diskcache"
	"github.com/filebrowser/filebrowser/v2/settings"
	"github.com/filebrowser/filebrowser/v2/share"
	"github.com/filebrowser/filebrowser/v2/storage"
	"github.com/filebrowser/filebrowser/v2/users"
)

func shareRevokeSetup(t *testing.T) (scope string, st *storage.Storage, token string) {
	t.Helper()
	key := []byte("test-signing-key")
	perm := users.Permissions{Create: true, Modify: true, Rename: true, Delete: true, Share: true, Download: true}
	scope = t.TempDir()
	st = scopedUserStorage(t, scope, perm, key)
	// A second user who shares a file inside the first user's scope.
	if err := st.Users.Save(&users.User{Username: "other", Password: "pw", Perm: perm}); err != nil {
		t.Fatal(err)
	}
	return scope, st, signToken(t, perm, key)
}

func shareExists(t *testing.T, st *storage.Storage, hash string) bool {
	t.Helper()
	_, err := st.Share.GetByHash(hash)
	return err == nil
}

func serve(t *testing.T, st *storage.Storage, h handleFunc, method, path string, query url.Values, token string) int {
	t.Helper()
	req, _ := http.NewRequest(method, "/", http.NoBody)
	req.URL.Path = path
	req.URL.RawQuery = query.Encode()
	req.Header.Set("X-Auth", token)
	rec := httptest.NewRecorder()
	handle(h, "", st, &settings.Server{}).ServeHTTP(rec, req)
	return rec.Code
}

// Regression for GHSA-r6pg-pg54-rcr5: deleting a file only removed the
// deleting user's own shares, so another user's public link to it survived
// and served whatever was later created at that path.
func TestGHSA_r6pg_DeleteRevokesAllUsersShares(t *testing.T) {
	scope, st, token := shareRevokeSetup(t)
	mustWrite(t, filepath.Join(scope, "dir", "doc.txt"), "v1")
	for _, l := range []*share.Link{
		{Hash: "mine", UserID: 1, Path: "/dir/doc.txt"},
		{Hash: "theirs", UserID: 2, Path: "/dir/doc.txt"},
		{Hash: "child", UserID: 2, Path: "/dir"},
		{Hash: "sibling", UserID: 2, Path: "/dirx"},
	} {
		if err := st.Share.Save(l); err != nil {
			t.Fatal(err)
		}
	}

	if code := serve(t, st, resourceDeleteHandler(diskcache.NewNoOp()), http.MethodDelete, "/dir/doc.txt", nil, token); code != http.StatusNoContent && code != http.StatusOK {
		t.Fatalf("delete status = %d", code)
	}
	for _, h := range []string{"mine", "theirs"} {
		if shareExists(t, st, h) {
			t.Errorf("VULNERABLE: share %q survived deleting its file", h)
		}
	}
	if !shareExists(t, st, "child") || !shareExists(t, st, "sibling") {
		t.Error("deleting a file revoked shares that do not point into it")
	}

	serve(t, st, resourceDeleteHandler(diskcache.NewNoOp()), http.MethodDelete, "/dir", nil, token)
	if shareExists(t, st, "child") {
		t.Error("VULNERABLE: share of a deleted folder survived")
	}
	if !shareExists(t, st, "sibling") {
		t.Error(`deleting "/dir" revoked the share of "/dirx"`)
	}
}

// Regression for GHSA-m8v4-4w34-rrvf: renaming a shared file left the link on
// the old path, which then served any file later created there.
func TestGHSA_m8v4_RenameRevokesShares(t *testing.T) {
	scope, st, token := shareRevokeSetup(t)
	mustWrite(t, filepath.Join(scope, "a.txt"), "a")
	mustWrite(t, filepath.Join(scope, "b.txt"), "b")
	for _, l := range []*share.Link{
		{Hash: "src", UserID: 2, Path: "/a.txt"},
		{Hash: "dst", UserID: 2, Path: "/b.txt"},
	} {
		if err := st.Share.Save(l); err != nil {
			t.Fatal(err)
		}
	}

	q := url.Values{"action": {"rename"}, "destination": {"/b.txt"}, "override": {"true"}}
	if code := serve(t, st, resourcePatchHandler(diskcache.NewNoOp()), http.MethodPatch, "/a.txt", q, token); code != http.StatusOK {
		t.Fatalf("rename status = %d", code)
	}
	if shareExists(t, st, "src") {
		t.Error("VULNERABLE: share of the renamed path survived")
	}
	if shareExists(t, st, "dst") {
		t.Error("VULNERABLE: share of the replaced destination now serves the moved file")
	}
}
