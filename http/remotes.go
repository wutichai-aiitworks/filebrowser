package fbhttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/mux"

	"github.com/filebrowser/filebrowser/v2/auth"
	fberrors "github.com/filebrowser/filebrowser/v2/errors"
	"github.com/filebrowser/filebrowser/v2/remote"
	"github.com/filebrowser/filebrowser/v2/storage"
	"github.com/filebrowser/filebrowser/v2/users"
)

// remotesAPI holds the process-wide remote-transfer state. Admin only; see
// docs/features/remote-transfer.md.
type remotesAPI struct {
	cfg     *remote.Config
	cfgErr  string
	store   *storage.Storage
	jobs    *remote.Jobs
	monitor *remote.Monitor
	pool    *remote.Pool
	timeout time.Duration
}

const maxRemoteBody = 64 << 10

func newRemotesAPI(store *storage.Storage) *remotesAPI {
	cfg, err := remote.ConfigFromEnv()
	return newRemotesAPIWith(cfg, err, store)
}

func newRemotesAPIWith(cfg *remote.Config, err error, store *storage.Storage) *remotesAPI {
	api := &remotesAPI{cfg: cfg, store: store, timeout: 30 * time.Second}
	if err != nil {
		api.cfgErr = err.Error()
		log.Printf("remote transfer disabled: %v", err)
	} else if cfg.Enabled {
		log.Printf("remote transfer enabled: allow=%v maxConcurrent=%d gdrive=%t", cfg.Allow.Entries(), cfg.MaxConcurrent, cfg.Drive)
	}
	api.jobs = remote.NewJobs(cfg.MaxConcurrent)
	api.monitor = remote.NewMonitor(cfg, api.loadAll, cfg.HealthInterval)
	api.pool = remote.NewPool(cfg)
	// The monitor lives for the whole process, like the HTTP server itself.
	api.monitor.Start(context.Background())
	return api
}

// loadAll feeds the health monitor.
func (a *remotesAPI) loadAll() ([]*remote.Target, map[uint]*remote.KeyProfile, error) {
	targets, err := a.store.Remotes.All()
	if err != nil {
		return nil, nil, err
	}
	profiles, err := a.store.Keys.All()
	if err != nil {
		return nil, nil, err
	}
	byID := make(map[uint]*remote.KeyProfile, len(profiles))
	for _, p := range profiles {
		byID[p.ID] = p
	}
	return targets, byID, nil
}

// profileFor resolves the key profile a target authenticates with (nil when
// the target does not use profile auth or the profile is gone; Connect then
// reports ErrNoProfile).
func (a *remotesAPI) profileFor(t *remote.Target) *remote.KeyProfile {
	if t.AuthType != remote.AuthProfile || t.KeyProfileID == 0 {
		return nil
	}
	p, err := a.store.Keys.Get(t.KeyProfileID)
	if err != nil {
		return nil
	}
	return p
}

func (a *remotesAPI) register(api *mux.Router, monkey func(handleFunc, string) http.Handler) {
	r := api.PathPrefix("/remotes").Subrouter()
	r.Handle("/status", monkey(withAdmin(a.status), "")).Methods("GET")
	if !a.cfg.Enabled {
		return
	}
	r.Handle("", monkey(a.enabled(a.list), "")).Methods("GET")
	r.Handle("", monkey(a.enabled(a.create), "")).Methods("POST")
	r.Handle("/keys", monkey(a.enabled(a.listKeys), "")).Methods("GET")
	r.Handle("/keys", monkey(a.enabled(a.createKey), "")).Methods("POST")
	r.Handle("/keys/{key:[0-9]+}", monkey(a.enabled(a.updateKey), "")).Methods("PUT")
	r.Handle("/keys/{key:[0-9]+}", monkey(a.enabled(a.removeKey), "")).Methods("DELETE")
	r.Handle("/health", monkey(a.enabled(a.health), "")).Methods("GET")
	r.Handle("/health", monkey(a.enabled(a.healthSweep), "")).Methods("POST")
	r.Handle("/jobs", monkey(a.enabled(a.listJobs), "")).Methods("GET")
	r.Handle("/jobs/{job:[0-9a-f]{24}}", monkey(a.enabled(a.getJob), "")).Methods("GET")
	r.Handle("/jobs/{job:[0-9a-f]{24}}", monkey(a.enabled(a.cancelJob), "")).Methods("DELETE")
	r.Handle("/{id:[0-9]+}", monkey(a.enabled(a.update), "")).Methods("PUT")
	r.Handle("/{id:[0-9]+}", monkey(a.enabled(a.remove), "")).Methods("DELETE")
	r.Handle("/{id:[0-9]+}/scan", monkey(a.enabled(a.scan), "")).Methods("POST")
	r.Handle("/{id:[0-9]+}/pin", monkey(a.enabled(a.pin), "")).Methods("POST")
	r.Handle("/{id:[0-9]+}/test", monkey(a.enabled(a.test), "")).Methods("POST")
	r.Handle("/{id:[0-9]+}/diagnose", monkey(a.enabled(a.diagnose), "")).Methods("POST")
	r.Handle("/{id:[0-9]+}/browse", monkey(a.enabled(a.browse), "")).Methods("GET")
	r.Handle("/{id:[0-9]+}/push", monkey(a.enabled(a.push), "")).Methods("POST")
	r.Handle("/{id:[0-9]+}/pull", monkey(a.enabled(a.pull), "")).Methods("POST")
	a.registerFS(r, monkey)
}

