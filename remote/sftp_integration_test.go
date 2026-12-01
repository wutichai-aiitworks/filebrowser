package remote

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/afero"
	"golang.org/x/crypto/ssh"

	"github.com/filebrowser/filebrowser/v2/files"
	"github.com/filebrowser/filebrowser/v2/remote/remotetest"
)

// harness wires a Config (allowlist 127.0.0.1/32), a target with a generated
// key installed on the test server, and a scoped local filesystem.
type harness struct {
	cfg    *Config
	target *Target
	srv    *remotetest.Server
	root   string
	local  *Local
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	allow, _ := ParseAllowlist("127.0.0.1/32")
	cfg := &Config{Enabled: true, Allow: allow, MaxConcurrent: 2, sealer: testSealer(t)}

	tg := &Target{ID: 1, Name: "test", Host: "127.0.0.1", Username: "backup", AuthType: AuthKey, BasePath: "/jail"}
	if err := cfg.ApplyCredentials(tg, Credentials{GenerateKey: true}); err != nil {
		t.Fatal(err)
	}
	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(tg.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	srv := remotetest.Start(t)
	srv.Authorized.Store(&pub)
	tg.Port = srv.Port
	if err := tg.Normalize(); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	scoped := files.NewScopedFs(afero.NewOsFs(), root)
	local := &Local{
		Fs:       scoped,
		Check:    func(p string) bool { return !strings.HasPrefix(p, "/private") },
		FileMode: 0o640, DirMode: 0o750,
	}
	return &harness{cfg: cfg, target: tg, srv: srv, root: root, local: local}
}

func (h *harness) writeLocal(t *testing.T, rel, content string) {
	t.Helper()
	p := filepath.Join(h.root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

type recorder struct {
	done, skipped, failed atomic.Int32
	bytes                 atomic.Int64
	issues                []string
}

func (r *recorder) Current(string)   {}
func (r *recorder) AddBytes(n int64) { r.bytes.Add(n) }
func (r *recorder) FileDone()        { r.done.Add(1) }
func (r *recorder) FileSkipped(p, why string) {
	r.skipped.Add(1)
	r.issues = append(r.issues, "skip "+p+": "+why)
}
func (r *recorder) FileFailed(p string, err error) {
	r.failed.Add(1)
	r.issues = append(r.issues, "fail "+p+": "+err.Error())
}

func TestScanDoesNotAuthenticate(t *testing.T) {
	h := newHarness(t)
	res, err := h.cfg.Scan(context.Background(), h.target)
	if err != nil {
		t.Fatal(err)
	}
	if res.Fingerprint != Fingerprint(h.srv.HostKey) {
		t.Fatalf("fingerprint %s != %s", res.Fingerprint, Fingerprint(h.srv.HostKey))
	}
	if n := h.srv.AuthAttempts(); n != 0 {
		t.Fatalf("scan offered credentials %d time(s); must abort before auth", n)
	}
}

func TestConnectEnforcesPin(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	if _, err := h.cfg.Connect(ctx, h.target, nil); !errors.Is(err, ErrUnpinned) {
		t.Fatalf("unpinned connect: %v", err)
	}
	h.target.HostKey = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	if _, err := h.cfg.Connect(ctx, h.target, nil); !errors.Is(err, ErrHostKeyMismatch) {
		t.Fatalf("wrong pin: %v", err)
	}
	if n := h.srv.AuthAttempts(); n != 0 {
		t.Fatalf("credentials offered to a server with the wrong host key (%d)", n)
	}
	h.target.HostKey = Fingerprint(h.srv.HostKey)
	sess, err := h.cfg.Connect(ctx, h.target, nil)
	if err != nil {
		t.Fatal(err)
	}
	sess.Close()
}

func TestConnectBoundedByContextOnStalledServer(t *testing.T) {
	h := newHarness(t)
	h.target.HostKey = Fingerprint(h.srv.HostKey)
	h.srv.Stall.Store(true)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := h.cfg.Connect(ctx, h.target, nil)
	if err == nil {
		t.Fatal("connect to stalled server succeeded")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("connect ignored its context: took %v", d)
	}
}

func TestConnectRespectsAllowlist(t *testing.T) {
	h := newHarness(t)
	h.target.HostKey = Fingerprint(h.srv.HostKey)
	h.cfg.Allow, _ = ParseAllowlist("10.0.0.0/8")
	if _, err := h.cfg.Connect(context.Background(), h.target, nil); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("want ErrNotAllowed, got %v", err)
	}
}

func TestPushAndPullRoundTrip(t *testing.T) {
	h := newHarness(t)
	h.target.HostKey = Fingerprint(h.srv.HostKey)
	ctx := context.Background()

	h.writeLocal(t, "Projects/a.txt", "alpha")
	h.writeLocal(t, "Projects/sub/b.txt", "bravo")
	h.writeLocal(t, "private/secret.txt", "nope")
	outside := filepath.Join(t.TempDir(), "outside.txt")
	_ = os.WriteFile(outside, []byte("outside"), 0o644)
	if err := os.Symlink(outside, filepath.Join(h.root, "Projects", "escape.txt")); err != nil {
		t.Fatal(err)
	}

	sess, err := h.cfg.Connect(ctx, h.target, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	dir, _ := JailPath(h.target.BasePath, "/inbox")

	rec := &recorder{}
	if err := Push(ctx, sess.Tree(), h.target.BasePath, h.local, []string{"/Projects", "/private"}, dir, ConflictSkip, rec); err != nil {
		t.Fatal(err)
	}
	if rec.done.Load() != 2 || rec.failed.Load() != 0 {
		t.Fatalf("push done=%d failed=%d issues=%v", rec.done.Load(), rec.failed.Load(), rec.issues)
	}
	if rec.skipped.Load() != 2 { // symlink + rule-denied /private
		t.Fatalf("push skipped=%d issues=%v", rec.skipped.Load(), rec.issues)
	}
	readRemote := func(p string) string {
		f, err := sess.SFTP.Open(p)
		if err != nil {
			t.Fatalf("open %s: %v", p, err)
		}
		defer f.Close()
		b, _ := io.ReadAll(f)
		return string(b)
	}
	if readRemote("/jail/inbox/Projects/a.txt") != "alpha" || readRemote("/jail/inbox/Projects/sub/b.txt") != "bravo" {
		t.Fatal("remote content mismatch")
	}
	if _, err := sess.SFTP.Lstat("/jail/inbox/Projects/escape.txt"); err == nil {
		t.Fatal("symlink target was pushed")
	}
	if _, err := os.Stat(filepath.Join(h.root, "Projects/a.txt")); err != nil {
		t.Fatal("copy-only violated: local source missing after push")
	}
	entries, _ := sess.SFTP.ReadDir("/jail/inbox/Projects")
	for _, e := range entries {
		if strings.Contains(e.Name(), partMarker) {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}

	// Re-push with skip: nothing transferred.
	rec2 := &recorder{}
	_ = Push(ctx, sess.Tree(), h.target.BasePath, h.local, []string{"/Projects"}, dir, ConflictSkip, rec2)
	if rec2.done.Load() != 0 || rec2.skipped.Load() != 3 {
		t.Fatalf("second push done=%d skipped=%d %v", rec2.done.Load(), rec2.skipped.Load(), rec2.issues)
	}

	// Pull back into a fresh local folder.
	if err := os.MkdirAll(filepath.Join(h.root, "restore"), 0o755); err != nil {
		t.Fatal(err)
	}
	src, _ := JailPath(h.target.BasePath, "/inbox/Projects")
	rec3 := &recorder{}
	if err := Pull(ctx, sess.Tree(), h.target.BasePath, h.local, []string{src}, "/restore", ConflictSkip, rec3); err != nil {
		t.Fatal(err)
	}
	if rec3.done.Load() != 2 || rec3.failed.Load() != 0 {
		t.Fatalf("pull done=%d failed=%d %v", rec3.done.Load(), rec3.failed.Load(), rec3.issues)
	}
	b, err := os.ReadFile(filepath.Join(h.root, "restore/Projects/sub/b.txt"))
	if err != nil || string(b) != "bravo" {
		t.Fatalf("pulled content: %q %v", b, err)
	}
	if _, err := sess.SFTP.Stat("/jail/inbox/Projects/a.txt"); err != nil {
		t.Fatal("copy-only violated: remote source missing after pull")
	}

	// Pull into a rule-denied folder is refused up front.
	_ = os.MkdirAll(filepath.Join(h.root, "private"), 0o755)
	if err := Pull(ctx, sess.Tree(), h.target.BasePath, h.local, []string{src}, "/private", ConflictSkip, &recorder{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("pull into denied dir: %v", err)
	}
	// Remote paths outside the jail are refused.
	recEsc := &recorder{}
	_ = Pull(ctx, sess.Tree(), h.target.BasePath, h.local, []string{"/etc"}, "/restore", ConflictSkip, recEsc)
	if recEsc.failed.Load() != 1 || recEsc.done.Load() != 0 {
		t.Fatalf("escape pull: %v", recEsc.issues)
	}
}

func TestJobsLifecycleAndCancel(t *testing.T) {
	m := NewJobs(1)
	started := make(chan struct{})
	j1 := m.Start(&Job{TargetID: 1, Direction: DirPush}, func(ctx context.Context, p Progress) error {
		p.FileDone()
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	<-started // j1 holds the only slot
	j2 := m.Start(&Job{TargetID: 1, Direction: DirPull}, func(context.Context, Progress) error { return nil })
	j3 := m.Start(&Job{TargetID: 1, Direction: DirPull}, func(context.Context, Progress) error {
		t.Error("job cancelled while queued must not run")
		return nil
	})
	if !m.RunningForTarget(1) {
		t.Fatal("target should be busy")
	}
	if !m.Cancel(j3.ID) || !m.Cancel(j1.ID) {
		t.Fatal("cancel failed")
	}
	waitFor := func(id string, want JobStatus) {
		t.Helper()
		for i := 0; i < 300; i++ {
			if j, _ := m.Get(id); j.Status == want {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		j, _ := m.Get(id)
		t.Fatalf("job %s status %s, want %s", id, j.Status, want)
	}
	waitFor(j1.ID, JobCancelled)
	waitFor(j3.ID, JobCancelled)
	waitFor(j2.ID, JobDone)
	if l := m.List(); len(l) != 3 || l[0].ID != j3.ID {
		t.Fatal("list order should be newest first")
	}
	if m.RunningForTarget(1) {
		t.Fatal("target should be idle")
	}
	b, _ := json.Marshal(m.List())
	if strings.Contains(string(b), "null") {
		t.Fatalf("job JSON must use [] not null for empty lists: %s", b)
	}
	if b, _ := json.Marshal(Disabled().Allow.Entries()); string(b) != "[]" {
		t.Fatalf("empty allowlist serialises as %s", b)
	}
	if m.Cancel("nope") {
		t.Fatal("unknown job cancelled")
	}
}
