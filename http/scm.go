package fbhttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/mux"

	fberrors "github.com/filebrowser/filebrowser/v2/errors"
	"github.com/filebrowser/filebrowser/v2/scm"
	"github.com/filebrowser/filebrowser/v2/settings"
	"github.com/filebrowser/filebrowser/v2/storage"
)

// scmAPI serves /api/scm: admin-only Git source control on folders inside
// the server root. See docs/features/source-control.md.
type scmAPI struct {
	cfg     *scm.Config
	cfgErr  string
	runner  *scm.Runner
	locks   *scm.Locks
	jobs    *scm.Jobs
	store   *storage.Storage
	root    string
	version string
}

const maxSCMBody = 4 << 20

func newSCMAPI(store *storage.Storage, server *settings.Server) *scmAPI {
	cfg, err := scm.ConfigFromEnv()
	return newSCMAPIWith(cfg, err, store, server.Root)
}

func newSCMAPIWith(cfg *scm.Config, err error, store *storage.Storage, root string) *scmAPI {
	a := &scmAPI{cfg: cfg, store: store, root: filepath.Clean(root), locks: scm.NewLocks(), jobs: scm.NewJobs()}
	if err != nil {
		a.cfgErr = err.Error()
		log.Printf("source control disabled: %v", err)
	}
	a.runner = scm.NewRunner(cfg)
	if cfg.Enabled {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		a.version = a.runner.Version(ctx)
		cancel()
		log.Printf("source control enabled: git %s allow=%v tokens=%t", a.version, cfg.Allow, cfg.Sealer() != nil)
		a.refreshProtected()
	}
	return a
}

// refreshProtected re-registers every repository's .git with the file-API
// guard (both the lexical and the symlink-resolved location).
func (a *scmAPI) refreshProtected() {
	repos, err := a.store.Repos.All()
	if err != nil {
		log.Printf("scm: cannot load repositories: %v", err)
		return
	}
	var dirs []string
	for _, r := range repos {
		abs := filepath.Join(a.root, filepath.FromSlash(r.Path))
		dirs = append(dirs, abs)
		if real, err := filepath.EvalSymlinks(abs); err == nil && real != abs {
			dirs = append(dirs, real)
		}
	}
	scm.Protect(dirs)
}

func (a *scmAPI) register(api *mux.Router, monkey func(handleFunc, string) http.Handler) {
	r := api.PathPrefix("/scm").Subrouter()
	r.Handle("/status", monkey(withAdmin(a.status), "")).Methods("GET")
	if !a.cfg.Enabled {
		return
	}
	h := func(fn handleFunc) http.Handler { return monkey(a.admin(fn), "") }
	r.Handle("/repos", h(a.listRepos)).Methods("GET")
	r.Handle("/repos", h(a.createRepo)).Methods("POST")
	r.Handle("/lookup", h(a.lookup)).Methods("GET")
	r.Handle("/tokens", h(a.listTokens)).Methods("GET")
	r.Handle("/tokens", h(a.createToken)).Methods("POST")
	r.Handle("/tokens/{tid:[0-9]+}", h(a.updateToken)).Methods("PUT")
	r.Handle("/tokens/{tid:[0-9]+}", h(a.removeToken)).Methods("DELETE")
	r.Handle("/jobs/{job:[0-9a-f]{24}}", h(a.getJob)).Methods("GET")
	r.Handle("/jobs/{job:[0-9a-f]{24}}", h(a.cancelJob)).Methods("DELETE")

	p := "/repos/{id:[0-9]+}"
	r.Handle(p, h(a.updateRepo)).Methods("PUT")
	r.Handle(p, h(a.removeRepo)).Methods("DELETE")
	r.Handle(p+"/status", h(a.repoStatus)).Methods("GET")
	r.Handle(p+"/diff", h(a.diff)).Methods("GET")
	r.Handle(p+"/log", h(a.log)).Methods("GET")
	r.Handle(p+"/commits/{sha:[0-9a-f]{4,64}}", h(a.show)).Methods("GET")
	r.Handle(p+"/commits/{sha:[0-9a-f]{4,64}}/diff", h(a.commitDiff)).Methods("GET")
	r.Handle(p+"/branches", h(a.branches)).Methods("GET")
	r.Handle(p+"/branches", h(a.createBranch)).Methods("POST")
	r.Handle(p+"/branches/delete", h(a.deleteBranch)).Methods("POST")
	r.Handle(p+"/switch", h(a.switchBranch)).Methods("POST")
	r.Handle(p+"/merge", h(a.merge)).Methods("POST")
	r.Handle(p+"/stage", h(a.stage)).Methods("POST")
	r.Handle(p+"/unstage", h(a.unstage)).Methods("POST")
	r.Handle(p+"/discard", h(a.discard)).Methods("POST")
	r.Handle(p+"/commit", h(a.commit)).Methods("POST")
	r.Handle(p+"/resolve", h(a.resolve)).Methods("POST")
	r.Handle(p+"/sequence", h(a.sequence)).Methods("POST")
	r.Handle(p+"/stash", h(a.stashList)).Methods("GET")
	r.Handle(p+"/stash", h(a.stashPush)).Methods("POST")
	r.Handle(p+"/stash/{n:[0-9]+}", h(a.stashShow)).Methods("GET")
	r.Handle(p+"/stash/{n:[0-9]+}/{action:apply|pop|drop}", h(a.stashAction)).Methods("POST")
	r.Handle(p+"/blame", h(a.blame)).Methods("GET")
	r.Handle(p+"/jobs", h(a.repoJobs)).Methods("GET")
	r.Handle(p+"/{op:fetch|pull|push}", h(a.network)).Methods("POST")
}

