package fbhttp

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/filebrowser/filebrowser/v2/settings"
	"github.com/filebrowser/filebrowser/v2/users"
)

func TestParseSheetsConfig(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

	if c := parseSheetsConfig(env(nil)); c.Enabled || c.MaxBytes != defaultSheetsMaxBytes {
		t.Fatalf("default config = %+v", c)
	}
	if c := parseSheetsConfig(env(map[string]string{envSheetsEnable: "true", envSheetsMaxBytes: "1048576"})); !c.Enabled || c.MaxBytes != 1<<20 {
		t.Fatalf("enabled config = %+v", c)
	}
	if c := parseSheetsConfig(env(map[string]string{envSheetsMaxBytes: "-5"})); c.MaxBytes != defaultSheetsMaxBytes {
		t.Fatalf("negative size must fall back to default, got %d", c.MaxBytes)
	}
	if c := parseSheetsConfig(env(map[string]string{envSheetsMaxBytes: "99999999999"})); c.MaxBytes != maxSheetsMaxBytes {
		t.Fatalf("size must be capped, got %d", c.MaxBytes)
	}
}

func TestEtagMatches(t *testing.T) {
	cases := []struct {
		header, current string
		want            bool
	}{
		{`"abc"`, `"abc"`, true},
		{`*`, `"abc"`, true},
		{`"x", "abc"`, `"abc"`, true},
		{`"x"`, `"abc"`, false},
		{`W/"abc"`, `"abc"`, false}, // weak validators never match a strong comparison
	}
	for _, c := range cases {
		if got := etagMatches(c.header, c.current); got != c.want {
			t.Errorf("etagMatches(%q, %q) = %v, want %v", c.header, c.current, got, c.want)
		}
	}
}

func TestResourcePutIfMatch(t *testing.T) {
	scope := t.TempDir()
	target := filepath.Join(scope, "book.csv")
	if err := os.WriteFile(target, []byte("a,b\n1,2\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	key := []byte("test-signing-key")
	perm := users.Permissions{Modify: true, Download: true}
	st := scopedUserStorage(t, scope, perm, key)
	token := signToken(t, perm, key)

	put := func(body, ifMatch string) *httptest.ResponseRecorder {
		req, _ := http.NewRequest(http.MethodPut, "/book.csv", strings.NewReader(body))
		req.Header.Set("X-Auth", token)
		if ifMatch != "" {
			req.Header.Set("If-Match", ifMatch)
		}
		rec := httptest.NewRecorder()
		handle(resourcePutHandler, "", st, &settings.Server{}).ServeHTTP(rec, req)
		return rec
	}
	rawETag := func() string {
		req, _ := http.NewRequest(http.MethodGet, "/book.csv", http.NoBody)
		req.Header.Set("X-Auth", token)
		rec := httptest.NewRecorder()
		handle(rawHandler, "", st, &settings.Server{}).ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("raw GET status = %d", rec.Code)
		}
		return rec.Header().Get("ETag")
	}

	loaded := rawETag()
	if loaded == "" {
		t.Fatal("raw GET must expose an ETag")
	}

	// 1. Matching If-Match saves and returns the new validator.
	rec := put("a,b\n1,3\n", loaded)
	if rec.Code != http.StatusOK {
		t.Fatalf("matching If-Match: status = %d", rec.Code)
	}
	fresh := rec.Header().Get("ETag")
	if fresh == "" || fresh == loaded {
		t.Fatalf("save must return a new ETag, got %q (was %q)", fresh, loaded)
	}
	if got := rawETag(); got != fresh {
		t.Fatalf("PUT ETag %q must equal subsequent raw ETag %q", fresh, got)
	}

	// 2. A stale If-Match is rejected and the file is left untouched.
	rec = put("CLOBBER\n", loaded)
	if rec.Code != http.StatusPreconditionFailed {
		t.Fatalf("stale If-Match: status = %d, want 412", rec.Code)
	}
	if rec.Header().Get("ETag") != fresh {
		t.Fatalf("412 must report the current ETag")
	}
	if data, _ := os.ReadFile(target); string(data) != "a,b\n1,3\n" {
		t.Fatalf("stale save must not write, file = %q", data)
	}

	// 3. No If-Match keeps the historical last-write-wins behaviour.
	if rec = put("a,b\n9,9\n", ""); rec.Code != http.StatusOK {
		t.Fatalf("unconditional PUT: status = %d", rec.Code)
	}
	if data, _ := os.ReadFile(target); string(data) != "a,b\n9,9\n" {
		t.Fatalf("unconditional save did not write, file = %q", data)
	}
}
