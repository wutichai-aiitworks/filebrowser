package fbhttp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"path"
	"strconv"
	"time"

	"github.com/gorilla/mux"
	"github.com/pkg/sftp"

	"github.com/filebrowser/filebrowser/v2/remote"
)

// Remote file manager: browse, create, edit, rename, delete, upload and
// download on a registered target. Admin-only, inside the target's base
// folder; see remote/fs.go for the jail rules. Every mutation is audited.

func (a *remotesAPI) registerFS(r *mux.Router, monkey func(handleFunc, string) http.Handler) {
	r.Handle("/{id:[0-9]+}/fs", monkey(a.enabled(a.fsGet), "")).Methods("GET")
	r.Handle("/{id:[0-9]+}/fs", monkey(a.enabled(a.fsDelete), "")).Methods("DELETE")
	r.Handle("/{id:[0-9]+}/fs/content", monkey(a.enabled(a.fsRead), "")).Methods("GET")
	r.Handle("/{id:[0-9]+}/fs/content", monkey(a.adminBody(remote.MaxEditBytes*2, a.fsWrite), "")).Methods("PUT")
	r.Handle("/{id:[0-9]+}/fs/mkdir", monkey(a.enabled(a.fsMkdir), "")).Methods("POST")
	r.Handle("/{id:[0-9]+}/fs/file", monkey(a.enabled(a.fsCreate), "")).Methods("POST")
	r.Handle("/{id:[0-9]+}/fs/rename", monkey(a.enabled(a.fsRename), "")).Methods("PATCH")
	r.Handle("/{id:[0-9]+}/fs/upload", monkey(a.adminBody(remote.MaxUploadBytes+(1<<20), a.fsUpload), "")).Methods("POST")
}

// notReady explains why a target cannot be connected to yet.
func notReady(t *remote.Target) error {
	if t.IsDrive() {
		return remote.ErrNoCredential
	}
	return remote.ErrUnpinned
}

// adminBody is like enabled() but with a caller-chosen body limit, for the
// two endpoints that legitimately carry large bodies.
func (a *remotesAPI) adminBody(limit int64, fn handleFunc) handleFunc {
	return withAdmin(func(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		return fn(w, r, d)
	})
}

// withFS resolves the target, borrows a pooled session and runs fn.
// retry allows one transparent reconnect if the pooled session was dead;
// it must be false when fn consumes a non-replayable stream (uploads).
func (a *remotesAPI) withFS(w http.ResponseWriter, r *http.Request, d *data, retry bool, fn func(f remote.FS, t *remote.Target) (int, error)) (int, error) {
	t, st, err := a.target(r, d)
	if st != 0 {
		return st, err
	}
	if !t.Ready() {
		return writeError(w, http.StatusPreconditionFailed, notReady(t))
	}
	var (
		status int
		ferr   error
	)
	err = a.pool.Do(r.Context(), t, a.profileFor(t), func(c remote.Tree) error {
		status, ferr = fn(remote.FS{T: c, Base: t.BasePath}, t)
		if retry && errors.Is(ferr, sftp.ErrSSHFxConnectionLost) {
			return ferr // let the pool retry on a fresh session
		}
		return nil
	})
	if err != nil {
		return writeError(w, fsErrStatus(err), err)
	}
	return status, ferr
}

func fsErrStatus(err error) int {
	switch {
	case errors.Is(err, remote.ErrConflict):
		return http.StatusPreconditionFailed
	case errors.Is(err, remote.ErrExists), errors.Is(err, remote.ErrReadOnly):
		return http.StatusConflict
	case errors.Is(err, remote.ErrTooLarge):
		return http.StatusRequestEntityTooLarge
	case errors.Is(err, remote.ErrBinary):
		return http.StatusUnsupportedMediaType
	case errors.Is(err, remote.ErrIsSymlink), errors.Is(err, remote.ErrInvalid):
		return http.StatusBadRequest
	case errors.Is(err, fs.ErrNotExist):
		return http.StatusNotFound
	case errors.Is(err, fs.ErrPermission):
		return http.StatusForbidden
	case errors.Is(err, remote.ErrNotAllowed):
		return http.StatusForbidden
	case errors.Is(err, remote.ErrHostKeyMismatch), errors.Is(err, remote.ErrUnpinned), errors.Is(err, remote.ErrDriveDisabled):
		return http.StatusPreconditionFailed
	}
	return http.StatusBadGateway
}

func fsFail(w http.ResponseWriter, err error) (int, error) {
	return writeError(w, fsErrStatus(err), err)
}

func auditFS(d *data, t *remote.Target, op string, detail string) {
	log.Printf("remote-fs %s target=%q path=%s actor=%q", op, t.Name, detail, d.user.Username)
}

// GET /fs?path=  → folder listing, or entry for a file; &raw=1 downloads.
func (a *remotesAPI) fsGet(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	rel := r.URL.Query().Get("path")
	raw := r.URL.Query().Get("raw") == "1"
	return a.withFS(w, r, d, true, func(f remote.FS, t *remote.Target) (int, error) {
		if raw {
			fh, e, err := f.OpenRead(rel)
			if err != nil {
				return fsFail(w, err)
			}
			defer fh.Close()
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": e.Name}))
			if e.Export == "" { // exported Google docs have no known size
				w.Header().Set("Content-Length", strconv.FormatInt(e.Size, 10))
			}
			w.Header().Set("X-Content-Type-Options", "nosniff")
			auditFS(d, t, "download", e.Path)
			_, err = io.Copy(w, fh)
			return 0, err
		}
		items, self, truncated, err := f.List(rel)
		if err != nil {
			return fsFail(w, err)
		}
		if items == nil {
			items = []remote.Entry{}
		}
		return renderJSON(w, r, map[string]any{
			"entry": self, "items": items, "truncated": truncated, "basePath": t.BasePath,
		})
	})
}