func (a *scmAPI) admin(fn handleFunc) handleFunc {
	return withAdmin(func(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, maxSCMBody)
		}
		return fn(w, r, d)
	})
}

func scmErrStatus(err error) int {
	var ge *scm.GitError
	switch {
	case errors.Is(err, scm.ErrInvalid):
		return http.StatusBadRequest
	case errors.Is(err, scm.ErrNotAllowed):
		return http.StatusForbidden
	case errors.Is(err, scm.ErrUnsafeRepo), errors.Is(err, scm.ErrBusy), errors.Is(err, scm.ErrMarkers):
		return http.StatusConflict
	case errors.Is(err, scm.ErrNoToken):
		return http.StatusBadRequest
	case errors.As(err, &ge):
		return http.StatusConflict
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, fberrors.ErrNotExist):
		return http.StatusNotFound
	case errors.Is(err, fberrors.ErrExist):
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}

func scmFail(w http.ResponseWriter, err error) (int, error) {
	return writeError(w, scmErrStatus(err), err)
}

func decodeJSON(r *http.Request, v any) error {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return fmt.Errorf("%w: malformed JSON or body too large", scm.ErrInvalid)
	}
	return nil
}

func auditSCM(d *data, repo *scm.Repo, op, detail string) {
	log.Printf("scm %s repo=%q %s actor=%q", op, repo.Name, detail, d.user.Username)
}

// ── status ───────────────────────────────────────────────────────────────

type scmStatus struct {
	Enabled     bool     `json:"enabled"`
	Allow       []string `json:"allow"`
	Tokens      bool     `json:"tokens"`
	GitVersion  string   `json:"gitVersion"`
	ConfigError string   `json:"configError,omitempty"`
}

func (a *scmAPI) status(w http.ResponseWriter, r *http.Request, _ *data) (int, error) {
	allow := a.cfg.Allow
	if allow == nil {
		allow = []string{}
	}
	return renderJSON(w, r, scmStatus{Enabled: a.cfg.Enabled, Allow: allow, Tokens: a.cfg.Sealer() != nil, GitVersion: a.version, ConfigError: a.cfgErr})
}

// ── paths ────────────────────────────────────────────────────────────────

// scopeAbs is the absolute folder the admin's file view is rooted at.
func (a *scmAPI) scopeAbs(d *data) string {
	return filepath.Join(a.root, filepath.Join("/", d.user.Scope))
}

// toRootRel converts a path from the admin's file view to a server-root
// relative slash path.
func (a *scmAPI) toRootRel(d *data, p string) (string, error) {
	abs := filepath.Join(a.scopeAbs(d), filepath.Join("/", filepath.FromSlash(p)))
	rel, err := filepath.Rel(a.root, abs)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("%w: choose a folder inside your scope (not the root itself)", scm.ErrInvalid)
	}
	return scm.CleanRepoPath(filepath.ToSlash(rel))
}

// scopePath is the repository path as seen from the admin's file view
// ("" when the repository lies outside the admin's scope).
func (a *scmAPI) scopePath(d *data, repo *scm.Repo) string {
	abs := filepath.Join(a.root, filepath.FromSlash(repo.Path))
	rel, err := filepath.Rel(a.scopeAbs(d), abs)
	if err != nil || strings.HasPrefix(rel, "..") {
		return ""
	}
	return "/" + filepath.ToSlash(rel)
}

// dir resolves a repository folder on disk. Symlinks are resolved and the
// result must stay inside the (resolved) server root.
func (a *scmAPI) dir(p string, mustExist bool) (string, error) {
	root, err := filepath.EvalSymlinks(a.root)
	if err != nil {
		return "", err
	}
	abs := filepath.Join(a.root, filepath.FromSlash(p))
	real, err := filepath.EvalSymlinks(abs)
	if errors.Is(err, fs.ErrNotExist) && !mustExist {
		parent, perr := filepath.EvalSymlinks(filepath.Dir(abs))
		if perr != nil {
			return "", fmt.Errorf("%w: the parent folder does not exist", scm.ErrInvalid)
		}
		real = filepath.Join(parent, filepath.Base(abs))
	} else if err != nil {
		return "", fmt.Errorf("%w: folder %s does not exist", scm.ErrInvalid, p)
	}
	if real != root && !strings.HasPrefix(real, root+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: the folder resolves outside the server root", scm.ErrInvalid)
	}
	return real, nil
}

// ── repositories ─────────────────────────────────────────────────────────

