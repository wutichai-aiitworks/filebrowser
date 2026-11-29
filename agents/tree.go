package agents

import (
	"context"
	"errors"
	"io"
	"os"
	"time"
)

// ErrReadOnly is returned by every write method of a [Tree]: P2 agents
// serve reads only, and v1 has no delete at all.
var ErrReadOnly = errors.New("agents: this agent tree is read-only")

// Tree adapts one agent to the method set of remote.Tree (the remote file
// manager's backend interface: RealPath, Stat, Lstat, ReadDir, Open, Put,
// CreateExcl, MkdirAll, Rename, Remove, RemoveDir, Chmod), so code written
// for SFTP and Drive targets can browse and copy from an agent. Add
// `var _ remote.Tree = (*agents.Tree)(nil)` where both packages meet.
// Paths are agent paths ("/" lists the roots, "/<root>/…"). Every call is bounded by the
// context given to NewTree plus the client's own deadlines.
type Tree struct {
	ctx     context.Context
	hub     Hub
	agentID string
}

// NewTree returns the read-only tree of agentID.
func NewTree(ctx context.Context, hub Hub, agentID string) *Tree {
	return &Tree{ctx: ctx, hub: hub, agentID: agentID}
}

func (t *Tree) check(p string) error {
	if !ValidPath(p) {
		return &Error{Kind: KindInvalid, Msg: "invalid agent path"}
	}
	return nil
}

// fsInfo implements os.FileInfo for an agent entry.
type fsInfo struct{ FileInfo }

func (f fsInfo) Name() string { return f.FileInfo.Name }
func (f fsInfo) Size() int64  { return f.FileInfo.Size }
func (f fsInfo) Mode() os.FileMode {
	m := os.FileMode(f.FileInfo.Mode & 0o777)
	switch f.Kind {
	case KindDir:
		m |= os.ModeDir
	case KindSymlink:
		m |= os.ModeSymlink
	case KindOther:
		m |= os.ModeIrregular
	}
	return m
}
func (f fsInfo) ModTime() time.Time { return time.UnixMilli(f.ModifiedUnixMs) }
func (f fsInfo) IsDir() bool        { return f.Kind == KindDir }
func (f fsInfo) Sys() any           { return nil }

// OSInfo wraps fi as an os.FileInfo.
func OSInfo(fi FileInfo) os.FileInfo { return fsInfo{fi} }

func (t *Tree) RealPath(p string) (string, error) {
	if err := t.check(p); err != nil {
		return "", err
	}
	return t.hub.RealPath(t.ctx, t.agentID, p)
}

func (t *Tree) Stat(p string) (os.FileInfo, error) {
	if err := t.check(p); err != nil {
		return nil, err
	}
	fi, err := t.hub.Stat(t.ctx, t.agentID, p)
	if err != nil {
		return nil, notExist(err)
	}
	return fsInfo{*fi}, nil
}

func (t *Tree) Lstat(p string) (os.FileInfo, error) {
	if err := t.check(p); err != nil {
		return nil, err
	}
	fi, err := t.hub.Lstat(t.ctx, t.agentID, p)
	if err != nil {
		return nil, notExist(err)
	}
	return fsInfo{*fi}, nil
}

func (t *Tree) ReadDir(p string) ([]os.FileInfo, error) {
	if err := t.check(p); err != nil {
		return nil, err
	}
	ls, err := t.hub.ReadDir(t.ctx, t.agentID, p)
	if err != nil {
		return nil, notExist(err)
	}
	out := make([]os.FileInfo, 0, len(ls.Entries))
	for _, e := range ls.Entries {
		out = append(out, fsInfo{e})
	}
	return out, nil
}

func (t *Tree) Open(p string) (io.ReadCloser, error) {
	if err := t.check(p); err != nil {
		return nil, err
	}
	r, err := t.hub.Open(t.ctx, t.agentID, p, 0, 0)
	if err != nil {
		return nil, notExist(err)
	}
	return r, nil
}

func (t *Tree) Put(string, io.Reader, int64, bool, time.Time) error { return ErrReadOnly }
func (t *Tree) CreateExcl(string) error                             { return ErrReadOnly }
func (t *Tree) MkdirAll(string) error                               { return ErrReadOnly }
func (t *Tree) Rename(string, string, bool) error                   { return ErrReadOnly }
func (t *Tree) Remove(string) error                                 { return ErrReadOnly }
func (t *Tree) RemoveDir(string) error                              { return ErrReadOnly }
func (t *Tree) Chmod(string, os.FileMode) error                     { return ErrReadOnly }

// notExistError keeps the hub message while matching os.ErrNotExist, which
// the remote FS layer tests with errors.Is.
type notExistError struct{ e *Error }

func (n notExistError) Error() string   { return n.e.Msg }
func (n notExistError) Unwrap() []error { return []error{n.e, os.ErrNotExist} }

func notExist(err error) error {
	if e, ok := AsError(err); ok && e.Kind == KindNotFound {
		return notExistError{e}
	}
	return err
}
