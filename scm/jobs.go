package scm

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sort"
	"sync"
	"time"
)

// Locks serialises mutating operations per repository.
type Locks struct {
	mu   sync.Mutex
	busy map[uint]string
}

// NewLocks returns an empty lock table.
func NewLocks() *Locks { return &Locks{busy: map[uint]string{}} }

// TryLock claims repo id for op. It returns ErrBusy (with the running op)
// instead of blocking, so the UI can tell the user what is in progress.
func (l *Locks) TryLock(id uint, op string) (func(), error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if cur, ok := l.busy[id]; ok {
		return nil, &BusyError{Op: cur}
	}
	l.busy[id] = op
	return func() {
		l.mu.Lock()
		delete(l.busy, id)
		l.mu.Unlock()
	}, nil
}

// Running returns the op holding id, if any.
func (l *Locks) Running(id uint) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.busy[id]
}

// BusyError reports the operation holding a repository.
type BusyError struct{ Op string }

func (e *BusyError) Error() string { return ErrBusy.Error() + " (" + e.Op + ")" }
func (e *BusyError) Unwrap() error { return ErrBusy }

// Job is a background network operation (clone, fetch, pull, push).
type Job struct {
	ID        string     `json:"id"`
	RepoID    uint       `json:"repoId"`
	Op        string     `json:"op"`
	Status    string     `json:"status"` // running, done, failed, conflict
	Output    string     `json:"output"`
	Error     string     `json:"error,omitempty"`
	Actor     string     `json:"actor"`
	StartedAt time.Time  `json:"startedAt"`
	EndedAt   *time.Time `json:"endedAt,omitempty"`
	cancel    context.CancelFunc
}

// JobResult is what a job function reports.
type JobResult struct {
	Output   string
	Conflict bool
}

// Jobs tracks background operations; finished jobs are kept for a while.
type Jobs struct {
	mu   sync.Mutex
	byID map[string]*Job
}

const keepJobs = 100

// NewJobs returns an empty registry.
func NewJobs() *Jobs { return &Jobs{byID: map[string]*Job{}} }

func newJobID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Start runs fn in the background. unlock (may be nil) is called when the
// job finishes; it releases the repository lock taken by the caller.
func (j *Jobs) Start(repoID uint, op, actor string, unlock func(), fn func(ctx context.Context) (JobResult, error)) Job {
	ctx, cancel := context.WithTimeout(context.Background(), networkTimeout)
	job := &Job{ID: newJobID(), RepoID: repoID, Op: op, Status: "running", Actor: actor, StartedAt: time.Now().UTC(), cancel: cancel}
	j.mu.Lock()
	j.byID[job.ID] = job
	j.evictLocked()
	snap := *job
	j.mu.Unlock()

	go func() {
		defer cancel()
		if unlock != nil {
			defer unlock()
		}
		res, err := fn(ctx)
		now := time.Now().UTC()
		j.mu.Lock()
		defer j.mu.Unlock()
		job.Output = res.Output
		job.EndedAt = &now
		switch {
		case err != nil:
			job.Status = "failed"
			job.Error = err.Error()
			if ctx.Err() == context.Canceled {
				job.Error = "cancelled"
			}
		case res.Conflict:
			job.Status = "conflict"
		default:
			job.Status = "done"
		}
	}()
	return snap
}

func (j *Jobs) evictLocked() {
	if len(j.byID) <= keepJobs {
		return
	}
	var done []*Job
	for _, x := range j.byID {
		if x.EndedAt != nil {
			done = append(done, x)
		}
	}
	sort.Slice(done, func(a, b int) bool { return done[a].StartedAt.Before(done[b].StartedAt) })
	for i := 0; i < len(done) && len(j.byID) > keepJobs; i++ {
		delete(j.byID, done[i].ID)
	}
}

// Get returns a snapshot of job id.
func (j *Jobs) Get(id string) (Job, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	x, ok := j.byID[id]
	if !ok {
		return Job{}, false
	}
	return *x, true
}

// Cancel stops a running job.
func (j *Jobs) Cancel(id string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	x, ok := j.byID[id]
	if !ok || x.EndedAt != nil {
		return false
	}
	x.cancel()
	return true
}

// ForRepo returns recent jobs of a repository, newest first.
func (j *Jobs) ForRepo(id uint) []Job {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := []Job{}
	for _, x := range j.byID {
		if x.RepoID == id {
			out = append(out, *x)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].StartedAt.After(out[b].StartedAt) })
	if len(out) > 20 {
		out = out[:20]
	}
	return out
}
