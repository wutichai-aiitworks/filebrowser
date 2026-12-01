package fbhttp

import (
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"sync"
	"time"
)

// revokedTokens holds the IDs (jti) of tokens signed out before they expired.
// An entry is kept only until its token would have expired anyway.
//
// It lives in memory: filebrowser is a single instance (the Bolt database is
// exclusively locked). After a restart a signed-out token is valid again until
// it expires; "sign out everywhere" and password changes use the persisted
// SessionEpoch instead and survive restarts.
var revokedTokens = &tokenDenylist{byID: map[string]time.Time{}}

type tokenDenylist struct {
	mu   sync.Mutex
	byID map[string]time.Time
}

func (l *tokenDenylist) revoke(id string, expires time.Time) {
	if id == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	for k, exp := range l.byID {
		if now.After(exp) {
			delete(l.byID, k)
		}
	}
	l.byID[id] = expires
}

func (l *tokenDenylist) revoked(id string) bool {
	if id == "" {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	exp, ok := l.byID[id]
	return ok && time.Now().Before(exp)
}

func newTokenID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// logoutHandler ends the caller's session server-side, so the token stops
// working even if it was copied. With ?everywhere=true it signs the user out
// of every session on every device.
var logoutHandler = withUser(func(w http.ResponseWriter, r *http.Request, d *data) (int, error) {
	if r.Method != http.MethodPost {
		return http.StatusMethodNotAllowed, nil
	}
	if r.URL.Query().Get("everywhere") == "true" {
		if err := d.store.Users.RevokeSessions(d.user.ID); err != nil {
			return http.StatusInternalServerError, err
		}
	}
	if tk := tokenFromContext(r); tk != nil && tk.ExpiresAt != nil {
		revokedTokens.revoke(tk.ID, tk.ExpiresAt.Time)
	}
	http.SetCookie(w, &http.Cookie{Name: "auth", Value: "", Path: "/", MaxAge: -1, SameSite: http.SameSiteStrictMode})
	return http.StatusNoContent, nil
})

func tokenExpirationFrom(d *data) time.Duration {
	return d.server.GetTokenExpirationTime(DefaultTokenExpirationTime)
}
