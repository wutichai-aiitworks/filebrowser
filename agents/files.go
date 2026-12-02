package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"hash"
	"io"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/grpc/metadata"

	"github.com/filebrowser/filebrowser/v2/agents/hubpb"
)

// P2: read-only file access to an agent's exported roots, through fbhub.
// fbhub validates every request and re-validates every answer; this side
// checks both again (defence in depth: a compromised fbhub or agent must
// not be able to hand filebrowser a hostile name or an altered file).

const (
	// fileTimeout covers fbhub's 30 s deadline for a forwarded call.
	fileTimeout = 35 * time.Second
	// listTimeout bounds a whole directory listing (up to 100 000 entries).
	listTimeout = 2 * time.Minute
	// MaxPathBytes and MaxNameBytes match the agent's path grammar.
	MaxPathBytes = 4096
	MaxNameBytes = 255
	// MaxListEntries caps one listing, as fbhub does.
	MaxListEntries = 100_000
	// maxChunk is fbhub's cap on one data chunk.
	maxChunk = 256 << 10
)

// ValidPath reports whether p follows the agent path grammar: "/" (the
// roots), or "/<root>/…" that path.Clean leaves unchanged, with no control
// characters, components of at most 255 bytes and a root name of 1-64
// [A-Za-z0-9._-].
func ValidPath(p string) bool {
	if p == "/" {
		return true
	}
	if len(p) > MaxPathBytes || !strings.HasPrefix(p, "/") || !utf8.ValidString(p) {
		return false
	}
	parts := strings.Split(p[1:], "/")
	for _, c := range parts {
		if c == "" || c == "." || c == ".." || len(c) > MaxNameBytes || hasControl(c) {
			return false
		}
	}
	return validRootName(parts[0])
}

func validRootName(n string) bool {
	if len(n) == 0 || len(n) > 64 {
		return false
	}
	for _, b := range []byte(n) {
		ok := b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '.' || b == '_' || b == '-'
		if !ok {
			return false
		}
	}
	return true
}

func hasControl(s string) bool {
	return strings.IndexFunc(s, unicode.IsControl) >= 0
}

// ValidName reports whether n is a safe single file name.
func ValidName(n string) bool {
	return n != "" && n != "." && n != ".." && len(n) <= MaxNameBytes &&
		utf8.ValidString(n) && !strings.Contains(n, "/") && !hasControl(n)
}

// BaseName is the last component of a valid path ("" for "/").
func BaseName(p string) string {
	return p[strings.LastIndexByte(p, '/')+1:]
}

// FileKind is what a path is.
type FileKind string

const (
	KindFile    FileKind = "file"
	KindDir     FileKind = "dir"
	KindSymlink FileKind = "symlink"
	KindOther   FileKind = "other"
)

// FileInfo describes one file on an agent.
type FileInfo struct {
	Name string   `json:"name"`
	Kind FileKind `json:"kind"`
	Size int64    `json:"size"`
	// Mode holds permission bits only (0o7777).
	Mode           uint32 `json:"mode"`
	ModifiedUnixMs int64  `json:"modifiedUnixMs"`
}

// Listing is a directory's entries, unsorted.
type Listing struct {
	Entries   []FileInfo `json:"entries"`
	Truncated bool       `json:"truncated"`
	// Skipped counts entries left out as unsafe to pass on.
	Skipped uint32 `json:"skipped"`
}

// PolicyRoot is one exported root, as the agent reported it.
type PolicyRoot struct {
	Name string `json:"name"`
	Path string `json:"path"`
	// Mode is "ro" or "rw"; only "rw" roots accept writes.
	Mode         string `json:"mode"`
	Chmod        bool   `json:"chmod"`
	MaxFileBytes uint64 `json:"maxFileBytes"`
	// Delete is "never" or "passkey" (P5).
	Delete string `json:"delete"`
	// Overwrite and Rename are "allow" or "passkey" (P5): replacing a file,
	// or any rename, needs a passkey approval. Empty from an older agent:
	// treat as "allow".
	Overwrite string `json:"overwrite"`
	Rename    string `json:"rename"`
}

// Policy is the agent's effective local policy (display only).
type Policy struct {
	Roots           []PolicyRoot `json:"roots"`
	MaxStreams      uint32       `json:"maxStreams"`
	MaxBandwidthBps uint64       `json:"maxBandwidthBps"`
	RPCTimeoutSecs  uint32       `json:"rpcTimeoutSecs"`
	DenyGlobs       []string     `json:"denyGlobs"`
	// Isolation is what confines the agent process: "landlock (…)" or
	// "none: …" (reduced isolation). As the agent reports it.
	Isolation string `json:"isolation"`
	// Approvers are the passkey approvers listed on the agent (P5).
	Approvers []string `json:"approvers"`
}