type repoView struct {
	*scm.Repo
	ScopePath string `json:"scopePath"`
	Busy      string `json:"busy"`
}

func (a *scmAPI) view(d *data, r *scm.Repo) repoView {
	return repoView{Repo: r, ScopePath: a.scopePath(d, r), Busy: a.locks.Running(r.ID)}
}

func (a *scmAPI) listRepos(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	repos, err := a.store.Repos.All()
	if err != nil {
		return http.StatusInternalServerError, err
	}
	out := make([]repoView, 0, len(repos))
	for _, x := range repos {
		out = append(out, a.view(d, x))
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return renderJSON(w, r, out)
}

func (a *scmAPI) repoFromPath(r *http.Request) (*scm.Repo, error) {
	id, err := strconv.ParseUint(mux.Vars(r)["id"], 10, 32)
	if err != nil {
		return nil, fberrors.ErrNotExist
	}
	return a.store.Repos.Get(uint(id))
}

// withRepo loads, resolves and vets the repository, takes its lock when op
// is a mutation, and runs fn.
func (a *scmAPI) withRepo(w http.ResponseWriter, r *http.Request, op string, fn func(ws *scm.Workspace, repo *scm.Repo) (int, error)) (int, error) {
	repo, err := a.repoFromPath(r)
	if err != nil {
		return scmFail(w, err)
	}
	dir, err := a.dir(repo.Path, true)
	if err != nil {
		return scmFail(w, err)
	}
	ws, err := a.runner.Open(r.Context(), dir)
	if err != nil {
		return scmFail(w, err)
	}
	if op != "" {
		unlock, err := a.locks.TryLock(repo.ID, op)
		if err != nil {
			return scmFail(w, err)
		}
		defer unlock()
	}
	return fn(ws, repo)
}

type repoRequest struct {
	Name        string `json:"name"`
	Path        string `json:"path"` // as seen in the admin's file view
	Mode        string `json:"mode"` // attach | init | clone (create only)
	RemoteURL   string `json:"remoteUrl"`
	TokenID     uint   `json:"tokenId"`
	AuthorName  string `json:"authorName"`
	AuthorEmail string `json:"authorEmail"`
	PullMode    string `json:"pullMode"`
}

func (a *scmAPI) checkToken(id uint) error {
	if id == 0 {
		return nil
	}
	if _, err := a.store.Tokens.Get(id); err != nil {
		return fmt.Errorf("%w: access token %d does not exist", scm.ErrInvalid, id)
	}
	return nil
}

func (a *scmAPI) createRepo(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	var req repoRequest
	if err := decodeJSON(r, &req); err != nil {
		return scmFail(w, err)
	}
	rel, err := a.toRootRel(d, req.Path)
	if err != nil {
		return scmFail(w, err)
	}
	if err := a.checkToken(req.TokenID); err != nil {
		return scmFail(w, err)
	}
	repo := &scm.Repo{Name: req.Name, Path: rel, TokenID: req.TokenID, AuthorName: req.AuthorName, AuthorEmail: req.AuthorEmail, PullMode: req.PullMode}
	if repo.Name == "" {
		repo.Name = filepath.Base(rel)
	}
	if err := repo.Normalize(); err != nil {
		return scmFail(w, err)
	}
	dir, err := a.dir(rel, req.Mode != "clone" && req.Mode != "init")
	if err != nil {
		return scmFail(w, err)
	}

	switch req.Mode {
	case "attach":
		ws, err := a.runner.Open(r.Context(), dir)
		if err != nil {
			return scmFail(w, err)
		}
		if req.RemoteURL != "" {
			if err := ws.SetOrigin(r.Context(), req.RemoteURL); err != nil {
				return scmFail(w, err)
			}
		}
	case "init":
		if err := os.MkdirAll(dir, d.settings.DirMode); err != nil {
			return scmFail(w, err)
		}
		if _, err := a.runner.Init(r.Context(), dir, req.RemoteURL); err != nil {
			return scmFail(w, err)
		}
	case "clone":
		if _, _, err := a.cfg.CheckURL(req.RemoteURL); err != nil {
			return scmFail(w, err)
		}
		if err := scm.CheckCloneTarget(dir); err != nil {
			return scmFail(w, err)
		}
	default:
		return scmFail(w, fmt.Errorf("%w: mode must be attach, init or clone", scm.ErrInvalid))
	}

	if err := a.store.Repos.Save(repo); err != nil {
		if errors.Is(err, fberrors.ErrExist) {
			return writeError(w, http.StatusConflict, errors.New("a repository with that name or folder is already registered"))
		}
		return scmFail(w, err)
	}
	a.refreshProtected()
	auditSCM(d, repo, "register", fmt.Sprintf("mode=%s path=%s", req.Mode, repo.Path))

	if req.Mode != "clone" {
		return renderJSON(w, r, map[string]any{"repo": a.view(d, repo)})
	}
	auth, err := a.auth(repo)
	if err != nil {
		_ = a.store.Repos.Delete(repo.ID)
		a.refreshProtected()
		return scmFail(w, err)
	}
	unlock, _ := a.locks.TryLock(repo.ID, "clone")
	url := req.RemoteURL
	job := a.jobs.Start(repo.ID, "clone", d.user.Username, unlock, func(ctx context.Context) (scm.JobResult, error) {
		out, err := a.runner.Clone(ctx, url, dir, auth)
		if err != nil {
			// A failed clone leaves nothing behind; drop the registration too.
			_ = a.store.Repos.Delete(repo.ID)
			a.refreshProtected()
		}
		log.Printf("scm clone repo=%q url=%s ok=%t actor=%q", repo.Name, url, err == nil, d.user.Username)
		return scm.JobResult{Output: out}, err
	})
	w.WriteHeader(http.StatusAccepted)
	return renderJSON(w, r, map[string]any{"repo": a.view(d, repo), "job": job})
}

func (a *scmAPI) updateRepo(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	var req repoRequest
	if err := decodeJSON(r, &req); err != nil {
		return scmFail(w, err)
	}
	if err := a.checkToken(req.TokenID); err != nil {
		return scmFail(w, err)
	}
	return a.withRepo(w, r, "settings", func(ws *scm.Workspace, repo *scm.Repo) (int, error) {
		if req.Name != "" {
			repo.Name = req.Name
		}
		repo.TokenID = req.TokenID
		repo.AuthorName, repo.AuthorEmail, repo.PullMode = req.AuthorName, req.AuthorEmail, req.PullMode
		if err := repo.Normalize(); err != nil {
			return scmFail(w, err)
		}
		if req.RemoteURL != "" {
			if err := ws.SetOrigin(r.Context(), req.RemoteURL); err != nil {
				return scmFail(w, err)
			}
		}
		if err := a.store.Repos.Save(repo); err != nil {
			if errors.Is(err, fberrors.ErrExist) {
				return writeError(w, http.StatusConflict, errors.New("a repository with that name already exists"))
			}
			return scmFail(w, err)
		}
		auditSCM(d, repo, "settings", fmt.Sprintf("token=%d pull=%s", repo.TokenID, repo.PullMode))
		return renderJSON(w, r, a.view(d, repo))
	})
}

// removeRepo unregisters a repository. Files on disk are never touched.
func (a *scmAPI) removeRepo(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	repo, err := a.repoFromPath(r)
	if err != nil {
		return scmFail(w, err)
	}
	if op := a.locks.Running(repo.ID); op != "" {
		return scmFail(w, &scm.BusyError{Op: op})
	}
	if err := a.store.Repos.Delete(repo.ID); err != nil {
		return http.StatusInternalServerError, err
	}
	a.refreshProtected()
	auditSCM(d, repo, "unregister", "path="+repo.Path)
	w.WriteHeader(http.StatusNoContent)
	return 0, nil
}

// lookup finds the registered repository containing a file-view path.
func (a *scmAPI) lookup(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	p := r.URL.Query().Get("path")
	abs := filepath.Join(a.scopeAbs(d), filepath.Join("/", filepath.FromSlash(p)))
	repos, err := a.store.Repos.All()
	if err != nil {
		return http.StatusInternalServerError, err
	}
	var best *scm.Repo
	for _, x := range repos {
		rabs := filepath.Join(a.root, filepath.FromSlash(x.Path))
		if (abs == rabs || strings.HasPrefix(abs, rabs+string(filepath.Separator))) && (best == nil || len(x.Path) > len(best.Path)) {
			best = x
		}
	}
	if best == nil {
		return renderJSON(w, r, map[string]any{"repo": nil})
	}
	res := map[string]any{"repo": a.view(d, best)}
	if dir, err := a.dir(best.Path, true); err == nil {
		if ws, err := a.runner.Open(r.Context(), dir); err == nil {
			if st, err := ws.Status(r.Context()); err == nil {
				res["branch"] = st.Branch
				res["detached"] = st.Detached
				res["changes"] = len(st.Staged) + len(st.Unstaged) + len(st.Untracked) + len(st.Conflicted)
				res["ahead"], res["behind"], res["state"] = st.Ahead, st.Behind, st.State
			}
		} else {
			res["error"] = err.Error()
		}
	}
	return renderJSON(w, r, res)
}

// ── read operations ──────────────────────────────────────────────────────

func (a *scmAPI) repoStatus(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	return a.withRepo(w, r, "", func(ws *scm.Workspace, repo *scm.Repo) (int, error) {
		st, err := ws.Status(r.Context())
		if err != nil {
			return scmFail(w, err)
		}
		return renderJSON(w, r, map[string]any{"repo": a.view(d, repo), "status": st})
	})
}

func (a *scmAPI) diff(w http.ResponseWriter, r *http.Request, _ *data) (int, error) {
	q := r.URL.Query()
	return a.withRepo(w, r, "", func(ws *scm.Workspace, _ *scm.Repo) (int, error) {
		df, err := ws.Diff(r.Context(), q.Get("path"), q.Get("orig"), q.Get("staged") == "1", q.Get("untracked") == "1")
		if err != nil {
			return scmFail(w, err)
		}
		return renderJSON(w, r, df)
	})
}

func atoi(s string, def int) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return def
}

