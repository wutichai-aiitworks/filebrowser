package remote

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"time"
)

// Interactive file management on a remote target. Every operation takes a
// path relative to the target's base folder and enforces two jails:
//
//  1. lexical: JailPath cleans the path under base, so ".." cannot climb out;
//  2. server-side: the parent directory is resolved with SFTP realpath (which
//     follows symlinks) and must still be inside the resolved base, so a
//     symlinked directory inside base cannot lead outside it.
//
// The final component of a path is never followed if it is a symlink: reads
// and writes refuse it, delete removes the link itself.

const (
	// MaxEditBytes bounds files opened in the text editor.
	MaxEditBytes = 10 << 20
	// MaxUploadBytes bounds a single upload.
	MaxUploadBytes   = 4 << 30
	maxDeleteEntries = 20000
	maxListEntries   = 5000
)

var (
	// ErrConflict means the file changed on the server since it was read.
	ErrConflict = errors.New("remote: the file changed on the server since you opened it")
	// ErrExists means the destination already exists.
	ErrExists = errors.New("remote: destination already exists")
	// ErrIsSymlink refuses following a symlink.
	ErrIsSymlink = errors.New("remote: refusing to follow a symlink")
	// ErrBinary refuses opening binary content in the text editor.
	ErrBinary = errors.New("remote: binary file cannot be edited as text")
	// ErrTooLarge refuses oversized edits/uploads.
	ErrTooLarge = errors.New("remote: file is too large")
)

// Entry describes a remote file or folder.
type Entry struct {
	Name    string    `json:"name"`
	Path    string    `json:"path"` // relative to the base folder, "/"-rooted
	IsDir   bool      `json:"isDir"`
	Symlink bool      `json:"symlink"`
	Size    int64     `json:"size"`
	Mode    string    `json:"mode"`
	ModTime time.Time `json:"modTime"`
	ETag    string    `json:"etag"`
	// Export is set for native Google Docs/Sheets/Slides: the Office format
	// ("xlsx", "docx", "pptx", …) they are converted to on read. Such files
	// are read-only.
	Export string `json:"export,omitempty"`
}

// exporter is implemented by FileInfo.Sys() values of backends with
// convert-on-read documents (Drive).
type exporter interface{ ExportFormat() string }

// ExportOf returns the convert-on-read format of fi, or "".
func ExportOf(fi os.FileInfo) string {
	if x, ok := fi.Sys().(exporter); ok {
		return x.ExportFormat()
	}
	return ""
}

// ETagOf is a cheap change detector: modification time and size.
func ETagOf(fi os.FileInfo) string {
	return fmt.Sprintf("%x-%x", fi.ModTime().UnixNano(), fi.Size())
}

func entryOf(base, full string, fi os.FileInfo) Entry {
	return Entry{
		Name: path.Base(full), Path: RelPath(base, full), IsDir: fi.IsDir(),
		Symlink: fi.Mode()&os.ModeSymlink != 0, Size: fi.Size(), Mode: fi.Mode().String(),
		ModTime: fi.ModTime(), ETag: ETagOf(fi), Export: ExportOf(fi),
	}
}

// FS is a target's file tree seen through its base folder.
type FS struct {
	T    Tree
	Base string
}

// resolve jails rel and verifies its parent, resolved server-side, stays
// inside the resolved base. It returns the absolute path to operate on.
func (f FS) resolve(rel string) (string, error) {
	full, err := JailPath(f.Base, rel)
	if err != nil {
		return "", err
	}
	realBase, err := f.T.RealPath(f.Base)
	if err != nil {
		return "", fmt.Errorf("remote: base folder %s: %w", f.Base, err)
	}
	if full == path.Clean(f.Base) {
		return full, nil
	}
	realParent, err := f.T.RealPath(path.Dir(full))
	if err != nil {
		return "", err
	}
	if !underBase(realBase, realParent) {
		return "", invalid("path resolves outside the base folder")
	}
	return full, nil
}

func (f FS) isBase(full string) bool { return path.Clean(full) == path.Clean(f.Base) }