// enabled wraps fn with the admin check.
func (a *remotesAPI) enabled(fn handleFunc) handleFunc {
	return withAdmin(func(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, maxRemoteBody)
		}
		return fn(w, r, d)
	})
}

type remoteStatus struct {
	Enabled       bool     `json:"enabled"`
	Drive         bool     `json:"drive"`
	Allow         []string `json:"allow"`
	MaxConcurrent int      `json:"maxConcurrent"`
	ConfigError   string   `json:"configError,omitempty"`
}

func (a *remotesAPI) status(w http.ResponseWriter, r *http.Request, _ *data) (int, error) {
	return renderJSON(w, r, remoteStatus{
		Enabled:       a.cfg.Enabled,
		Drive:         a.cfg.Enabled && a.cfg.Drive,
		Allow:         a.cfg.Allow.Entries(),
		MaxConcurrent: a.cfg.MaxConcurrent,
		ConfigError:   a.cfgErr,
	})
}

// ───────────────────────── helpers ─────────────────────────

// errReauth is returned when currentPassword is missing or wrong.
var errReauth = errors.New("your filebrowser login password is incorrect (this is not the SSH key passphrase)")

// reauth verifies the admin's own password before a sensitive change.
func reauth(d *data, password string) (int, error) {
	if d.settings.AuthMethod != auth.MethodJSONAuth {
		return http.StatusForbidden, errors.New("managing remote servers requires password (json) authentication")
	}
	if password == "" || !users.CheckPwd(password, d.user.Password) {
		return http.StatusForbidden, errReauth
	}
	return 0, nil
}

func (a *remotesAPI) target(r *http.Request, d *data) (*remote.Target, int, error) {
	id, err := strconv.ParseUint(mux.Vars(r)["id"], 10, 32)
	if err != nil {
		return nil, http.StatusNotFound, nil
	}
	t, err := d.store.Remotes.Get(uint(id))
	if err != nil {
		return nil, errToStatus(err), err
	}
	return t, 0, nil
}

func remoteErrStatus(err error) int {
	switch {
	case errors.Is(err, remote.ErrInvalid):
		return http.StatusBadRequest
	case errors.Is(err, remote.ErrNotAllowed):
		return http.StatusForbidden
	default:
		return errToStatus(err)
	}
}

// writeError renders {"error": msg} with status, so the UI can show it.
func writeError(w http.ResponseWriter, status int, err error) (int, error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
	return 0, err
}

func (a *remotesAPI) localFor(d *data) *remote.Local {
	return &remote.Local{
		Fs:       d.user.Fs,
		Check:    d.Check,
		FileMode: d.settings.FileMode,
		DirMode:  d.settings.DirMode,
	}
}

// ───────────────────────── targets ─────────────────────────

