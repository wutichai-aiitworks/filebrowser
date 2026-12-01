package fbhttp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/gorilla/mux"

	"github.com/filebrowser/filebrowser/v2/agents"
	"github.com/filebrowser/filebrowser/v2/auth"
	"github.com/filebrowser/filebrowser/v2/users"
)

// agentsAPI is the admin UI's view of fbhub (filebrowser-agent's control
// plane hub). Everything security-relevant happens in fbhub; this layer
// adds filebrowser's own admin check, re-authentication with the admin's
// password for issue/approve/revoke, and an audit line per change. See
// docs/features/agents.md.
type agentsAPI struct {
	cfg    *agents.Config
	cfgErr string
	hub    agents.Hub
}

const maxAgentsBody = 16 << 10

func newAgentsAPI() *agentsAPI {
	cfg, err := agents.ConfigFromEnv()
	if err != nil {
		log.Printf("agents disabled: %v", err)
		return newAgentsAPIWith(cfg, err.Error(), nil)
	}
	if !cfg.Enabled {
		return newAgentsAPIWith(cfg, "", nil)
	}
	client, err := agents.Dial(cfg.Socket)
	if err != nil {
		log.Printf("agents disabled: %v", err)
		cfg.Enabled = false
		return newAgentsAPIWith(cfg, err.Error(), nil)
	}
	log.Printf("agents enabled: fbhub control socket %s", cfg.Socket)
	return newAgentsAPIWith(cfg, "", client)
}

func newAgentsAPIWith(cfg *agents.Config, cfgErr string, hub agents.Hub) *agentsAPI {
	if hub == nil {
		cfg.Enabled = false
	}
	return &agentsAPI{cfg: cfg, cfgErr: cfgErr, hub: hub}
}

func (a *agentsAPI) register(api *mux.Router, monkey func(handleFunc, string) http.Handler) {
	r := api.PathPrefix("/agents").Subrouter()
	r.Handle("/status", monkey(withAdmin(a.status), "")).Methods("GET")
	if !a.cfg.Enabled {
		return
	}
	r.Handle("", monkey(a.admin(a.list), "")).Methods("GET")
	r.Handle("/tokens", monkey(a.admin(a.issue), "")).Methods("POST")
	r.Handle("/tokens/{token:[a-z2-7]{16}}", monkey(a.admin(a.cancelToken), "")).Methods("DELETE")
	r.Handle("/{id:[a-z2-7]{26}}/approve", monkey(a.admin(a.approve), "")).Methods("POST")
	r.Handle("/{id:[a-z2-7]{26}}/revoke", monkey(a.admin(a.revoke), "")).Methods("POST")
	r.Handle("/{id:[a-z2-7]{26}}/disconnect", monkey(a.admin(a.disconnect), "")).Methods("POST")
	r.Handle("/{id:[a-z2-7]{26}}/rotate", monkey(a.admin(a.rotate), "")).Methods("POST")
	// P5: fbhub's own key.
	r.Handle("/hub/rotate", monkey(a.admin(a.hubRotateBegin), "")).Methods("POST")
	r.Handle("/hub/rotate/finish", monkey(a.admin(a.hubRotateFinish), "")).Methods("POST")
	// P2: read-only browsing (agents_fs.go).
	r.Handle("/{id:[a-z2-7]{26}}/fs", monkey(a.admin(a.fsList), "")).Methods("GET")
	r.Handle("/{id:[a-z2-7]{26}}/fs/stat", monkey(a.admin(a.fsStat), "")).Methods("GET")
	r.Handle("/{id:[a-z2-7]{26}}/fs/download", monkey(a.admin(a.fsDownload), "")).Methods("GET")
	// P3: writes on the agent's "rw" roots (agents_write.go).
	r.Handle("/{id:[a-z2-7]{26}}/fs/upload", monkey(a.adminStream(a.fsUpload), "")).Methods("POST")
	r.Handle("/{id:[a-z2-7]{26}}/fs/mkdir", monkey(a.admin(a.fsMkdir), "")).Methods("POST")
	r.Handle("/{id:[a-z2-7]{26}}/fs/create", monkey(a.admin(a.fsCreate), "")).Methods("POST")
	r.Handle("/{id:[a-z2-7]{26}}/fs/rename", monkey(a.admin(a.fsRename), "")).Methods("POST")
	r.Handle("/{id:[a-z2-7]{26}}/fs/chmod", monkey(a.admin(a.fsChmod), "")).Methods("POST")
	// P5: passkey approvals the AGENT verifies, for delete and for gated
	// overwrite and rename (agents_write.go).
	r.Handle("/{id:[a-z2-7]{26}}/fs/approve", monkey(a.admin(a.fsApproveBegin), "")).Methods("POST")
	r.Handle("/{id:[a-z2-7]{26}}/fs/delete", monkey(a.admin(a.fsDelete), "")).Methods("POST")
}

