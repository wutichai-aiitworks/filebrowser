package agents

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testPasskey stands in for a browser's passkey in TestRealFbhub: it signs
// WebAuthn assertions the real agent verifies.
type testPasskey struct {
	key  *ecdsa.PrivateKey
	cred []byte
}

func newTestPasskey(t *testing.T) *testPasskey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(t, err)
	return &testPasskey{key: k, cred: []byte("go-test-passkey-0001")}
}

// approverTOML is the agent.toml entry for this passkey.
func (p *testPasskey) approverTOML(t *testing.T) string {
	t.Helper()
	spki, err := x509.MarshalPKIXPublicKey(&p.key.PublicKey)
	must(t, err)
	return fmt.Sprintf("\n[[approvers]]\nname = \"gopher\"\ncredential_id = %q\npublic_key = %q\n"+
		"rp_id = \"localhost\"\norigins = [\"http://localhost:8080\"]\n",
		b64url.EncodeToString(p.cred), base64.StdEncoding.EncodeToString(spki))
}

// approve signs ch as a browser at http://localhost:8080 would.
func (p *testPasskey) approve(t *testing.T, ch *Challenge) *Approved {
	t.Helper()
	cdj := fmt.Sprintf(`{"type":"webauthn.get","challenge":%q,"origin":"http://localhost:8080","crossOrigin":false}`, ch.Challenge)
	rp := sha256.Sum256([]byte("localhost"))
	ad := append(rp[:], 0x05, 0, 0, 0, 1) // user present + verified
	ch2 := sha256.Sum256([]byte(cdj))
	msg := sha256.Sum256(append(append([]byte(nil), ad...), ch2[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, p.key, msg[:])
	must(t, err)
	return &Approved{Nonce: ch.Nonce, Approval: Approval{
		CredentialID: b64url.EncodeToString(p.cred), AuthenticatorData: b64url.EncodeToString(ad),
		ClientDataJSON: b64url.EncodeToString([]byte(cdj)), Signature: b64url.EncodeToString(sig),
	}}
}

// realApprovals drives P5 overwrite and rename gates through the real
// binaries: "gate" has overwrite = rename = "passkey"; "up" gates nothing.
func realApprovals(ctx context.Context, t *testing.T, c *Client, id, gate string, pk *testPasskey) {
	t.Helper()
	read := func(n string) string {
		b, err := os.ReadFile(filepath.Join(gate, n))
		must(t, err)
		return string(b)
	}
	put := func(p, body string, a *Approved) error {
		_, err := c.Put(ctx, id, p, strings.NewReader(body), PutOptions{Replace: true, Approved: a})
		return err
	}
	begin := func(op ApprovalOp) *Challenge {
		ch, err := c.BeginApproval(ctx, id, op)
		must(t, err)
		return ch
	}

	err := put("/gate/g.txt", "evil", nil)
	failIf(t, kindOf(err) != KindDenied || !strings.Contains(err.Error(), "passkey"), "unapproved overwrite: %v", err)
	failIf(t, read("g.txt") != "old", "overwritten without approval")
	must(t, put("/gate/new.txt", "fresh", nil)) // a new file needs none

	ow := ApprovalOp{Op: OpOverwrite, Path: "/gate/g.txt"}
	err = put("/gate/h.txt", "evil", pk.approve(t, begin(ow)))
	failIf(t, kindOf(err) != KindDenied, "approval for g.txt used on h.txt: %v", err)
	must(t, put("/gate/g.txt", "approved", pk.approve(t, begin(ow))))
	failIf(t, read("g.txt") != "approved", "approved overwrite: %q", read("g.txt"))
	again := pk.approve(t, begin(ow))
	must(t, put("/gate/g.txt", "once", again))
	failIf(t, kindOf(put("/gate/g.txt", "twice", again)) != KindDenied, "replayed approval accepted")

	_, err = c.Rename(ctx, id, "/gate/h.txt", "/gate/i.txt", false, nil)
	failIf(t, kindOf(err) != KindDenied, "unapproved rename: %v", err)
	mv := ApprovalOp{Op: OpRename, From: "/gate/h.txt", To: "/gate/i.txt"}
	_, err = c.Rename(ctx, id, "/gate/h.txt", "/gate/j.txt", false, pk.approve(t, begin(mv)))
	failIf(t, kindOf(err) != KindDenied, "approval for i.txt used for j.txt: %v", err)
	_, err = c.Rename(ctx, id, "/gate/h.txt", "/gate/i.txt", false, pk.approve(t, begin(mv)))
	must(t, err)
	failIf(t, read("i.txt") != "hhh", "approved rename")

	if _, err := c.BeginApproval(ctx, id, ApprovalOp{Op: OpOverwrite, Path: "/up/a/b/f.txt"}); kindOf(err) != KindInvalid {
		t.Fatalf("challenge for an ungated overwrite: %v", err)
	}

	// B4: the approval binds the file found when it was issued; another
	// file renamed into its place before the upload is not replaced.
	ch := begin(ow)
	failIf(t, !strings.Contains(ch.Intent, "object=file:"), "intent binds the object: %q", ch.Intent)
	approved := pk.approve(t, ch)
	must(t, os.Rename(filepath.Join(gate, "i.txt"), filepath.Join(gate, "g.txt")))
	err = put("/gate/g.txt", "evil", approved)
	failIf(t, kindOf(err) != KindDenied || !strings.Contains(err.Error(), "changed since"), "swapped file: %v", err)
	failIf(t, read("g.txt") != "hhh", "the swapped-in file was replaced")
}