func policyOf(p *hubpb.Policy) *Policy {
	if p == nil {
		return nil
	}
	out := &Policy{
		Roots:      make([]PolicyRoot, 0, len(p.GetRoots())),
		MaxStreams: p.GetMaxStreams(), MaxBandwidthBps: p.GetMaxBandwidthBps(),
		RPCTimeoutSecs: p.GetRpcTimeoutSecs(), DenyGlobs: p.GetDenyGlobs(), Isolation: p.GetIsolation(),
		Approvers: p.GetApprovers(),
	}
	for _, r := range p.GetRoots() {
		out.Roots = append(out.Roots, PolicyRoot{
			Name: r.GetName(), Path: r.GetPath(), Mode: r.GetMode(),
			Chmod: r.GetChmod(), MaxFileBytes: r.GetMaxFileBytes(), Delete: r.GetDelete(),
			Overwrite: r.GetOverwrite(), Rename: r.GetRename(),
		})
	}
	return out
}

var errBadAnswer = &Error{Kind: KindIntegrity, Msg: "agent answer rejected by filebrowser"}

func fileInfo(i *hubpb.FileInfo) (FileInfo, bool) {
	var k FileKind
	switch i.GetKind() {
	case hubpb.FileKind_FILE_KIND_FILE:
		k = KindFile
	case hubpb.FileKind_FILE_KIND_DIR:
		k = KindDir
	case hubpb.FileKind_FILE_KIND_SYMLINK:
		k = KindSymlink
	case hubpb.FileKind_FILE_KIND_OTHER:
		k = KindOther
	default:
		return FileInfo{}, false
	}
	if i.GetSize() > 1<<62 {
		return FileInfo{}, false
	}
	return FileInfo{
		Name: i.GetName(), Kind: k, Size: int64(i.GetSize()), Mode: i.GetMode() & 0o7777,
		ModifiedUnixMs: i.GetMtimeUnixMs(),
	}, true
}

type callerKey struct{}

type caller struct{ user, req string }

// WithCaller tags ctx with the filebrowser user and request ID that fbhub
// and the agent write into their audit logs.
func WithCaller(ctx context.Context, user, reqID string) context.Context {
	return context.WithValue(ctx, callerKey{}, caller{user: headerSafe(user), req: headerSafe(reqID)})
}

