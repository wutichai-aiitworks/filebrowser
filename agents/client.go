package agents

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/filebrowser/filebrowser/v2/agents/hubpb"
)

const (
	// callTimeout bounds every control call.
	callTimeout = 10 * time.Second
	// revokeTimeout covers fbhub waiting up to 10 s for the agent's
	// acknowledgement before it closes the session.
	revokeTimeout = 25 * time.Second
	// maxMsg matches fbhub's 1 MiB cap.
	maxMsg = 1 << 20
)

var (
	agentIDRe = regexp.MustCompile(`^[a-z2-7]{26}$`)
	tokenIDRe = regexp.MustCompile(`^[a-z2-7]{16}$`)
	pinRe     = regexp.MustCompile(`^sha256:[A-Za-z0-9+/]{43}$`)
)

// ValidAgentID reports whether id has the agent ID format (26 lower-case
// base32 characters).
func ValidAgentID(id string) bool { return agentIDRe.MatchString(id) }

// ValidTokenID reports whether id has the token ID format.
func ValidTokenID(id string) bool { return tokenIDRe.MatchString(id) }

// ValidPin reports whether p looks like an SPKI pin ("sha256:" + 43
// base64 characters). fbhub parses it strictly; this only filters input.
func ValidPin(p string) bool { return pinRe.MatchString(p) }

// Kind classifies a hub error for the HTTP layer.
type Kind int

const (
	KindInternal    Kind = iota
	KindInvalid          // bad input
	KindNotFound         // no such agent
	KindConflict         // wrong state, wrong fingerprint, name taken
	KindExhausted        // too many tokens / agents
	KindUnavailable      // fbhub unreachable, not serving agents yet, or agent offline
	KindDenied           // refused by the agent's local policy
	KindIntegrity        // an agent answer failed validation (fbhub or here)
	KindExists           // the target exists (put/create/rename without replace)
	KindTooLarge         // over the upload size limit
)

// Error is a hub failure with a message that is safe to show an admin.
type Error struct {
	Kind Kind
	Msg  string
}

func (e *Error) Error() string { return e.Msg }

// classify turns a gRPC failure into an *Error. fbhub's status messages are
// written for operators, so they are passed through; transport failures get
// a fixed hint instead of internal detail.
func classify(err error) error {
	if err == nil {
		return nil
	}
	st, ok := status.FromError(err)
	if !ok {
		return &Error{Kind: KindInternal, Msg: "fbhub call failed"}
	}
	switch st.Code() {
	case codes.InvalidArgument:
		return &Error{Kind: KindInvalid, Msg: st.Message()}
	case codes.NotFound:
		return &Error{Kind: KindNotFound, Msg: st.Message()}
	case codes.AlreadyExists:
		return &Error{Kind: KindExists, Msg: st.Message()}
	case codes.FailedPrecondition:
		return &Error{Kind: KindConflict, Msg: st.Message()}
	case codes.OutOfRange:
		return &Error{Kind: KindTooLarge, Msg: st.Message()}
	case codes.ResourceExhausted:
		return &Error{Kind: KindExhausted, Msg: st.Message()}
	case codes.PermissionDenied:
		return &Error{Kind: KindDenied, Msg: st.Message()}
	case codes.DataLoss:
		return &Error{Kind: KindIntegrity, Msg: st.Message()}
	case codes.Unavailable, codes.DeadlineExceeded, codes.Canceled:
		msg := "fbhub is unreachable: is it running, and is filebrowser's uid in control.allow_uids?"
		if st.Code() != codes.Canceled && isHubMessage(st.Message()) {
			msg = st.Message()
		}
		return &Error{Kind: KindUnavailable, Msg: msg}
	default:
		return &Error{Kind: KindInternal, Msg: "fbhub error: " + st.Message()}
	}
}

// isHubMessage tells fbhub's own reasons ("the agent listener is not
// serving yet", "agent … is not connected", "agent: … timed out") apart
// from grpc-go transport text.
func isHubMessage(m string) bool {
	return len(m) < 300 && (strings.HasPrefix(m, "the agent listener") || strings.HasPrefix(m, "agent"))
}

// State of an enrolled agent.
type State string

const (
	StatePending State = "pending"
	StateActive  State = "active"
	StateRevoked State = "revoked"
	StateUnknown State = "unknown"
)

