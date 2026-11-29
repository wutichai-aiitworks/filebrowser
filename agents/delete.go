package agents

import (
	"context"
	"encoding/base64"
	"time"

	"github.com/filebrowser/filebrowser/v2/agents/hubpb"
)

// P5: passkey-approved delete. filebrowser only relays: the agent issues
// the challenge and verifies the WebAuthn assertion against approver keys
// in its own root-owned config, so neither filebrowser nor fbhub can
// approve a delete. Binary fields cross the HTTP API as unpadded base64url.

var b64url = base64.RawURLEncoding

// AllowedCredential is a passkey the agent accepts, for allowCredentials.
type AllowedCredential struct {
	RPID         string `json:"rpId"`
	CredentialID string `json:"credentialId"`
}

// DeleteChallenge is what the browser signs with a passkey.
type DeleteChallenge struct {
	Nonce         string              `json:"nonce"`
	Challenge     string              `json:"challenge"`
	ExpiresUnixMs int64               `json:"expiresUnixMs"`
	Allow         []AllowedCredential `json:"allow"`
}

// Approval is a WebAuthn assertion (base64url fields).
type Approval struct {
	CredentialID      string `json:"credentialId"`
	AuthenticatorData string `json:"authenticatorData"`
	ClientDataJSON    string `json:"clientDataJSON"`
	Signature         string `json:"signature"`
}

// deleteTimeout covers fbhub's 120 s for a recursive delete.
const deleteTimeout = 130 * time.Second

// BeginDelete asks the agent for a one-time challenge to delete p.
func (c *Client) BeginDelete(ctx context.Context, agentID, p string, recursive bool) (*DeleteChallenge, error) {
	ctx, cancel := bounded(outgoing(ctx), fileTimeout)
	defer cancel()
	r, err := c.hub.BeginDelete(ctx, &hubpb.BeginDeleteFileRequest{AgentId: agentID, Path: p, Recursive: recursive})
	if err != nil {
		return nil, classify(err)
	}
	if len(r.GetNonce()) != 32 || len(r.GetChallenge()) != 32 || len(r.GetAllow()) == 0 {
		return nil, errBadAnswer
	}
	out := &DeleteChallenge{
		Nonce: b64url.EncodeToString(r.GetNonce()), Challenge: b64url.EncodeToString(r.GetChallenge()),
		ExpiresUnixMs: r.GetExpiresUnixMs(),
	}
	for _, a := range r.GetAllow() {
		out.Allow = append(out.Allow, AllowedCredential{RPID: a.GetRpId(), CredentialID: b64url.EncodeToString(a.GetCredentialId())})
	}
	return out, nil
}

// Delete sends the passkey approval for deleting p; the agent verifies it.
// Returns the approver's name.
func (c *Client) Delete(ctx context.Context, agentID, p string, recursive bool, nonce string, a Approval) (string, error) {
	dec := func(s string) ([]byte, bool) {
		b, err := b64url.DecodeString(s)
		return b, err == nil
	}
	n, ok1 := dec(nonce)
	cred, ok2 := dec(a.CredentialID)
	ad, ok3 := dec(a.AuthenticatorData)
	cdj, ok4 := dec(a.ClientDataJSON)
	sig, ok5 := dec(a.Signature)
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 {
		return "", &Error{Kind: KindInvalid, Msg: "approval fields must be base64url"}
	}
	ctx, cancel := bounded(outgoing(ctx), deleteTimeout)
	defer cancel()
	r, err := c.hub.Delete(ctx, &hubpb.DeleteFileRequest{
		AgentId: agentID, Path: p, Recursive: recursive, Nonce: n,
		Approval: &hubpb.Approval{CredentialId: cred, AuthenticatorData: ad, ClientDataJson: cdj, Signature: sig},
	})
	if err != nil {
		return "", classify(err)
	}
	return r.GetApprovedBy(), nil
}