// admin wraps fn with the admin check, a body cap and no-store caching
// (the token response carries a secret).
func (a *agentsAPI) admin(fn handleFunc) handleFunc {
	return withAdmin(func(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, maxAgentsBody)
		}
		w.Header().Set("Cache-Control", "no-store")
		return fn(w, r, d)
	})
}

type agentsStatus struct {
	Enabled     bool           `json:"enabled"`
	Socket      string         `json:"socket,omitempty"`
	ConfigError string         `json:"configError,omitempty"`
	Hub         *agents.Status `json:"hub,omitempty"`
	HubError    string         `json:"hubError,omitempty"`
}

func (a *agentsAPI) status(w http.ResponseWriter, r *http.Request, _ *data) (int, error) {
	res := agentsStatus{Enabled: a.cfg.Enabled, ConfigError: a.cfgErr}
	if a.cfg.Enabled {
		res.Socket = a.cfg.Socket
		st, err := a.hub.Status(r.Context())
		if err != nil {
			res.HubError = hubMessage(err)
		} else {
			res.Hub = st
		}
	}
	return renderJSON(w, r, res)
}

// agentView merges an enrollment record with its live session, if any.
type agentView struct {
	agents.Enrollment
	Session *agents.Session `json:"session,omitempty"`
}

type agentsList struct {
	Agents []agentView    `json:"agents"`
	Tokens []agents.Token `json:"tokens"`
	Hub    *agents.Status `json:"hub"`
}

func (a *agentsAPI) list(w http.ResponseWriter, r *http.Request, _ *data) (int, error) {
	ctx := r.Context()
	st, err := a.hub.Status(ctx)
	if err != nil {
		return a.hubError(w, err)
	}
	recs, tokens, err := a.hub.Enrollments(ctx)
	if err != nil {
		return a.hubError(w, err)
	}
	sessions, err := a.hub.Sessions(ctx)
	if err != nil {
		return a.hubError(w, err)
	}
	live := make(map[string]agents.Session, len(sessions))
	for _, s := range sessions {
		live[s.AgentID] = s
	}
	out := agentsList{Agents: make([]agentView, 0, len(recs)), Tokens: tokens, Hub: st}
	for _, e := range recs {
		v := agentView{Enrollment: e}
		// The fingerprint of a pending agent is withheld: the admin must
		// paste the one printed on the target, so the comparison can't be
		// skipped by copying it from this page.
		if e.State == agents.StatePending {
			v.Pin = ""
		}
		if s, ok := live[e.AgentID]; ok {
			s := s
			v.Session = &s
		}
		out.Agents = append(out.Agents, v)
	}
	return renderJSON(w, r, out)
}

type issueRequest struct {
	Name            string `json:"name"`
	ExpectedHost    string `json:"expectedHost"`
	TTLSecs         uint32 `json:"ttlSecs"`
	CurrentPassword string `json:"currentPassword"`
}

