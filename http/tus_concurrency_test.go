package fbhttp

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/filebrowser/filebrowser/v2/settings"
	"github.com/filebrowser/filebrowser/v2/users"
)

// slowReader stalls before its first byte, so concurrent PATCHes overlap in
// the window between the size check and the write.
type slowReader struct {
	r       *strings.Reader
	stalled bool
}

func (s *slowReader) Read(p []byte) (int, error) {
	if !s.stalled {
		s.stalled = true
		time.Sleep(50 * time.Millisecond)
	}
	return s.r.Read(p)
}

// Regression for GHSA-4r8p-gqj2-mwgm: concurrent PATCHes at the same offset
// all passed the size check and all appended, writing past Upload-Length.
func TestGHSA_4r8p_ConcurrentPatchesCannotExceedLength(t *testing.T) {
	scope := t.TempDir()
	key := []byte("test-signing-key")
	perm := users.Permissions{Create: true, Modify: true}
	st := scopedUserStorage(t, scope, perm, key)
	token := signToken(t, perm, key)
	cache := newMemoryUploadCache()
	t.Cleanup(cache.Close)
	post := handle(tusPostHandler(cache), "", st, &settings.Server{})
	patch := handle(tusPatchHandler(cache), "", st, &settings.Server{})

	req, _ := http.NewRequest(http.MethodPost, "/file.txt", http.NoBody)
	req.Header.Set("X-Auth", token)
	req.Header.Set("Upload-Length", "5")
	rec := httptest.NewRecorder()
	post.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST status = %d", rec.Code)
	}

	const n = 8
	codes := make([]int, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest(http.MethodPatch, "/file.txt", &slowReader{r: strings.NewReader("hello")})
			req.Header.Set("X-Auth", token)
			req.Header.Set("Content-Type", "application/offset+octet-stream")
			req.Header.Set("Upload-Offset", "0")
			rec := httptest.NewRecorder()
			patch.ServeHTTP(rec, req)
			codes[i] = rec.Code
		}()
	}
	wg.Wait()

	ok := 0
	for _, c := range codes {
		if c == http.StatusNoContent {
			ok++
		}
	}
	data, _ := os.ReadFile(filepath.Join(scope, "file.txt"))
	if len(data) > 5 || string(data) != "hello" {
		t.Fatalf("VULNERABLE: file = %q (%d bytes) after concurrent PATCHes, codes %v", data, len(data), codes)
	}
	if ok != 1 {
		t.Fatalf("%d PATCHes succeeded, want exactly 1 (codes %v)", ok, codes)
	}
}
