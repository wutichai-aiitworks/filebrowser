package fbhttp

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/mux"

	"github.com/filebrowser/filebrowser/v2/agents"
)

// P3 writes to an agent's "rw" roots. Admin only, like every agents route.
// The agent's local policy is the authority (read-only roots, chmod,
// max_file_bytes, P5 passkey gates); fbhub and the agent refuse anything
// it doesn't allow. Writes are POSTs, which filebrowser authenticates only
// by the X-Auth header (never the cookie), so they can't be forged
// cross-site.
//
// P5: delete, and overwrite or rename on roots that gate them, carry a
// passkey approval the agent verifies: POST …/fs/approve returns the
// agent's challenge for one operation, and the operation then carries the
// signed assertion (rename and delete in their JSON body, upload in the
// X-Agent-Approval header, since its body is the file).

// adminStream is admin() without the JSON body cap, for uploads: the body
// streams straight to fbhub, and the agent enforces the size cap.
func (a *agentsAPI) adminStream(fn handleFunc) handleFunc {
	return withAdmin(func(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
		w.Header().Set("Cache-Control", "no-store")
		return fn(w, r, d)
	})
}

func (a *agentsAPI) writeDone(w http.ResponseWriter, r *http.Request, d *data, q agentFSRequest, op string, fi *agents.FileInfo, err error) (int, error) {
	var n int64
	if fi != nil {
		n = fi.Size
	}
	q.audit(d, op, auditWrite(err), n)
	if err != nil {
		return a.hubError(w, err)
	}
	return renderJSON(w, r, agentEntry{FileInfo: *fi, Path: q.path})
}

func auditWrite(err error) string {
	if e, ok := agents.AsError(err); ok {
		switch e.Kind {
		case agents.KindExists:
			return "exists"
		case agents.KindTooLarge:
			return "too_large"
		}
	}
	return auditResult(err)
}

// writablePath validates a write target: an agent path below a root.
func writablePath(p string) bool {
	return agents.ValidPath(p) && strings.Contains(p[1:], "/")
}

// rootOf is the root component of a valid agent path.
func rootOf(p string) string {
	r, _, _ := strings.Cut(p[1:], "/")
	return r
}

var errWritePath = errors.New("path must be /<root>/… (a root itself can't be written)")

// approvalHeader carries an upload's passkey approval: unpadded base64url
// of the JSON {"nonce": …, "approval": {…}}.
const approvalHeader = "X-Agent-Approval"

// maxApprovalHeader bounds the header (an assertion is well under 4 KiB).
const maxApprovalHeader = 16 << 10

var errApprovalHeader = errors.New(approvalHeader + " must be base64url JSON {nonce, approval}")

// headerApproval reads an upload's approval; nil when there is none.
func headerApproval(r *http.Request) (*agents.Approved, error) {
	v := r.Header.Get(approvalHeader)
	if v == "" {
		return nil, nil
	}
	if len(v) > maxApprovalHeader {
		return nil, errApprovalHeader
	}
	raw, err := base64.RawURLEncoding.DecodeString(v)
	if err != nil {
		return nil, errApprovalHeader
	}
	var a agents.Approved
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if dec.Decode(&a) != nil || a.Nonce == "" {
		return nil, errApprovalHeader
	}
	return &a, nil
}

// bodyApproval is the approval sent in a JSON body, nil when there is none.
func bodyApproval(nonce string, a *agents.Approval) *agents.Approved {
	if nonce == "" || a == nil {
		return nil
	}
	return &agents.Approved{Nonce: nonce, Approval: *a}
}