func (a *scmAPI) log(w http.ResponseWriter, r *http.Request, _ *data) (int, error) {
	q := r.URL.Query()
	return a.withRepo(w, r, "", func(ws *scm.Workspace, _ *scm.Repo) (int, error) {
		cs, more, err := ws.Log(r.Context(), atoi(q.Get("skip"), 0), atoi(q.Get("limit"), 100), q.Get("all") == "1", q.Get("path"))
		if err != nil {
			return scmFail(w, err)
		}
		return renderJSON(w, r, map[string]any{"commits": cs, "more": more})
	})
}

func (a *scmAPI) show(w http.ResponseWriter, r *http.Request, _ *data) (int, error) {
	return a.withRepo(w, r, "", func(ws *scm.Workspace, _ *scm.Repo) (int, error) {
		c, err := ws.Show(r.Context(), mux.Vars(r)["sha"])
		if err != nil {
			return scmFail(w, err)
		}
		return renderJSON(w, r, c)
	})
}

func (a *scmAPI) commitDiff(w http.ResponseWriter, r *http.Request, _ *data) (int, error) {
	return a.withRepo(w, r, "", func(ws *scm.Workspace, _ *scm.Repo) (int, error) {
		df, err := ws.CommitDiff(r.Context(), mux.Vars(r)["sha"], r.URL.Query().Get("path"))
		if err != nil {
			return scmFail(w, err)
		}
		return renderJSON(w, r, df)
	})
}

