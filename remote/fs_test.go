package remote

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

func fsHarness(t *testing.T) (*Pool, *Target, *KeyProfile, func(func(FS))) {
	t.Helper()
	cfg, kp, tg, _ := profileHarness(t)
	p := NewPool(cfg)
	t.Cleanup(p.Close)
	run := func(fn func(FS)) {
		t.Helper()
		err := p.Do(context.Background(), tg, kp, func(c Tree) error {
			if err := c.MkdirAll(tg.BasePath); err != nil {
				return err
			}
			fn(FS{T: c, Base: tg.BasePath})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return p, tg, kp, run
}

func TestPoolReusesAndInvalidates(t *testing.T) {
	cfg, kp, tg, srv := profileHarness(t)
	p := NewPool(cfg)
	defer p.Close()
	ctx := context.Background()
	noop := func(Tree) error { return nil }

	if err := p.Do(ctx, tg, kp, noop); err != nil {
		t.Fatal(err)
	}
	after1 := srv.AuthAttempts()
	if err := p.Do(ctx, tg, kp, noop); err != nil {
		t.Fatal(err)
	}
	if srv.AuthAttempts() != after1 || p.Size() != 1 {
		t.Fatalf("second call should reuse the session (auth %d→%d, size %d)", after1, srv.AuthAttempts(), p.Size())
	}

	// A changed pin invalidates the cached session even without Evict.
	changed := *tg
	changed.HostKey = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	if err := p.Do(ctx, &changed, kp, noop); !errors.Is(err, ErrHostKeyMismatch) {
		t.Fatalf("stale pin must not reuse the old session: %v", err)
	}

	if err := p.Do(ctx, tg, kp, noop); err != nil {
		t.Fatal(err)
	}
	p.Evict(tg.ID)
	if p.Size() != 0 {
		t.Fatal("evict did not drop the session")
	}
}

func TestFSCreateEditConflict(t *testing.T) {
	_, _, _, run := fsHarness(t)
	run(func(f FS) {
		if _, err := f.Mkdir("/docs/sub"); err != nil {
			t.Fatal(err)
		}
		if _, err := f.Mkdir("/docs"); !errors.Is(err, ErrExists) {
			t.Fatalf("mkdir existing: %v", err)
		}
		if _, err := f.CreateFile("/docs/a.txt"); err != nil {
			t.Fatal(err)
		}
		if _, err := f.CreateFile("/docs/a.txt"); !errors.Is(err, ErrExists) {
			t.Fatalf("create existing: %v", err)
		}

		_, e, err := f.ReadText("/docs/a.txt")
		if err != nil {
			t.Fatal(err)
		}
		e2, err := f.WriteText("/docs/a.txt", []byte("v1"), e.ETag, false)
		if err != nil {
			t.Fatal(err)
		}
		// Saving again with the original (now stale) ETag must conflict.
		if _, err := f.WriteText("/docs/a.txt", []byte("v2"), e.ETag, false); !errors.Is(err, ErrConflict) {
			t.Fatalf("stale etag: %v", err)
		}
		if _, err := f.WriteText("/docs/a.txt", []byte("v2"), e2.ETag, false); err != nil {
			t.Fatalf("fresh etag: %v", err)
		}
		if _, err := f.WriteText("/docs/a.txt", []byte("v3"), "bogus", true); err != nil {
			t.Fatalf("force: %v", err)
		}
		got, _, _ := f.ReadText("/docs/a.txt")
		if string(got) != "v3" {
			t.Fatalf("content %q", got)
		}
		// New file via save: etag "" means create-if-absent.
		if _, err := f.WriteText("/docs/new.md", []byte("# hi"), "", false); err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteText("/", []byte("x"), "", true); err == nil {
			t.Fatal("writing the base folder accepted")
		}

		// Binary content is refused by the text editor path.
		if _, err := f.Upload("/docs", "bin.dat", strings.NewReader("a\x00b"), false); err != nil {
			t.Fatal(err)
		}
		if _, _, err := f.ReadText("/docs/bin.dat"); !errors.Is(err, ErrBinary) {
			t.Fatalf("binary: %v", err)
		}
		if _, err := f.Upload("/docs", "bin.dat", strings.NewReader("z"), false); !errors.Is(err, ErrExists) {
			t.Fatalf("upload without overwrite: %v", err)
		}
		if _, err := f.Upload("/docs", "../escape", strings.NewReader("z"), false); err == nil {
			t.Fatal("upload name with a separator accepted")
		}

		items, self, _, err := f.List("/docs")
		if err != nil || !self.IsDir || len(items) != 4 || !items[0].IsDir || items[0].Name != "sub" {
			t.Fatalf("list: %+v %v", items, err)
		}
		// Traversal is clamped to the base folder.
		if _, self, _, err := f.List("../../.."); err != nil || self.Path != "/" {
			t.Fatalf("traversal list: %+v %v", self, err)
		}

		fh, e, err := f.OpenRead("/docs/a.txt")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(fh)
		fh.Close()
		if string(b) != "v3" || e.Size != 2 {
			t.Fatalf("download: %q %+v", b, e)
		}
	})
}

func TestFSRenameAndDelete(t *testing.T) {
	_, _, _, run := fsHarness(t)
	run(func(f FS) {
		for _, p := range []string{"/t/a.txt", "/t/b.txt", "/t/d/x.txt", "/t/d/e/y.txt"} {
			if _, err := f.WriteText(p, []byte(p), "", false); err != nil {
				if _, err2 := f.Mkdir(p[:strings.LastIndex(p, "/")]); err2 != nil && !errors.Is(err2, ErrExists) {
					t.Fatal(err2)
				}
				if _, err := f.WriteText(p, []byte(p), "", false); err != nil {
					t.Fatal(err)
				}
			}
		}

		if _, err := f.Rename("/t/a.txt", "/t/b.txt", false); !errors.Is(err, ErrExists) {
			t.Fatalf("rename onto existing: %v", err)
		}
		if _, err := f.Rename("/t/a.txt", "/t/b.txt", true); err != nil {
			t.Fatalf("rename overwrite: %v", err)
		}
		if got, _, _ := f.ReadText("/t/b.txt"); string(got) != "/t/a.txt" {
			t.Fatalf("overwrite content %q", got)
		}
		if _, err := f.Rename("/t/d", "/t/d/e/inside", false); err == nil {
			t.Fatal("moving a folder into itself accepted")
		}
		if _, err := f.Rename("/", "/x", false); err == nil {
			t.Fatal("renaming the base accepted")
		}

		if _, err := f.Delete("/"); err == nil {
			t.Fatal("deleting the base accepted")
		}
		if _, err := f.Delete("../.."); err == nil {
			t.Fatal("traversal to base accepted for delete")
		}
		n, err := f.Delete("/t/d")
		if err != nil || n != 4 { // x.txt, y.txt, e, d
			t.Fatalf("delete tree: n=%d err=%v", n, err)
		}
		if _, _, _, err := f.List("/t/d"); err == nil {
			t.Fatal("deleted folder still listed")
		}
	})
}

func TestFSSymlinksNotFollowed(t *testing.T) {
	_, _, _, run := fsHarness(t)
	run(func(f FS) {
		if err := f.T.(SFTPTree).C.MkdirAll("/outside"); err != nil {
			t.Fatal(err)
		}
		w, _ := f.T.(SFTPTree).C.Create("/outside/secret.txt")
		_, _ = w.Write([]byte("secret"))
		w.Close()
		if err := f.T.(SFTPTree).C.Symlink("/outside/secret.txt", f.Base+"/link.txt"); err != nil {
			t.Skipf("in-memory server lacks symlinks: %v", err)
		}
		if _, _, err := f.ReadText("/link.txt"); !errors.Is(err, ErrIsSymlink) {
			t.Fatalf("read through symlink: %v", err)
		}
		if _, err := f.WriteText("/link.txt", []byte("pwn"), "", true); !errors.Is(err, ErrIsSymlink) {
			t.Fatalf("write through symlink: %v", err)
		}
		if _, err := f.Delete("/link.txt"); err != nil {
			t.Fatalf("delete link: %v", err)
		}
		if _, err := f.T.(SFTPTree).C.Stat("/outside/secret.txt"); err != nil {
			t.Fatal("deleting the link removed its target")
		}
	})
}
