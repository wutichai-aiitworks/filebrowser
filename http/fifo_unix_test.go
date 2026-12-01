//go:build unix

package fbhttp

import (
	"archive/zip"
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/filebrowser/filebrowser/v2/settings"
	"github.com/filebrowser/filebrowser/v2/share"
	"github.com/filebrowser/filebrowser/v2/storage"
	"github.com/filebrowser/filebrowser/v2/users"
)

// Regression for GHSA-8q5j-8wcr-8v2v: opening a FIFO blocks until a writer
// appears, so an archive download of a folder holding one, or a public share
// of one, hung forever, anonymously in the share case.
func TestGHSA_8q5j_FIFODoesNotHangDownloads(t *testing.T) {
	key := []byte("test-signing-key")
	perm := users.Permissions{Download: true, Share: true}
	scope := t.TempDir()
	mustWrite(t, filepath.Join(scope, "dir", "a.txt"), "hello")
	pipe := filepath.Join(scope, "dir", "pipe")
	if err := syscall.Mkfifo(pipe, 0o644); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	// Whatever happens, release any reader still blocked on the FIFO so a
	// failing test does not leak a stuck goroutine into the next one.
	t.Cleanup(func() {
		if f, err := os.OpenFile(pipe, os.O_RDWR|syscall.O_NONBLOCK, 0); err == nil {
			f.Close()
		}
	})

	st := scopedUserStorage(t, scope, perm, key)
	token := signToken(t, perm, key)
	if err := st.Share.Save(&share.Link{Hash: "dirshare", UserID: 1, Path: "/dir"}); err != nil {
		t.Fatal(err)
	}

	t.Run("archive download skips the FIFO", func(t *testing.T) {
		rec := serveWithin(t, st, rawHandler, http.MethodGet, "/dir?algo=zip", token)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		names := zipNames(t, rec.Body.Bytes())
		if !strings.Contains(names, "a.txt") || strings.Contains(names, "pipe") {
			t.Fatalf("archive entries = %s, want a.txt without pipe", names)
		}
	})

	t.Run("public archive download skips the FIFO", func(t *testing.T) {
		rec := serveWithin(t, st, publicDlHandler, http.MethodGet, "dirshare/?algo=zip", "")
		if names := zipNames(t, rec.Body.Bytes()); strings.Contains(names, "pipe") {
			t.Fatalf("public archive contains the FIFO: %s", names)
		}
	})

	t.Run("public file download of the FIFO", func(t *testing.T) {
		rec := serveWithin(t, st, publicDlHandler, http.MethodGet, "dirshare/pipe", "")
		if rec.Code == http.StatusOK {
			t.Fatalf("served a FIFO with status 200")
		}
	})

	t.Run("symlink to the FIFO", func(t *testing.T) {
		if err := os.Symlink("pipe", filepath.Join(scope, "dir", "pipe-link")); err != nil {
			t.Skipf("symlink: %v", err)
		}
		if rec := serveWithin(t, st, rawHandler, http.MethodGet, "/dir/pipe-link", token); rec.Code == http.StatusOK {
			t.Fatal("served a FIFO through a symlink with status 200")
		}
	})

	t.Run("sharing the FIFO is refused", func(t *testing.T) {
		rec := serveWithin(t, st, sharePostHandler, http.MethodPost, "/dir/pipe", token)
		if rec.Code != http.StatusUnsupportedMediaType {
			t.Fatalf("status = %d, want 415", rec.Code)
		}
	})
}

// serveWithin fails the test instead of hanging when the handler blocks.
func serveWithin(t *testing.T, st *storage.Storage, h handleFunc, method, target, token string) *httptest.ResponseRecorder {
	t.Helper()
	req, _ := http.NewRequest(method, "/", http.NoBody)
	req.URL.Path = strings.SplitN(target, "?", 2)[0]
	if i := strings.IndexByte(target, '?'); i >= 0 {
		req.URL.RawQuery = target[i+1:]
	}
	if token != "" {
		req.Header.Set("X-Auth", token)
	}
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		handle(h, "", st, &settings.Server{}).ServeHTTP(rec, req)
	}()
	select {
	case <-done:
		return rec
	case <-time.After(5 * time.Second):
		t.Fatalf("VULNERABLE: %s %s hung on a FIFO", method, target)
		return nil
	}
}

func zipNames(t *testing.T, body []byte) string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatalf("not a zip (%d bytes): %v", len(body), err)
	}
	names := make([]string, 0, len(zr.File))
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	return strings.Join(names, ",")
}