func (a *scmAPI) branches(w http.ResponseWriter, r *http.Request, _ *data) (int, error) {
	return a.withRepo(w, r, "", func(ws *scm.Workspace, _ *scm.Repo) (int, error) {
		bs, err := ws.Branches(r.Context())
		if err != nil {
			return scmFail(w, err)
		}
		return renderJSON(w, r, bs)
	})
}

func (a *scmAPI) stashList(w http.ResponseWriter, r *http.Request, _ *data) (int, error) {
	return a.withRepo(w, r, "", func(ws *scm.Workspace, _ *scm.Repo) (int, error) {
		s, err := ws.Stashes(r.Context())
		if err != nil {
			return scmFail(w, err)
		}
		return renderJSON(w, r, s)
	})
}

func (a *scmAPI) stashShow(w http.ResponseWriter, r *http.Request, _ *data) (int, error) {
	return a.withRepo(w, r, "", func(ws *scm.Workspace, _ *scm.Repo) (int, error) {
		df, err := ws.StashShow(r.Context(), atoi(mux.Vars(r)["n"], -1))
		if err != nil {
			return scmFail(w, err)
		}
		return renderJSON(w, r, df)
	})
}

func (a *scmAPI) blame(w http.ResponseWriter, r *http.Request, _ *data) (int, error) {
	return a.withRepo(w, r, "", func(ws *scm.Workspace, _ *scm.Repo) (int, error) {
		b, err := ws.Blame(r.Context(), r.URL.Query().Get("path"))
		if err != nil {
			return scmFail(w, err)
		}
		return renderJSON(w, r, b)
	})
}

// ── mutations ────────────────────────────────────────────────────────────

type pathsRequest struct {
	Paths   []string `json:"paths"`
	All     bool     `json:"all"`
	Confirm bool     `json:"confirm"`
}

func (a *scmAPI) stage(w http.ResponseWriter, r *http.Request, _ *data) (int, error) {
	var req pathsRequest
	if err := decodeJSON(r, &req); err != nil {
		return scmFail(w, err)
	}
	return a.withRepo(w, r, "stage", func(ws *scm.Workspace, _ *scm.Repo) (int, error) {
		if err := ws.Stage(r.Context(), req.Paths, req.All); err != nil {
			return scmFail(w, err)
		}
		w.WriteHeader(http.StatusNoContent)
		return 0, nil
	})
}

func (a *scmAPI) unstage(w http.ResponseWriter, r *http.Request, _ *data) (int, error) {
	var req pathsRequest
	if err := decodeJSON(r, &req); err != nil {
		return scmFail(w, err)
	}
	return a.withRepo(w, r, "unstage", func(ws *scm.Workspace, _ *scm.Repo) (int, error) {
		if err := ws.Unstage(r.Context(), req.Paths, req.All); err != nil {
			return scmFail(w, err)
		}
		w.WriteHeader(http.StatusNoContent)
		return 0, nil
	})
}

func (a *scmAPI) discard(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	var req pathsRequest
	if err := decodeJSON(r, &req); err != nil {
		return scmFail(w, err)
	}
	if !req.Confirm {
		return writeError(w, http.StatusBadRequest, errors.New("discarding changes requires confirm: true"))
	}
	return a.withRepo(w, r, "discard", func(ws *scm.Workspace, repo *scm.Repo) (int, error) {
		n, err := ws.Discard(r.Context(), req.Paths)
		auditSCM(d, repo, "discard", fmt.Sprintf("paths=%d discarded=%d err=%v", len(req.Paths), n, err))
		if err != nil {
			return scmFail(w, err)
		}
		return renderJSON(w, r, map[string]int{"discarded": n})
	})
}

