package agents

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/filebrowser/filebrowser/v2/agents/hubpb"
)

// fileHub is a fake fbhub for the file RPCs. lie selects a hostile answer;
// "" answers honestly with the file "/r/a.txt" = "hello".
type fileHub struct {
	hubpb.UnimplementedHubServer
	lie string // set before serving, read-only afterwards
	// mu guards the recorded fields below: gRPC may still be running the
	// handler of a stream the client already abandoned when the next RPC
	// lands, so handlers write and tests read them only via set/get.
	mu   sync.Mutex
	user string
	put  string
	// approved records the approval a Put or Rename carried (P5).
	approved string
}

func (f *fileHub) set(p *string, v string) { f.mu.Lock(); *p = v; f.mu.Unlock() }

func (f *fileHub) get(p *string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return *p
}

func info(name string, kind hubpb.FileKind, size uint64) *hubpb.FileInfo {
	return &hubpb.FileInfo{Name: name, Kind: kind, Size: size, Mode: 0o100644, MtimeUnixMs: 1000}
}

func (f *fileHub) Stat(ctx context.Context, r *hubpb.FileRequest) (*hubpb.FileInfo, error) {
	if md, ok := metadata.FromIncomingContext(ctx); ok && len(md.Get("x-fb-user")) == 1 {
		f.set(&f.user, md.Get("x-fb-user")[0]+"/"+strings.Join(md.Get("x-fb-req"), ""))
	}
	switch f.lie {
	case "wrong-name":
		return info("passwd", hubpb.FileKind_FILE_KIND_FILE, 1), nil
	case "bad-kind":
		return info("a.txt", 42, 1), nil
	case "denied":
		return nil, status.Error(codes.PermissionDenied, "agent: refused by the agent policy: matches a deny glob")
	case "offline":
		return nil, status.Error(codes.Unavailable, "agent abcdefghijklmnopqrstuvwxyz is not connected")
	case "data-loss":
		return nil, status.Error(codes.DataLoss, "agent answer rejected: checksum mismatch")
	}
	return info(r.GetPath()[strings.LastIndexByte(r.GetPath(), '/')+1:], hubpb.FileKind_FILE_KIND_FILE, 5), nil
}

func (f *fileHub) Lstat(ctx context.Context, r *hubpb.FileRequest) (*hubpb.FileInfo, error) {
	return f.Stat(ctx, r)
}

func (f *fileHub) RealPath(_ context.Context, r *hubpb.FileRequest) (*hubpb.RealPathResponse, error) {
	if f.lie == "other-root" {
		return &hubpb.RealPathResponse{Path: "/etc/passwd"}, nil
	}
	return &hubpb.RealPathResponse{Path: r.GetPath()}, nil
}

func (f *fileHub) ReadDir(_ *hubpb.FileRequest, st grpc.ServerStreamingServer[hubpb.DirChunk]) error {
	entries := []*hubpb.FileInfo{info("a.txt", hubpb.FileKind_FILE_KIND_FILE, 5), info("sub", hubpb.FileKind_FILE_KIND_DIR, 0)}
	if f.lie == "bad-names" {
		entries = append(entries, info("../x", hubpb.FileKind_FILE_KIND_FILE, 0), info("a\nb", hubpb.FileKind_FILE_KIND_FILE, 0), info("k", 9, 0))
	}
	if err := st.Send(&hubpb.DirChunk{Entries: entries[:1], Skipped: 2}); err != nil {
		return err
	}
	return st.Send(&hubpb.DirChunk{Entries: entries[1:], Truncated: f.lie == "truncated"})
}