func stateOf(s hubpb.AgentState) State {
	switch s {
	case hubpb.AgentState_AGENT_STATE_PENDING:
		return StatePending
	case hubpb.AgentState_AGENT_STATE_ACTIVE:
		return StateActive
	case hubpb.AgentState_AGENT_STATE_REVOKED:
		return StateRevoked
	default:
		return StateUnknown
	}
}

// Status is the hub's identity.
type Status struct {
	HubPin   string `json:"hubPin"`
	Version  string `json:"version"`
	Sessions uint32 `json:"sessions"`
	// P5: set while fbhub rotates its key; Unacked are the active agents
	// that haven't recorded the next key yet.
	NextHubPin string   `json:"nextHubPin,omitempty"`
	Unacked    []string `json:"unackedAgents,omitempty"`
}

// Session is a live, authenticated agent connection. Hello facts
// (version, os, arch, hostname) are self-reported: display only.
type Session struct {
	AgentID             string `json:"agentId"`
	Pin                 string `json:"pin"`
	RemoteAddr          string `json:"remoteAddr"`
	AgentVersion        string `json:"agentVersion"`
	OS                  string `json:"os"`
	Arch                string `json:"arch"`
	Hostname            string `json:"hostname"`
	ConnectedUnixMs     int64  `json:"connectedUnixMs"`
	LastHeartbeatUnixMs int64  `json:"lastHeartbeatUnixMs"`
	// Policy is the agent's exported roots and limits, as it reported them.
	Policy *Policy `json:"policy,omitempty"`
}

// Enrollment is one registry record. Pin is withheld from the UI while the
// agent is pending (see the HTTP layer).
type Enrollment struct {
	AgentID        string `json:"agentId"`
	Pin            string `json:"pin,omitempty"`
	Name           string `json:"name"`
	State          State  `json:"state"`
	ExpectedHost   string `json:"expectedHost"`
	ReportedHost   string `json:"reportedHost"`
	EnrolledFrom   string `json:"enrolledFrom"`
	CreatedUnixMs  int64  `json:"createdUnixMs"`
	ApprovedUnixMs int64  `json:"approvedUnixMs"`
	RevokedUnixMs  int64  `json:"revokedUnixMs"`
	Connected      bool   `json:"connected"`
	// P4: when the key last rotated (0 = never), and whether a rotation is
	// waiting for the agent to reconnect with its new key.
	RotatedUnixMs   int64 `json:"rotatedUnixMs"`
	RotationPending bool  `json:"rotationPending"`
}

// Rotated is the outcome of a key rotation. The agent's ID changes with
// its key; Completed says whether it already reconnected with the new one.
type Rotated struct {
	NewAgentID string `json:"newAgentId"`
	NewPin     string `json:"newPin"`
	Completed  bool   `json:"completed"`
}

// Token is an outstanding enrollment token (never its secret).
type Token struct {
	TokenID       string `json:"tokenId"`
	Name          string `json:"name"`
	ExpectedHost  string `json:"expectedHost"`
	IssuedUnixMs  int64  `json:"issuedUnixMs"`
	ExpiresUnixMs int64  `json:"expiresUnixMs"`
}

// Issued is a new token; Enrollment holds the secret and is shown once.
type Issued struct {
	TokenID       string `json:"tokenId"`
	Enrollment    string `json:"enrollment"`
	ExpiresUnixMs int64  `json:"expiresUnixMs"`
}

