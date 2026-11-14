package remote

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/pkg/sftp"
	"github.com/spf13/afero"
)

// Conflict is the policy when the destination already exists.
type Conflict string

const (
	ConflictSkip      Conflict = "skip"
	ConflictOverwrite Conflict = "overwrite"
	ConflictRename    Conflict = "rename"
	// ConflictNewer overwrites only when the source is newer: a one-way,
	// non-destructive mirror (nothing is ever deleted).
	ConflictNewer Conflict = "newer"
)

// ParseConflict validates a conflict policy; "" means skip.
func ParseConflict(s string) (Conflict, error) {
	switch c := Conflict(s); c {
	case "":
		return ConflictSkip, nil
	case ConflictSkip, ConflictOverwrite, ConflictRename, ConflictNewer:
		return c, nil
	}
	return "", invalid("conflict must be skip, overwrite, rename or newer")
}

const (
	maxSources  = 500
	maxDepth    = 64
	copyBufSize = 256 << 10
	partMarker  = ".fbpart-"
)

// Local is the admin's scoped filesystem plus its rule checker.
type Local struct {
	Fs       afero.Fs
	Check    func(path string) bool
	FileMode fs.FileMode
	DirMode  fs.FileMode
}

func (l *Local) lstat(name string) (os.FileInfo, error) {
	if ls, ok := l.Fs.(afero.Lstater); ok {
		fi, _, err := ls.LstatIfPossible(name)
		return fi, err
	}
	return l.Fs.Stat(name)
}

// Progress receives transfer events. Implementations must be goroutine-safe.
type Progress interface {
	Current(path string)
	AddBytes(n int64)
	FileDone()
	FileSkipped(path, reason string)
	FileFailed(path string, err error)
}

func isSymlink(fi os.FileInfo) bool { return fi.Mode()&os.ModeSymlink != 0 }

func randSuffix() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func partName(dst string) string {
	return path.Join(path.Dir(dst), "."+path.Base(dst)+partMarker+randSuffix())
}

// ctxReader aborts a copy promptly when ctx is cancelled and reports bytes.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
	p   Progress
}

func (c *ctxReader) Read(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := c.r.Read(b)
	if n > 0 {
		c.p.AddBytes(int64(n))
	}
	return n, err
}

// renamedCandidate returns "name (n).ext".
func renamedCandidate(p string, n int) string {
	dir, base := path.Split(p)
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if stem == "" {
		stem, ext = base, ""
	}
	return dir + fmt.Sprintf("%s (%d)%s", stem, n, ext)
}

// errSkip signals a conflict-policy skip (not a failure).
type errSkip struct{ reason string }

func (e errSkip) Error() string { return e.reason }

// resolveConflict decides the final destination given what exists there.
// exists(p) returns (info, nil) or (nil, fs.ErrNotExist).
func resolveConflict(dst string, src os.FileInfo, policy Conflict, exists func(string) (os.FileInfo, error)) (string, bool, error) {
	fi, err := exists(dst)
	if errors.Is(err, fs.ErrNotExist) {
		return dst, false, nil
	}
	if err != nil {
		return "", false, err
	}
	if fi.IsDir() || isSymlink(fi) {
		return "", false, errSkip{"destination exists and is a directory or symlink"}
	}
	switch policy {
	case ConflictOverwrite:
		return dst, true, nil
	case ConflictNewer:
		if src.ModTime().After(fi.ModTime()) {
			return dst, true, nil
		}
		return "", false, errSkip{"destination is up to date"}
	case ConflictRename:
		for n := 1; n < 1000; n++ {
			cand := renamedCandidate(dst, n)
			if _, err := exists(cand); errors.Is(err, fs.ErrNotExist) {
				return cand, false, nil
			}
		}
		return "", false, errors.New("no free name for rename")
	default:
		return "", false, errSkip{"destination exists"}
	}
}

func underBase(base, p string) bool {
	base = path.Clean(base)
	p = path.Clean(p)
	return p == base || base == "/" || strings.HasPrefix(p, base+"/")
}

// ───────────────────────────── Push ─────────────────────────────