func (f *fileHub) Open(r *hubpb.OpenFileRequest, st grpc.ServerStreamingServer[hubpb.OpenChunk]) error {
	data := []byte("hello")
	send := func(c *hubpb.OpenChunk) { _ = st.Send(c) }
	inf := func(n string, k hubpb.FileKind, size uint64) *hubpb.OpenChunk {
		return &hubpb.OpenChunk{Part: &hubpb.OpenChunk_Info{Info: info(n, k, size)}}
	}
	dat := func(d []byte) *hubpb.OpenChunk { return &hubpb.OpenChunk{Part: &hubpb.OpenChunk_Data{Data: d}} }
	trl := func(n uint64, s []byte) *hubpb.OpenChunk {
		return &hubpb.OpenChunk{Part: &hubpb.OpenChunk_Trailer{Trailer: &hubpb.OpenTrailer{Bytes: n, Sha256: s}}}
	}
	name := r.GetPath()[strings.LastIndexByte(r.GetPath(), '/')+1:]
	switch f.lie {
	case "bad-hash":
		send(inf(name, hubpb.FileKind_FILE_KIND_FILE, 5))
		send(dat(data))
		send(trl(5, make([]byte, 32)))
	case "too-much":
		send(inf(name, hubpb.FileKind_FILE_KIND_FILE, 5))
		send(dat([]byte("hello!")))
	case "no-trailer":
		send(inf(name, hubpb.FileKind_FILE_KIND_FILE, 5))
		send(dat(data))
	case "shrunk":
		short := sha256.Sum256(data[:3])
		send(inf(name, hubpb.FileKind_FILE_KIND_FILE, 5))
		send(dat(data[:3]))
		send(trl(3, short[:]))
	case "dir":
		send(inf(name, hubpb.FileKind_FILE_KIND_DIR, 0))
	case "wrong-name":
		send(inf("passwd", hubpb.FileKind_FILE_KIND_FILE, 5))
	case "data-first":
		send(dat(data))
	case "empty":
	case "trailer-twice":
		send(inf(name, hubpb.FileKind_FILE_KIND_FILE, 5))
		send(dat(data))
		send(&hubpb.OpenChunk{})
	case "missing":
		return status.Error(codes.NotFound, "agent: no such file or directory")
	default:
		off, lim := r.GetOffset(), r.GetLimit()
		part := data[min(off, 5):]
		if lim > 0 {
			part = part[:min(lim, uint64(len(part)))]
		}
		ps := sha256.Sum256(part)
		send(inf(name, hubpb.FileKind_FILE_KIND_FILE, 5))
		send(dat(part))
		send(trl(uint64(len(part)), ps[:]))
	}
	return nil
}

func serveFiles(t *testing.T, f *fileHub) *Client {
	t.Helper()
	return serveImpl(t, f)
}

