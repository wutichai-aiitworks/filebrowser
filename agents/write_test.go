package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/filebrowser/filebrowser/v2/agents/hubpb"
)

// Put is the fake hub's upload: it checks the stream like fbhub does and
// records "path:replace:limit:mtime=data".
func (f *fileHub) Put(st grpc.ClientStreamingServer[hubpb.PutFileMsg, hubpb.FileInfo]) error {
	first, err := st.Recv()
	if err != nil {
		return err
	}
	h := first.GetHeader()
	if h == nil {
		return status.Error(codes.InvalidArgument, "header first")
	}
	var data bytes.Buffer
	for {
		m, err := st.Recv()
		if err != nil {
			return status.Error(codes.Canceled, "upload ended before its trailer")
		}
		if d := m.GetData(); d != nil {
			if len(d) > maxChunk {
				return status.Error(codes.InvalidArgument, "chunk too large")
			}
			data.Write(d)
			continue
		}
		tr := m.GetTrailer()
		sum := sha256.Sum256(data.Bytes())
		if tr == nil || tr.GetBytes() != uint64(data.Len()) || !bytes.Equal(tr.GetSha256(), sum[:]) {
			return status.Error(codes.DataLoss, "agent answer rejected: upload checksum mismatch")
		}
		break
	}
	switch f.lie {
	case "exists":
		return status.Error(codes.AlreadyExists, "agent: already exists")
	case "too-large":
		return status.Error(codes.OutOfRange, "agent: the file exceeds the size limit")
	case "wrong-name":
		return st.SendAndClose(info("passwd", hubpb.FileKind_FILE_KIND_FILE, 1))
	}
	f.put = fmt.Sprintf("%s:%t:%d:%d=%s", h.GetPath(), h.GetReplace(), h.GetLimit(), h.GetMtimeUnixMs(), data.String())
	return st.SendAndClose(info(BaseName(h.GetPath()), hubpb.FileKind_FILE_KIND_FILE, uint64(data.Len())))
}

func (f *fileHub) writeAnswer(p string, kind hubpb.FileKind) (*hubpb.FileInfo, error) {
	switch f.lie {
	case "exists":
		return nil, status.Error(codes.AlreadyExists, "agent: already exists")
	case "denied":
		return nil, status.Error(codes.PermissionDenied, "agent: refused by the agent policy: this root is read-only")
	case "wrong-name":
		return info("passwd", kind, 0), nil
	}
	return info(BaseName(p), kind, 0), nil
}

func (f *fileHub) CreateExcl(_ context.Context, r *hubpb.FileRequest) (*hubpb.FileInfo, error) {
	return f.writeAnswer(r.GetPath(), hubpb.FileKind_FILE_KIND_FILE)
}

func (f *fileHub) MkdirAll(_ context.Context, r *hubpb.FileRequest) (*hubpb.FileInfo, error) {
	return f.writeAnswer(r.GetPath(), hubpb.FileKind_FILE_KIND_DIR)
}

func (f *fileHub) Rename(_ context.Context, r *hubpb.RenameFileRequest) (*hubpb.FileInfo, error) {
	return f.writeAnswer(r.GetTo(), hubpb.FileKind_FILE_KIND_FILE)
}

func (f *fileHub) Chmod(_ context.Context, r *hubpb.ChmodFileRequest) (*hubpb.FileInfo, error) {
	i, err := f.writeAnswer(r.GetPath(), hubpb.FileKind_FILE_KIND_FILE)
	if i != nil {
		i.Mode = r.GetMode()
	}
	return i, err
}

func TestClientPutStreamsChunksAndTrailer(t *testing.T) {
	f := &fileHub{}
	c := serveFiles(t, f)
	big := strings.Repeat("0123456789", 70_000) // 700 KB: three chunks
	fi, err := c.Put(context.Background(), "a", "/r/big.bin", strings.NewReader(big), 0, true, time.UnixMilli(42))
	if err != nil || fi.Name != "big.bin" || fi.Size != int64(len(big)) {
		t.Fatalf("Put = %+v, %v", fi, err)
	}
	if want := "/r/big.bin:true:0:42=" + big; f.put != want {
		t.Fatalf("hub received %d bytes, header %q", len(f.put), f.put[:40])
	}
	// Empty files work too.
	if _, err := c.Put(context.Background(), "a", "/r/empty", strings.NewReader(""), 0, false, time.Time{}); err != nil {
		t.Fatal(err)
	}
}

// failingReader yields some data, then an error.
type failingReader struct{ n int }

func (r *failingReader) Read(p []byte) (int, error) {
	if r.n > 0 {
		r.n--
		return copy(p, "abc"), nil
	}
	return 0, errors.New("disk on fire")
}

func TestClientPutRefusals(t *testing.T) {
	ctx := context.Background()
	f := &fileHub{}
	c := serveFiles(t, f)
	if _, err := c.Put(ctx, "a", "/r/x", strings.NewReader("12345"), 4, false, time.Time{}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over the caller's limit: %v", err)
	}
	if _, err := c.Put(ctx, "a", "/r/x", &failingReader{n: 2}, 0, false, time.Time{}); err == nil || !strings.Contains(err.Error(), "disk on fire") {
		t.Fatalf("a failing source must abandon the upload: %v", err)
	}
	if f.put != "" {
		t.Fatalf("an abandoned upload was committed: %q", f.put)
	}
	for lie, want := range map[string]Kind{"exists": KindExists, "too-large": KindTooLarge, "wrong-name": KindIntegrity} {
		_, err := serveFiles(t, &fileHub{lie: lie}).Put(ctx, "a", "/r/x", strings.NewReader("d"), 0, false, time.Time{})
		if kindOfErr(err) != want {
			t.Errorf("put %s: %v", lie, err)
		}
	}
}