// Push copies local sources (paths in the admin's scope) into remoteDir, an
// absolute, already-jailed remote directory under base.
func Push(ctx context.Context, s *sftp.Client, base string, local *Local, sources []string, remoteDir string, policy Conflict, p Progress) error {
	if len(sources) == 0 || len(sources) > maxSources {
		return invalid("between 1 and %d sources are required", maxSources)
	}
	if !underBase(base, remoteDir) {
		return invalid("remote directory escapes the base path")
	}
	if err := s.MkdirAll(remoteDir); err != nil {
		return fmt.Errorf("create remote directory: %w", err)
	}
	for _, src := range sources {
		if err := ctx.Err(); err != nil {
			return err
		}
		src = path.Clean("/" + src)
		if src == "/" {
			p.FileFailed(src, invalid("cannot push the whole scope root; pick folders or files"))
			continue
		}
		pushEntry(ctx, s, base, local, src, path.Join(remoteDir, path.Base(src)), policy, p, 0)
	}
	return ctx.Err()
}

func pushEntry(ctx context.Context, s *sftp.Client, base string, local *Local, src, dst string, policy Conflict, p Progress, depth int) {
	if ctx.Err() != nil {
		return
	}
	if !local.Check(src) {
		p.FileSkipped(src, "denied by rules")
		return
	}
	if !underBase(base, dst) {
		p.FileFailed(src, invalid("destination escapes the base path"))
		return
	}
	fi, err := local.lstat(src)
	if errors.Is(err, fs.ErrPermission) {
		// The scoped filesystem refuses entries (e.g. symlinks) that resolve
		// outside the admin's scope. That is a policy skip, not a failure.
		p.FileSkipped(src, "outside scope or not permitted")
		return
	}
	if err != nil {
		p.FileFailed(src, err)
		return
	}
	switch {
	case isSymlink(fi):
		p.FileSkipped(src, "symlink")
	case fi.IsDir():
		if depth >= maxDepth {
			p.FileFailed(src, errors.New("directory nesting too deep"))
			return
		}
		if err := s.MkdirAll(dst); err != nil {
			p.FileFailed(src, err)
			return
		}
		entries, err := afero.ReadDir(local.Fs, src)
		if err != nil {
			p.FileFailed(src, err)
			return
		}
		for _, e := range entries {
			pushEntry(ctx, s, base, local, path.Join(src, e.Name()), path.Join(dst, e.Name()), policy, p, depth+1)
		}
	case fi.Mode().IsRegular():
		pushFile(ctx, s, local, src, dst, fi, policy, p)
	default:
		p.FileSkipped(src, "not a regular file")
	}
}

func pushFile(ctx context.Context, s *sftp.Client, local *Local, src, dst string, fi os.FileInfo, policy Conflict, p Progress) {
	p.Current(src)
	final, replace, err := resolveConflict(dst, fi, policy, s.Lstat)
	var sk errSkip
	if errors.As(err, &sk) {
		p.FileSkipped(src, sk.reason)
		return
	}
	if err != nil {
		p.FileFailed(src, err)
		return
	}

	in, err := local.Fs.Open(src)
	if err != nil {
		p.FileFailed(src, err)
		return
	}
	defer in.Close()

	tmp := partName(final)
	out, err := s.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		p.FileFailed(src, err)
		return
	}
	buf := make([]byte, copyBufSize)
	_, err = io.CopyBuffer(out, &ctxReader{ctx: ctx, r: in, p: p}, buf)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		_ = s.Chtimes(tmp, fi.ModTime(), fi.ModTime())
		err = remoteRename(s, tmp, final, replace)
	}
	if err != nil {
		_ = s.Remove(tmp)
		p.FileFailed(src, err)
		return
	}
	p.FileDone()
}

