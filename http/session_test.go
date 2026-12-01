package fbhttp

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"

	fbAuth "github.com/filebrowser/filebrowser/v2/auth"
	"github.com/filebrowser/filebrowser/v2/settings"
	"github.com/filebrowser/filebrowser/v2/storage"
	"github.com/filebrowser/filebrowser/v2/users"
)

const sessionTestPassword = "correct horse battery staple"

// loginStorage is a storage with JSON auth and one user, "alice", whose
// password is sessionTestPassword.
func loginStorage(t *testing.T) (*storage.Storage, *users.User) {
	t.Helper()
	key := []byte("test-signing-key")
	st := scopedUserStorage(t, t.TempDir(), users.Permissions{}, key)
	if err := st.Settings.Save(&settings.Settings{Key: key, AuthMethod: fbAuth.MethodJSONAuth, MinimumPasswordLength: 8}); err != nil {
		t.Fatal(err)
	}
	if err := st.Auth.Save(&fbAuth.JSONAuth{}); err != nil {
		t.Fatal(err)
	}
	hash, err := users.ValidateAndHashPwd(sessionTestPassword, 8)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Users.Save(&users.User{Username: "alice", Password: hash, Perm: users.Permissions{Download: true}}); err != nil {
		t.Fatal(err)
	}
	u, err := st.Users.Get("", false, "alice")
	if err != nil {
		t.Fatal(err)
	}
	return st, u
}

func doLogin(t *testing.T, st *storage.Storage, username, password string) *httptest.ResponseRecorder {
	t.Helper()
	body := `{"username":"` + username + `","password":"` + password + `"}`
	req, _ := http.NewRequest(http.MethodPost, "/api/login", strings.NewReader(body))
	rec := httptest.NewRecorder()
	handle(loginHandler(time.Hour), "", st, &settings.Server{}).ServeHTTP(rec, req)
	return rec
}

func mustLogin(t *testing.T, st *storage.Storage) string {
	t.Helper()
	rec := doLogin(t, st, "alice", sessionTestPassword)
	if rec.Code != http.StatusOK {
		t.Fatalf("login status = %d", rec.Code)
	}
	return rec.Body.String()
}

// tokenWorks reports whether an authenticated endpoint accepts token.
func tokenWorks(t *testing.T, st *storage.Storage, token string) bool {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, "/api/renew", http.NoBody)
	req.Header.Set("X-Auth", token)
	rec := httptest.NewRecorder()
	handle(renewHandler(time.Hour), "", st, &settings.Server{}).ServeHTTP(rec, req)
	return rec.Code == http.StatusOK
}

func logoutReq(t *testing.T, st *storage.Storage, token, query string) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, "/api/logout"+query, http.NoBody)
	req.URL.RawQuery = strings.TrimPrefix(query, "?")
	req.Header.Set("X-Auth", token)
	rec := httptest.NewRecorder()
	handle(logoutHandler, "", st, &settings.Server{}).ServeHTTP(rec, req)
	return rec.Code
}

func TestLogoutRevokesOnlyThatToken(t *testing.T) {
	st, _ := loginStorage(t)
	laptop, phone := mustLogin(t, st), mustLogin(t, st)

	if code := logoutReq(t, st, laptop, ""); code != http.StatusNoContent {
		t.Fatalf("logout status = %d", code)
	}
	if tokenWorks(t, st, laptop) {
		t.Error("token still works after logout")
	}
	if !tokenWorks(t, st, phone) {
		t.Error("logout ended another session")
	}
}

func TestLogoutEverywhereRevokesAllTokens(t *testing.T) {
	st, _ := loginStorage(t)
	laptop, phone := mustLogin(t, st), mustLogin(t, st)

	if code := logoutReq(t, st, laptop, "?everywhere=true"); code != http.StatusNoContent {
		t.Fatalf("logout status = %d", code)
	}
	if tokenWorks(t, st, laptop) || tokenWorks(t, st, phone) {
		t.Error("a session survived sign out everywhere")
	}
	if !tokenWorks(t, st, mustLogin(t, st)) {
		t.Error("cannot sign in again after sign out everywhere")
	}
}

func TestPasswordChangeRevokesSessions(t *testing.T) {
	st, alice := loginStorage(t)
	other := mustLogin(t, st)
	current := mustLogin(t, st)

	body := `{"what":"user","which":["password"],"current_password":"` + sessionTestPassword +
		`","data":{"id":` + uidStr(alice.ID) + `,"password":"a brand new passphrase"}}`
	req, _ := http.NewRequest(http.MethodPut, "/api/users/"+uidStr(alice.ID), strings.NewReader(body))
	req.Header.Set("X-Auth", current)
	rec := httptest.NewRecorder()
	router := mux.NewRouter()
	router.Handle("/api/users/{id:[0-9]+}", handle(userPutHandler, "", st, &settings.Server{}))
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("password change status = %d body %q", rec.Code, rec.Body.String())
	}

	if tokenWorks(t, st, other) || tokenWorks(t, st, current) {
		t.Error("a token issued before the password change still works")
	}
	rotated := rec.Header().Get("X-Auth-Token")
	if rotated == "" || !tokenWorks(t, st, rotated) {
		t.Error("the user who changed the password did not get a working fresh token")
	}
}

