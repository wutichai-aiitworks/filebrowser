package fbhttp

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/gorilla/mux"

	fberrors "github.com/filebrowser/filebrowser/v2/errors"
	"github.com/filebrowser/filebrowser/v2/remote"
)

// checkProfile verifies a profile-auth target references an existing profile.
func (a *remotesAPI) checkProfile(t *remote.Target) (int, error) {
	if t.AuthType != remote.AuthProfile {
		return 0, nil
	}
	if _, err := a.store.Keys.Get(t.KeyProfileID); err != nil {
		if errors.Is(err, fberrors.ErrNotExist) {
			return http.StatusBadRequest, fmt.Errorf("%w: SSH key profile %d does not exist", remote.ErrInvalid, t.KeyProfileID)
		}
		return http.StatusInternalServerError, err
	}
	return 0, nil
}

// usage maps profile ID → IDs of targets using it.
func (a *remotesAPI) usage() (map[uint][]uint, []*remote.Target, error) {
	targets, err := a.store.Remotes.All()
	if err != nil {
		return nil, nil, err
	}
	use := map[uint][]uint{}
	for _, t := range targets {
		if t.AuthType == remote.AuthProfile && t.KeyProfileID != 0 {
			use[t.KeyProfileID] = append(use[t.KeyProfileID], t.ID)
		}
	}
	return use, targets, nil
}

func (a *remotesAPI) keyFromPath(r *http.Request) (*remote.KeyProfile, int, error) {
	id, err := strconv.ParseUint(mux.Vars(r)["key"], 10, 32)
	if err != nil {
		return nil, http.StatusNotFound, nil
	}
	p, err := a.store.Keys.Get(uint(id))
	if err != nil {
		return nil, errToStatus(err), err
	}
	return p, 0, nil
}