// GET /fs/content?path= → text content + ETag for the editor.
func (a *remotesAPI) fsRead(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	rel := r.URL.Query().Get("path")
	return a.withFS(w, r, d, true, func(f remote.FS, _ *remote.Target) (int, error) {
		data, e, err := f.ReadText(rel)
		if err != nil {
			return fsFail(w, err)
		}
		return renderJSON(w, r, map[string]any{"entry": e, "content": string(data)})
	})
}

type fsWriteRequest struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	ETag    string `json:"etag"`
	Force   bool   `json:"force"`
}

// PUT /fs/content → save; 412 when the file changed on the server.
func (a *remotesAPI) fsWrite(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	var req fsWriteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return writeError(w, http.StatusBadRequest, errors.New("malformed JSON or body too large"))
	}
	return a.withFS(w, r, d, true, func(f remote.FS, t *remote.Target) (int, error) {
		e, err := f.WriteText(req.Path, []byte(req.Content), req.ETag, req.Force)
		if err != nil {
			return fsFail(w, err)
		}
		auditFS(d, t, "write", fmt.Sprintf("%s bytes=%d force=%t", e.Path, e.Size, req.Force))
		return renderJSON(w, r, e)
	})
}

type fsPathRequest struct {
	Path    string `json:"path"`
	Confirm bool   `json:"confirm"`
}

func decodePath(r *http.Request) (fsPathRequest, error) {
	var req fsPathRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Path == "" {
		return req, errors.New("a path is required")
	}
	return req, nil
}

func (a *remotesAPI) fsMkdir(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	req, err := decodePath(r)
	if err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	return a.withFS(w, r, d, true, func(f remote.FS, t *remote.Target) (int, error) {
		e, err := f.Mkdir(req.Path)
		if err != nil {
			return fsFail(w, err)
		}
		auditFS(d, t, "mkdir", e.Path)
		return renderJSON(w, r, e)
	})
}

func (a *remotesAPI) fsCreate(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	req, err := decodePath(r)
	if err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	return a.withFS(w, r, d, true, func(f remote.FS, t *remote.Target) (int, error) {
		e, err := f.CreateFile(req.Path)
		if err != nil {
			return fsFail(w, err)
		}
		auditFS(d, t, "create", e.Path)
		return renderJSON(w, r, e)
	})
}

type fsRenameRequest struct {
	From      string `json:"from"`
	To        string `json:"to"`
	Overwrite bool   `json:"overwrite"`
}

func (a *remotesAPI) fsRename(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	var req fsRenameRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.From == "" || req.To == "" {
		return writeError(w, http.StatusBadRequest, errors.New("from and to are required"))
	}
	return a.withFS(w, r, d, true, func(f remote.FS, t *remote.Target) (int, error) {
		e, err := f.Rename(req.From, req.To, req.Overwrite)
		if err != nil {
			return fsFail(w, err)
		}
		auditFS(d, t, "rename", fmt.Sprintf("%s -> %s overwrite=%t", path.Clean("/"+req.From), e.Path, req.Overwrite))
		return renderJSON(w, r, e)
	})
}

// DELETE /fs  {"path": "...", "confirm": true}
func (a *remotesAPI) fsDelete(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	req, err := decodePath(r)
	if err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	if !req.Confirm {
		return writeError(w, http.StatusBadRequest, errors.New("deleting requires confirm: true"))
	}
	return a.withFS(w, r, d, true, func(f remote.FS, t *remote.Target) (int, error) {
		start := time.Now()
		n, err := f.Delete(req.Path)
		auditFS(d, t, "delete", fmt.Sprintf("%s entries=%d ms=%d err=%v", path.Clean("/"+req.Path), n, time.Since(start).Milliseconds(), err))
		if err != nil {
			return fsFail(w, err)
		}
		return renderJSON(w, r, map[string]int{"deleted": n})
	})
}

// POST /fs/upload?dir=&overwrite=1, multipart field "file". Streamed: the
// part is copied straight to the remote temp file, never buffered whole.
func (a *remotesAPI) fsUpload(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	dir := r.URL.Query().Get("dir")
	overwrite := r.URL.Query().Get("overwrite") == "1"
	mr, err := r.MultipartReader()
	if err != nil {
		return writeError(w, http.StatusBadRequest, errors.New("expected a multipart upload"))
	}
	part, err := mr.NextPart()
	if err != nil || part.FormName() != "file" || part.FileName() == "" {
		return writeError(w, http.StatusBadRequest, errors.New("expected a \"file\" part"))
	}
	defer part.Close()
	name := path.Base(part.FileName())
	return a.withFS(w, r, d, false, func(f remote.FS, t *remote.Target) (int, error) {
		e, err := f.Upload(dir, name, part, overwrite)
		if err != nil {
			return fsFail(w, err)
		}
		auditFS(d, t, "upload", fmt.Sprintf("%s bytes=%d overwrite=%t", e.Path, e.Size, overwrite))
		return renderJSON(w, r, e)
	})
}