// fsUpload streams the request body to the agent:
// POST …/fs/upload?path=/<root>/…&replace=true&mtime=<unix ms>, with an
// X-Agent-Approval header to replace a file on an overwrite = "passkey"
// root.
func (a *agentsAPI) fsUpload(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	q, err := agentPath(r)
	if err != nil || !writablePath(q.path) {
		return writeError(w, http.StatusBadRequest, errWritePath)
	}
	approved, err := headerApproval(r)
	if err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	replace := r.URL.Query().Get("replace") == "true"
	var mtime time.Time
	if v := r.URL.Query().Get("mtime"); v != "" {
		ms, perr := strconv.ParseInt(v, 10, 64)
		if perr != nil || ms < 0 {
			return writeError(w, http.StatusBadRequest, errors.New("mtime must be Unix milliseconds"))
		}
		mtime = time.UnixMilli(ms)
	}
	ctx := agents.WithCaller(r.Context(), d.user.Username, q.reqID)
	fi, err := a.hub.Put(ctx, q.id, q.path, r.Body, agents.PutOptions{Replace: replace, Mtime: mtime, Approved: approved})
	if errors.Is(err, agents.ErrTooLarge) {
		err = &agents.Error{Kind: agents.KindTooLarge, Msg: err.Error()}
	}
	op := "upload"
	if approved != nil {
		op = "overwrite"
	}
	return a.writeDone(w, r, d, q, op, fi, err)
}

type agentPathBody struct {
	Path string `json:"path"`
}

func (a *agentsAPI) pathBody(w http.ResponseWriter, r *http.Request) (agentFSRequest, bool) {
	var b agentPathBody
	if err := decodeAgentsBody(r, &b); err != nil {
		_, _ = writeError(w, http.StatusBadRequest, err)
		return agentFSRequest{}, false
	}
	if !writablePath(b.Path) {
		_, _ = writeError(w, http.StatusBadRequest, errWritePath)
		return agentFSRequest{}, false
	}
	return agentFSRequest{id: mux.Vars(r)["id"], path: b.Path, reqID: newReqID()}, true
}

func (a *agentsAPI) fsMkdir(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	q, ok := a.pathBody(w, r)
	if !ok {
		return 0, nil
	}
	fi, err := a.hub.MkdirAll(agents.WithCaller(r.Context(), d.user.Username, q.reqID), q.id, q.path)
	return a.writeDone(w, r, d, q, "mkdir", fi, err)
}

func (a *agentsAPI) fsCreate(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	q, ok := a.pathBody(w, r)
	if !ok {
		return 0, nil
	}
	fi, err := a.hub.CreateExcl(agents.WithCaller(r.Context(), d.user.Username, q.reqID), q.id, q.path)
	return a.writeDone(w, r, d, q, "create", fi, err)
}

type agentRenameBody struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Replace bool   `json:"replace"`
	// P5: on roots that gate renames (or replacing a file).
	Nonce    string           `json:"nonce"`
	Approval *agents.Approval `json:"approval"`
}

// renameOK checks a rename's paths: both below one root.
func renameOK(from, to string) error {
	if !writablePath(from) || !writablePath(to) {
		return errWritePath
	}
	if rootOf(from) != rootOf(to) {
		return errors.New("rename must stay within one root")
	}
	return nil
}

func (a *agentsAPI) fsRename(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	var b agentRenameBody
	if err := decodeAgentsBody(r, &b); err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	if err := renameOK(b.From, b.To); err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	q := agentFSRequest{id: mux.Vars(r)["id"], path: b.From + " -> " + b.To, reqID: newReqID()}
	ctx := agents.WithCaller(r.Context(), d.user.Username, q.reqID)
	fi, err := a.hub.Rename(ctx, q.id, b.From, b.To, b.Replace, bodyApproval(b.Nonce, b.Approval))
	q.audit(d, "rename", auditWrite(err), 0)
	if err != nil {
		return a.hubError(w, err)
	}
	return renderJSON(w, r, agentEntry{FileInfo: *fi, Path: b.To})
}

type agentChmodBody struct {
	Path string `json:"path"`
	Mode uint32 `json:"mode"`
}