func (a *remotesAPI) list(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	all, err := d.store.Remotes.All()
	if err != nil {
		return http.StatusInternalServerError, err
	}
	out := make([]remote.View, 0, len(all))
	for _, t := range all {
		out = append(out, t.View())
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return renderJSON(w, r, out)
}

type targetRequest struct {
	Name            string          `json:"name"`
	Kind            remote.Kind     `json:"kind"`
	DriveRoot       string          `json:"driveRoot"`
	Subject         string          `json:"subject"`
	ServiceAccount  string          `json:"serviceAccount"`
	Host            string          `json:"host"`
	Port            int             `json:"port"`
	Username        string          `json:"username"`
	AuthType        remote.AuthType `json:"authType"`
	KeyProfileID    uint            `json:"keyProfileId"`
	BasePath        string          `json:"basePath"`
	GenerateKey     bool            `json:"generateKey"`
	PrivateKey      string          `json:"privateKey"`
	Passphrase      string          `json:"passphrase"`
	Password        string          `json:"password"`
	CurrentPassword string          `json:"currentPassword"`
}

func (t *targetRequest) creds() remote.Credentials {
	return remote.Credentials{
		GenerateKey: t.GenerateKey,
		PrivateKey:  []byte(t.PrivateKey),
		Passphrase:  []byte(t.Passphrase),
		Password:    []byte(t.Password),
		// Drive: the service-account JSON key, pasted or uploaded as text.
		ServiceAccount: []byte(t.ServiceAccount),
	}
}

func decodeTarget(r *http.Request) (*targetRequest, error) {
	req := &targetRequest{}
	if err := json.NewDecoder(r.Body).Decode(req); err != nil {
		return nil, fmt.Errorf("%w: malformed JSON", remote.ErrInvalid)
	}
	return req, nil
}

func (a *remotesAPI) create(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	req, err := decodeTarget(r)
	if err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	if st, err := reauth(d, req.CurrentPassword); st != 0 {
		return writeError(w, st, err)
	}
	if req.Kind == remote.KindDrive && !a.cfg.Drive {
		return writeError(w, http.StatusBadRequest, remote.ErrDriveDisabled)
	}

	t := &remote.Target{
		Name: req.Name, Kind: req.Kind, Host: req.Host, Port: req.Port, Username: req.Username,
		AuthType: req.AuthType, KeyProfileID: req.KeyProfileID, BasePath: req.BasePath,
		DriveRoot: req.DriveRoot, Subject: req.Subject,
	}
	if err := t.Normalize(); err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	if t.AuthType != remote.AuthProfile && req.creds().Empty() {
		return writeError(w, http.StatusBadRequest, fmt.Errorf("%w: a credential is required", remote.ErrInvalid))
	}
	if st, err := a.checkProfile(t); st != 0 {
		return writeError(w, st, err)
	}
	// Validate credentials before the first save, so a bad key never leaves
	// an orphaned target behind.
	if err := remote.ValidateCredentials(t.AuthType, req.creds()); err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}

	if err := d.store.Remotes.Save(t); err != nil {
		return writeError(w, remoteErrStatus(err), err)
	}
	if err := a.cfg.ApplyCredentials(t, req.creds()); err != nil {
		_ = d.store.Remotes.Delete(t.ID)
		return writeError(w, remoteErrStatus(err), err)
	}
	if err := d.store.Remotes.Save(t); err != nil {
		_ = d.store.Remotes.Delete(t.ID)
		return writeError(w, remoteErrStatus(err), err)
	}
	log.Printf("remote-target create id=%d name=%q kind=%s %s actor=%q", t.ID, t.Name, t.Kind, endpointOf(t), d.user.Username)
	return renderJSON(w, r, t.View())
}