// List returns a folder's entries, folders first.
func (f FS) List(rel string) ([]Entry, Entry, bool, error) {
	full, err := f.resolve(rel)
	if err != nil {
		return nil, Entry{}, false, err
	}
	self, err := f.T.Stat(full)
	if err != nil {
		return nil, Entry{}, false, err
	}
	if !self.IsDir() {
		return nil, entryOf(f.Base, full, self), false, nil
	}
	infos, err := f.T.ReadDir(full)
	if err != nil {
		return nil, Entry{}, false, err
	}
	out := make([]Entry, 0, len(infos))
	for _, fi := range infos {
		name := fi.Name()
		if name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
			continue
		}
		if len(out) >= maxListEntries {
			break
		}
		out = append(out, entryOf(f.Base, path.Join(full, name), fi))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, entryOf(f.Base, full, self), len(infos) > maxListEntries, nil
}

// lstatRegular returns info for a regular file, refusing symlinks.
func (f FS) lstatRegular(full string) (os.FileInfo, error) {
	fi, err := f.T.Lstat(full)
	if err != nil {
		return nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil, ErrIsSymlink
	}
	if !fi.Mode().IsRegular() {
		return nil, invalid("not a regular file")
	}
	return fi, nil
}

// ReadText reads a text file for the editor.
func (f FS) ReadText(rel string) ([]byte, Entry, error) {
	full, err := f.resolve(rel)
	if err != nil {
		return nil, Entry{}, err
	}
	fi, err := f.lstatRegular(full)
	if err != nil {
		return nil, Entry{}, err
	}
	if fi.Size() > MaxEditBytes {
		return nil, Entry{}, ErrTooLarge
	}
	fh, err := f.T.Open(full)
	if err != nil {
		return nil, Entry{}, err
	}
	defer fh.Close()
	data, err := io.ReadAll(io.LimitReader(fh, MaxEditBytes+1))
	if err != nil {
		return nil, Entry{}, err
	}
	if len(data) > MaxEditBytes {
		return nil, Entry{}, ErrTooLarge
	}
	if bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0 {
		return nil, Entry{}, ErrBinary
	}
	return data, entryOf(f.Base, full, fi), nil
}

// OpenRead opens a regular file for streaming download.
func (f FS) OpenRead(rel string) (io.ReadCloser, Entry, error) {
	full, err := f.resolve(rel)
	if err != nil {
		return nil, Entry{}, err
	}
	fi, err := f.lstatRegular(full)
	if err != nil {
		return nil, Entry{}, err
	}
	fh, err := f.T.Open(full)
	if err != nil {
		return nil, Entry{}, err
	}
	return fh, entryOf(f.Base, full, fi), nil
}

// writeAtomic streams r into full through the backend's atomic Put.
func (f FS) writeAtomic(full string, r io.Reader, limit int64, replace bool) error {
	return f.T.Put(full, r, limit, replace, time.Time{})
}

// WriteText saves editor content. etag must match the file's current ETag
// unless force is set; an empty etag means "create only if absent".
func (f FS) WriteText(rel string, data []byte, etag string, force bool) (Entry, error) {
	if len(data) > MaxEditBytes {
		return Entry{}, ErrTooLarge
	}
	full, err := f.resolve(rel)
	if err != nil {
		return Entry{}, err
	}
	if f.isBase(full) {
		return Entry{}, invalid("cannot write to the base folder itself")
	}
	cur, err := f.T.Lstat(full)
	exists := err == nil
	switch {
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return Entry{}, err
	case exists && cur.Mode()&os.ModeSymlink != 0:
		return Entry{}, ErrIsSymlink
	case exists && !cur.Mode().IsRegular():
		return Entry{}, invalid("destination is not a regular file")
	case exists && !force && etag != ETagOf(cur):
		return Entry{}, ErrConflict
	case !exists && etag != "" && !force:
		return Entry{}, ErrConflict // it was deleted on the server meanwhile
	}
	if err := f.writeAtomic(full, bytes.NewReader(data), MaxEditBytes, exists); err != nil {
		return Entry{}, err
	}
	if exists {
		_ = f.T.Chmod(full, cur.Mode().Perm())
	}
	fi, err := f.T.Lstat(full)
	if err != nil {
		return Entry{}, err
	}
	return entryOf(f.Base, full, fi), nil
}