func TestClientUnaryWrites(t *testing.T) {
	ctx := WithCaller(context.Background(), "admin", "r1")
	c := serveFiles(t, &fileHub{})
	if fi, err := c.CreateExcl(ctx, "a", "/r/new"); err != nil || fi.Name != "new" {
		t.Fatalf("CreateExcl = %+v, %v", fi, err)
	}
	if fi, err := c.MkdirAll(ctx, "a", "/r/d/e"); err != nil || fi.Kind != KindDir || fi.Name != "e" {
		t.Fatalf("MkdirAll = %+v, %v", fi, err)
	}
	if fi, err := c.Rename(ctx, "a", "/r/new", "/r/d/moved", false); err != nil || fi.Name != "moved" {
		t.Fatalf("Rename = %+v, %v", fi, err)
	}
	if fi, err := c.Chmod(ctx, "a", "/r/d/moved", 0o640); err != nil || fi.Mode != 0o640 {
		t.Fatalf("Chmod = %+v, %v", fi, err)
	}
	if _, err := c.Chmod(ctx, "a", "/r/x", 0o4755); kindOfErr(err) != KindInvalid {
		t.Fatalf("setuid chmod reached the hub: %v", err)
	}
	for lie, want := range map[string]Kind{"exists": KindExists, "denied": KindDenied, "wrong-name": KindIntegrity} {
		h := serveFiles(t, &fileHub{lie: lie})
		calls := []func() error{
			func() error { _, err := h.CreateExcl(ctx, "a", "/r/x"); return err },
			func() error { _, err := h.MkdirAll(ctx, "a", "/r/x"); return err },
			func() error { _, err := h.Rename(ctx, "a", "/r/a", "/r/x", false); return err },
			func() error { _, err := h.Chmod(ctx, "a", "/r/x", 0o600); return err },
		}
		for i, call := range calls {
			if err := call(); kindOfErr(err) != want {
				t.Errorf("%s call %d: %v", lie, i, err)
			}
		}
	}
}

func (f *fileHub) BeginDelete(_ context.Context, _ *hubpb.BeginDeleteFileRequest) (*hubpb.BeginDeleteFileResponse, error) {
	if f.lie == "bad-challenge" {
		return &hubpb.BeginDeleteFileResponse{Nonce: []byte("short")}, nil
	}
	return &hubpb.BeginDeleteFileResponse{
		Nonce: bytes.Repeat([]byte{1}, 32), Challenge: bytes.Repeat([]byte{2}, 32), ExpiresUnixMs: 5,
		Allow: []*hubpb.AllowedCredential{{RpId: "localhost", CredentialId: []byte("cred")}},
	}, nil
}

func (f *fileHub) Delete(_ context.Context, r *hubpb.DeleteFileRequest) (*hubpb.DeleteFileResponse, error) {
	a := r.GetApproval()
	if string(a.GetSignature()) != "sig" || len(r.GetNonce()) != 32 {
		return nil, status.Error(codes.PermissionDenied, "agent: passkey approval rejected: signature does not verify")
	}
	f.put = fmt.Sprintf("deleted %s recursive=%t", r.GetPath(), r.GetRecursive())
	return &hubpb.DeleteFileResponse{ApprovedBy: "alice"}, nil
}

func TestClientPasskeyDelete(t *testing.T) {
	ctx := context.Background()
	f := &fileHub{}
	c := serveFiles(t, f)
	ch, err := c.BeginDelete(ctx, "a", "/r/x", true)
	if err != nil || len(ch.Allow) != 1 || ch.Allow[0].CredentialID != "Y3JlZA" {
		t.Fatalf("BeginDelete = %+v, %v", ch, err)
	}
	ok := Approval{CredentialID: "Y3JlZA", AuthenticatorData: "YQ", ClientDataJSON: "Yg", Signature: b64url.EncodeToString([]byte("sig"))}
	who, err := c.Delete(ctx, "a", "/r/x", true, ch.Nonce, ok)
	if err != nil || who != "alice" || f.put != "deleted /r/x recursive=true" {
		t.Fatalf("Delete = %q, %v (%s)", who, err, f.put)
	}
	bad := ok
	bad.Signature = b64url.EncodeToString([]byte("forged"))
	if _, err := c.Delete(ctx, "a", "/r/x", true, ch.Nonce, bad); kindOfErr(err) != KindDenied {
		t.Fatalf("forged approval: %v", err)
	}
	bad.Signature = "not base64url!"
	if _, err := c.Delete(ctx, "a", "/r/x", true, ch.Nonce, bad); kindOfErr(err) != KindInvalid {
		t.Fatalf("bad encoding: %v", err)
	}
	if _, err := serveFiles(t, &fileHub{lie: "bad-challenge"}).BeginDelete(ctx, "a", "/r/x", false); kindOfErr(err) != KindIntegrity {
		t.Fatalf("malformed challenge: %v", err)
	}
}