func (a *remotesAPI) update(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	t, st, err := a.target(r, d)
	if st != 0 {
		return st, err
	}
	req, err := decodeTarget(r)
	if err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	if st, err := reauth(d, req.CurrentPassword); st != 0 {
		return writeError(w, st, err)
	}
	if a.jobs.RunningForTarget(t.ID) {
		return writeError(w, http.StatusConflict, errors.New("target has running transfers"))
	}

	if req.Kind != "" && req.Kind != t.Kind && !(t.Kind == "" && req.Kind == remote.KindSFTP) {
		return writeError(w, http.StatusBadRequest, fmt.Errorf("%w: a target's kind cannot be changed; create a new one", remote.ErrInvalid))
	}
	if t.IsDrive() && !a.cfg.Drive {
		return writeError(w, http.StatusBadRequest, remote.ErrDriveDisabled)
	}

	prevHost, prevPort, prevAuth := t.Host, t.Port, t.AuthType
	t.Name, t.Host, t.Port, t.Username, t.BasePath = req.Name, req.Host, req.Port, req.Username, req.BasePath
	t.DriveRoot, t.Subject = req.DriveRoot, req.Subject
	if req.AuthType != "" && !t.IsDrive() {
		t.AuthType = req.AuthType
	}
	if t.AuthType == remote.AuthProfile && req.KeyProfileID != 0 {
		t.KeyProfileID = req.KeyProfileID
	}
	if err := t.Normalize(); err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	if st, err := a.checkProfile(t); st != 0 {
		return writeError(w, st, err)
	}
	creds := req.creds()
	if t.AuthType == remote.AuthProfile {
		// Switching to a profile drops any inline credential.
		if err := a.cfg.ApplyCredentials(t, remote.Credentials{}); err != nil {
			return writeError(w, remoteErrStatus(err), err)
		}
	} else if !creds.Empty() {
		if err := a.cfg.ApplyCredentials(t, creds); err != nil {
			return writeError(w, remoteErrStatus(err), err)
		}
	} else if t.AuthType != prevAuth {
		return writeError(w, http.StatusBadRequest, fmt.Errorf("%w: changing auth type needs a new credential", remote.ErrInvalid))
	}
	// A different endpoint is a different server: the pin no longer applies.
	if t.Host != prevHost || t.Port != prevPort {
		t.HostKey = ""
	}
	if err := d.store.Remotes.Save(t); err != nil {
		return writeError(w, remoteErrStatus(err), err)
	}
	a.monitor.Forget(t.ID)
	a.monitor.Kick()
	a.pool.Evict(t.ID)
	log.Printf("remote-target update id=%d name=%q kind=%s %s credsChanged=%t actor=%q",
		t.ID, t.Name, t.Kind, endpointOf(t), !creds.Empty(), d.user.Username)
	return renderJSON(w, r, t.View())
}

func (a *remotesAPI) remove(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	t, st, err := a.target(r, d)
	if st != 0 {
		return st, err
	}
	var req struct {
		CurrentPassword string `json:"currentPassword"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if st, err := reauth(d, req.CurrentPassword); st != 0 {
		return writeError(w, st, err)
	}
	if a.jobs.RunningForTarget(t.ID) {
		return writeError(w, http.StatusConflict, errors.New("target has running transfers"))
	}
	if err := d.store.Remotes.Delete(t.ID); err != nil {
		return http.StatusInternalServerError, err
	}
	a.monitor.Forget(t.ID)
	a.pool.Evict(t.ID)
	log.Printf("remote-target delete id=%d name=%q actor=%q", t.ID, t.Name, d.user.Username)
	w.WriteHeader(http.StatusNoContent)
	return 0, nil
}

// endpointOf renders a target's address for audit lines.
func endpointOf(t *remote.Target) string {
	if t.IsDrive() {
		return fmt.Sprintf("driveRoot=%s sa=%s subject=%q", t.DriveRoot, t.ClientEmail, t.Subject)
	}
	return fmt.Sprintf("host=%s:%d", t.Host, t.Port)
}

// errNoHostKey refuses host-key operations on Drive targets.
var errNoHostKey = fmt.Errorf("%w: Google Drive targets have no host key to scan or pin", remote.ErrInvalid)

// ───────────────────────── connectivity ─────────────────────────

func (a *remotesAPI) scan(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	t, st, err := a.target(r, d)
	if st != 0 {
		return st, err
	}
	if t.IsDrive() {
		return writeError(w, http.StatusBadRequest, errNoHostKey)
	}
	ctx, cancel := context.WithTimeout(r.Context(), a.timeout)
	defer cancel()
	res, err := a.cfg.Scan(ctx, t)
	if err != nil {
		return writeError(w, http.StatusBadGateway, err)
	}
	return renderJSON(w, r, map[string]any{
		"fingerprint": res.Fingerprint,
		"algorithm":   res.Algorithm,
		"address":     res.Address,
		"pinned":      t.HostKey,
		"matches":     t.HostKey != "" && t.HostKey == res.Fingerprint,
	})
}

func (a *remotesAPI) pin(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	t, st, err := a.target(r, d)
	if st != 0 {
		return st, err
	}
	var req struct {
		Fingerprint     string `json:"fingerprint"`
		CurrentPassword string `json:"currentPassword"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return writeError(w, http.StatusBadRequest, errors.New("malformed JSON"))
	}
	if st, err := reauth(d, req.CurrentPassword); st != 0 {
		return writeError(w, st, err)
	}
	if t.IsDrive() {
		return writeError(w, http.StatusBadRequest, errNoHostKey)
	}
	if !strings.HasPrefix(req.Fingerprint, "SHA256:") || len(req.Fingerprint) > 64 {
		return writeError(w, http.StatusBadRequest, errors.New("fingerprint must be an OpenSSH SHA256 fingerprint"))
	}
	// Re-scan and require the server to still present the confirmed key, so a
	// pin can only ever record a key that was actually observed.
	ctx, cancel := context.WithTimeout(r.Context(), a.timeout)
	defer cancel()
	res, err := a.cfg.Scan(ctx, t)
	if err != nil {
		return writeError(w, http.StatusBadGateway, err)
	}
	if res.Fingerprint != req.Fingerprint {
		return writeError(w, http.StatusConflict, errors.New("server now presents a different host key; scan again"))
	}
	prev := t.HostKey
	t.HostKey = res.Fingerprint
	if err := d.store.Remotes.Save(t); err != nil {
		return http.StatusInternalServerError, err
	}
	a.monitor.Forget(t.ID)
	a.monitor.Kick()
	a.pool.Evict(t.ID)
	log.Printf("remote-target pin id=%d name=%q fingerprint=%s previous=%q actor=%q", t.ID, t.Name, t.HostKey, prev, d.user.Username)
	return renderJSON(w, r, t.View())
}

