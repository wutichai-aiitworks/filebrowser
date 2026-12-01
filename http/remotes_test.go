package fbhttp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/asdine/storm/v3"
	"github.com/golang-jwt/jwt/v5"
	"github.com/gorilla/mux"
	"golang.org/x/crypto/ssh"

	"github.com/filebrowser/filebrowser/v2/auth"
	"github.com/filebrowser/filebrowser/v2/remote"
	"github.com/filebrowser/filebrowser/v2/remote/remotetest"
	"github.com/filebrowser/filebrowser/v2/settings"
	"github.com/filebrowser/filebrowser/v2/storage"
	"github.com/filebrowser/filebrowser/v2/storage/bolt"
	"github.com/filebrowser/filebrowser/v2/users"
)

const remotesTestPassword = "Adm1n-Passw0rd!"

type remotesFixture struct {
	t      *testing.T
	router *mux.Router
	root   string
	admin  string // token
	user   string // non-admin token
	st     *storage.Storage
}

func newRemotesFixture(t *testing.T, cfg *remote.Config) *remotesFixture {
	t.Helper()
	root := t.TempDir()
	db, err := storm.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st, err := bolt.NewStorage(db)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := users.HashPwd(remotesTestPassword)
	if err != nil {
		t.Fatal(err)
	}
	adminPerm := users.Permissions{Admin: true, Create: true, Download: true, Modify: true}
	if err := st.Users.Save(&users.User{Username: "admin", Password: hash, Scope: "/", Perm: adminPerm}); err != nil {
		t.Fatal(err)
	}
	userPerm := users.Permissions{Create: true, Download: true}
	if err := st.Users.Save(&users.User{Username: "bob", Password: hash, Scope: "/", Perm: userPerm}); err != nil {
		t.Fatal(err)
	}
	key := []byte("remotes-test-signing-key")
	if err := st.Settings.Save(&settings.Settings{
		Key: key, AuthMethod: auth.MethodJSONAuth, FileMode: 0o640, DirMode: 0o750,
	}); err != nil {
		t.Fatal(err)
	}

	server := &settings.Server{Root: root}
	r := mux.NewRouter()
	api := r.PathPrefix("/api").Subrouter()
	monkey := func(fn handleFunc, prefix string) http.Handler { return handle(fn, prefix, st, server) }
	newRemotesAPIWith(cfg, nil, st).register(api, monkey)

	return &remotesFixture{
		t: t, router: r, root: root,
		admin: signToken(t, adminPerm, key),
		user:  signTokenFor(t, 2, "bob", userPerm, key),
		st:    st,
	}
}

