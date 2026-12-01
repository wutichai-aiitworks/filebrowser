package fbhttp

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"sort"
	"strconv"

	"github.com/gorilla/mux"

	"github.com/filebrowser/filebrowser/v2/agents"
)

// Read-only browsing of an agent's exported roots (P2). Admin only, like
// the rest of /api/agents. Every request is audited here, in fbhub and on
// the agent, under one request ID.

type agentEntry struct {
	agents.FileInfo
	Path string `json:"path"`
}

type agentListing struct {
	Path      string       `json:"path"`
	Entries   []agentEntry `json:"entries"`
	Truncated bool         `json:"truncated"`
	Skipped   uint32       `json:"skipped"`
}

// agentFSRequest is the validated path and audit context of one call.
type agentFSRequest struct {
	id, path, reqID string
}

func newReqID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func agentPath(r *http.Request) (agentFSRequest, error) {
	p := r.URL.Query().Get("path")
	if p == "" {
		p = "/"
	}
	if !agents.ValidPath(p) {
		return agentFSRequest{}, errors.New("path must be / or /<root>/… without . or .. components")
	}
	return agentFSRequest{id: mux.Vars(r)["id"], path: p, reqID: newReqID()}, nil
}

func (q agentFSRequest) audit(d *data, op, result string, bytes int64) {
	log.Printf("agents: admin=%s op=%s agent=%s path=%q req=%s result=%s bytes=%d",
		d.user.Username, op, q.id, q.path, q.reqID, result, bytes)
}

func auditResult(err error) string {
	if err == nil {
		return "ok"
	}
	if e, ok := agents.AsError(err); ok {
		switch e.Kind {
		case agents.KindNotFound:
			return "not_found"
		case agents.KindDenied:
			return "denied"
		case agents.KindIntegrity:
			return "integrity"
		case agents.KindUnavailable:
			return "unavailable"
		}
	}
	return "error"
}

func (a *agentsAPI) fsList(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	q, err := agentPath(r)
	if err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	ctx := agents.WithCaller(r.Context(), d.user.Username, q.reqID)
	ls, err := a.hub.ReadDir(ctx, q.id, q.path)
	q.audit(d, "list", auditResult(err), 0)
	if err != nil {
		return a.hubError(w, err)
	}
	out := agentListing{Path: q.path, Entries: make([]agentEntry, 0, len(ls.Entries)), Truncated: ls.Truncated, Skipped: ls.Skipped}
	for _, e := range ls.Entries {
		p := "/" + e.Name
		if q.path != "/" {
			p = q.path + p
		}
		out.Entries = append(out.Entries, agentEntry{FileInfo: e, Path: p})
	}
	// Directories first, then by name; the agent sends them unsorted.
	sort.Slice(out.Entries, func(i, j int) bool {
		di, dj := out.Entries[i].Kind == agents.KindDir, out.Entries[j].Kind == agents.KindDir
		if di != dj {
			return di
		}
		return out.Entries[i].Name < out.Entries[j].Name
	})
	return renderJSON(w, r, out)
}

func (a *agentsAPI) fsStat(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	q, err := agentPath(r)
	if err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	ctx := agents.WithCaller(r.Context(), d.user.Username, q.reqID)
	fi, err := a.hub.Stat(ctx, q.id, q.path)
	q.audit(d, "stat", auditResult(err), 0)
	if err != nil {
		return a.hubError(w, err)
	}
	return renderJSON(w, r, agentEntry{FileInfo: *fi, Path: q.path})
}

// fsDownload streams one file as an attachment. The content comes from
// another host, so it is never rendered: octet-stream, nosniff and a
// sandbox CSP. If the stream fails after the headers are sent, the
// connection is aborted so the browser can't save a cut file as complete.
func (a *agentsAPI) fsDownload(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	q, err := agentPath(r)
	if err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	if q.path == "/" {
		return writeError(w, http.StatusBadRequest, errors.New("not a file"))
	}
	ctx := agents.WithCaller(r.Context(), d.user.Username, q.reqID)
	rd, err := a.hub.Open(ctx, q.id, q.path, 0, 0)
	if err != nil {
		q.audit(d, "download", auditResult(err), 0)
		return a.hubError(w, err)
	}
	defer rd.Close()
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	disp := mime.FormatMediaType("attachment", map[string]string{"filename": rd.Meta().Name})
	if disp == "" {
		disp = "attachment"
	}
	h.Set("Content-Disposition", disp)
	h.Set("Content-Length", strconv.FormatInt(rd.Len(), 10))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.WriteHeader(http.StatusOK)
	n, err := io.CopyBuffer(w, rd, make([]byte, 256<<10))
	q.audit(d, "download", auditResult(err), n)
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	return 0, nil
}