func (a *remotesAPI) test(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	t, st, err := a.target(r, d)
	if st != 0 {
		return st, err
	}
	h := a.monitor.Check(r.Context(), t, a.profileFor(t))
	ok := h.State == remote.HealthOK || h.State == remote.HealthSlow
	res := map[string]any{
		"ok": ok, "latencyMs": h.LatencyMs, "state": h.State,
		"basePathExists":  h.BasePathExists,
		"hostKeyMismatch": h.State == remote.HealthHostKey,
	}
	if !ok {
		res["error"] = h.Error
		if h.State == remote.HealthUnverified {
			res["error"] = notReady(t).Error()
		}
	}
	return renderJSON(w, r, res)
}

type remoteEntry struct {
	Name    string    `json:"name"`
	Path    string    `json:"path"`
	IsDir   bool      `json:"isDir"`
	Symlink bool      `json:"symlink"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"modTime"`
	Export  string    `json:"export,omitempty"`
}

const maxBrowseEntries = 5000

func (a *remotesAPI) browse(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	t, st, err := a.target(r, d)
	if st != 0 {
		return st, err
	}
	rel := r.URL.Query().Get("path")
	full, err := remote.JailPath(t.BasePath, rel)
	if err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	if !t.Ready() {
		return writeError(w, http.StatusPreconditionFailed, notReady(t))
	}
	ctx, cancel := context.WithTimeout(r.Context(), a.timeout)
	defer cancel()
	sess, err := a.cfg.Open(ctx, t, a.profileFor(t))
	if err != nil {
		return writeError(w, http.StatusBadGateway, err)
	}
	defer sess.Close()
	infos, err := sess.Tree().ReadDir(full)
	if err != nil {
		return writeError(w, http.StatusBadGateway, err)
	}
	items := make([]remoteEntry, 0, len(infos))
	for _, fi := range infos {
		if len(items) >= maxBrowseEntries {
			break
		}
		name := fi.Name()
		if name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
			continue
		}
		p := path.Join(full, name)
		items = append(items, remoteEntry{
			Name: name, Path: remote.RelPath(t.BasePath, p), IsDir: fi.IsDir(),
			Symlink: fi.Mode()&os.ModeSymlink != 0, Size: fi.Size(), ModTime: fi.ModTime(),
			Export: remote.ExportOf(fi),
		})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].IsDir != items[j].IsDir {
			return items[i].IsDir
		}
		return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
	})
	return renderJSON(w, r, map[string]any{
		"path":      remote.RelPath(t.BasePath, full),
		"basePath":  t.BasePath,
		"items":     items,
		"truncated": len(infos) > maxBrowseEntries,
	})
}

// ───────────────────────── transfers ─────────────────────────

type transferRequest struct {
	Sources     []string `json:"sources"`
	Destination string   `json:"destination"`
	Conflict    string   `json:"conflict"`
}