// Hub is what filebrowser needs from fbhub. *Client implements it; tests
// substitute fakes.
type Hub interface {
	Status(ctx context.Context) (*Status, error)
	Sessions(ctx context.Context) ([]Session, error)
	Enrollments(ctx context.Context) ([]Enrollment, []Token, error)
	Disconnect(ctx context.Context, agentID string) (bool, error)
	IssueToken(ctx context.Context, name, expectedHost string, ttlSecs uint32) (*Issued, error)
	CancelToken(ctx context.Context, tokenID string) (bool, error)
	Approve(ctx context.Context, agentID, pin string) (*Enrollment, error)
	Revoke(ctx context.Context, agentID string) (*Enrollment, bool, error)
	// RotateKey has a live agent replace its key (P4).
	RotateKey(ctx context.Context, agentID string) (*Rotated, error)
	// P5: rotate fbhub's own key (see hubkey.go).
	BeginHubRotation(ctx context.Context) (*HubRotation, error)
	FinishHubRotation(ctx context.Context, force bool) (*HubRotation, error)
	// P5: passkey approvals for delete, overwrite and rename (approve.go).
	BeginApproval(ctx context.Context, agentID string, op ApprovalOp) (*Challenge, error)
	Delete(ctx context.Context, agentID, p string, recursive bool, a Approved) (string, error)
	// P2 read-only file access (see files.go).
	Stat(ctx context.Context, agentID, p string) (*FileInfo, error)
	Lstat(ctx context.Context, agentID, p string) (*FileInfo, error)
	RealPath(ctx context.Context, agentID, p string) (string, error)
	ReadDir(ctx context.Context, agentID, p string) (*Listing, error)
	Open(ctx context.Context, agentID, p string, offset, limit int64) (FileStream, error)
	// P3 writes (see write.go); approved is P5 (nil for none).
	Put(ctx context.Context, agentID, p string, r io.Reader, o PutOptions) (*FileInfo, error)
	CreateExcl(ctx context.Context, agentID, p string) (*FileInfo, error)
	MkdirAll(ctx context.Context, agentID, p string) (*FileInfo, error)
	Rename(ctx context.Context, agentID, from, to string, replace bool, approved *Approved) (*FileInfo, error)
	Chmod(ctx context.Context, agentID, p string, mode uint32) (*FileInfo, error)
	Close() error
}

// Client talks to fbhub over its Unix socket.
type Client struct {
	conn *grpc.ClientConn
	hub  hubpb.HubClient
}

// Dial prepares a client for the socket at path. The connection is made
// lazily and re-established after fbhub restarts. The transport has no TLS
// on purpose: it is a local socket whose peer uid fbhub checks.
func Dial(path string) (*Client, error) {
	conn, err := grpc.NewClient("unix://"+path,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(maxMsg), grpc.MaxCallSendMsgSize(maxMsg)),
	)
	if err != nil {
		return nil, fmt.Errorf("agents: %w", err)
	}
	return &Client{conn: conn, hub: hubpb.NewHubClient(conn)}, nil
}

// Close releases the connection.
func (c *Client) Close() error { return c.conn.Close() }

func bounded(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, d)
}

func (c *Client) Status(ctx context.Context) (*Status, error) {
	ctx, cancel := bounded(ctx, callTimeout)
	defer cancel()
	r, err := c.hub.Status(ctx, &hubpb.StatusRequest{})
	if err != nil {
		return nil, classify(err)
	}
	st := &Status{HubPin: r.GetHubPin(), Version: r.GetVersion(), Sessions: r.GetSessions()}
	if n := r.GetNextHubPin(); n != "" {
		if !ValidPin(n) {
			return nil, errBadAnswer
		}
		if st.Unacked, err = names(r.GetUnackedAgents()); err != nil {
			return nil, err
		}
		st.NextHubPin = n
	}
	return st, nil
}

func (c *Client) Sessions(ctx context.Context) ([]Session, error) {
	ctx, cancel := bounded(ctx, callTimeout)
	defer cancel()
	r, err := c.hub.ListAgents(ctx, &hubpb.ListAgentsRequest{})
	if err != nil {
		return nil, classify(err)
	}
	out := make([]Session, 0, len(r.GetAgents()))
	for _, a := range r.GetAgents() {
		out = append(out, Session{
			AgentID: a.GetAgentId(), Pin: a.GetPin(), RemoteAddr: a.GetRemoteAddr(),
			AgentVersion: a.GetAgentVersion(), OS: a.GetOs(), Arch: a.GetArch(), Hostname: a.GetHostname(),
			ConnectedUnixMs: a.GetConnectedUnixMs(), LastHeartbeatUnixMs: a.GetLastHeartbeatUnixMs(),
			Policy: policyOf(a.GetPolicy()),
		})
	}
	return out, nil
}

func enrollment(e *hubpb.Enrollment) *Enrollment {
	if e == nil {
		return nil
	}
	return &Enrollment{
		AgentID: e.GetAgentId(), Pin: e.GetPin(), Name: e.GetName(), State: stateOf(e.GetState()),
		ExpectedHost: e.GetExpectedHost(), ReportedHost: e.GetReportedHost(), EnrolledFrom: e.GetEnrolledFrom(),
		CreatedUnixMs: e.GetCreatedUnixMs(), ApprovedUnixMs: e.GetApprovedUnixMs(),
		RevokedUnixMs: e.GetRevokedUnixMs(), Connected: e.GetConnected(),
		RotatedUnixMs: e.GetRotatedUnixMs(), RotationPending: e.GetRotationPending(),
	}
}