// identity: repository settings, else the repository's git config, else the
// filebrowser user name.
func (a *scmAPI) identity(ctx context.Context, ws *scm.Workspace, repo *scm.Repo, d *data) scm.Identity {
	if repo.AuthorName != "" && repo.AuthorEmail != "" {
		return scm.Identity{Name: repo.AuthorName, Email: repo.AuthorEmail}
	}
	if id := ws.ConfiguredIdentity(ctx); id.Name != "" && id.Email != "" {
		return scm.Identity{}
	}
	return scm.Identity{Name: d.user.Username, Email: d.user.Username + "@users.noreply.filebrowser"}
}

func (a *scmAPI) commit(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	var req struct {
		Message  string `json:"message"`
		Amend    bool   `json:"amend"`
		StageAll bool   `json:"stageAll"`
	}
	if err := decodeJSON(r, &req); err != nil {
		return scmFail(w, err)
	}
	return a.withRepo(w, r, "commit", func(ws *scm.Workspace, repo *scm.Repo) (int, error) {
		if req.StageAll {
			if err := ws.Stage(r.Context(), nil, true); err != nil {
				return scmFail(w, err)
			}
		}
		sha, err := ws.Commit(r.Context(), req.Message, req.Amend, a.identity(r.Context(), ws, repo, d))
		if err != nil {
			return scmFail(w, err)
		}
		auditSCM(d, repo, "commit", fmt.Sprintf("sha=%s amend=%t", sha, req.Amend))
		return renderJSON(w, r, map[string]string{"sha": sha})
	})
}

type branchRequest struct {
	Name   string `json:"name"`
	Start  string `json:"start"`
	Switch bool   `json:"switch"`
	Force  bool   `json:"force"`
	Stash  bool   `json:"stash"`
	Rebase bool   `json:"rebase"`
}

func (a *scmAPI) createBranch(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	var req branchRequest
	if err := decodeJSON(r, &req); err != nil {
		return scmFail(w, err)
	}
	return a.withRepo(w, r, "branch", func(ws *scm.Workspace, repo *scm.Repo) (int, error) {
		if err := ws.CreateBranch(r.Context(), req.Name, req.Start, req.Switch); err != nil {
			return scmFail(w, err)
		}
		auditSCM(d, repo, "branch-create", fmt.Sprintf("name=%s start=%s", req.Name, req.Start))
		w.WriteHeader(http.StatusNoContent)
		return 0, nil
	})
}

func (a *scmAPI) deleteBranch(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	var req branchRequest
	if err := decodeJSON(r, &req); err != nil {
		return scmFail(w, err)
	}
	return a.withRepo(w, r, "branch", func(ws *scm.Workspace, repo *scm.Repo) (int, error) {
		if err := ws.DeleteBranch(r.Context(), req.Name, req.Force); err != nil {
			return scmFail(w, err)
		}
		auditSCM(d, repo, "branch-delete", fmt.Sprintf("name=%s force=%t", req.Name, req.Force))
		w.WriteHeader(http.StatusNoContent)
		return 0, nil
	})
}

func (a *scmAPI) switchBranch(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	var req branchRequest
	if err := decodeJSON(r, &req); err != nil {
		return scmFail(w, err)
	}
	return a.withRepo(w, r, "switch", func(ws *scm.Workspace, repo *scm.Repo) (int, error) {
		if err := ws.Switch(r.Context(), req.Name, req.Stash); err != nil {
			return scmFail(w, err)
		}
		auditSCM(d, repo, "switch", fmt.Sprintf("branch=%s stash=%t", req.Name, req.Stash))
		w.WriteHeader(http.StatusNoContent)
		return 0, nil
	})
}

func (a *scmAPI) merge(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	var req branchRequest
	if err := decodeJSON(r, &req); err != nil {
		return scmFail(w, err)
	}
	return a.withRepo(w, r, "merge", func(ws *scm.Workspace, repo *scm.Repo) (int, error) {
		var (
			conflict bool
			err      error
		)
		if req.Rebase {
			conflict, err = ws.Rebase(r.Context(), req.Name)
		} else {
			conflict, err = ws.Merge(r.Context(), req.Name)
		}
		auditSCM(d, repo, map[bool]string{true: "rebase", false: "merge"}[req.Rebase], fmt.Sprintf("branch=%s conflict=%t err=%v", req.Name, conflict, err))
		if err != nil {
			return scmFail(w, err)
		}
		return renderJSON(w, r, map[string]bool{"conflict": conflict})
	})
}

func (a *scmAPI) resolve(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	var req struct {
		Path  string `json:"path"`
		Take  string `json:"take"`
		Force bool   `json:"force"`
	}
	if err := decodeJSON(r, &req); err != nil {
		return scmFail(w, err)
	}
	return a.withRepo(w, r, "resolve", func(ws *scm.Workspace, repo *scm.Repo) (int, error) {
		if err := ws.Resolve(r.Context(), req.Path, req.Take, req.Force); err != nil {
			return scmFail(w, err)
		}
		auditSCM(d, repo, "resolve", fmt.Sprintf("path=%s take=%s", req.Path, req.Take))
		w.WriteHeader(http.StatusNoContent)
		return 0, nil
	})
}

