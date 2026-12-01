package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"strconv"
	"strings"
	"time"

	"github.com/filebrowser/filebrowser/v2/agents/hubpb"
)

// P5: passkey approvals for the operations an agent's policy gates: delete
// (delete = "passkey"), replacing an existing file (overwrite = "passkey")
// and rename (rename = "passkey"). filebrowser only relays: the agent
// issues the challenge and verifies the WebAuthn assertion against
// approver keys in its own root-owned config, so neither filebrowser nor
// fbhub can approve anything. Binary fields cross the HTTP API as unpadded
// base64url.
//
// B1: the challenge is SHA-256 of an intent text the agent returns with
// it. BeginApproval checks that hash and that the intent names exactly the
// agent and operation asked for, so a relay (fbhub) can't swap in the
// challenge of another operation; the browser checks it again before
// anyone signs.

var b64url = base64.RawURLEncoding

// AllowedCredential is a passkey the agent accepts, for allowCredentials.
type AllowedCredential struct {
	RPID         string `json:"rpId"`
	CredentialID string `json:"credentialId"`
}

// Challenge is what the browser signs with a passkey.
type Challenge struct {
	// Intent is the text approved; Challenge is its SHA-256.
	Intent        string              `json:"intent"`
	Nonce         string              `json:"nonce"`
	Challenge     string              `json:"challenge"`
	ExpiresUnixMs int64               `json:"expiresUnixMs"`
	Allow         []AllowedCredential `json:"allow"`
	// Entries a recursive delete removes (from the intent), else 0.
	Entries int64 `json:"entries,omitempty"`
}

// Approval is a WebAuthn assertion (base64url fields).
type Approval struct {
	CredentialID      string `json:"credentialId"`
	AuthenticatorData string `json:"authenticatorData"`
	ClientDataJSON    string `json:"clientDataJSON"`
	Signature         string `json:"signature"`
}

// Approved is an approval with the nonce of its challenge, sent with the
// operation it approves.
type Approved struct {
	Nonce    string   `json:"nonce"`
	Approval Approval `json:"approval"`
}

// The operations an approval can be for.
const (
	OpDelete    = "delete"
	OpOverwrite = "overwrite"
	OpRename    = "rename"
)

// ApprovalOp names one operation to approve: Path (and Recursive) for a
// delete, Path for an overwrite, From, To and Replace for a rename.
type ApprovalOp struct {
	Op        string `json:"op"`
	Path      string `json:"path,omitempty"`
	Recursive bool   `json:"recursive,omitempty"`
	From      string `json:"from,omitempty"`
	To        string `json:"to,omitempty"`
	Replace   bool   `json:"replace,omitempty"`
}

func (o ApprovalOp) request(agentID string) (*hubpb.BeginApprovalFileRequest, error) {
	r := &hubpb.BeginApprovalFileRequest{AgentId: agentID}
	switch o.Op {
	case OpDelete:
		r.Op = &hubpb.BeginApprovalFileRequest_Delete{Delete: &hubpb.DeleteOp{Path: o.Path, Recursive: o.Recursive}}
	case OpOverwrite:
		r.Op = &hubpb.BeginApprovalFileRequest_Overwrite{Overwrite: &hubpb.OverwriteOp{Path: o.Path}}
	case OpRename:
		r.Op = &hubpb.BeginApprovalFileRequest_Rename{Rename: &hubpb.RenameOp{From: o.From, To: o.To, Replace: o.Replace}}
	default:
		return nil, &Error{Kind: KindInvalid, Msg: `op must be "delete", "overwrite" or "rename"`}
	}
	return r, nil
}

// deleteTimeout covers fbhub's 120 s for a recursive delete.
const deleteTimeout = 130 * time.Second

// BeginApproval asks the agent for a one-time challenge for op.
func (c *Client) BeginApproval(ctx context.Context, agentID string, op ApprovalOp) (*Challenge, error) {
	req, err := op.request(agentID)
	if err != nil {
		return nil, err
	}
	ctx, cancel := bounded(outgoing(ctx), fileTimeout)
	defer cancel()
	r, err := c.hub.BeginApproval(ctx, req)
	if err != nil {
		return nil, classify(err)
	}
	if len(r.GetNonce()) != 32 || len(r.GetChallenge()) != 32 || len(r.GetAllow()) == 0 {
		return nil, errBadAnswer
	}
	entries, err := checkIntent(r.GetIntent(), agentID, op, r.GetNonce(), r.GetExpiresUnixMs(), r.GetChallenge())
	if err != nil {
		return nil, err
	}
	out := &Challenge{
		Intent: r.GetIntent(), Entries: entries,
		Nonce: b64url.EncodeToString(r.GetNonce()), Challenge: b64url.EncodeToString(r.GetChallenge()),
		ExpiresUnixMs: r.GetExpiresUnixMs(),
	}
	for _, a := range r.GetAllow() {
		out.Allow = append(out.Allow, AllowedCredential{RPID: a.GetRpId(), CredentialID: b64url.EncodeToString(a.GetCredentialId())})
	}
	return out, nil
}

