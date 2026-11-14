package remote

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"
)

// Direction of a transfer.
type Direction string

const (
	DirPush Direction = "push"
	DirPull Direction = "pull"
)

// JobStatus is the lifecycle state of a job.
type JobStatus string

const (
	JobQueued    JobStatus = "queued"
	JobRunning   JobStatus = "running"
	JobDone      JobStatus = "done"
	JobFailed    JobStatus = "failed"
	JobCancelled JobStatus = "cancelled"
)

const (
	maxJobHistory = 200
	maxJobErrors  = 50
	jobTimeout    = 12 * time.Hour
)

// JobIssue is one skipped or failed file.
type JobIssue struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
	Failed bool   `json:"failed"`
}

// Job is a push or pull run. Exported fields are a snapshot-safe view.
type Job struct {
	ID           string     `json:"id"`
	TargetID     uint       `json:"targetId"`
	TargetName   string     `json:"targetName"`
	Direction    Direction  `json:"direction"`
	Actor        string     `json:"actor"`
	Sources      []string   `json:"sources"`
	Destination  string     `json:"destination"`
	Conflict     Conflict   `json:"conflict"`
	Status       JobStatus  `json:"status"`
	FilesDone    int        `json:"filesDone"`
	FilesSkipped int        `json:"filesSkipped"`
	FilesFailed  int        `json:"filesFailed"`
	Bytes        int64      `json:"bytes"`
	CurrentPath  string     `json:"currentPath"`
	Error        string     `json:"error,omitempty"`
	Issues       []JobIssue `json:"issues"`
	CreatedAt    time.Time  `json:"createdAt"`
	StartedAt    *time.Time `json:"startedAt,omitempty"`
	FinishedAt   *time.Time `json:"finishedAt,omitempty"`

	mu     *sync.Mutex
	cancel context.CancelFunc
}

// progress adapts a Job to the Progress interface.
type progress struct{ j *Job }

func (p progress) Current(path string) {
	p.j.mu.Lock()
	p.j.CurrentPath = path
	p.j.mu.Unlock()
}

func (p progress) AddBytes(n int64) {
	p.j.mu.Lock()
	p.j.Bytes += n
	p.j.mu.Unlock()
}

func (p progress) FileDone() {
	p.j.mu.Lock()
	p.j.FilesDone++
	p.j.mu.Unlock()
}

func (p progress) issue(path, reason string, failed bool) {
	p.j.mu.Lock()
	defer p.j.mu.Unlock()
	if failed {
		p.j.FilesFailed++
	} else {
		p.j.FilesSkipped++
	}
	if len(p.j.Issues) < maxJobErrors {
		p.j.Issues = append(p.j.Issues, JobIssue{Path: path, Reason: reason, Failed: failed})
	}
}

func (p progress) FileSkipped(path, reason string) { p.issue(path, reason, false) }
func (p progress) FileFailed(path string, err error) {
	p.issue(path, err.Error(), true)
}

// JobFunc performs the transfer; it is given a progress sink.
type JobFunc func(ctx context.Context, p Progress) error

// Jobs runs transfers with bounded concurrency and keeps recent history.
type Jobs struct {
	mu    sync.Mutex
	order []*Job // oldest first
	byID  map[string]*Job
	sem   chan struct{}
}

// NewJobs creates a manager allowing maxConcurrent simultaneous jobs.
func NewJobs(maxConcurrent int) *Jobs {
	if maxConcurrent < 1 {
		maxConcurrent = 1
	}
	return &Jobs{byID: map[string]*Job{}, sem: make(chan struct{}, maxConcurrent)}
}

// Start queues a job and returns its snapshot immediately.
func (m *Jobs) Start(j *Job, fn JobFunc) Job {
	ctx, cancel := context.WithTimeout(context.Background(), jobTimeout)
	j.ID = randSuffix() + randSuffix()
	j.Status = JobQueued
	j.CreatedAt = time.Now().UTC()
	j.Issues = []JobIssue{}
	j.mu = &sync.Mutex{}
	j.cancel = cancel

	m.mu.Lock()
	m.order = append(m.order, j)
	m.byID[j.ID] = j
	m.evictLocked()
	m.mu.Unlock()

	go m.run(ctx, j, fn)
	return j.snapshot()
}