func (a *agentsAPI) issue(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	var req issueRequest
	if err := decodeAgentsBody(r, &req); err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	if st, err := agentsReauth(d, req.CurrentPassword); st != 0 {
		return writeError(w, st, err)
	}
	issued, err := a.hub.IssueToken(r.Context(), strings.TrimSpace(req.Name), strings.TrimSpace(req.ExpectedHost), req.TTLSecs)
	if err != nil {
		return a.hubError(w, err)
	}
	log.Printf("agents: admin=%s issued enrollment token %s name=%q host=%q", d.user.Username, issued.TokenID, req.Name, req.ExpectedHost)
	return renderJSON(w, r, issued)
}

func (a *agentsAPI) cancelToken(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	id := mux.Vars(r)["token"]
	was, err := a.hub.CancelToken(r.Context(), id)
	if err != nil {
		return a.hubError(w, err)
	}
	log.Printf("agents: admin=%s cancelled enrollment token %s (outstanding=%t)", d.user.Username, id, was)
	return renderJSON(w, r, map[string]bool{"wasOutstanding": was})
}

func (a *agentsAPI) approve(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	var req struct {
		Pin             string `json:"pin"`
		CurrentPassword string `json:"currentPassword"`
	}
	if err := decodeAgentsBody(r, &req); err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	pin := strings.TrimSpace(req.Pin)
	if !agents.ValidPin(pin) {
		return writeError(w, http.StatusBadRequest, errors.New("paste the fingerprint printed on the target (sha256:…)"))
	}
	if st, err := agentsReauth(d, req.CurrentPassword); st != 0 {
		return writeError(w, st, err)
	}
	id := mux.Vars(r)["id"]
	rec, err := a.hub.Approve(r.Context(), id, pin)
	if err != nil {
		log.Printf("agents: admin=%s approve %s refused: %v", d.user.Username, id, err)
		return a.hubError(w, err)
	}
	log.Printf("agents: admin=%s approved agent %s name=%q", d.user.Username, id, rec.Name)
	return renderJSON(w, r, rec)
}

func (a *agentsAPI) revoke(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	var req struct {
		CurrentPassword string `json:"currentPassword"`
	}
	if err := decodeAgentsBody(r, &req); err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	if st, err := agentsReauth(d, req.CurrentPassword); st != 0 {
		return writeError(w, st, err)
	}
	id := mux.Vars(r)["id"]
	rec, was, err := a.hub.Revoke(r.Context(), id)
	if err != nil {
		return a.hubError(w, err)
	}
	log.Printf("agents: admin=%s revoked agent %s name=%q connected=%t", d.user.Username, id, rec.Name, was)
	return renderJSON(w, r, map[string]any{"agent": rec, "wasConnected": was})
}

// rotate has a live agent replace its key (P4). Like revoke, it changes
// who the hub trusts, so it needs the admin's password.
func (a *agentsAPI) rotate(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	var req struct {
		CurrentPassword string `json:"currentPassword"`
	}
	if err := decodeAgentsBody(r, &req); err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	if st, err := agentsReauth(d, req.CurrentPassword); st != 0 {
		return writeError(w, st, err)
	}
	id := mux.Vars(r)["id"]
	rot, err := a.hub.RotateKey(r.Context(), id)
	if err != nil {
		log.Printf("agents: admin=%s rotate agent %s refused: %s", d.user.Username, id, hubMessage(err))
		return a.hubError(w, err)
	}
	log.Printf("agents: admin=%s rotated key of agent %s -> %s completed=%t", d.user.Username, id, rot.NewAgentID, rot.Completed)
	return renderJSON(w, r, rot)
}

