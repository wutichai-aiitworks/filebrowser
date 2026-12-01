package fbhttp

import (
	"strings"
	"sync"
	"time"
)

// Login throttling: after loginFreeAttempts consecutive failures for a
// username, further attempts for it are refused (429) for a delay that
// doubles with each failure, from loginBaseDelay up to loginMaxDelay. A
// success clears the count, and failures are forgotten after loginWindow
// without one.
//
// It is keyed by username, not by client address. The client address is not
// trustworthy here (realip honours X-Forwarded-For, which a client can set),
// and behind a reverse proxy every client shares one RemoteAddr, so a per-IP
// lock would either be trivially bypassed or lock out everyone at once.
// Per-address limits belong at the edge (gateway, Cloudflare). Unknown
// usernames are throttled exactly like real ones, so the 429 reveals nothing
// about which accounts exist.
const (
	loginFreeAttempts = 5
	loginBaseDelay    = 30 * time.Second
	loginMaxDelay     = 15 * time.Minute
	loginWindow       = time.Hour
	loginMaxTracked   = 10000
)

var loginLimiter = newLoginThrottle(time.Now)

type loginThrottle struct {
	mu      sync.Mutex
	now     func() time.Time
	entries map[string]*loginEntry
}

type loginEntry struct {
	failures     int
	lastFailure  time.Time
	blockedUntil time.Time
}

func newLoginThrottle(now func() time.Time) *loginThrottle {
	return &loginThrottle{now: now, entries: map[string]*loginEntry{}}
}

func loginKey(username string) string {
	return strings.ToLower(strings.TrimSpace(username))
}

// retryAfter reports how long the username must wait before another attempt,
// or 0 when it may try now.
func (t *loginThrottle) retryAfter(username string) time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.entries[loginKey(username)]
	if !ok {
		return 0
	}
	if wait := e.blockedUntil.Sub(t.now()); wait > 0 {
		return wait
	}
	return 0
}

func (t *loginThrottle) fail(username string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	key := loginKey(username)
	e, ok := t.entries[key]
	if !ok {
		if len(t.entries) >= loginMaxTracked {
			t.sweep(now)
		}
		if len(t.entries) >= loginMaxTracked {
			// Spraying more names than we track: stop adding new ones rather
			// than evicting, which would reset the counts of names under attack.
			return
		}
		e = &loginEntry{}
		t.entries[key] = e
	}
	if now.Sub(e.lastFailure) > loginWindow {
		e.failures = 0
	}
	e.failures++
	e.lastFailure = now
	if e.failures >= loginFreeAttempts {
		delay := loginMaxDelay
		if shift := e.failures - loginFreeAttempts; shift < 6 {
			delay = min(loginBaseDelay<<shift, loginMaxDelay)
		}
		e.blockedUntil = now.Add(delay)
	}
}

func (t *loginThrottle) succeed(username string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.entries, loginKey(username))
}

// sweep drops entries that are neither blocked nor recent. Caller holds mu.
func (t *loginThrottle) sweep(now time.Time) {
	for k, e := range t.entries {
		if now.After(e.blockedUntil) && now.Sub(e.lastFailure) > loginWindow {
			delete(t.entries, k)
		}
	}
}