// A full update ("all") carries the whole user from the client. An omitted or
// stale sessionEpoch must not reset the stored one and revive old tokens.
func TestFullUserUpdateKeepsSessionEpoch(t *testing.T) {
	st, alice := loginStorage(t)
	if err := st.Users.RevokeSessions(alice.ID); err != nil {
		t.Fatal(err)
	}
	before, _ := st.Users.Get("", false, alice.ID)

	stale := *before
	stale.SessionEpoch = 0
	stale.Locale = "fr"
	if err := st.Users.Update(&stale); err != nil {
		t.Fatal(err)
	}
	if err := st.Users.Update(&stale, "SessionEpoch"); err != nil {
		t.Fatal(err)
	}
	after, _ := st.Users.Get("", false, alice.ID)
	if after.SessionEpoch != before.SessionEpoch {
		t.Fatalf("SessionEpoch changed from %d to %d by a client update", before.SessionEpoch, after.SessionEpoch)
	}
	if after.Locale != "fr" {
		t.Fatal("the rest of the update was not applied")
	}
}

func TestDeletedUserTokenRejected(t *testing.T) {
	st, alice := loginStorage(t)
	token := mustLogin(t, st)
	if err := st.Users.Delete(alice.ID); err != nil {
		t.Fatal(err)
	}
	if tokenWorks(t, st, token) {
		t.Fatal("token of a deleted user still works")
	}
}

func TestLoginThrottle(t *testing.T) {
	st, _ := loginStorage(t)
	t.Cleanup(func() { loginLimiter = newLoginThrottle(time.Now) })
	now := time.Now()
	loginLimiter = newLoginThrottle(func() time.Time { return now })

	for i := range loginFreeAttempts {
		if rec := doLogin(t, st, "alice", "wrong"); rec.Code != http.StatusForbidden {
			t.Fatalf("attempt %d: status = %d, want 403", i+1, rec.Code)
		}
	}
	// Locked: even the right password is refused, case variants included.
	rec := doLogin(t, st, "ALICE", sessionTestPassword)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429 after %d failures", rec.Code, loginFreeAttempts)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Error("429 without Retry-After")
	}

	now = now.Add(loginBaseDelay + time.Second)
	if rec := doLogin(t, st, "alice", "wrong"); rec.Code != http.StatusForbidden {
		t.Fatalf("after the delay: status = %d, want 403", rec.Code)
	}
	// That failure doubled the delay.
	now = now.Add(loginBaseDelay + time.Second)
	if rec := doLogin(t, st, "alice", sessionTestPassword); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("delay did not grow: status = %d", rec.Code)
	}
	now = now.Add(loginBaseDelay)
	if rec := doLogin(t, st, "alice", sessionTestPassword); rec.Code != http.StatusOK {
		t.Fatalf("correct password after the delay: status = %d", rec.Code)
	}
	// Success cleared the count.
	if rec := doLogin(t, st, "alice", "wrong"); rec.Code != http.StatusForbidden {
		t.Fatalf("count not cleared by success: status = %d", rec.Code)
	}

	// Unknown names are throttled the same way, so 429 does not reveal
	// which accounts exist.
	for range loginFreeAttempts {
		doLogin(t, st, "nobody", "x")
	}
	if rec := doLogin(t, st, "nobody", "x"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("unknown user: status = %d, want 429", rec.Code)
	}
}

func TestLoginThrottleDelayIsCapped(t *testing.T) {
	now := time.Now()
	th := newLoginThrottle(func() time.Time { return now })
	for range 100 {
		th.fail("x")
	}
	if wait := th.retryAfter("x"); wait > loginMaxDelay || wait <= 0 {
		t.Fatalf("retryAfter = %s, want (0, %s]", wait, loginMaxDelay)
	}
	now = now.Add(loginMaxDelay + loginWindow + time.Second)
	if th.retryAfter("x") != 0 {
		t.Fatal("still blocked long after the window")
	}
}

func TestSecurityHeaders(t *testing.T) {
	h := securityHeaders(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	req.Header.Set("X-Forwarded-Proto", "https")
	h.ServeHTTP(rec, req)
	for name, want := range map[string]string{
		"X-Frame-Options":           "SAMEORIGIN",
		"X-Content-Type-Options":    "nosniff",
		"Referrer-Policy":           "same-origin",
		"Strict-Transport-Security": "max-age=31536000",
	} {
		if got := rec.Header().Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'self'") {
		t.Errorf("CSP lacks frame-ancestors: %q", csp)
	}

	plain := httptest.NewRecorder()
	h.ServeHTTP(plain, httptest.NewRequest(http.MethodGet, "/", http.NoBody))
	if plain.Header().Get("Strict-Transport-Security") != "" {
		t.Error("HSTS sent over plain HTTP")
	}
}

func uidStr(id uint) string { return strconv.FormatUint(uint64(id), 10) }