func (c *Client) Enrollments(ctx context.Context) ([]Enrollment, []Token, error) {
	ctx, cancel := bounded(ctx, callTimeout)
	defer cancel()
	r, err := c.hub.ListEnrollments(ctx, &hubpb.ListEnrollmentsRequest{})
	if err != nil {
		return nil, nil, classify(err)
	}
	agents := make([]Enrollment, 0, len(r.GetAgents()))
	for _, a := range r.GetAgents() {
		agents = append(agents, *enrollment(a))
	}
	tokens := make([]Token, 0, len(r.GetTokens()))
	for _, t := range r.GetTokens() {
		tokens = append(tokens, Token{
			TokenID: t.GetTokenId(), Name: t.GetName(), ExpectedHost: t.GetExpectedHost(),
			IssuedUnixMs: t.GetIssuedUnixMs(), ExpiresUnixMs: t.GetExpiresUnixMs(),
		})
	}
	return agents, tokens, nil
}

func (c *Client) Disconnect(ctx context.Context, agentID string) (bool, error) {
	ctx, cancel := bounded(ctx, callTimeout)
	defer cancel()
	r, err := c.hub.Disconnect(ctx, &hubpb.DisconnectRequest{AgentId: agentID})
	if err != nil {
		return false, classify(err)
	}
	return r.GetWasConnected(), nil
}

func (c *Client) IssueToken(ctx context.Context, name, expectedHost string, ttlSecs uint32) (*Issued, error) {
	ctx, cancel := bounded(ctx, callTimeout)
	defer cancel()
	r, err := c.hub.IssueToken(ctx, &hubpb.IssueTokenRequest{Name: name, ExpectedHost: expectedHost, TtlSecs: ttlSecs})
	if err != nil {
		return nil, classify(err)
	}
	return &Issued{TokenID: r.GetTokenId(), Enrollment: r.GetEnrollment(), ExpiresUnixMs: r.GetExpiresUnixMs()}, nil
}

func (c *Client) CancelToken(ctx context.Context, tokenID string) (bool, error) {
	ctx, cancel := bounded(ctx, callTimeout)
	defer cancel()
	r, err := c.hub.CancelToken(ctx, &hubpb.CancelTokenRequest{TokenId: tokenID})
	if err != nil {
		return false, classify(err)
	}
	return r.GetWasOutstanding(), nil
}

func (c *Client) Approve(ctx context.Context, agentID, pin string) (*Enrollment, error) {
	ctx, cancel := bounded(ctx, callTimeout)
	defer cancel()
	r, err := c.hub.Approve(ctx, &hubpb.ApproveRequest{AgentId: agentID, Pin: pin})
	if err != nil {
		return nil, classify(err)
	}
	if r.GetAgent() == nil {
		return nil, &Error{Kind: KindInternal, Msg: "fbhub returned no agent"}
	}
	return enrollment(r.GetAgent()), nil
}

func (c *Client) Revoke(ctx context.Context, agentID string) (*Enrollment, bool, error) {
	ctx, cancel := bounded(ctx, revokeTimeout)
	defer cancel()
	r, err := c.hub.Revoke(ctx, &hubpb.RevokeRequest{AgentId: agentID})
	if err != nil {
		return nil, false, classify(err)
	}
	if r.GetAgent() == nil {
		return nil, false, &Error{Kind: KindInternal, Msg: "fbhub returned no agent"}
	}
	return enrollment(r.GetAgent()), r.GetWasConnected(), nil
}

// rotateTimeout covers fbhub waiting up to 10 s for the agent to
// reconnect with its new key, plus its two agent round trips.
const rotateTimeout = 45 * time.Second

func (c *Client) RotateKey(ctx context.Context, agentID string) (*Rotated, error) {
	ctx, cancel := bounded(ctx, rotateTimeout)
	defer cancel()
	r, err := c.hub.RotateKey(ctx, &hubpb.RotateKeyRequest{AgentId: agentID})
	if err != nil {
		return nil, classify(err)
	}
	if !ValidAgentID(r.GetNewAgentId()) || !ValidPin(r.GetNewPin()) {
		return nil, errBadAnswer
	}
	return &Rotated{NewAgentID: r.GetNewAgentId(), NewPin: r.GetNewPin(), Completed: r.GetCompleted()}, nil
}

// AsError extracts an *Error (or reports false).
func AsError(err error) (*Error, bool) {
	var e *Error
	ok := errors.As(err, &e)
	return e, ok
}