func (a *scmAPI) sequence(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	var req struct {
		Action string `json:"action"`
	}
	if err := decodeJSON(r, &req); err != nil {
		return scmFail(w, err)
	}
	return a.withRepo(w, r, "sequence", func(ws *scm.Workspace, repo *scm.Repo) (int, error) {
		err := ws.Sequence(r.Context(), req.Action, a.identity(r.Context(), ws, repo, d))
		auditSCM(d, repo, "sequence", fmt.Sprintf("action=%s err=%v", req.Action, err))
		if err != nil {
			return scmFail(w, err)
		}
		w.WriteHeader(http.StatusNoContent)
		return 0, nil
	})
}

func (a *scmAPI) stashPush(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	var req struct {
		Message   string `json:"message"`
		Untracked bool   `json:"untracked"`
	}
	if err := decodeJSON(r, &req); err != nil {
		return scmFail(w, err)
	}
	return a.withRepo(w, r, "stash", func(ws *scm.Workspace, repo *scm.Repo) (int, error) {
		if err := ws.StashPush(r.Context(), req.Message, req.Untracked); err != nil {
			return scmFail(w, err)
		}
		auditSCM(d, repo, "stash-push", "")
		w.WriteHeader(http.StatusNoContent)
		return 0, nil
	})
}

func (a *scmAPI) stashAction(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	v := mux.Vars(r)
	return a.withRepo(w, r, "stash", func(ws *scm.Workspace, repo *scm.Repo) (int, error) {
		if err := ws.StashApply(r.Context(), atoi(v["n"], -1), v["action"]); err != nil {
			return scmFail(w, err)
		}
		auditSCM(d, repo, "stash-"+v["action"], "n="+v["n"])
		w.WriteHeader(http.StatusNoContent)
		return 0, nil
	})
}

// ── network (background jobs) ────────────────────────────────────────────

func (a *scmAPI) auth(repo *scm.Repo) (*scm.Auth, error) {
	if repo.TokenID == 0 {
		return nil, nil
	}
	t, err := a.store.Tokens.Get(repo.TokenID)
	if err != nil {
		return nil, scm.ErrNoToken
	}
	secret, err := a.cfg.OpenToken(t)
	if err != nil {
		return nil, err
	}
	return &scm.Auth{Host: t.Host, User: t.Username, Token: secret}, nil
}

func (a *scmAPI) network(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	op := mux.Vars(r)["op"]
	repo, err := a.repoFromPath(r)
	if err != nil {
		return scmFail(w, err)
	}
	dir, err := a.dir(repo.Path, true)
	if err != nil {
		return scmFail(w, err)
	}
	ws, err := a.runner.Open(r.Context(), dir)
	if err != nil {
		return scmFail(w, err)
	}
	auth, err := a.auth(repo)
	if err != nil {
		return scmFail(w, err)
	}
	id := a.identity(r.Context(), ws, repo, d)
	unlock, err := a.locks.TryLock(repo.ID, op)
	if err != nil {
		return scmFail(w, err)
	}
	actor := d.user.Username
	job := a.jobs.Start(repo.ID, op, actor, unlock, func(ctx context.Context) (scm.JobResult, error) {
		var (
			res scm.JobResult
			err error
		)
		switch op {
		case "fetch":
			res.Output, err = ws.Fetch(ctx, auth)
		case "pull":
			res.Output, res.Conflict, err = ws.Pull(ctx, auth, repo.PullMode, id)
		case "push":
			res.Output, err = ws.Push(ctx, auth)
		}
		log.Printf("scm %s repo=%q ok=%t conflict=%t actor=%q", op, repo.Name, err == nil, res.Conflict, actor)
		return res, err
	})
	w.WriteHeader(http.StatusAccepted)
	return renderJSON(w, r, job)
}

func (a *scmAPI) getJob(w http.ResponseWriter, r *http.Request, _ *data) (int, error) {
	j, ok := a.jobs.Get(mux.Vars(r)["job"])
	if !ok {
		return http.StatusNotFound, nil
	}
	return renderJSON(w, r, j)
}

func (a *scmAPI) cancelJob(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	if !a.jobs.Cancel(mux.Vars(r)["job"]) {
		return http.StatusNotFound, nil
	}
	log.Printf("scm job-cancel id=%s actor=%q", mux.Vars(r)["job"], d.user.Username)
	w.WriteHeader(http.StatusNoContent)
	return 0, nil
}

func (a *scmAPI) repoJobs(w http.ResponseWriter, r *http.Request, _ *data) (int, error) {
	repo, err := a.repoFromPath(r)
	if err != nil {
		return scmFail(w, err)
	}
	return renderJSON(w, r, a.jobs.ForRepo(repo.ID))
}

// ── tokens ───────────────────────────────────────────────────────────────

