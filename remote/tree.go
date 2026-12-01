package remote

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"time"

	"github.com/pkg/sftp"
)

// Tree is the primitive, path-addressed file tree a target exposes. Paths are
// absolute ("/"-rooted) in the target's own namespace; jailing under the
// target's base folder is done by the callers (FS, Push, Pull), never here.
//
// SFTP servers implement it through SFTPTree; Google Drive through driveTree.
// Every backend must keep these semantics, because the jail and the
// copy-only guarantees are written against them:
//
//   - Lstat never follows a link: links (SFTP symlinks, Drive shortcuts)
//     report os.ModeSymlink, and callers refuse or skip them.
//   - Put is atomic: readers never observe a partial file. It fails with
//     ErrExists when p exists and replace is false.
//   - RealPath resolves links in every component, so callers can verify a
//     resolved parent is still inside the resolved base.
type Tree interface {
	RealPath(p string) (string, error)
	Stat(p string) (os.FileInfo, error)
	Lstat(p string) (os.FileInfo, error)
	ReadDir(p string) ([]os.FileInfo, error)
	Open(p string) (io.ReadCloser, error)
	// Put streams r into p. limit < 0 means unlimited; exceeding limit
	// fails with ErrTooLarge and leaves nothing behind. A non-zero mtime is
	// applied to the new file.
	Put(p string, r io.Reader, limit int64, replace bool, mtime time.Time) error
	// CreateExcl creates an empty file, failing with ErrExists if p exists.
	CreateExcl(p string) error
	MkdirAll(p string) error
	// Rename moves from to to. With replace, an existing regular file at
	// to is replaced; otherwise an existing destination fails with ErrExists.
	Rename(from, to string, replace bool) error
	Remove(p string) error
	RemoveDir(p string) error
	Chmod(p string, mode os.FileMode) error
}

// TreeRemover is implemented by backends that delete a whole subtree in one
// call (Drive moves the folder to its trash). FS.Delete prefers it over a
// client-side recursive walk.
type TreeRemover interface {
	RemoveAll(p string) (int, error)
}

// Conn is an open, authenticated connection to a target.
type Conn interface {
	Tree() Tree
	Close() error
}

// Open connects to t with the backend its Kind selects. kp is only used by
// SFTP targets with profile auth.
func (c *Config) Open(ctx context.Context, t *Target, kp *KeyProfile) (Conn, error) {
	if t.Kind == KindDrive {
		return c.ConnectDrive(ctx, t)
	}
	return c.Connect(ctx, t, kp)
}

// Tree exposes the session through the backend-neutral interface.
func (s *Session) Tree() Tree { return SFTPTree{C: s.SFTP} }

// SFTPTree adapts an *sftp.Client to Tree.
type SFTPTree struct{ C *sftp.Client }

var _ Tree = SFTPTree{}

func (s SFTPTree) RealPath(p string) (string, error)       { return s.C.RealPath(p) }
func (s SFTPTree) Stat(p string) (os.FileInfo, error)      { return s.C.Stat(p) }
func (s SFTPTree) Lstat(p string) (os.FileInfo, error)     { return s.C.Lstat(p) }
func (s SFTPTree) ReadDir(p string) ([]os.FileInfo, error) { return s.C.ReadDir(p) }
func (s SFTPTree) Open(p string) (io.ReadCloser, error)    { return s.C.Open(p) }
func (s SFTPTree) MkdirAll(p string) error                 { return s.C.MkdirAll(p) }
func (s SFTPTree) Remove(p string) error                   { return s.C.Remove(p) }
func (s SFTPTree) RemoveDir(p string) error                { return s.C.RemoveDirectory(p) }
func (s SFTPTree) Chmod(p string, m os.FileMode) error     { return s.C.Chmod(p, m) }

// Put writes to a hidden temp file next to p, then renames it over p.
func (s SFTPTree) Put(p string, r io.Reader, limit int64, replace bool, mtime time.Time) error {
	if !replace {
		if _, err := s.C.Lstat(p); err == nil {
			return ErrExists
		}
	}
	tmp := partName(p)
	out, err := s.C.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return err
	}
	src := r
	if limit >= 0 {
		src = io.LimitReader(r, limit+1)
	}
	buf := make([]byte, copyBufSize)
	n, err := io.CopyBuffer(out, src, buf)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && limit >= 0 && n > limit {
		err = ErrTooLarge
	}
	if err == nil && !mtime.IsZero() {
		_ = s.C.Chtimes(tmp, mtime, mtime)
	}
	if err == nil {
		err = remoteRename(s.C, tmp, p, replace)
	}
	if err != nil {
		_ = s.C.Remove(tmp)
		return err
	}
	return nil
}

func (s SFTPTree) CreateExcl(p string) error {
	fh, err := s.C.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		if _, serr := s.C.Lstat(p); serr == nil {
			return ErrExists
		}
		return err
	}
	return fh.Close()
}

func (s SFTPTree) Rename(from, to string, replace bool) error {
	if dst, err := s.C.Lstat(to); err == nil {
		if !replace || dst.IsDir() {
			return ErrExists
		}
		return remoteRename(s.C, from, to, true)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return s.C.Rename(from, to)
}