func (a *remotesAPI) listKeys(w http.ResponseWriter, r *http.Request, _ *data) (int, error) {
	all, err := a.store.Keys.All()
	if err != nil {
		return http.StatusInternalServerError, err
	}
	use, _, err := a.usage()
	if err != nil {
		return http.StatusInternalServerError, err
	}
	out := make([]remote.ProfileView, 0, len(all))
	for _, p := range all {
		out = append(out, p.View(use[p.ID]))
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return renderJSON(w, r, out)
}

type keyRequest struct {
	Name            string `json:"name"`
	Generate        bool   `json:"generate"`
	PrivateKey      string `json:"privateKey"`
	Passphrase      string `json:"passphrase"`
	CurrentPassword string `json:"currentPassword"`
}

func (k *keyRequest) input() remote.KeyInput {
	return remote.KeyInput{Generate: k.Generate, PrivateKey: []byte(k.PrivateKey), Passphrase: []byte(k.Passphrase)}
}

func decodeKey(r *http.Request) (*keyRequest, error) {
	req := &keyRequest{}
	if err := json.NewDecoder(r.Body).Decode(req); err != nil {
		return nil, fmt.Errorf("%w: malformed JSON", remote.ErrInvalid)
	}
	return req, nil
}

func (a *remotesAPI) createKey(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	req, err := decodeKey(r)
	if err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	if st, err := reauth(d, req.CurrentPassword); st != 0 {
		return writeError(w, st, err)
	}
	if err := remote.ValidateKeyInput(req.input()); err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	p := &remote.KeyProfile{Name: req.Name}
	if err := p.Normalize(); err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	if err := a.store.Keys.Save(p); err != nil {
		if errors.Is(err, fberrors.ErrExist) {
			return writeError(w, http.StatusConflict, errors.New("a key with that name already exists"))
		}
		return writeError(w, remoteErrStatus(err), err)
	}
	if err := a.cfg.ApplyKey(p, req.input()); err != nil {
		_ = a.store.Keys.Delete(p.ID)
		return writeError(w, remoteErrStatus(err), err)
	}
	if err := a.store.Keys.Save(p); err != nil {
		_ = a.store.Keys.Delete(p.ID)
		return writeError(w, remoteErrStatus(err), err)
	}
	log.Printf("remote-key create id=%d name=%q fingerprint=%s generated=%t actor=%q", p.ID, p.Name, p.Fingerprint, p.Generated, d.user.Username)
	return renderJSON(w, r, p.View(nil))
}

func (a *remotesAPI) updateKey(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	p, st, err := a.keyFromPath(r)
	if st != 0 {
		return st, err
	}
	req, err := decodeKey(r)
	if err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	if st, err := reauth(d, req.CurrentPassword); st != 0 {
		return writeError(w, st, err)
	}
	use, _, err := a.usage()
	if err != nil {
		return http.StatusInternalServerError, err
	}

	rotate := !req.input().Empty()
	if rotate {
		for _, tid := range use[p.ID] {
			if a.jobs.RunningForTarget(tid) {
				return writeError(w, http.StatusConflict, errors.New("a server using this key has running transfers"))
			}
		}
	}
	if req.Name != "" {
		p.Name = req.Name
	}
	if err := p.Normalize(); err != nil {
		return writeError(w, http.StatusBadRequest, err)
	}
	prevFP := p.Fingerprint
	if rotate {
		if err := a.cfg.ApplyKey(p, req.input()); err != nil {
			return writeError(w, remoteErrStatus(err), err)
		}
	}
	if err := a.store.Keys.Save(p); err != nil {
		if errors.Is(err, fberrors.ErrExist) {
			return writeError(w, http.StatusConflict, errors.New("a key with that name already exists"))
		}
		return writeError(w, remoteErrStatus(err), err)
	}
	if rotate {
		for _, tid := range use[p.ID] {
			a.monitor.Forget(tid)
			a.pool.Evict(tid)
		}
		a.monitor.Kick()
		log.Printf("remote-key rotate id=%d name=%q fingerprint=%s previous=%s servers=%d actor=%q",
			p.ID, p.Name, p.Fingerprint, prevFP, len(use[p.ID]), d.user.Username)
	} else {
		log.Printf("remote-key rename id=%d name=%q actor=%q", p.ID, p.Name, d.user.Username)
	}
	return renderJSON(w, r, p.View(use[p.ID]))
}

func (a *remotesAPI) removeKey(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	p, st, err := a.keyFromPath(r)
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
	use, targets, err := a.usage()
	if err != nil {
		return http.StatusInternalServerError, err
	}
	if ids := use[p.ID]; len(ids) > 0 {
		names := []string{}
		for _, t := range targets {
			for _, id := range ids {
				if t.ID == id {
					names = append(names, t.Name)
				}
			}
		}
		return writeError(w, http.StatusConflict, fmt.Errorf("key is used by: %s — switch those servers to another key first", strings.Join(names, ", ")))
	}
	if err := a.store.Keys.Delete(p.ID); err != nil {
		return http.StatusInternalServerError, err
	}
	log.Printf("remote-key delete id=%d name=%q fingerprint=%s actor=%q", p.ID, p.Name, p.Fingerprint, d.user.Username)
	w.WriteHeader(http.StatusNoContent)
	return 0, nil
}

// ───────────────────────── health ─────────────────────────

type healthResponse struct {
	IntervalSeconds int64           `json:"intervalSeconds"`
	Items           []remote.Health `json:"items"`
}

func (a *remotesAPI) health(w http.ResponseWriter, r *http.Request, _ *data) (int, error) {
	targets, err := a.store.Remotes.All()
	if err != nil {
		return http.StatusInternalServerError, err
	}
	return renderJSON(w, r, healthResponse{
		IntervalSeconds: int64(a.monitor.Interval().Seconds()),
		Items:           a.monitor.Snapshot(targets),
	})
}

// healthSweep runs a full check now. It is bounded by the request context so
// a slow fleet cannot pin the handler; unfinished probes keep their old state.
func (a *remotesAPI) healthSweep(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	a.monitor.CheckAll(r.Context())
	return a.health(w, r, d)
}
