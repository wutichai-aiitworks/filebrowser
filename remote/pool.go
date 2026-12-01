package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/pkg/sftp"
)

// The pool holds any backend's connection (SFTP session or Drive client).

const poolIdle = 2 * time.Minute

// Pool keeps one authenticated SFTP session per target for interactive file
// management, so browsing does not pay an SSH handshake per request.
//
// A cached session is reused only while the target and its credential are
// unchanged: the fingerprint covers host, port, user, pinned host key, auth
// type, sealed secret and key-profile rotation. Anything else reconnects
// through Config.Connect, so pinning, the allowlist and auth rules are never
// bypassed.
type Pool struct {
	cfg  *Config
	mu   sync.Mutex
	byID map[uint]*pooled
	stop chan struct{}
}

type pooled struct {
	sess     Conn
	cancel   context.CancelFunc
	version  string
	lastUsed time.Time
}

// NewPool creates a pool and starts its idle reaper.
func NewPool(cfg *Config) *Pool {
	p := &Pool{cfg: cfg, byID: map[uint]*pooled{}, stop: make(chan struct{})}
	go p.reap()
	return p
}

func sessionVersion(t *Target, kp *KeyProfile) string {
	v := fmt.Sprintf("%s|%s|%d|%s|%s|%s|%s|%s|%x", t.Kind, t.Host, t.Port, t.Username, t.HostKey, t.AuthType, t.DriveRoot, t.Subject, t.SecretBox)
	if kp != nil {
		v += fmt.Sprintf("|%d|%d", kp.ID, kp.RotatedAt.UnixNano())
	}
	return v
}

func (p *Pool) get(ctx context.Context, t *Target, kp *KeyProfile) (Tree, error) {
	ver := sessionVersion(t, kp)
	p.mu.Lock()
	if e, ok := p.byID[t.ID]; ok {
		if e.version == ver {
			e.lastUsed = time.Now()
			c := e.sess.Tree()
			p.mu.Unlock()
			return c, nil
		}
		delete(p.byID, t.ID)
		go closePooled(e)
	}
	p.mu.Unlock()

	// The session outlives this request, so it is bound to a pool-owned
	// context; the request context only bounds the connection attempt.
	sctx, cancel := context.WithCancel(context.Background())
	type res struct {
		s   Conn
		err error
	}
	ch := make(chan res, 1)
	go func() {
		s, err := p.cfg.Open(sctx, t, kp)
		ch <- res{s, err}
	}()
	var r res
	select {
	case r = <-ch:
	case <-ctx.Done():
		cancel()
		return nil, ctx.Err()
	}
	if r.err != nil {
		cancel()
		return nil, r.err
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if e, ok := p.byID[t.ID]; ok && e.version == ver { // lost a race: keep the first
		go func() { _ = r.s.Close(); cancel() }()
		e.lastUsed = time.Now()
		return e.sess.Tree(), nil
	}
	p.byID[t.ID] = &pooled{sess: r.s, cancel: cancel, version: ver, lastUsed: time.Now()}
	return r.s.Tree(), nil
}

// Do runs fn with a pooled connection's tree. If the cached connection turns out to
// be dead, it is replaced and fn is retried once.
func (p *Pool) Do(ctx context.Context, t *Target, kp *KeyProfile, fn func(Tree) error) error {
	for attempt := 0; ; attempt++ {
		c, err := p.get(ctx, t, kp)
		if err != nil {
			return err
		}
		err = fn(c)
		if attempt == 0 && connectionLost(err) {
			p.Evict(t.ID)
			continue
		}
		return err
	}
}

func connectionLost(err error) bool {
	if err == nil {
		return false
	}
	var ne net.Error
	return errors.Is(err, sftp.ErrSSHFxConnectionLost) || errors.Is(err, io.EOF) ||
		errors.Is(err, net.ErrClosed) || (errors.As(err, &ne) && !ne.Timeout())
}

// Evict closes and forgets the session for a target (after it is updated,
// deleted, re-pinned or re-keyed).
func (p *Pool) Evict(id uint) {
	p.mu.Lock()
	e, ok := p.byID[id]
	delete(p.byID, id)
	p.mu.Unlock()
	if ok {
		go closePooled(e)
	}
}

// EvictAll closes every session (e.g. after a key-profile rotation).
func (p *Pool) EvictAll() {
	p.mu.Lock()
	old := p.byID
	p.byID = map[uint]*pooled{}
	p.mu.Unlock()
	for _, e := range old {
		go closePooled(e)
	}
}

func closePooled(e *pooled) {
	_ = e.sess.Close()
	e.cancel()
}

func (p *Pool) reap() {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-p.stop:
			return
		case <-t.C:
		}
		p.mu.Lock()
		for id, e := range p.byID {
			if time.Since(e.lastUsed) > poolIdle {
				delete(p.byID, id)
				go closePooled(e)
			}
		}
		p.mu.Unlock()
	}
}

// Close shuts the pool down (tests).
func (p *Pool) Close() {
	close(p.stop)
	p.EvictAll()
}

// Size reports how many sessions are cached (tests).
func (p *Pool) Size() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.byID)
}