func decodeTransfer(r *http.Request) (*transferRequest, remote.Conflict, error) {
	req := &transferRequest{}
	if err := json.NewDecoder(r.Body).Decode(req); err != nil {
		return nil, "", fmt.Errorf("%w: malformed JSON", remote.ErrInvalid)
	}
	c, err := remote.ParseConflict(req.Conflict)
	if err != nil {
		return nil, "", err
	}
	if len(req.Sources) == 0 || len(req.Sources) > 500 {
		return nil, "", fmt.Errorf("%w: between 1 and 500 sources are required", remote.ErrInvalid)
	}
	return req, c, nil
}

func (a *remotesAPI) push(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	t, st, err := a.target(r, d)
	if st != 0 {
		return st, err
	}
	req, conflict, err := decodeTransfer(r)
	if err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	if !t.Ready() {
		return writeError(w, http.StatusPreconditionFailed, notReady(t))
	}
	remoteDir, err := remote.JailPath(t.BasePath, req.Destination)
	if err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	sources := make([]string, 0, len(req.Sources))
	for _, s := range req.Sources {
		sources = append(sources, slashClean(s))
	}

	local, cfg, target, kp := a.localFor(d), a.cfg, *t, a.profileFor(t)
	job := a.jobs.Start(&remote.Job{
		TargetID: t.ID, TargetName: t.Name, Direction: remote.DirPush, Actor: d.user.Username,
		Sources: sources, Destination: remote.RelPath(t.BasePath, remoteDir), Conflict: conflict,
	}, func(ctx context.Context, p remote.Progress) error {
		sess, err := cfg.Open(ctx, &target, kp)
		if err != nil {
			return err
		}
		defer sess.Close()
		return remote.Push(ctx, sess.Tree(), target.BasePath, local, sources, remoteDir, conflict, p)
	})
	return renderJSON(w, r, job)
}

func (a *remotesAPI) pull(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	t, st, err := a.target(r, d)
	if st != 0 {
		return st, err
	}
	req, conflict, err := decodeTransfer(r)
	if err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	if !t.Ready() {
		return writeError(w, http.StatusPreconditionFailed, notReady(t))
	}
	sources := make([]string, 0, len(req.Sources))
	labels := make([]string, 0, len(req.Sources))
	for _, s := range req.Sources {
		full, err := remote.JailPath(t.BasePath, s)
		if err != nil {
			return writeError(w, http.StatusBadRequest, err)
		}
		sources = append(sources, full)
		labels = append(labels, remote.RelPath(t.BasePath, full))
	}
	localDir := slashClean(req.Destination)
	if !d.Check(localDir) {
		return writeError(w, http.StatusForbidden, fberrors.ErrPermissionDenied)
	}

	local, cfg, target, kp := a.localFor(d), a.cfg, *t, a.profileFor(t)
	job := a.jobs.Start(&remote.Job{
		TargetID: t.ID, TargetName: t.Name, Direction: remote.DirPull, Actor: d.user.Username,
		Sources: labels, Destination: localDir, Conflict: conflict,
	}, func(ctx context.Context, p remote.Progress) error {
		sess, err := cfg.Open(ctx, &target, kp)
		if err != nil {
			return err
		}
		defer sess.Close()
		return remote.Pull(ctx, sess.Tree(), target.BasePath, local, sources, localDir, conflict, p)
	})
	return renderJSON(w, r, job)
}

func (a *remotesAPI) listJobs(w http.ResponseWriter, r *http.Request, _ *data) (int, error) {
	return renderJSON(w, r, a.jobs.List())
}

func (a *remotesAPI) getJob(w http.ResponseWriter, r *http.Request, _ *data) (int, error) {
	j, ok := a.jobs.Get(mux.Vars(r)["job"])
	if !ok {
		return http.StatusNotFound, nil
	}
	return renderJSON(w, r, j)
}

func (a *remotesAPI) cancelJob(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	id := mux.Vars(r)["job"]
	if !a.jobs.Cancel(id) {
		return http.StatusNotFound, nil
	}
	log.Printf("remote-transfer cancel id=%s actor=%q", id, d.user.Username)
	w.WriteHeader(http.StatusNoContent)
	return 0, nil
}

// diagnose runs a step-by-step connectivity check and records the resulting
// health, so the card, the Connectivity graph and the monitor agree.
func (a *remotesAPI) diagnose(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	t, st, err := a.target(r, d)
	if st != 0 {
		return st, err
	}
	res := a.cfg.Diagnose(r.Context(), t, a.profileFor(t))
	a.monitor.Record(res.Health)
	return renderJSON(w, r, res)
}