func (a *agentsAPI) fsChmod(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	var b agentChmodBody
	if err := decodeAgentsBody(r, &b); err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	if !writablePath(b.Path) || b.Mode > 0o777 {
		return writeError(w, http.StatusBadRequest, errors.New("path must be /<root>/… and mode 0-0777"))
	}
	q := agentFSRequest{id: mux.Vars(r)["id"], path: b.Path, reqID: newReqID()}
	fi, err := a.hub.Chmod(agents.WithCaller(r.Context(), d.user.Username, q.reqID), q.id, b.Path, b.Mode)
	return a.writeDone(w, r, d, q, "chmod", fi, err)
}

type agentDeleteBody struct {
	Path      string `json:"path"`
	Recursive bool   `json:"recursive"`
	// Present on the second call only.
	Nonce    string           `json:"nonce"`
	Approval *agents.Approval `json:"approval"`
}

func (a *agentsAPI) deleteBody(w http.ResponseWriter, r *http.Request) (agentDeleteBody, agentFSRequest, bool) {
	var b agentDeleteBody
	if err := decodeAgentsBody(r, &b); err != nil {
		_, _ = writeError(w, http.StatusBadRequest, err)
		return b, agentFSRequest{}, false
	}
	if !writablePath(b.Path) {
		_, _ = writeError(w, http.StatusBadRequest, errWritePath)
		return b, agentFSRequest{}, false
	}
	return b, agentFSRequest{id: mux.Vars(r)["id"], path: b.Path, reqID: newReqID()}, true
}

// fsApproveBegin returns the agent's one-time WebAuthn challenge for one
// gated operation: {"op":"delete","path","recursive"},
// {"op":"overwrite","path"} or {"op":"rename","from","to","replace"}.
// Nothing changes yet; the agent refuses a challenge for an operation its
// policy forbids or doesn't gate.
func (a *agentsAPI) fsApproveBegin(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	var op agents.ApprovalOp
	if err := decodeAgentsBody(r, &op); err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	shown := op.Path
	switch op.Op {
	case agents.OpDelete, agents.OpOverwrite:
		if !writablePath(op.Path) || op.From != "" || op.To != "" || op.Replace {
			return writeError(w, http.StatusBadRequest, errWritePath)
		}
		if op.Op == agents.OpOverwrite && op.Recursive {
			return writeError(w, http.StatusBadRequest, errors.New("recursive is for delete only"))
		}
	case agents.OpRename:
		if err := renameOK(op.From, op.To); err != nil || op.Path != "" || op.Recursive {
			return writeError(w, http.StatusBadRequest, errors.New("rename needs from and to below one root"))
		}
		shown = op.From + " -> " + op.To
	default:
		return writeError(w, http.StatusBadRequest, errors.New(`op must be "delete", "overwrite" or "rename"`))
	}
	q := agentFSRequest{id: mux.Vars(r)["id"], path: shown, reqID: newReqID()}
	ch, err := a.hub.BeginApproval(agents.WithCaller(r.Context(), d.user.Username, q.reqID), q.id, op)
	q.audit(d, op.Op+"-begin", auditResult(err), 0)
	if err != nil {
		return a.hubError(w, err)
	}
	return renderJSON(w, r, ch)
}

// fsDelete forwards the passkey assertion; the agent verifies it and only
// then deletes. filebrowser can't approve a delete on its own.
func (a *agentsAPI) fsDelete(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	b, q, ok := a.deleteBody(w, r)
	if !ok {
		return 0, nil
	}
	if b.Nonce == "" || b.Approval == nil {
		return writeError(w, http.StatusBadRequest, errors.New("a passkey approval is required"))
	}
	who, err := a.hub.Delete(agents.WithCaller(r.Context(), d.user.Username, q.reqID), q.id, q.path, b.Recursive,
		agents.Approved{Nonce: b.Nonce, Approval: *b.Approval})
	q.audit(d, "delete", auditResult(err), 0)
	if err != nil {
		return a.hubError(w, err)
	}
	log.Printf("agents: admin=%s deleted agent=%s path=%q recursive=%t approved_by=%q", d.user.Username, q.id, q.path, b.Recursive, who)
	return renderJSON(w, r, map[string]string{"approvedBy": who})
}