// Upload stores a stream as dir/name.
func (f FS) Upload(dirRel, name string, r io.Reader, overwrite bool) (Entry, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
		return Entry{}, invalid("invalid file name")
	}
	full, err := f.resolve(path.Join("/"+dirRel, name))
	if err != nil {
		return Entry{}, err
	}
	cur, err := f.T.Lstat(full)
	exists := err == nil
	if exists && (!overwrite || cur.Mode()&os.ModeSymlink != 0 || !cur.Mode().IsRegular()) {
		return Entry{}, ErrExists
	}
	if err := f.writeAtomic(full, r, MaxUploadBytes, exists); err != nil {
		return Entry{}, err
	}
	fi, err := f.T.Lstat(full)
	if err != nil {
		return Entry{}, err
	}
	return entryOf(f.Base, full, fi), nil
}

// Mkdir creates a folder (parents included).
func (f FS) Mkdir(rel string) (Entry, error) {
	full, err := f.resolve(rel)
	if err != nil {
		return Entry{}, err
	}
	if _, err := f.T.Lstat(full); err == nil {
		return Entry{}, ErrExists
	}
	if err := f.T.MkdirAll(full); err != nil {
		return Entry{}, err
	}
	fi, err := f.T.Lstat(full)
	if err != nil {
		return Entry{}, err
	}
	return entryOf(f.Base, full, fi), nil
}

// CreateFile creates an empty file, failing if it exists.
func (f FS) CreateFile(rel string) (Entry, error) {
	full, err := f.resolve(rel)
	if err != nil {
		return Entry{}, err
	}
	if f.isBase(full) {
		return Entry{}, invalid("invalid file path")
	}
	if err := f.T.CreateExcl(full); err != nil {
		return Entry{}, err
	}
	fi, err := f.T.Lstat(full)
	if err != nil {
		return Entry{}, err
	}
	return entryOf(f.Base, full, fi), nil
}

// Rename moves from → to inside the base folder.
func (f FS) Rename(fromRel, toRel string, overwrite bool) (Entry, error) {
	from, err := f.resolve(fromRel)
	if err != nil {
		return Entry{}, err
	}
	to, err := f.resolve(toRel)
	if err != nil {
		return Entry{}, err
	}
	if f.isBase(from) || f.isBase(to) {
		return Entry{}, invalid("cannot rename the base folder")
	}
	if from == to {
		return Entry{}, invalid("source and destination are the same")
	}
	if strings.HasPrefix(to, from+"/") {
		return Entry{}, invalid("cannot move a folder into itself")
	}
	if _, err := f.T.Lstat(from); err != nil {
		return Entry{}, err
	}
	if err := f.T.Rename(from, to, overwrite); err != nil {
		return Entry{}, err
	}
	fi, err := f.T.Lstat(to)
	if err != nil {
		return Entry{}, err
	}
	return entryOf(f.Base, to, fi), nil
}

// Delete removes a file, symlink (not its target) or folder tree. It returns
// how many entries were removed.
func (f FS) Delete(rel string) (int, error) {
	full, err := f.resolve(rel)
	if err != nil {
		return 0, err
	}
	if f.isBase(full) {
		return 0, invalid("cannot delete the base folder itself")
	}
	if tr, ok := f.T.(TreeRemover); ok {
		return tr.RemoveAll(full)
	}
	n := 0
	err = f.deleteTree(full, &n, 0)
	return n, err
}

func (f FS) deleteTree(full string, n *int, depth int) error {
	if *n >= maxDeleteEntries {
		return fmt.Errorf("remote: refusing to delete more than %d entries at once", maxDeleteEntries)
	}
	if depth > maxDepth {
		return errors.New("remote: folder nesting too deep to delete")
	}
	fi, err := f.T.Lstat(full)
	if err != nil {
		return err
	}
	if fi.IsDir() && fi.Mode()&os.ModeSymlink == 0 {
		entries, err := f.T.ReadDir(full)
		if err != nil {
			return err
		}
		for _, e := range entries {
			name := e.Name()
			if name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
				continue
			}
			if err := f.deleteTree(path.Join(full, name), n, depth+1); err != nil {
				return err
			}
		}
		if err := f.T.RemoveDir(full); err != nil {
			return err
		}
	} else if err := f.T.Remove(full); err != nil {
		return err
	}
	*n++
	return nil
}