// headerSafe keeps printable ASCII, at most 64 bytes.
func headerSafe(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r > ' ' && r < 0x7f && b.Len() < 64 {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func outgoing(ctx context.Context) context.Context {
	c, ok := ctx.Value(callerKey{}).(caller)
	if !ok {
		return ctx
	}
	var kv []string
	if c.user != "" {
		kv = append(kv, "x-fb-user", c.user)
	}
	if c.req != "" {
		kv = append(kv, "x-fb-req", c.req)
	}
	return metadata.AppendToOutgoingContext(ctx, kv...)
}

func (c *Client) statLike(ctx context.Context, lstat bool, agentID, p string) (*FileInfo, error) {
	ctx, cancel := bounded(outgoing(ctx), fileTimeout)
	defer cancel()
	req := &hubpb.FileRequest{AgentId: agentID, Path: p}
	var r *hubpb.FileInfo
	var err error
	if lstat {
		r, err = c.hub.Lstat(ctx, req)
	} else {
		r, err = c.hub.Stat(ctx, req)
	}
	if err != nil {
		return nil, classify(err)
	}
	fi, ok := fileInfo(r)
	if !ok || fi.Name != BaseName(p) {
		return nil, errBadAnswer
	}
	return &fi, nil
}

// Stat follows symlinks (inside the root only).
func (c *Client) Stat(ctx context.Context, agentID, p string) (*FileInfo, error) {
	return c.statLike(ctx, false, agentID, p)
}

// Lstat never follows the last component.
func (c *Client) Lstat(ctx context.Context, agentID, p string) (*FileInfo, error) {
	return c.statLike(ctx, true, agentID, p)
}

// RealPath resolves every component; the result stays in p's root.
func (c *Client) RealPath(ctx context.Context, agentID, p string) (string, error) {
	ctx, cancel := bounded(outgoing(ctx), fileTimeout)
	defer cancel()
	r, err := c.hub.RealPath(ctx, &hubpb.FileRequest{AgentId: agentID, Path: p})
	if err != nil {
		return "", classify(err)
	}
	got := r.GetPath()
	if !ValidPath(got) || rootOf(got) != rootOf(p) {
		return "", errBadAnswer
	}
	return got, nil
}

func rootOf(p string) string {
	if p == "/" {
		return ""
	}
	r, _, _ := strings.Cut(p[1:], "/")
	return r
}

// ReadDir lists a directory (Lstat semantics). Unsafe names are dropped
// and counted in Skipped.
func (c *Client) ReadDir(ctx context.Context, agentID, p string) (*Listing, error) {
	ctx, cancel := bounded(outgoing(ctx), listTimeout)
	defer cancel()
	st, err := c.hub.ReadDir(ctx, &hubpb.FileRequest{AgentId: agentID, Path: p})
	if err != nil {
		return nil, classify(err)
	}
	out := &Listing{Entries: []FileInfo{}}
	for {
		m, err := st.Recv()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, classify(err)
		}
		if full := out.add(m); full {
			return out, nil
		}
	}
}

// add appends one batch, dropping unsafe entries (counted in Skipped).
// It reports true once the listing is full.
func (l *Listing) add(m *hubpb.DirChunk) bool {
	l.Truncated = l.Truncated || m.GetTruncated()
	l.Skipped += m.GetSkipped()
	for _, e := range m.GetEntries() {
		if len(l.Entries) >= MaxListEntries {
			l.Truncated = true
			return true
		}
		fi, ok := fileInfo(e)
		if !ok || !ValidName(fi.Name) {
			l.Skipped++
			continue
		}
		l.Entries = append(l.Entries, fi)
	}
	return false
}

// FileStream is an open agent file: its info, the number of bytes it will
// deliver, and the data. *Reader implements it.
type FileStream interface {
	io.ReadCloser
	Meta() FileInfo
	Len() int64
}

// Reader streams one file from an agent. Read returns an *Error of kind
// KindIntegrity, never io.EOF, if the data doesn't match the trailer's byte
// count and SHA-256, so a caller can't mistake a cut or altered stream for
// a complete file.
type Reader struct {
	Info   FileInfo
	stream interface {
		Recv() (*hubpb.OpenChunk, error)
	}
	cancel context.CancelFunc
	buf    bytes.Buffer
	sum    hash.Hash
	got    int64
	want   int64
	done   bool
	err    error
}

// Open starts streaming p from offset; limit 0 means to the end. Cancel
// with Close, or through ctx.
func (c *Client) Open(ctx context.Context, agentID, p string, offset, limit int64) (FileStream, error) {
	if offset < 0 || limit < 0 {
		return nil, &Error{Kind: KindInvalid, Msg: "offset and limit must not be negative"}
	}
	ctx, cancel := context.WithCancel(outgoing(ctx))
	st, err := c.hub.Open(ctx, &hubpb.OpenFileRequest{
		AgentId: agentID, Path: p, Offset: uint64(offset), Limit: uint64(limit),
	})
	if err != nil {
		cancel()
		return nil, classify(err)
	}
	first, err := st.Recv()
	if err != nil {
		cancel()
		if errors.Is(err, io.EOF) {
			return nil, errBadAnswer
		}
		return nil, classify(err)
	}
	fi, ok := fileInfo(first.GetInfo())
	if first.GetInfo() == nil || !ok || fi.Kind != KindFile || fi.Name != BaseName(p) {
		cancel()
		return nil, errBadAnswer
	}
	avail := max(fi.Size-offset, 0)
	want := avail
	if limit > 0 {
		want = min(limit, avail)
	}
	return &Reader{Info: fi, stream: st, cancel: cancel, sum: sha256.New(), want: want}, nil
}

// Len is the number of bytes the stream will deliver.
func (r *Reader) Len() int64 { return r.want }

// Meta is the file's info, as checked when the stream opened.
func (r *Reader) Meta() FileInfo { return r.Info }

func (r *Reader) fail(e error) (int, error) {
	r.err = e
	r.cancel()
	return 0, e
}

func (r *Reader) Read(p []byte) (int, error) {
	for r.buf.Len() == 0 {
		if r.err != nil {
			return 0, r.err
		}
		if r.done {
			return 0, io.EOF
		}
		m, err := r.stream.Recv()
		switch {
		case errors.Is(err, io.EOF):
			err = &Error{Kind: KindIntegrity, Msg: "agent stream ended without a trailer"}
		case err != nil:
			err = classify(err)
		default:
			err = r.accept(m)
		}
		if err != nil {
			return r.fail(err)
		}
	}
	return r.buf.Read(p)
}

// accept checks one stream message: data within the announced length, or
// the trailer whose count and SHA-256 must match what was received.
func (r *Reader) accept(m *hubpb.OpenChunk) error {
	switch part := m.GetPart().(type) {
	case *hubpb.OpenChunk_Data:
		d := part.Data
		if len(d) > maxChunk || r.got+int64(len(d)) > r.want {
			return errBadAnswer
		}
		r.got += int64(len(d))
		r.sum.Write(d)
		r.buf.Write(d)
	case *hubpb.OpenChunk_Trailer:
		t := part.Trailer
		if int64(t.GetBytes()) != r.got || !bytes.Equal(t.GetSha256(), r.sum.Sum(nil)) {
			return &Error{Kind: KindIntegrity, Msg: "agent file checksum mismatch"}
		}
		if r.got != r.want {
			return &Error{Kind: KindIntegrity, Msg: "the file changed on the agent while it was read"}
		}
		r.done = true
		r.cancel()
	default:
		return errBadAnswer
	}
	return nil
}

// Close cancels the stream.
func (r *Reader) Close() error {
	r.cancel()
	return nil
}