// errSwapped refuses a challenge that is not for the operation asked for.
var errSwapped = &Error{Kind: KindIntegrity, Msg: "the approval challenge is not for this operation; refused before anyone signs it"}

// intentKeys are the lines an intent may carry (fbagent-approve/2).
var intentKeys = map[string]bool{
	"op": true, "agent": true, "path": true, "recursive": true, "from": true, "to": true,
	"replace": true, "object": true, "replaces": true, "entries": true, "tree": true,
	"nonce": true, "expires": true,
}

// parseIntent splits an fbagent-approve/2 intent into its key=value lines;
// nil on a missing header or newline, or a duplicate or unknown key.
func parseIntent(intent string) map[string]string {
	lines := strings.Split(strings.TrimSuffix(intent, "\n"), "\n")
	if len(lines) < 2 || lines[0] != "fbagent-approve/2" || !strings.HasSuffix(intent, "\n") {
		return nil
	}
	got := map[string]string{}
	for _, l := range lines[1:] {
		k, v, ok := strings.Cut(l, "=")
		if _, dup := got[k]; !ok || dup || !intentKeys[k] {
			return nil
		}
		got[k] = v
	}
	return got
}

// intentWant is what an intent for op on agentID must say.
func intentWant(agentID string, op ApprovalOp, nonce []byte, expires int64) map[string]string {
	want := map[string]string{
		"op": op.Op, "agent": agentID, "nonce": b64url.EncodeToString(nonce),
		"expires": strconv.FormatInt(expires, 10),
	}
	switch op.Op {
	case OpDelete:
		want["path"], want["recursive"] = op.Path, strconv.FormatBool(op.Recursive)
	case OpOverwrite:
		want["path"] = op.Path
	case OpRename:
		want["from"], want["to"], want["replace"] = op.From, op.To, strconv.FormatBool(op.Replace)
	}
	return want
}

// sameOperation: got carries exactly want's lines, and no argument of
// another operation.
func sameOperation(got, want map[string]string) bool {
	for _, k := range []string{"path", "recursive", "from", "to", "replace"} {
		if _, ok := want[k]; !ok && got[k] != "" {
			return false
		}
	}
	for k, v := range want {
		if g, ok := got[k]; !ok || g != v {
			return false
		}
	}
	return true
}

// checkIntent verifies intent is what challenge commits to and names
// exactly agentID and op (with this nonce and expiry); every other line is
// the agent's binding of the object. Returns a recursive delete's entries.
func checkIntent(intent, agentID string, op ApprovalOp, nonce []byte, expires int64, challenge []byte) (int64, error) {
	sum := sha256.Sum256([]byte(intent))
	if len(intent) > 8192 || !bytes.Equal(sum[:], challenge) {
		return 0, errSwapped
	}
	got := parseIntent(intent)
	if got == nil || !sameOperation(got, intentWant(agentID, op, nonce, expires)) {
		return 0, errSwapped
	}
	e, ok := got["entries"]
	if !ok {
		return 0, nil
	}
	n, err := strconv.ParseInt(e, 10, 64)
	if err != nil || n < 0 {
		return 0, errSwapped
	}
	return n, nil
}

// wire decodes an approval for fbhub. A nil approval is none (nil, nil).
func (a *Approved) wire() ([]byte, *hubpb.Approval, error) {
	if a == nil {
		return nil, nil, nil
	}
	var bad bool
	dec := func(s string) []byte {
		b, err := b64url.DecodeString(s)
		bad = bad || err != nil || s == ""
		return b
	}
	n := dec(a.Nonce)
	ap := &hubpb.Approval{
		CredentialId: dec(a.Approval.CredentialID), AuthenticatorData: dec(a.Approval.AuthenticatorData),
		ClientDataJson: dec(a.Approval.ClientDataJSON), Signature: dec(a.Approval.Signature),
	}
	if bad {
		return nil, nil, &Error{Kind: KindInvalid, Msg: "approval fields must be base64url"}
	}
	return n, ap, nil
}

// Delete sends the passkey approval for deleting p; the agent verifies it.
// Returns the approver's name.
func (c *Client) Delete(ctx context.Context, agentID, p string, recursive bool, a Approved) (string, error) {
	n, ap, err := a.wire()
	if err != nil {
		return "", err
	}
	ctx, cancel := bounded(outgoing(ctx), deleteTimeout)
	defer cancel()
	r, err := c.hub.Delete(ctx, &hubpb.DeleteFileRequest{
		AgentId: agentID, Path: p, Recursive: recursive, Nonce: n, Approval: ap,
	})
	if err != nil {
		return "", classify(err)
	}
	return r.GetApprovedBy(), nil
}
