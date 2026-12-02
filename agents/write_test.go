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
	f.set(&f.approved, approvedOf(h.GetNonce(), h.GetApproval()))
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
	f.set(&f.put, fmt.Sprintf("%s:%t:%d:%d=%s", h.GetPath(), h.GetReplace(), h.GetLimit(), h.GetMtimeUnixMs(), data.String()))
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
	f.set(&f.approved, approvedOf(r.GetNonce(), r.GetApproval()))
	return f.writeAnswer(r.GetTo(), hubpb.FileKind_FILE_KIND_FILE)
}

// approvedOf summarizes an approval the hub received ("" for none).
func approvedOf(nonce []byte, a *hubpb.Approval) string {
	if len(nonce) == 0 && a == nil {
		return ""
	}
	return fmt.Sprintf("nonce=%d sig=%s", len(nonce), a.GetSignature())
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
	fi, err := c.Put(context.Background(), "a", "/r/big.bin", strings.NewReader(big), PutOptions{Replace: true, Mtime: time.UnixMilli(42)})
	if err != nil || fi.Name != "big.bin" || fi.Size != int64(len(big)) {
		t.Fatalf("Put = %+v, %v", fi, err)
	}
	if want := "/r/big.bin:true:0:42=" + big; f.get(&f.put) != want {
		t.Fatalf("hub received %d bytes, header %q", len(f.get(&f.put)), f.get(&f.put)[:40])
	}
	// Empty files work too.
	if _, err := c.Put(context.Background(), "a", "/r/empty", strings.NewReader(""), PutOptions{}); err != nil {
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
	if _, err := c.Put(ctx, "a", "/r/x", strings.NewReader("12345"), PutOptions{Limit: 4}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over the caller's limit: %v", err)
	}
	if _, err := c.Put(ctx, "a", "/r/x", &failingReader{n: 2}, PutOptions{}); err == nil || !strings.Contains(err.Error(), "disk on fire") {
		t.Fatalf("a failing source must abandon the upload: %v", err)
	}
	if f.get(&f.put) != "" {
		t.Fatalf("an abandoned upload was committed: %q", f.get(&f.put))
	}
	for lie, want := range map[string]Kind{"exists": KindExists, "too-large": KindTooLarge, "wrong-name": KindIntegrity} {
		_, err := serveFiles(t, &fileHub{lie: lie}).Put(ctx, "a", "/r/x", strings.NewReader("d"), PutOptions{})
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
	if fi, err := c.Rename(ctx, "a", "/r/new", "/r/d/moved", false, nil); err != nil || fi.Name != "moved" {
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
			func() error { _, err := h.Rename(ctx, "a", "/r/a", "/r/x", false, nil); return err },
			func() error { _, err := h.Chmod(ctx, "a", "/r/x", 0o600); return err },
		}
		for i, call := range calls {
			if err := call(); kindOfErr(err) != want {
				t.Errorf("%s call %d: %v", lie, i, err)
			}
		}
	}
}

// stubIntent is the agent's intent text (fbagent-approve/2) for args.
func stubIntent(agentID, op, args string, nonce []byte) string {
	return fmt.Sprintf("fbagent-approve/2\nop=%s\nagent=%s\n%sobject=file:1:2:3:4\nnonce=%s\nexpires=5\n",
		op, agentID, args, b64url.EncodeToString(nonce))
}

func (f *fileHub) BeginApproval(_ context.Context, r *hubpb.BeginApprovalFileRequest) (*hubpb.ApprovalChallenge, error) {
	if f.lie == "bad-challenge" {
		return &hubpb.ApprovalChallenge{Nonce: []byte("short")}, nil
	}
	var name, args string
	switch op := r.GetOp().(type) {
	case *hubpb.BeginApprovalFileRequest_Delete:
		f.set(&f.put, fmt.Sprintf("begin delete %s recursive=%t", op.Delete.GetPath(), op.Delete.GetRecursive()))
		name, args = "delete", fmt.Sprintf("path=%s\nrecursive=%t\n", op.Delete.GetPath(), op.Delete.GetRecursive())
	case *hubpb.BeginApprovalFileRequest_Overwrite:
		f.set(&f.put, "begin overwrite "+op.Overwrite.GetPath())
		name, args = "overwrite", "path="+op.Overwrite.GetPath()+"\n"
	case *hubpb.BeginApprovalFileRequest_Rename:
		f.set(&f.put, fmt.Sprintf("begin rename %s -> %s replace=%t", op.Rename.GetFrom(), op.Rename.GetTo(), op.Rename.GetReplace()))
		name, args = "rename", fmt.Sprintf("from=%s\nto=%s\nreplace=%t\n", op.Rename.GetFrom(), op.Rename.GetTo(), op.Rename.GetReplace())
	default:
		return nil, status.Error(codes.InvalidArgument, "no operation to approve")
	}
	nonce, agent := bytes.Repeat([]byte{1}, 32), r.GetAgentId()
	intent := stubIntent(agent, name, args, nonce)
	switch f.lie {
	case "swap": // a hostile relay: the challenge of another operation
		intent = stubIntent(agent, "delete", "path=/r\nrecursive=true\n", nonce)
	case "swap-agent":
		intent = stubIntent("other", name, args, nonce)
	case "extra-arg":
		intent = stubIntent(agent, name, args+"from=/r/evil\n", nonce)
	}
	sum := sha256.Sum256([]byte(intent))
	if f.lie == "swap-hash" { // the intent shown, but the challenge of another
		other := sha256.Sum256([]byte(stubIntent(agent, "delete", "path=/r\nrecursive=true\n", nonce)))
		sum = other
	}
	return &hubpb.ApprovalChallenge{
		Intent: intent, Nonce: nonce, Challenge: sum[:], ExpiresUnixMs: 5,
		Allow: []*hubpb.AllowedCredential{{RpId: "localhost", CredentialId: []byte("cred")}},
	}, nil
}

func (f *fileHub) Delete(_ context.Context, r *hubpb.DeleteFileRequest) (*hubpb.DeleteFileResponse, error) {
	a := r.GetApproval()
	if string(a.GetSignature()) != "sig" || len(r.GetNonce()) != 32 {
		return nil, status.Error(codes.PermissionDenied, "agent: passkey approval rejected: signature does not verify")
	}
	f.set(&f.put, fmt.Sprintf("deleted %s recursive=%t", r.GetPath(), r.GetRecursive()))
	return &hubpb.DeleteFileResponse{ApprovedBy: "alice"}, nil
}

func TestClientPasskeyDelete(t *testing.T) {
	ctx := context.Background()
	f := &fileHub{}
	c := serveFiles(t, f)
	ch, err := c.BeginApproval(ctx, "a", ApprovalOp{Op: OpDelete, Path: "/r/x", Recursive: true})
	if err != nil || len(ch.Allow) != 1 || ch.Allow[0].CredentialID != "Y3JlZA" || f.get(&f.put) != "begin delete /r/x recursive=true" {
		t.Fatalf("BeginApproval = %+v, %v (%s)", ch, err, f.get(&f.put))
	}
	ok := Approved{Nonce: ch.Nonce, Approval: Approval{
		CredentialID: "Y3JlZA", AuthenticatorData: "YQ", ClientDataJSON: "Yg", Signature: b64url.EncodeToString([]byte("sig")),
	}}
	who, err := c.Delete(ctx, "a", "/r/x", true, ok)
	if err != nil || who != "alice" || f.get(&f.put) != "deleted /r/x recursive=true" {
		t.Fatalf("Delete = %q, %v (%s)", who, err, f.get(&f.put))
	}
	bad := ok
	bad.Approval.Signature = b64url.EncodeToString([]byte("forged"))
	if _, err := c.Delete(ctx, "a", "/r/x", true, bad); kindOfErr(err) != KindDenied {
		t.Fatalf("forged approval: %v", err)
	}
	bad.Approval.Signature = "not base64url!"
	if _, err := c.Delete(ctx, "a", "/r/x", true, bad); kindOfErr(err) != KindInvalid {
		t.Fatalf("bad encoding: %v", err)
	}
	if _, err := serveFiles(t, &fileHub{lie: "bad-challenge"}).BeginApproval(ctx, "a", ApprovalOp{Op: OpDelete, Path: "/r/x"}); kindOfErr(err) != KindIntegrity {
		t.Fatalf("malformed challenge: %v", err)
	}
}

// B1: a relay that swaps the challenge for another operation (or agent,
// or adds an argument) is caught before anyone signs.
func TestClientRefusesASwappedChallenge(t *testing.T) {
	ctx := context.Background()
	op := ApprovalOp{Op: OpDelete, Path: "/r/tmp/a.txt"}
	ch, err := serveFiles(t, &fileHub{}).BeginApproval(ctx, "a", op)
	if err != nil || !strings.Contains(ch.Intent, "path=/r/tmp/a.txt\n") {
		t.Fatalf("honest challenge: %+v, %v", ch, err)
	}
	for _, lie := range []string{"swap", "swap-hash", "swap-agent", "extra-arg"} {
		_, err := serveFiles(t, &fileHub{lie: lie}).BeginApproval(ctx, "a", op)
		if kindOfErr(err) != KindIntegrity || !strings.Contains(err.Error(), "not for this operation") {
			t.Errorf("%s: %v", lie, err)
		}
	}
}

// P5: overwrite and rename approvals travel with Put's header and Rename.
func TestClientPasskeyOverwriteAndRename(t *testing.T) {
	ctx := context.Background()
	f := &fileHub{}
	c := serveFiles(t, f)
	for op, want := range map[ApprovalOp]string{
		{Op: OpOverwrite, Path: "/r/x"}:                              "begin overwrite /r/x",
		{Op: OpRename, From: "/r/a", To: "/r/b", Replace: true}:      "begin rename /r/a -> /r/b replace=true",
		{Op: OpRename, From: "/r/a", To: "/r/sub/a", Replace: false}: "begin rename /r/a -> /r/sub/a replace=false",
	} {
		if _, err := c.BeginApproval(ctx, "a", op); err != nil || f.get(&f.put) != want {
			t.Errorf("BeginApproval(%+v) = %v, hub saw %q", op, err, f.get(&f.put))
		}
	}
	if _, err := c.BeginApproval(ctx, "a", ApprovalOp{Op: "chmod", Path: "/r/x"}); kindOfErr(err) != KindInvalid {
		t.Fatalf("unknown op reached the hub: %v", err)
	}
	a := &Approved{Nonce: b64url.EncodeToString(bytes.Repeat([]byte{1}, 32)), Approval: Approval{
		CredentialID: "Y3JlZA", AuthenticatorData: "YQ", ClientDataJSON: "Yg", Signature: b64url.EncodeToString([]byte("sig")),
	}}
	if _, err := c.Put(ctx, "a", "/r/x", strings.NewReader("d"), PutOptions{Replace: true, Approved: a}); err != nil || f.get(&f.approved) != "nonce=32 sig=sig" {
		t.Fatalf("Put with approval = %v, hub saw %q", err, f.get(&f.approved))
	}
	if _, err := c.Put(ctx, "a", "/r/x", strings.NewReader("d"), PutOptions{Replace: true}); err != nil || f.get(&f.approved) != "" {
		t.Fatalf("Put without approval = %v, hub saw %q", err, f.get(&f.approved))
	}
	if _, err := c.Rename(ctx, "a", "/r/a", "/r/b", true, a); err != nil || f.get(&f.approved) != "nonce=32 sig=sig" {
		t.Fatalf("Rename with approval = %v, hub saw %q", err, f.get(&f.approved))
	}
	broken := *a
	broken.Nonce = ""
	if _, err := c.Rename(ctx, "a", "/r/a", "/r/b", true, &broken); kindOfErr(err) != KindInvalid {
		t.Fatalf("approval without a nonce: %v", err)
	}
	if _, err := c.Put(ctx, "a", "/r/x", strings.NewReader("d"), PutOptions{Replace: true, Approved: &broken}); kindOfErr(err) != KindInvalid {
		t.Fatalf("approval without a nonce: %v", err)
	}
}