func (a *scmAPI) tokenUsage() (map[uint][]uint, error) {
	repos, err := a.store.Repos.All()
	if err != nil {
		return nil, err
	}
	use := map[uint][]uint{}
	for _, r := range repos {
		if r.TokenID != 0 {
			use[r.TokenID] = append(use[r.TokenID], r.ID)
		}
	}
	return use, nil
}

func (a *scmAPI) listTokens(w http.ResponseWriter, r *http.Request, _ *data) (int, error) {
	all, err := a.store.Tokens.All()
	if err != nil {
		return http.StatusInternalServerError, err
	}
	use, err := a.tokenUsage()
	if err != nil {
		return http.StatusInternalServerError, err
	}
	out := make([]scm.TokenView, 0, len(all))
	for _, t := range all {
		out = append(out, t.View(use[t.ID]))
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return renderJSON(w, r, out)
}

type tokenRequest struct {
	Name            string `json:"name"`
	Host            string `json:"host"`
	Username        string `json:"username"`
	Token           string `json:"token"`
	CurrentPassword string `json:"currentPassword"`
}

func (a *scmAPI) createToken(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	var req tokenRequest
	if err := decodeJSON(r, &req); err != nil {
		return scmFail(w, err)
	}
	if st, err := reauth(d, req.CurrentPassword); st != 0 {
		return writeError(w, st, err)
	}
	if strings.TrimSpace(req.Token) == "" {
		return writeError(w, http.StatusBadRequest, errors.New("the token is required"))
	}
	t := &scm.Token{Name: req.Name, Host: req.Host, Username: req.Username}
	if err := t.Normalize(); err != nil {
		return scmFail(w, err)
	}
	if err := a.store.Tokens.Save(t); err != nil {
		if errors.Is(err, fberrors.ErrExist) {
			return writeError(w, http.StatusConflict, errors.New("a token with that name already exists"))
		}
		return scmFail(w, err)
	}
	// The AAD binds the ciphertext to the record ID, so seal after the ID exists.
	if err := a.cfg.SealToken(t, req.Token); err != nil {
		_ = a.store.Tokens.Delete(t.ID)
		return scmFail(w, err)
	}
	if err := a.store.Tokens.Save(t); err != nil {
		_ = a.store.Tokens.Delete(t.ID)
		return scmFail(w, err)
	}
	log.Printf("scm token-create id=%d name=%q host=%s actor=%q", t.ID, t.Name, t.Host, d.user.Username)
	return renderJSON(w, r, t.View(nil))
}

func (a *scmAPI) tokenFromPath(r *http.Request) (*scm.Token, error) {
	id, err := strconv.ParseUint(mux.Vars(r)["tid"], 10, 32)
	if err != nil {
		return nil, fberrors.ErrNotExist
	}
	return a.store.Tokens.Get(uint(id))
}

func (a *scmAPI) updateToken(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	t, err := a.tokenFromPath(r)
	if err != nil {
		return scmFail(w, err)
	}
	var req tokenRequest
	if err := decodeJSON(r, &req); err != nil {
		return scmFail(w, err)
	}
	if st, err := reauth(d, req.CurrentPassword); st != 0 {
		return writeError(w, st, err)
	}
	if req.Name != "" {
		t.Name = req.Name
	}
	if req.Host != "" {
		t.Host = req.Host
	}
	if req.Username != "" {
		t.Username = req.Username
	}
	if err := t.Normalize(); err != nil {
		return scmFail(w, err)
	}
	rotated := strings.TrimSpace(req.Token) != ""
	if rotated {
		if err := a.cfg.SealToken(t, req.Token); err != nil {
			return scmFail(w, err)
		}
	}
	if err := a.store.Tokens.Save(t); err != nil {
		if errors.Is(err, fberrors.ErrExist) {
			return writeError(w, http.StatusConflict, errors.New("a token with that name already exists"))
		}
		return scmFail(w, err)
	}
	use, _ := a.tokenUsage()
	log.Printf("scm token-update id=%d name=%q host=%s rotated=%t actor=%q", t.ID, t.Name, t.Host, rotated, d.user.Username)
	return renderJSON(w, r, t.View(use[t.ID]))
}

func (a *scmAPI) removeToken(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	t, err := a.tokenFromPath(r)
	if err != nil {
		return scmFail(w, err)
	}
	var req tokenRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	if st, err := reauth(d, req.CurrentPassword); st != 0 {
		return writeError(w, st, err)
	}
	use, err := a.tokenUsage()
	if err != nil {
		return http.StatusInternalServerError, err
	}
	if n := len(use[t.ID]); n > 0 {
		return writeError(w, http.StatusConflict, fmt.Errorf("token is used by %d repositor%s — detach it first", n, map[bool]string{true: "y", false: "ies"}[n == 1]))
	}
	if err := a.store.Tokens.Delete(t.ID); err != nil {
		return http.StatusInternalServerError, err
	}
	log.Printf("scm token-delete id=%d name=%q actor=%q", t.ID, t.Name, d.user.Username)
	w.WriteHeader(http.StatusNoContent)
	return 0, nil
}