func TestValidPath(t *testing.T) {
	for _, ok := range []string{"/", "/r", "/r/a b/ç.txt", "/logs-1.v_2/..x", "/r/" + strings.Repeat("a", 255)} {
		if !ValidPath(ok) {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{
		"", "r", "//", "/r/", "/r//a", "/r/.", "/r/..", "/r/../etc", "/..", "/r/a\x00", "/r/a\nb",
		"/bad root", "/r:x", "/" + strings.Repeat("a", 65), "/r/" + strings.Repeat("a", 256),
		"/r" + strings.Repeat("/abcdefg", 600), "/r/\xff",
	} {
		if ValidPath(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
	if !ValidName("a.txt") || ValidName("..") || ValidName("a/b") || ValidName("a\tb") || ValidName("") {
		t.Fatal("ValidName")
	}
	if BaseName("/r/a.txt") != "a.txt" || BaseName("/r") != "r" || BaseName("/") != "" {
		t.Fatal("BaseName")
	}
}

func TestClientFiles(t *testing.T) {
	f := &fileHub{}
	c := serveFiles(t, f)
	ctx := WithCaller(context.Background(), "ad min\n", "req-1")
	fi, err := c.Stat(ctx, "a", "/r/a.txt")
	if err != nil || fi.Name != "a.txt" || fi.Kind != KindFile || fi.Size != 5 || fi.Mode != 0o644 || fi.ModifiedUnixMs != 1000 {
		t.Fatalf("Stat = %+v, %v", fi, err)
	}
	if f.get(&f.user) != "admin/req-1" {
		t.Fatalf("audit metadata = %q", f.get(&f.user))
	}
	if _, err := c.Lstat(context.Background(), "a", "/r/a.txt"); err != nil {
		t.Fatal(err)
	}
	if p, err := c.RealPath(ctx, "a", "/r/a.txt"); err != nil || p != "/r/a.txt" {
		t.Fatalf("RealPath = %q, %v", p, err)
	}
	ls, err := c.ReadDir(ctx, "a", "/r")
	if err != nil || len(ls.Entries) != 2 || ls.Skipped != 2 || ls.Truncated {
		t.Fatalf("ReadDir = %+v, %v", ls, err)
	}
	for _, tc := range []struct {
		off, lim int64
		want     string
	}{{0, 0, "hello"}, {1, 3, "ell"}, {4, 0, "o"}, {9, 0, ""}} {
		rd, err := c.Open(ctx, "a", "/r/a.txt", tc.off, tc.lim)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rd)
		if err != nil || string(b) != tc.want || rd.Len() != int64(len(tc.want)) || rd.Meta().Name != "a.txt" {
			t.Fatalf("Open(%d,%d) = %q (len %d), %v", tc.off, tc.lim, b, rd.Len(), err)
		}
		_ = rd.Close()
	}
	if _, err := c.Open(ctx, "a", "/r/a.txt", -1, 0); err == nil {
		t.Fatal("negative offset accepted")
	}
}

func kindOfErr(err error) Kind {
	if e, ok := AsError(err); ok {
		return e.Kind
	}
	return -1
}

func TestClientRejectsHostileFileAnswers(t *testing.T) {
	ctx := context.Background()
	kind := kindOfErr
	for _, lie := range []string{"wrong-name", "bad-kind"} {
		if _, err := serveFiles(t, &fileHub{lie: lie}).Stat(ctx, "a", "/r/a.txt"); kind(err) != KindIntegrity {
			t.Errorf("stat %s: %v", lie, err)
		}
	}
	if _, err := serveFiles(t, &fileHub{lie: "other-root"}).RealPath(ctx, "a", "/r/a.txt"); kind(err) != KindIntegrity {
		t.Errorf("realpath into another root: %v", err)
	}
	ls, err := serveFiles(t, &fileHub{lie: "bad-names"}).ReadDir(ctx, "a", "/r")
	if err != nil || len(ls.Entries) != 2 || ls.Skipped != 5 {
		t.Errorf("bad names: %+v, %v", ls, err)
	}
	if ls, _ := serveFiles(t, &fileHub{lie: "truncated"}).ReadDir(ctx, "a", "/r"); !ls.Truncated {
		t.Error("truncated flag lost")
	}
}

func TestClientRejectsHostileStreams(t *testing.T) {
	ctx := context.Background()
	kind := kindOfErr
	for _, lie := range []string{"dir", "wrong-name", "data-first", "empty"} {
		if _, err := serveFiles(t, &fileHub{lie: lie}).Open(ctx, "a", "/r/a.txt", 0, 0); kind(err) != KindIntegrity {
			t.Errorf("open %s: %v", lie, err)
		}
	}
	// These fail while reading: never a clean EOF on a bad stream.
	for _, lie := range []string{"bad-hash", "too-much", "no-trailer", "shrunk", "trailer-twice"} {
		rd, err := serveFiles(t, &fileHub{lie: lie}).Open(ctx, "a", "/r/a.txt", 0, 0)
		if err != nil {
			t.Fatalf("%s: %v", lie, err)
		}
		_, err = io.ReadAll(rd)
		if kind(err) != KindIntegrity {
			t.Errorf("read %s: %v", lie, err)
		}
		if _, again := rd.Read(make([]byte, 1)); kind(again) != KindIntegrity {
			t.Errorf("%s: error not sticky: %v", lie, again)
		}
	}
}

func TestClientMapsHubFileRefusals(t *testing.T) {
	ctx := context.Background()
	// Hub refusals map to kinds the HTTP layer turns into statuses.
	for lie, want := range map[string]Kind{"denied": KindDenied, "offline": KindUnavailable, "data-loss": KindIntegrity} {
		_, err := serveFiles(t, &fileHub{lie: lie}).Stat(ctx, "a", "/r/a.txt")
		e, ok := AsError(err)
		if !ok || e.Kind != want {
			t.Errorf("%s: %v", lie, err)
		}
		if lie == "offline" && !strings.Contains(e.Msg, "is not connected") {
			t.Errorf("offline message lost: %q", e.Msg)
		}
	}
	_, err := serveFiles(t, &fileHub{lie: "missing"}).Open(ctx, "a", "/r/a.txt", 0, 0)
	if kindOfErr(err) != KindNotFound {
		t.Errorf("missing: %v", err)
	}
}

func TestTreeReads(t *testing.T) {
	c := serveFiles(t, &fileHub{})
	tr := NewTree(context.Background(), c, "a")
	fi, err := tr.Stat("/r/a.txt")
	if err != nil || fi.Name() != "a.txt" || fi.Size() != 5 || fi.IsDir() || fi.Mode() != 0o644 || fi.ModTime().UnixMilli() != 1000 || fi.Sys() != nil {
		t.Fatalf("Stat = %v, %v", fi, err)
	}
	if _, err := tr.Lstat("/r/a.txt"); err != nil {
		t.Fatal(err)
	}
	ls, err := tr.ReadDir("/r")
	if err != nil || len(ls) != 2 || !ls[1].IsDir() || ls[1].Mode()&os.ModeDir == 0 {
		t.Fatalf("ReadDir = %v, %v", ls, err)
	}
	if p, err := tr.RealPath("/r/a.txt"); err != nil || p != "/r/a.txt" {
		t.Fatal(p, err)
	}
	rc, err := tr.Open("/r/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(rc); string(b) != "hello" {
		t.Fatalf("Open read %q", b)
	}
	if OSInfo(FileInfo{Kind: KindSymlink}).Mode()&os.ModeSymlink == 0 || OSInfo(FileInfo{Kind: KindOther}).Mode()&os.ModeIrregular == 0 {
		t.Fatal("kind bits")
	}
}

func TestTreeWritesAndMapsErrors(t *testing.T) {
	f := &fileHub{}
	tr := NewTree(context.Background(), serveFiles(t, f), "a")
	if err := tr.Put("/r/x", strings.NewReader("data"), -1, false, time.UnixMilli(5000)); err != nil {
		t.Fatal(err)
	}
	if f.get(&f.put) != "/r/x:false:0:5000=data" {
		t.Fatalf("put reached the hub as %q", f.get(&f.put))
	}
	for _, err := range []error{tr.CreateExcl("/r/x"), tr.MkdirAll("/r/x"), tr.Rename("/r/a", "/r/x", true), tr.Chmod("/r/x", 0o600)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, err := range []error{tr.Remove("/r/x"), tr.RemoveDir("/r/x")} {
		if !errors.Is(err, ErrNoDelete) {
			t.Fatalf("delete allowed: %v", err)
		}
	}
	exists := NewTree(context.Background(), serveFiles(t, &fileHub{lie: "exists"}), "a")
	if err := exists.Put("/r/x", strings.NewReader("d"), -1, false, time.Time{}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("exists mapping: %v", err)
	}
	if err := exists.Rename("/r/a", "/r/x", false); !errors.Is(err, os.ErrExist) {
		t.Fatalf("rename exists mapping: %v", err)
	}
	big := NewTree(context.Background(), serveFiles(t, &fileHub{lie: "too-large"}), "a")
	if err := big.Put("/r/x", strings.NewReader("d"), -1, false, time.Time{}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("too-large mapping: %v", err)
	}
	for _, err := range []error{tr.Put("/r/../x", strings.NewReader(""), -1, false, time.Time{}), tr.CreateExcl("r"), tr.MkdirAll("/r//x"), tr.Rename("/r/a", "/r/../b", false), tr.Rename("x", "/r/b", false), tr.Chmod("/r/./x", 0o600)} {
		if kindOfErr(err) != KindInvalid {
			t.Fatalf("bad path reached the hub: %v", err)
		}
	}
	for _, bad := range []string{"/r/../x", "r"} {
		checkTreeRefuses(t, tr, bad)
	}
	missing := NewTree(context.Background(), serveFiles(t, &fileHub{lie: "missing"}), "a")
	if _, err := missing.Open("/r/a.txt"); !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "no such file") {
		t.Fatalf("not-exist mapping: %v", err)
	}
	denied := NewTree(context.Background(), serveFiles(t, &fileHub{lie: "denied"}), "a")
	if _, err := denied.Stat("/r/a.txt"); errors.Is(err, os.ErrNotExist) {
		t.Fatal("denied must not look like not-exist")
	}
}

// checkTreeRefuses asserts that every read method refuses p before any call.
func checkTreeRefuses(t *testing.T, tr *Tree, p string) {
	t.Helper()
	_, e1 := tr.Stat(p)
	_, e2 := tr.Open(p)
	_, e3 := tr.ReadDir(p)
	_, e4 := tr.Lstat(p)
	_, e5 := tr.RealPath(p)
	for i, err := range []error{e1, e2, e3, e4, e5} {
		if kindOfErr(err) != KindInvalid {
			t.Errorf("%q method %d: %v", p, i, err)
		}
	}
}