// hubRotateBegin starts rotating fbhub's own key (P5). It changes which
// hub key every agent trusts, so it needs the admin's password.
func (a *agentsAPI) hubRotateBegin(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	var req struct {
		CurrentPassword string `json:"currentPassword"`
	}
	if err := decodeAgentsBody(r, &req); err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	if st, err := agentsReauth(d, req.CurrentPassword); st != 0 {
		return writeError(w, st, err)
	}
	rot, err := a.hub.BeginHubRotation(r.Context())
	if err != nil {
		log.Printf("agents: admin=%s begin hub key rotation refused: %s", d.user.Username, hubMessage(err))
		return a.hubError(w, err)
	}
	log.Printf("agents: admin=%s began hub key rotation %s -> %s (waiting for %d agents)", d.user.Username, rot.HubPin, rot.NextHubPin, len(rot.Unacked))
	return renderJSON(w, r, rot)
}

// hubRotateFinish switches fbhub to its next key and retires the old one.
// 409 while agents haven't recorded the next key, unless force (they must
// then re-enroll).
func (a *agentsAPI) hubRotateFinish(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	var req struct {
		CurrentPassword string `json:"currentPassword"`
		Force           bool   `json:"force"`
	}
	if err := decodeAgentsBody(r, &req); err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	if st, err := agentsReauth(d, req.CurrentPassword); st != 0 {
		return writeError(w, st, err)
	}
	rot, err := a.hub.FinishHubRotation(r.Context(), req.Force)
	if err != nil {
		log.Printf("agents: admin=%s finish hub key rotation (force=%t) refused: %s", d.user.Username, req.Force, hubMessage(err))
		return a.hubError(w, err)
	}
	log.Printf("agents: admin=%s finished hub key rotation -> %s force=%t left_behind=%d", d.user.Username, rot.HubPin, req.Force, len(rot.Unacked))
	return renderJSON(w, r, rot)
}

func (a *agentsAPI) disconnect(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	id := mux.Vars(r)["id"]
	was, err := a.hub.Disconnect(r.Context(), id)
	if err != nil {
		return a.hubError(w, err)
	}
	log.Printf("agents: admin=%s disconnected agent %s (connected=%t)", d.user.Username, id, was)
	return renderJSON(w, r, map[string]bool{"wasConnected": was})
}

// ───────────────────────── helpers ─────────────────────────

var errAgentsReauth = errors.New("your filebrowser login password is incorrect")

// agentsReauth verifies the admin's own password before a sensitive change.
func agentsReauth(d *data, password string) (int, error) {
	if d.settings.AuthMethod != auth.MethodJSONAuth {
		return http.StatusForbidden, errors.New("managing agents requires password (json) authentication")
	}
	if password == "" || !users.CheckPwd(password, d.user.Password) {
		return http.StatusForbidden, errAgentsReauth
	}
	return 0, nil
}

func decodeAgentsBody(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return errors.New("request body is required")
		}
		return errors.New("invalid request body")
	}
	return nil
}

func hubMessage(err error) string {
	if e, ok := agents.AsError(err); ok {
		return e.Msg
	}
	if errors.Is(err, context.Canceled) {
		return "request cancelled"
	}
	return "fbhub call failed"
}

// hubError maps a hub failure onto an HTTP status with a JSON message.
func (a *agentsAPI) hubError(w http.ResponseWriter, err error) (int, error) {
	st := http.StatusInternalServerError
	if e, ok := agents.AsError(err); ok {
		switch e.Kind {
		case agents.KindInvalid:
			st = http.StatusBadRequest
		case agents.KindNotFound:
			st = http.StatusNotFound
		case agents.KindConflict:
			st = http.StatusConflict
		case agents.KindExhausted:
			st = http.StatusTooManyRequests
		case agents.KindUnavailable, agents.KindIntegrity:
			st = http.StatusBadGateway
		case agents.KindDenied:
			st = http.StatusForbidden
		case agents.KindExists:
			st = http.StatusConflict
		case agents.KindTooLarge:
			st = http.StatusRequestEntityTooLarge
		}
	}
	return writeError(w, st, errors.New(hubMessage(err)))
}