// remoteRename moves tmp over dst. posix-rename replaces atomically; plain
// SFTP rename fails if dst exists, so fall back to remove+rename only when
// the policy explicitly allows replacement.
func remoteRename(s *sftp.Client, tmp, dst string, replace bool) error {
	if replace {
		if err := s.PosixRename(tmp, dst); err == nil {
			return nil
		}
		if err := s.Remove(dst); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return s.Rename(tmp, dst)
}

// ───────────────────────────── Pull ─────────────────────────────

// Pull copies remote sources (absolute, already-jailed paths under base) into
// localDir in the admin's scope.
func Pull(ctx context.Context, s *sftp.Client, base string, local *Local, sources []string, localDir string, policy Conflict, p Progress) error {
	if len(sources) == 0 || len(sources) > maxSources {
		return invalid("between 1 and %d sources are required", maxSources)
	}
	localDir = path.Clean("/" + localDir)
	if !local.Check(localDir) {
		return invalid("local directory is denied by rules")
	}
	if fi, err := local.lstat(localDir); err != nil || !fi.IsDir() || isSymlink(fi) {
		return invalid("local directory does not exist")
	}
	for _, src := range sources {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !underBase(base, src) {
			p.FileFailed(src, invalid("source escapes the base path"))
			continue
		}
		if path.Clean(src) == path.Clean(base) {
			p.FileFailed(src, invalid("cannot pull the whole base path; pick folders or files"))
			continue
		}
		pullEntry(ctx, s, base, local, src, path.Join(localDir, path.Base(src)), policy, p, 0)
	}
	return ctx.Err()
}

func pullEntry(ctx context.Context, s *sftp.Client, base string, local *Local, src, dst string, policy Conflict, p Progress, depth int) {
	if ctx.Err() != nil {
		return
	}
	label := RelPath(base, src)
	if !local.Check(dst) {
		p.FileSkipped(label, "destination denied by rules")
		return
	}
	fi, err := s.Lstat(src)
	if err != nil {
		p.FileFailed(label, err)
		return
	}
	switch {
	case isSymlink(fi):
		p.FileSkipped(label, "symlink")
	case fi.IsDir():
		if depth >= maxDepth {
			p.FileFailed(label, errors.New("directory nesting too deep"))
			return
		}
		if lfi, err := local.lstat(dst); err == nil && (isSymlink(lfi) || !lfi.IsDir()) {
			p.FileSkipped(label, "local destination exists and is not a directory")
			return
		}
		if err := local.Fs.MkdirAll(dst, local.DirMode); err != nil {
			p.FileFailed(label, err)
			return
		}
		entries, err := s.ReadDir(src)
		if err != nil {
			p.FileFailed(label, err)
			return
		}
		for _, e := range entries {
			name := e.Name()
			if name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
				continue
			}
			pullEntry(ctx, s, base, local, path.Join(src, name), path.Join(dst, name), policy, p, depth+1)
		}
	case fi.Mode().IsRegular():
		pullFile(ctx, s, local, src, label, dst, fi, policy, p)
	default:
		p.FileSkipped(label, "not a regular file")
	}
}

func pullFile(ctx context.Context, s *sftp.Client, local *Local, src, label, dst string, fi os.FileInfo, policy Conflict, p Progress) {
	p.Current(label)
	final, _, err := resolveConflict(dst, fi, policy, local.lstat)
	var sk errSkip
	if errors.As(err, &sk) {
		p.FileSkipped(label, sk.reason)
		return
	}
	if err != nil {
		p.FileFailed(label, err)
		return
	}
	if !local.Check(final) {
		p.FileSkipped(label, "destination denied by rules")
		return
	}

	in, err := s.Open(src)
	if err != nil {
		p.FileFailed(label, err)
		return
	}
	defer in.Close()

	tmp := partName(final)
	out, err := local.Fs.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, local.FileMode)
	if err != nil {
		p.FileFailed(label, err)
		return
	}
	buf := make([]byte, copyBufSize)
	_, err = io.CopyBuffer(out, &ctxReader{ctx: ctx, r: in, p: p}, buf)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		_ = local.Fs.Chtimes(tmp, fi.ModTime(), fi.ModTime())
		err = local.Fs.Rename(tmp, final)
	}
	if err != nil {
		_ = local.Fs.Remove(tmp)
		p.FileFailed(label, err)
		return
	}
	p.FileDone()
}