func signTokenFor(t *testing.T, id uint, name string, perm users.Permissions, key []byte) string {
	t.Helper()
	claims := &authToken{
		User: userInfo{ID: id, Username: name, Perm: perm},
		RegisteredClaims: jwt.RegisteredClaims{
			IssuedAt:  jwt.NewNumericDate(time.Now().Add(-time.Minute)),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func (f *remotesFixture) do(token, method, path, body string) (int, map[string]any, []any) {
	f.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("X-Auth", token)
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	var obj map[string]any
	var arr []any
	b := rec.Body.Bytes()
	if len(b) > 0 && b[0] == '[' {
		_ = json.Unmarshal(b, &arr)
	} else {
		_ = json.Unmarshal(b, &obj)
	}
	return rec.Code, obj, arr
}

func enabledConfig(t *testing.T) *remote.Config {
	t.Helper()
	allow, _ := remote.ParseAllowlist("127.0.0.1/32")
	cfg, err := remote.NewConfig(allow, make([]byte, 32), 2)
	if err != nil {
		t.Fatal(err)
	}
	cfg.HealthInterval = 0 // tests drive checks explicitly
	return cfg
}

func TestRemotesDisabledRegistersOnlyStatus(t *testing.T) {
	f := newRemotesFixture(t, remote.Disabled())
	code, obj, _ := f.do(f.admin, "GET", "/api/remotes/status", "")
	if code != 200 || obj["enabled"] != false {
		t.Fatalf("status: %d %v", code, obj)
	}
	if code, _, _ := f.do(f.admin, "GET", "/api/remotes", ""); code != http.StatusNotFound && code != http.StatusMethodNotAllowed {
		t.Fatalf("list should not be routed when disabled, got %d", code)
	}
}

func TestRemotesAdminOnly(t *testing.T) {
	f := newRemotesFixture(t, enabledConfig(t))
	for _, c := range []struct{ m, p string }{
		{"GET", "/api/remotes/status"}, {"GET", "/api/remotes"}, {"POST", "/api/remotes"},
		{"GET", "/api/remotes/jobs"}, {"POST", "/api/remotes/1/push"}, {"POST", "/api/remotes/1/diagnose"},
	} {
		if code, _, _ := f.do(f.user, c.m, c.p, "{}"); code != http.StatusForbidden {
			t.Errorf("%s %s as non-admin: %d, want 403", c.m, c.p, code)
		}
		if code, _, _ := f.do("", c.m, c.p, "{}"); code != http.StatusUnauthorized {
			t.Errorf("%s %s anonymous: %d, want 401", c.m, c.p, code)
		}
	}
}

func TestRemotesEndToEnd(t *testing.T) {
	f := newRemotesFixture(t, enabledConfig(t))
	srv := remotetest.Start(t)
	if err := os.MkdirAll(filepath.Join(f.root, "Projects", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(f.root, "Projects", "a.txt"), []byte("alpha"), 0o644)
	_ = os.WriteFile(filepath.Join(f.root, "Projects", "sub", "b.txt"), []byte("bravo"), 0o644)
	_ = os.MkdirAll(filepath.Join(f.root, "Restore"), 0o755)

	create := `{"name":"backup","host":"127.0.0.1","port":` + strconv.Itoa(srv.Port) +
		`,"username":"backup","authType":"key","generateKey":true,"basePath":"/jail","currentPassword":"%s"}`

	// Re-auth is mandatory.
	if code, _, _ := f.do(f.admin, "POST", "/api/remotes", strings.Replace(create, "%s", "wrong", 1)); code != http.StatusForbidden {
		t.Fatalf("create with wrong password: %d", code)
	}
	code, obj, _ := f.do(f.admin, "POST", "/api/remotes", strings.Replace(create, "%s", remotesTestPassword, 1))
	if code != 200 {
		t.Fatalf("create: %d %v", code, obj)
	}
	id := strconv.Itoa(int(obj["id"].(float64)))
	if obj["hasSecret"] != true || !strings.HasPrefix(obj["publicKey"].(string), "ssh-ed25519 ") || obj["pinned"] != false {
		t.Fatalf("create view: %v", obj)
	}

	// No secret ever leaves the API.
	_, _, list := f.do(f.admin, "GET", "/api/remotes", "")
	raw, _ := json.Marshal(list)
	if strings.Contains(string(raw), "PRIVATE") || strings.Contains(strings.ToLower(string(raw)), "box") {
		t.Fatalf("list leaks secrets: %s", raw)
	}

	// Unpinned: transfers refused.
	if code, _, _ := f.do(f.admin, "POST", "/api/remotes/"+id+"/push", `{"sources":["/Projects"],"destination":"/"}`); code != http.StatusPreconditionFailed {
		t.Fatalf("push before pin: %d", code)
	}

	// Scan + pin.
	code, obj, _ = f.do(f.admin, "POST", "/api/remotes/"+id+"/scan", "")
	if code != 200 || obj["fingerprint"] != remote.Fingerprint(srv.HostKey) {
		t.Fatalf("scan: %d %v", code, obj)
	}
	if srv.AuthAttempts() != 0 {
		t.Fatal("scan offered credentials")
	}
	if code, _, _ := f.do(f.admin, "POST", "/api/remotes/"+id+"/pin",
		`{"fingerprint":"SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA","currentPassword":"`+remotesTestPassword+`"}`); code != http.StatusConflict {
		t.Fatalf("pin of unobserved key: %d", code)
	}
	code, obj, _ = f.do(f.admin, "POST", "/api/remotes/"+id+"/pin",
		`{"fingerprint":"`+remote.Fingerprint(srv.HostKey)+`","currentPassword":"`+remotesTestPassword+`"}`)
	if code != 200 || obj["pinned"] != true {
		t.Fatalf("pin: %d %v", code, obj)
	}

	// Test connection.
	code, obj, _ = f.do(f.admin, "POST", "/api/remotes/"+id+"/test", "")
	if code != 200 || obj["ok"] != true {
		t.Fatalf("test: %d %v", code, obj)
	}

	waitJob := func(jobID string) map[string]any {
		t.Helper()
		for i := 0; i < 300; i++ {
			_, j, _ := f.do(f.admin, "GET", "/api/remotes/jobs/"+jobID, "")
			if s := j["status"]; s != "queued" && s != "running" {
				return j
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("job %s did not finish", jobID)
		return nil
	}

	// Push.
	code, obj, _ = f.do(f.admin, "POST", "/api/remotes/"+id+"/push", `{"sources":["/Projects"],"destination":"/inbox","conflict":"skip"}`)
	if code != 200 {
		t.Fatalf("push: %d %v", code, obj)
	}
	job := waitJob(obj["id"].(string))
	if job["status"] != "done" || job["filesDone"].(float64) != 2 {
		t.Fatalf("push job: %v", job)
	}

	// Browse, including a traversal attempt that must stay inside the jail.
	code, obj, _ = f.do(f.admin, "GET", "/api/remotes/"+id+"/browse?path=/inbox/Projects", "")
	if code != 200 || len(obj["items"].([]any)) != 2 {
		t.Fatalf("browse: %d %v", code, obj)
	}
	code, obj, _ = f.do(f.admin, "GET", "/api/remotes/"+id+"/browse?path=../../inbox", "")
	if code != 200 || obj["path"] != "/inbox" {
		t.Fatalf("traversal browse should be clamped to /inbox: %d %v", code, obj)
	}

	// Pull back (rename policy keeps both copies on the second run).
	for i := 0; i < 2; i++ {
		code, obj, _ = f.do(f.admin, "POST", "/api/remotes/"+id+"/pull", `{"sources":["/inbox/Projects/a.txt"],"destination":"/Restore","conflict":"rename"}`)
		if code != 200 {
			t.Fatalf("pull: %d %v", code, obj)
		}
		if j := waitJob(obj["id"].(string)); j["status"] != "done" {
			t.Fatalf("pull job: %v", j)
		}
	}
	for _, name := range []string{"a.txt", "a (1).txt"} {
		if b, err := os.ReadFile(filepath.Join(f.root, "Restore", name)); err != nil || string(b) != "alpha" {
			t.Fatalf("pulled %s: %q %v", name, b, err)
		}
	}
	if _, err := os.Stat(filepath.Join(f.root, "Projects", "a.txt")); err != nil {
		t.Fatal("copy-only violated")
	}

	// Jobs list.
	if _, _, jobs := f.do(f.admin, "GET", "/api/remotes/jobs", ""); len(jobs) != 3 {
		t.Fatalf("jobs: %d", len(jobs))
	}

	// Changing the endpoint clears the pin.
	upd := `{"name":"backup","host":"127.0.0.1","port":2222,"username":"backup","basePath":"/jail","currentPassword":"` + remotesTestPassword + `"}`
	code, obj, _ = f.do(f.admin, "PUT", "/api/remotes/"+id, upd)
	if code != 200 || obj["pinned"] != false || obj["hasSecret"] != true {
		t.Fatalf("update: %d %v", code, obj)
	}

	// Delete needs re-auth.
	if code, _, _ := f.do(f.admin, "DELETE", "/api/remotes/"+id, `{"currentPassword":"nope"}`); code != http.StatusForbidden {
		t.Fatalf("delete with wrong password: %d", code)
	}
	if code, _, _ := f.do(f.admin, "DELETE", "/api/remotes/"+id, `{"currentPassword":"`+remotesTestPassword+`"}`); code != http.StatusNoContent {
		t.Fatalf("delete: %d", code)
	}
}

func TestRemotesRejectDisallowedDestination(t *testing.T) {
	f := newRemotesFixture(t, enabledConfig(t))
	code, obj, _ := f.do(f.admin, "POST", "/api/remotes",
		`{"name":"meta","host":"169.254.169.254","port":22,"username":"u","authType":"password","password":"p","currentPassword":"`+remotesTestPassword+`"}`)
	if code != 200 {
		t.Fatalf("create: %d %v", code, obj)
	}
	id := strconv.Itoa(int(obj["id"].(float64)))
	if code, obj, _ := f.do(f.admin, "POST", "/api/remotes/"+id+"/scan", ""); code != http.StatusBadGateway || !strings.Contains(obj["error"].(string), "FB_REMOTES_ALLOW") {
		t.Fatalf("scan of disallowed host: %d %v", code, obj)
	}
}

func TestRemoteKeyProfilesAndHealth(t *testing.T) {
	f := newRemotesFixture(t, enabledConfig(t))
	srv := remotetest.Start(t)
	pw := remotesTestPassword

	// Create a key profile (re-auth required, no secrets returned).
	if code, _, _ := f.do(f.admin, "POST", "/api/remotes/keys", `{"name":"backup-key","generate":true,"currentPassword":"bad"}`); code != http.StatusForbidden {
		t.Fatalf("create key with wrong password: %d", code)
	}
	code, key, _ := f.do(f.admin, "POST", "/api/remotes/keys", `{"name":"backup-key","generate":true,"currentPassword":"`+pw+`"}`)
	if code != 200 || !strings.HasPrefix(key["publicKey"].(string), "ssh-ed25519 ") || !strings.HasPrefix(key["fingerprint"].(string), "SHA256:") {
		t.Fatalf("create key: %d %v", code, key)
	}
	keyID := strconv.Itoa(int(key["id"].(float64)))
	if code, _, _ := f.do(f.admin, "POST", "/api/remotes/keys", `{"name":"backup-key","generate":true,"currentPassword":"`+pw+`"}`); code != http.StatusConflict {
		t.Fatalf("duplicate key name: %d", code)
	}
	_, _, keys := f.do(f.admin, "GET", "/api/remotes/keys", "")
	raw, _ := json.Marshal(keys)
	if len(keys) != 1 || strings.Contains(string(raw), "PRIVATE") || strings.Contains(strings.ToLower(string(raw)), "box") {
		t.Fatalf("list keys leaks or wrong: %s", raw)
	}

	// The test server only trusts this profile's key.
	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(key["publicKey"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	srv.Authorized.Store(&pub)

	// Server referencing the profile; an unknown profile is rejected.
	body := func(profile string) string {
		return `{"name":"vault","host":"127.0.0.1","port":` + strconv.Itoa(srv.Port) +
			`,"username":"backup","authType":"profile","keyProfileId":` + profile + `,"basePath":"/v","currentPassword":"` + pw + `"}`
	}
	if code, _, _ := f.do(f.admin, "POST", "/api/remotes", body("404")); code != http.StatusBadRequest {
		t.Fatalf("server with unknown profile: %d", code)
	}
	code, tg, _ := f.do(f.admin, "POST", "/api/remotes", body(keyID))
	if code != 200 || tg["authType"] != "profile" || tg["publicKey"] != "" {
		t.Fatalf("create profile server: %d %v", code, tg)
	}
	id := strconv.Itoa(int(tg["id"].(float64)))

	// Health before pinning: unverified, never contacted.
	_, h, _ := f.do(f.admin, "GET", "/api/remotes/health", "")
	if items := h["items"].([]any); len(items) != 1 || items[0].(map[string]any)["state"] != "unverified" {
		t.Fatalf("health before pin: %v", h)
	}

	f.do(f.admin, "POST", "/api/remotes/"+id+"/pin", `{"fingerprint":"`+remote.Fingerprint(srv.HostKey)+`","currentPassword":"`+pw+`"}`)
	_, h, _ = f.do(f.admin, "POST", "/api/remotes/health", "")
	item := h["items"].([]any)[0].(map[string]any)
	if item["state"] != "ok" || item["checkedAt"] == nil {
		t.Fatalf("health after pin: %v", item)
	}

	// The profile reports which servers use it, and cannot be deleted while used.
	_, _, keys = f.do(f.admin, "GET", "/api/remotes/keys", "")
	if used := keys[0].(map[string]any)["usedBy"].([]any); len(used) != 1 {
		t.Fatalf("usedBy: %v", keys[0])
	}
	if code, obj, _ := f.do(f.admin, "DELETE", "/api/remotes/keys/"+keyID, `{"currentPassword":"`+pw+`"}`); code != http.StatusConflict || !strings.Contains(obj["error"].(string), "vault") {
		t.Fatalf("delete used key: %d %v", code, obj)
	}

	// Rotation: new fingerprint; the server still trusts the old key → auth state.
	code, rot, _ := f.do(f.admin, "PUT", "/api/remotes/keys/"+keyID, `{"name":"backup-key-2026","generate":true,"currentPassword":"`+pw+`"}`)
	if code != 200 || rot["fingerprint"] == key["fingerprint"] || rot["name"] != "backup-key-2026" {
		t.Fatalf("rotate: %d %v", code, rot)
	}
	_, h, _ = f.do(f.admin, "POST", "/api/remotes/health", "")
	if st := h["items"].([]any)[0].(map[string]any)["state"]; st != "auth" {
		t.Fatalf("after rotation without installing new key: %v", st)
	}

	// Switch the server to a password, then the key can be deleted.
	upd := `{"name":"vault","host":"127.0.0.1","port":` + strconv.Itoa(srv.Port) + `,"username":"backup","authType":"password","password":"x","basePath":"/v","currentPassword":"` + pw + `"}`
	if code, obj, _ := f.do(f.admin, "PUT", "/api/remotes/"+id, upd); code != 200 || obj["keyProfileId"].(float64) != 0 {
		t.Fatalf("switch to password: %d %v", code, obj)
	}
	if code, _, _ := f.do(f.admin, "DELETE", "/api/remotes/keys/"+keyID, `{"currentPassword":"`+pw+`"}`); code != http.StatusNoContent {
		t.Fatalf("delete unused key: %d", code)
	}
}

func TestRemoteDiagnoseRecordsHealth(t *testing.T) {
	f := newRemotesFixture(t, enabledConfig(t))
	srv := remotetest.Start(t)
	pw := remotesTestPassword
	_, key, _ := f.do(f.admin, "POST", "/api/remotes/keys", `{"name":"k","generate":true,"currentPassword":"`+pw+`"}`)
	keyID := strconv.Itoa(int(key["id"].(float64)))
	_, tg, _ := f.do(f.admin, "POST", "/api/remotes", `{"name":"s","host":"127.0.0.1","port":`+strconv.Itoa(srv.Port)+
		`,"username":"u","authType":"profile","keyProfileId":`+keyID+`,"basePath":"/","currentPassword":"`+pw+`"}`)
	id := strconv.Itoa(int(tg["id"].(float64)))

	// Unpinned: stops after the handshake, reports the fingerprint.
	code, d, _ := f.do(f.admin, "POST", "/api/remotes/"+id+"/diagnose", "")
	steps := d["steps"].([]any)
	if code != 200 || len(steps) != 6 || steps[2].(map[string]any)["status"] != "warn" || steps[3].(map[string]any)["status"] != "skipped" {
		t.Fatalf("unpinned diagnose: %d %v", code, d)
	}
	if !strings.Contains(steps[2].(map[string]any)["detail"].(string), remote.Fingerprint(srv.HostKey)) {
		t.Fatalf("handshake step should show the fingerprint: %v", steps[2])
	}

	f.do(f.admin, "POST", "/api/remotes/"+id+"/pin", `{"fingerprint":"`+remote.Fingerprint(srv.HostKey)+`","currentPassword":"`+pw+`"}`)
	_, d, _ = f.do(f.admin, "POST", "/api/remotes/"+id+"/diagnose", "")
	if d["health"].(map[string]any)["state"] != "ok" {
		t.Fatalf("pinned diagnose: %v", d)
	}
	// The result is visible to the Connectivity view without another probe.
	_, h, _ := f.do(f.admin, "GET", "/api/remotes/health", "")
	if st := h["items"].([]any)[0].(map[string]any)["state"]; st != "ok" {
		t.Fatalf("health after diagnose: %v", st)
	}
}

func TestRemoteFileManagerAPI(t *testing.T) {
	f := newRemotesFixture(t, enabledConfig(t))
	srv := remotetest.Start(t)
	pw := remotesTestPassword
	_, key, _ := f.do(f.admin, "POST", "/api/remotes/keys", `{"name":"fm","generate":true,"currentPassword":"`+pw+`"}`)
	keyID := strconv.Itoa(int(key["id"].(float64)))
	_, tg, _ := f.do(f.admin, "POST", "/api/remotes", `{"name":"fm","host":"127.0.0.1","port":`+strconv.Itoa(srv.Port)+
		`,"username":"u","authType":"profile","keyProfileId":`+keyID+`,"basePath":"/","currentPassword":"`+pw+`"}`)
	id := strconv.Itoa(int(tg["id"].(float64)))
	base := "/api/remotes/" + id + "/fs"

	// Unpinned servers are refused; non-admins are refused.
	if code, _, _ := f.do(f.admin, "GET", base+"?path=/", ""); code != http.StatusPreconditionFailed {
		t.Fatalf("unpinned fs: %d", code)
	}
	f.do(f.admin, "POST", "/api/remotes/"+id+"/pin", `{"fingerprint":"`+remote.Fingerprint(srv.HostKey)+`","currentPassword":"`+pw+`"}`)
	if code, _, _ := f.do(f.user, "GET", base+"?path=/", ""); code != http.StatusForbidden {
		t.Fatalf("non-admin fs: %d", code)
	}

	if code, o, _ := f.do(f.admin, "POST", base+"/mkdir", `{"path":"/proj"}`); code != 200 || o["isDir"] != true {
		t.Fatalf("mkdir: %d %v", code, o)
	}
	if code, _, _ := f.do(f.admin, "POST", base+"/file", `{"path":"/proj/app.py"}`); code != 200 {
		t.Fatalf("create: %d", code)
	}
	if code, _, _ := f.do(f.admin, "POST", base+"/file", `{"path":"/proj/app.py"}`); code != http.StatusConflict {
		t.Fatalf("create existing: %d", code)
	}

	_, rd, _ := f.do(f.admin, "GET", base+"/content?path=/proj/app.py", "")
	etag := rd["entry"].(map[string]any)["etag"].(string)
	code, saved, _ := f.do(f.admin, "PUT", base+"/content", `{"path":"/proj/app.py","content":"print(1)\n","etag":"`+etag+`"}`)
	if code != 200 {
		t.Fatalf("save: %d %v", code, saved)
	}
	if code, _, _ := f.do(f.admin, "PUT", base+"/content", `{"path":"/proj/app.py","content":"x","etag":"`+etag+`"}`); code != http.StatusPreconditionFailed {
		t.Fatalf("stale save should be 412, got %d", code)
	}

	// Raw download streams the file as an attachment.
	req := httptest.NewRequest("GET", base+"?path=/proj/app.py&raw=1", nil)
	req.Header.Set("X-Auth", f.admin)
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Body.String() != "print(1)\n" || !strings.Contains(rec.Header().Get("Content-Disposition"), "app.py") {
		t.Fatalf("download: %d %q %v", rec.Code, rec.Body.String(), rec.Header())
	}

	// Multipart upload.
	body := "--B\r\nContent-Disposition: form-data; name=\"file\"; filename=\"notes.txt\"\r\nContent-Type: text/plain\r\n\r\nhello\r\n--B--\r\n"
	req = httptest.NewRequest("POST", base+"/upload?dir=/proj", strings.NewReader(body))
	req.Header.Set("X-Auth", f.admin)
	req.Header.Set("Content-Type", "multipart/form-data; boundary=B")
	rec = httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body.String())
	}

	_, ls, _ := f.do(f.admin, "GET", base+"?path=/proj", "")
	if items := ls["items"].([]any); len(items) != 2 {
		t.Fatalf("list: %v", ls)
	}

	if code, _, _ := f.do(f.admin, "PATCH", base+"/rename", `{"from":"/proj/notes.txt","to":"/proj/app.py"}`); code != http.StatusConflict {
		t.Fatalf("rename onto existing: %d", code)
	}
	if code, _, _ := f.do(f.admin, "PATCH", base+"/rename", `{"from":"/proj/notes.txt","to":"/proj/README.md"}`); code != 200 {
		t.Fatalf("rename: %d", code)
	}

	if code, _, _ := f.do(f.admin, "DELETE", base, `{"path":"/proj"}`); code != http.StatusBadRequest {
		t.Fatalf("delete without confirm: %d", code)
	}
	if code, _, _ := f.do(f.admin, "DELETE", base, `{"path":"/","confirm":true}`); code != http.StatusBadRequest {
		t.Fatalf("delete base: %d", code)
	}
	if code, o, _ := f.do(f.admin, "DELETE", base, `{"path":"/proj","confirm":true}`); code != 200 || o["deleted"].(float64) != 3 {
		t.Fatalf("delete: %d %v", code, o)
	}
}