func (m *Jobs) run(ctx context.Context, j *Job, fn JobFunc) {
	defer j.cancel()
	select {
	case m.sem <- struct{}{}:
		defer func() { <-m.sem }()
	case <-ctx.Done():
		m.finish(j, ctx.Err())
		return
	}
	// select picks randomly when both are ready: never start a job that was
	// cancelled while it was queued.
	if err := ctx.Err(); err != nil {
		m.finish(j, err)
		return
	}

	now := time.Now().UTC()
	j.mu.Lock()
	j.Status, j.StartedAt = JobRunning, &now
	j.mu.Unlock()
	log.Printf("remote-transfer start id=%s actor=%q target=%q direction=%s sources=%d dest=%q",
		j.ID, j.Actor, j.TargetName, j.Direction, len(j.Sources), j.Destination)

	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				err = errors.New("internal error during transfer")
				log.Printf("remote-transfer panic id=%s: %v", j.ID, r)
			}
		}()
		err = fn(ctx, progress{j})
	}()
	m.finish(j, err)
}

func (m *Jobs) finish(j *Job, err error) {
	now := time.Now().UTC()
	j.mu.Lock()
	j.FinishedAt = &now
	j.CurrentPath = ""
	switch {
	case errors.Is(err, context.Canceled):
		j.Status = JobCancelled
	case err != nil:
		j.Status, j.Error = JobFailed, err.Error()
	case j.FilesFailed > 0:
		j.Status, j.Error = JobFailed, "some files failed"
	default:
		j.Status = JobDone
	}
	s := *j
	j.mu.Unlock()
	log.Printf("remote-transfer end id=%s actor=%q target=%q direction=%s status=%s files=%d skipped=%d failed=%d bytes=%d err=%q",
		s.ID, s.Actor, s.TargetName, s.Direction, s.Status, s.FilesDone, s.FilesSkipped, s.FilesFailed, s.Bytes, s.Error)
}

// evictLocked drops the oldest finished jobs beyond the history limit.
func (m *Jobs) evictLocked() {
	for len(m.order) > maxJobHistory {
		idx := -1
		for i, j := range m.order {
			j.mu.Lock()
			done := j.FinishedAt != nil
			j.mu.Unlock()
			if done {
				idx = i
				break
			}
		}
		if idx < 0 {
			return
		}
		delete(m.byID, m.order[idx].ID)
		m.order = append(m.order[:idx], m.order[idx+1:]...)
	}
}

func (j *Job) snapshot() Job {
	j.mu.Lock()
	defer j.mu.Unlock()
	s := *j
	// Non-nil copies: an empty slice must serialise as [] (not null) for the UI.
	s.Sources = append(make([]string, 0, len(j.Sources)), j.Sources...)
	s.Issues = append(make([]JobIssue, 0, len(j.Issues)), j.Issues...)
	s.mu, s.cancel = nil, nil
	return s
}

// List returns snapshots, newest first.
func (m *Jobs) List() []Job {
	m.mu.Lock()
	jobs := append([]*Job(nil), m.order...)
	m.mu.Unlock()
	out := make([]Job, 0, len(jobs))
	for i := len(jobs) - 1; i >= 0; i-- {
		out = append(out, jobs[i].snapshot())
	}
	return out
}

// Get returns one job snapshot.
func (m *Jobs) Get(id string) (Job, bool) {
	m.mu.Lock()
	j, ok := m.byID[id]
	m.mu.Unlock()
	if !ok {
		return Job{}, false
	}
	return j.snapshot(), true
}

// Cancel stops a queued or running job.
func (m *Jobs) Cancel(id string) bool {
	m.mu.Lock()
	j, ok := m.byID[id]
	m.mu.Unlock()
	if ok {
		j.cancel()
	}
	return ok
}

// RunningForTarget reports whether target has unfinished jobs.
func (m *Jobs) RunningForTarget(id uint) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.order {
		j.mu.Lock()
		busy := j.TargetID == id && j.FinishedAt == nil
		j.mu.Unlock()
		if busy {
			return true
		}
	}
	return false
}
