package remote

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"sync"
	"time"
)

// HealthState classifies the last probe of a target.
type HealthState string

const (
	HealthOK         HealthState = "ok"
	HealthSlow       HealthState = "slow"
	HealthDown       HealthState = "down"
	HealthAuth       HealthState = "auth"       // reached the server, credential rejected or missing
	HealthHostKey    HealthState = "hostkey"    // host key differs from the pin
	HealthBlocked    HealthState = "blocked"    // destination outside FB_REMOTES_ALLOW
	HealthUnverified HealthState = "unverified" // no pinned host key: not probed
	HealthPending    HealthState = "pending"    // not checked yet
)

const (
	slowThreshold   = 750 * time.Millisecond
	probeTimeout    = 15 * time.Second
	probeParallel   = 4
	defaultInterval = 60 * time.Second
)

// Health is the latest probe result for one target.
type Health struct {
	TargetID       uint        `json:"targetId"`
	State          HealthState `json:"state"`
	LatencyMs      int64       `json:"latencyMs"`
	BasePathExists bool        `json:"basePathExists"`
	Error          string      `json:"error,omitempty"`
	CheckedAt      *time.Time  `json:"checkedAt,omitempty"`
}

// Loader returns the current targets and key profiles (by ID).
type Loader func() ([]*Target, map[uint]*KeyProfile, error)

// Monitor periodically probes every target and keeps the latest result.
// Unpinned targets are never contacted; their state is HealthUnverified.
type Monitor struct {
	cfg      *Config
	load     Loader
	interval time.Duration

	mu      sync.RWMutex
	results map[uint]Health
	kick    chan struct{}
}

// NewMonitor builds a monitor; interval <= 0 disables the background loop
// (on-demand checks still work).
func NewMonitor(cfg *Config, load Loader, interval time.Duration) *Monitor {
	return &Monitor{cfg: cfg, load: load, interval: interval, results: map[uint]Health{}, kick: make(chan struct{}, 1)}
}

// Interval reports the background probe interval (0 = disabled).
func (m *Monitor) Interval() time.Duration { return m.interval }

// Start runs the background loop until ctx ends.
func (m *Monitor) Start(ctx context.Context) {
	if m.interval <= 0 || !m.cfg.Enabled {
		return
	}
	go func() {
		t := time.NewTicker(m.interval)
		defer t.Stop()
		m.CheckAll(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			case <-m.kick:
			}
			m.CheckAll(ctx)
		}
	}()
}

// Kick requests an immediate background sweep (non-blocking).
func (m *Monitor) Kick() {
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

// Snapshot returns results for every current target, in target order.
func (m *Monitor) Snapshot(targets []*Target) []Health {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Health, 0, len(targets))
	for _, t := range targets {
		h, ok := m.results[t.ID]
		switch {
		case t.HostKey == "" && !(ok && reachabilityFailure(h.State)):
			// Unpinned: report "unverified" unless a check proved it cannot
			// even be reached, which is the more useful thing to show.
			h = Health{TargetID: t.ID, State: HealthUnverified}
		case !ok:
			h = Health{TargetID: t.ID, State: HealthPending}
		}
		out = append(out, h)
	}
	return out
}

// Forget drops the stored result for a deleted or re-keyed target.
func (m *Monitor) Forget(id uint) {
	m.mu.Lock()
	delete(m.results, id)
	m.mu.Unlock()
}

// CheckAll probes every target with bounded parallelism.
func (m *Monitor) CheckAll(ctx context.Context) {
	targets, profiles, err := m.load()
	if err != nil {
		return
	}
	sem := make(chan struct{}, probeParallel)
	var wg sync.WaitGroup
	live := map[uint]bool{}
	for _, t := range targets {
		live[t.ID] = true
		t := t
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			m.Check(ctx, t, profiles[t.KeyProfileID])
		}()
	}
	wg.Wait()
	m.mu.Lock()
	for id := range m.results {
		if !live[id] {
			delete(m.results, id)
		}
	}
	m.mu.Unlock()
}

// Check probes one target now and stores the result.
func (m *Monitor) Check(ctx context.Context, t *Target, kp *KeyProfile) Health {
	h := m.probe(ctx, t, kp)
	if h.State != HealthUnverified {
		m.mu.Lock()
		m.results[t.ID] = h
		m.mu.Unlock()
	}
	return h
}

func (m *Monitor) probe(ctx context.Context, t *Target, kp *KeyProfile) Health {
	h := Health{TargetID: t.ID}
	if !t.Ready() {
		h.State = HealthUnverified
		return h
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	start := time.Now()
	sess, err := m.cfg.Open(ctx, t, kp)
	h.LatencyMs = time.Since(start).Milliseconds()
	now := time.Now().UTC()
	h.CheckedAt = &now
	if err != nil {
		h.State, h.Error = classify(err), err.Error()
		return h
	}
	defer sess.Close()
	if fi, err := sess.Tree().Stat(t.BasePath); err == nil && fi.IsDir() {
		h.BasePathExists = true
	}
	h.State = HealthOK
	if time.Duration(h.LatencyMs)*time.Millisecond > slowThreshold {
		h.State = HealthSlow
	}
	return h
}

// reachabilityFailure reports states detectable without authenticating.
func reachabilityFailure(s HealthState) bool { return s == HealthDown || s == HealthBlocked }

func classify(err error) HealthState {
	switch {
	case errors.Is(err, ErrHostKeyMismatch):
		return HealthHostKey
	case errors.Is(err, ErrNotAllowed), errors.Is(err, ErrDriveDisabled):
		return HealthBlocked
	case errors.Is(err, ErrNoProfile), errors.Is(err, ErrNoCredential), errors.Is(err, ErrUnseal),
		errors.Is(err, ErrDriveAuth), errors.Is(err, fs.ErrPermission),
		strings.Contains(err.Error(), "unable to authenticate"):
		return HealthAuth
	default:
		return HealthDown
	}
}
