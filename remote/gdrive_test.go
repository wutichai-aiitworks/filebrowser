package remote

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/afero"
)

// ───────────────────────── fake Drive ─────────────────────────

type fakeFile struct {
	dfile
	parents []string
	trashed bool
	content []byte
}

type fakeDrive struct {
	t        *testing.T
	mu       sync.Mutex
	files    map[string]*fakeFile
	sessions map[string]*fakeSession
	seq      int
	tokens   int
	failNext int // fail the next N chunk PUTs with 503 after storing half
	srv      *httptest.Server
}

type fakeSession struct {
	fileID string // "" = create
	meta   driveMeta
	data   []byte
}

const fakeRoot = "rootFolder0001"

func newFakeDrive(t *testing.T) *fakeDrive {
	f := &fakeDrive{t: t, files: map[string]*fakeFile{}, sessions: map[string]*fakeSession{}}
	f.files[fakeRoot] = &fakeFile{dfile: dfile{ID: fakeRoot, Name: "Team", MimeType: driveFolderMime}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeDrive) add(parent, name, mimeType string, content []byte, created time.Time) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	id := fmt.Sprintf("file%010d", f.seq)
	f.files[id] = &fakeFile{
		dfile:   dfile{ID: id, Name: name, MimeType: mimeType, Size: int64(len(content)), CreatedTime: created, ModifiedTime: created},
		parents: []string{parent}, content: content,
	}
	return id
}

func (f *fakeDrive) byName(parent, name string) *fakeFile {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range f.files {
		if x.Name == name && !x.trashed && len(x.parents) > 0 && x.parents[0] == parent {
			return x
		}
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func driveErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]any{"message": msg, "errors": []map[string]string{{"reason": "x"}}}})
}

var parentQ = regexp.MustCompile(`^'([A-Za-z0-9_-]+)' in parents and trashed = false$`)

func (f *fakeDrive) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := r.URL.Path
	if p == "/token" {
		if err := r.ParseForm(); err != nil || r.Form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" || r.Form.Get("assertion") == "" {
			writeJSON(w, 400, map[string]string{"error": "invalid_grant", "error_description": "bad assertion"})
			return
		}
		f.tokens++
		writeJSON(w, 200, map[string]any{"access_token": "tok", "token_type": "Bearer", "expires_in": 3600})
		return
	}
	if r.Header.Get("Authorization") != "Bearer tok" {
		driveErr(w, 401, "no token")
		return
	}
	switch {
	case p == "/drive/v3/files" && r.Method == http.MethodGet:
		m := parentQ.FindStringSubmatch(r.URL.Query().Get("q"))
		if m == nil {
			driveErr(w, 400, "bad q")
			return
		}
		out := []dfile{}
		for _, x := range f.files {
			if !x.trashed && len(x.parents) > 0 && x.parents[0] == m[1] {
				out = append(out, x.dfile)
			}
		}
		writeJSON(w, 200, map[string]any{"files": out})
	case p == "/drive/v3/files" && r.Method == http.MethodPost:
		var meta driveMeta
		_ = json.NewDecoder(r.Body).Decode(&meta)
		f.seq++
		id := fmt.Sprintf("file%010d", f.seq)
		now := time.Now().UTC()
		f.files[id] = &fakeFile{dfile: dfile{ID: id, Name: meta.Name, MimeType: meta.MimeType, CreatedTime: now, ModifiedTime: now}, parents: meta.Parents}
		writeJSON(w, 200, f.files[id].dfile)
	case strings.HasPrefix(p, "/drive/v3/files/"):
		rest := strings.TrimPrefix(p, "/drive/v3/files/")
		id, export := strings.CutSuffix(rest, "/export")
		x, ok := f.files[id]
		if !ok || x.trashed {
			driveErr(w, 404, "File not found: "+id)
			return
		}
		switch {
		case export:
			_, _ = w.Write([]byte("EXPORT:" + r.URL.Query().Get("mimeType")))
		case r.Method == http.MethodGet && r.URL.Query().Get("alt") == "media":
			_, _ = w.Write(x.content)
		case r.Method == http.MethodGet:
			writeJSON(w, 200, map[string]any{"id": x.ID, "name": x.Name, "mimeType": x.MimeType, "capabilities": map[string]bool{"canAddChildren": true}})
		case r.Method == http.MethodPatch:
			var meta driveMeta
			_ = json.NewDecoder(r.Body).Decode(&meta)
			if meta.Trashed {
				x.trashed = true
			}
			if meta.Name != "" {
				x.Name = meta.Name
			}
			if add := r.URL.Query().Get("addParents"); add != "" {
				x.parents = []string{add}
			}
			writeJSON(w, 200, map[string]string{"id": x.ID})
		}
	case strings.HasPrefix(p, "/upload/drive/v3/files") && r.URL.Query().Get("uploadType") == "resumable":
		var meta driveMeta
		_ = json.NewDecoder(r.Body).Decode(&meta)
		f.seq++
		sid := fmt.Sprintf("s%d", f.seq)
		f.sessions[sid] = &fakeSession{fileID: strings.TrimPrefix(strings.TrimPrefix(p, "/upload/drive/v3/files"), "/"), meta: meta}
		w.Header().Set("Location", f.srv.URL+"/session/"+sid)
		w.WriteHeader(200)
	case strings.HasPrefix(p, "/session/"):
		s, ok := f.sessions[strings.TrimPrefix(p, "/session/")]
		if !ok {
			driveErr(w, 404, "no session")
			return
		}
		if r.Method == http.MethodDelete {
			delete(f.sessions, strings.TrimPrefix(p, "/session/"))
			w.WriteHeader(204)
			return
		}
		f.chunk(w, r, s)
	default:
		driveErr(w, 404, "no route "+p)
	}
}

// chunk implements the resumable PUT semantics, including status queries.
func (f *fakeDrive) chunk(w http.ResponseWriter, r *http.Request, s *fakeSession) {
	cr := r.Header.Get("Content-Range")
	body, _ := io.ReadAll(r.Body)
	spec, total, _ := strings.Cut(strings.TrimPrefix(cr, "bytes "), "/")
	if spec != "*" {
		a, _, _ := strings.Cut(spec, "-")
		start, _ := strconv.Atoi(a)
		if start != len(s.data) {
			f.t.Errorf("chunk starts at %d but session holds %d", start, len(s.data))
		}
		if f.failNext > 0 {
			f.failNext--
			s.data = append(s.data, body[:len(body)/2]...) // partial receipt
			driveErr(w, 503, "backend error")
			return
		}
		s.data = append(s.data, body...)
	}
	if total == "*" || strconv.Itoa(len(s.data)) != total {
		if len(s.data) > 0 {
			w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", len(s.data)-1))
		}
		w.WriteHeader(http.StatusPermanentRedirect)
		return
	}
	now := time.Now().UTC()
	if s.fileID != "" {
		x := f.files[s.fileID]
		x.content, x.Size, x.ModifiedTime = s.data, int64(len(s.data)), now
		writeJSON(w, 200, x.dfile)
		return
	}
	f.seq++
	id := fmt.Sprintf("file%010d", f.seq)
	f.files[id] = &fakeFile{dfile: dfile{ID: id, Name: s.meta.Name, MimeType: "application/octet-stream", Size: int64(len(s.data)), CreatedTime: now, ModifiedTime: now}, parents: s.meta.Parents, content: s.data}
	writeJSON(w, 200, f.files[id].dfile)
}

// ───────────────────────── harness ─────────────────────────

func testServiceAccount(t *testing.T, tokenURI string) []byte {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(k)
	b, _ := json.Marshal(map[string]string{
		"type": "service_account", "project_id": "p", "private_key_id": "kid",
		"private_key":  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
		"client_email": "fb@p.iam.gserviceaccount.com", "token_uri": tokenURI,
	})
	return b
}

func driveHarness(t *testing.T) (*fakeDrive, *Config, *Target, *driveTree) {
	t.Helper()
	fd := newFakeDrive(t)
	allow, _ := ParseAllowlist("10.0.0.0/8")
	key := bytes.Repeat([]byte{7}, 32)
	cfg, err := NewConfig(allow, key, 2)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(fd.srv.URL)
	cfg.Drive = true
	cfg.drive = &driveEndpoints{
		API: fd.srv.URL + "/drive/v3", Upload: fd.srv.URL + "/upload/drive/v3", Token: fd.srv.URL + "/token",
		hosts: []string{u.Host}, allowHTTP: true,
	}
	tg := &Target{ID: 1, Name: "drive", Kind: KindDrive, DriveRoot: fakeRoot}
	if err := tg.Normalize(); err != nil {
		t.Fatal(err)
	}
	// token_uri points somewhere hostile: it must be ignored.
	if err := cfg.ApplyCredentials(tg, Credentials{ServiceAccount: testServiceAccount(t, "https://evil.example/token")}); err != nil {
		t.Fatal(err)
	}
	conn, err := cfg.Open(context.Background(), tg, nil)
	if err != nil {
		t.Fatal(err)
	}
	return fd, cfg, tg, conn.Tree().(*driveTree)
}

// ───────────────────────── tests ─────────────────────────

func TestParseServiceAccount(t *testing.T) {
	good := testServiceAccount(t, "")
	if _, err := ParseServiceAccount(good); err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{
		"empty":    nil,
		"not json": []byte("nope"),
		"type":     bytes.Replace(good, []byte(`"service_account"`), []byte(`"authorized_user"`), 1),
		"email":    bytes.Replace(good, []byte("iam.gserviceaccount.com"), []byte("evil.com"), 1),
		"huge":     bytes.Repeat([]byte("a"), maxServiceKey+1),
	} {
		if _, err := ParseServiceAccount(b); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: want ErrInvalid, got %v", name, err)
		}
	}
}

func TestDriveTargetNormalize(t *testing.T) {
	tg := &Target{Name: "d", Kind: KindDrive, DriveRoot: "abc", Host: "x"}
	if err := tg.Normalize(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("short root accepted: %v", err)
	}
	tg = &Target{Name: "d", Kind: KindDrive, DriveRoot: "0AbCdEfGhIjK' or '1'='1"}
	if err := tg.Normalize(); !errors.Is(err, ErrInvalid) {
		t.Fatal("query-injection root accepted")
	}
	tg = &Target{Name: "d", Kind: KindDrive, DriveRoot: "0AbCdEfGhIjKlMnOp", Host: "h", Port: 22, HostKey: "SHA256:x", Subject: " Ops@Example.com "}
	if err := tg.Normalize(); err != nil {
		t.Fatal(err)
	}
	if tg.Host != "" || tg.HostKey != "" || tg.AuthType != AuthServiceAccount || tg.Subject != "ops@example.com" || tg.BasePath != "/" {
		t.Fatalf("not normalised: %+v", tg)
	}
	if tg.Ready() {
		t.Fatal("ready without a key")
	}
}

func TestDriveDisplayNames(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	items := []*dfile{
		{ID: "bbbbbbbb2", Name: "report.txt", CreatedTime: t0.Add(time.Hour)},
		{ID: "aaaaaaaa1", Name: "report.txt", CreatedTime: t0},
		{ID: "cccccccc3", Name: "Budget", MimeType: "application/vnd.google-apps.spreadsheet"},
		{ID: "dddddddd4", Name: "a/b", MimeType: "text/plain"},
		{ID: "eeeeeeee5", Name: "..", MimeType: "text/plain"},
		{ID: "ffffffff6", Name: "Form", MimeType: "application/vnd.google-apps.form"},
	}
	assignDisplayNames(items)
	want := map[string]string{
		"aaaaaaaa1": "report.txt", "bbbbbbbb2": "report (~bbbbbb).txt", "cccccccc3": "Budget.xlsx",
		"dddddddd4": "a_b", "eeeeeeee5": "_..", "ffffffff6": "Form",
	}
	for _, f := range items {
		if f.display != want[f.ID] {
			t.Errorf("%s: got %q want %q", f.ID, f.display, want[f.ID])
		}
	}
	if m := (driveInfo{items[5]}).Mode(); m&fs.ModeIrregular == 0 {
		t.Error("non-exportable native must be irregular")
	}
}

func TestDriveFSRoundTrip(t *testing.T) {
	fd, _, tg, tree := driveHarness(t)
	f := FS{T: tree, Base: tg.BasePath}

	if _, err := f.Mkdir("/docs"); err != nil {
		t.Fatal(err)
	}
	e, err := f.WriteText("/docs/a.txt", []byte("hello"), "", false)
	if err != nil {
		t.Fatal(err)
	}
	data, got, err := f.ReadText("/docs/a.txt")
	if err != nil || string(data) != "hello" {
		t.Fatalf("read back %q %v", data, err)
	}
	if got.ETag != e.ETag {
		t.Fatalf("etag drift %s vs %s", got.ETag, e.ETag)
	}
	// Stale etag → conflict; force overwrites in place (same Drive ID).
	id := fd.byName(fd.byName(fakeRoot, "docs").ID, "a.txt").ID
	if _, err := f.WriteText("/docs/a.txt", []byte("x"), "stale", false); !errors.Is(err, ErrConflict) {
		t.Fatalf("want conflict, got %v", err)
	}
	if _, err := f.WriteText("/docs/a.txt", []byte("v2"), "", true); err != nil {
		t.Fatal(err)
	}
	if x := fd.byName(fd.byName(fakeRoot, "docs").ID, "a.txt"); x.ID != id || string(x.content) != "v2" {
		t.Fatalf("overwrite created a new file or lost data: %+v", x)
	}

	if _, err := f.CreateFile("/docs/a.txt"); !errors.Is(err, ErrExists) {
		t.Fatalf("create over existing: %v", err)
	}
	if _, err := f.Rename("/docs/a.txt", "/b.txt", false); err != nil {
		t.Fatal(err)
	}
	items, _, _, err := f.List("/")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || !items[0].IsDir || items[1].Name != "b.txt" {
		t.Fatalf("listing after move: %+v", items)
	}
	n, err := f.Delete("/docs")
	if err != nil || n != 1 {
		t.Fatalf("delete: %d %v", n, err)
	}
	if fd.files[fd.byName(fakeRoot, "b.txt").ID].trashed {
		t.Fatal("wrong file trashed")
	}
	if _, err := f.Delete("/"); !errors.Is(err, ErrInvalid) {
		t.Fatal("deleting the base must be refused")
	}
	if _, _, _, err := f.List("/../.."); err != nil {
		t.Fatalf("jail should clamp to root: %v", err)
	}
}

func TestDriveNativeAndShortcut(t *testing.T) {
	fd, _, tg, tree := driveHarness(t)
	f := FS{T: tree, Base: tg.BasePath}
	fd.add(fakeRoot, "Budget", "application/vnd.google-apps.spreadsheet", nil, time.Now())
	dir := fd.add(fakeRoot, "dir", driveFolderMime, nil, time.Now())
	fd.add(dir, "x.txt", "text/plain", []byte("x"), time.Now())
	fd.add(fakeRoot, "link", driveShortcut, nil, time.Now())

	items, _, _, err := f.List("/")
	if err != nil {
		t.Fatal(err)
	}
	var budget *Entry
	for i := range items {
		if items[i].Name == "Budget.xlsx" {
			budget = &items[i]
		}
	}
	if budget == nil || budget.Export != "xlsx" {
		t.Fatalf("native sheet not exported in listing: %+v", items)
	}
	rc, _, err := f.OpenRead("/Budget.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if !strings.Contains(string(b), "spreadsheetml") {
		t.Fatalf("export used wrong format: %s", b)
	}
	if _, err := f.WriteText("/Budget.xlsx", []byte("x"), "", true); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("writing over a native doc: %v", err)
	}
	// Renaming a native keeps its Drive name extension-free.
	if _, err := f.Rename("/Budget.xlsx", "/Plan.xlsx", false); err != nil {
		t.Fatal(err)
	}
	if fd.byName(fakeRoot, "Plan") == nil {
		t.Fatal("native renamed with extension")
	}
	if _, _, err := f.OpenRead("/link"); !errors.Is(err, ErrIsSymlink) {
		t.Fatalf("shortcut followed: %v", err)
	}
	if _, err := tree.Lstat("/link/anything"); !errors.Is(err, ErrInvalid) && !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("traversed a shortcut: %v", err)
	}
}

func TestDriveResumableUpload(t *testing.T) {
	old := driveChunk
	driveChunk = 256 << 10
	t.Cleanup(func() { driveChunk = old })
	fd, _, _, tree := driveHarness(t)

	payload := bytes.Repeat([]byte("0123456789abcdef"), (3*driveChunk+1000)/16)
	fd.failNext = 1 // the first chunk half-arrives and 503s; must resume
	if err := tree.Put("/big.bin", bytes.NewReader(payload), -1, false, time.Time{}); err != nil {
		t.Fatal(err)
	}
	x := fd.byName(fakeRoot, "big.bin")
	if x == nil || !bytes.Equal(x.content, payload) {
		t.Fatalf("upload corrupted: got %d bytes want %d", len(x.content), len(payload))
	}
	// Exactly one chunk boundary: last-chunk detection by peek.
	exact := bytes.Repeat([]byte{1}, driveChunk)
	if err := tree.Put("/exact.bin", bytes.NewReader(exact), -1, false, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if x := fd.byName(fakeRoot, "exact.bin"); x == nil || len(x.content) != driveChunk {
		t.Fatal("chunk-aligned upload wrong")
	}
	// Empty file.
	if err := tree.Put("/empty", bytes.NewReader(nil), -1, false, time.Time{}); err != nil {
		t.Fatal(err)
	}
	// Over the limit: nothing is created.
	if err := tree.Put("/toolarge.bin", bytes.NewReader(payload), int64(driveChunk), false, time.Time{}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("limit: %v", err)
	}
	if fd.byName(fakeRoot, "toolarge.bin") != nil {
		t.Fatal("over-limit upload left a file behind")
	}
	if err := tree.Put("/big.bin", bytes.NewReader([]byte("x")), -1, false, time.Time{}); !errors.Is(err, ErrExists) {
		t.Fatalf("no-replace put: %v", err)
	}
}

func TestDrivePushPull(t *testing.T) {
	_, _, tg, tree := driveHarness(t)
	local := newLocal(t)
	writeLocal(t, local, "/proj/a.txt", "A")
	writeLocal(t, local, "/proj/sub/b.txt", "B")
	rec := &recorder{}
	if err := Push(context.Background(), tree, tg.BasePath, local, []string{"/proj"}, "/inbox", ConflictSkip, rec); err != nil {
		t.Fatal(err)
	}
	if rec.done.Load() != 2 || rec.failed.Load() != 0 {
		t.Fatalf("push: done=%d issues=%v", rec.done.Load(), rec.issues)
	}
	if err := local.Fs.MkdirAll("/restore", 0o755); err != nil {
		t.Fatal(err)
	}
	rec2 := &recorder{}
	if err := Pull(context.Background(), tree, tg.BasePath, local, []string{"/inbox/proj"}, "/restore", ConflictSkip, rec2); err != nil {
		t.Fatal(err)
	}
	if rec2.done.Load() != 2 {
		t.Fatalf("pull: done=%d issues=%v", rec2.done.Load(), rec2.issues)
	}
	if got := readLocal(t, local, "/restore/proj/sub/b.txt"); got != "B" {
		t.Fatalf("pulled %q", got)
	}
}

func TestDriveHostGuard(t *testing.T) {
	g := hostGuard{hosts: googleEndpoints.hosts}
	for raw, want := range map[string]bool{
		"https://www.googleapis.com/drive/v3/files":   true,
		"https://doc-0s.googleusercontent.com/x":      true,
		"http://www.googleapis.com/drive/v3/files":    false,
		"https://evil.example/token":                  false,
		"https://googleusercontent.com.evil.example/": false,
		"https://www.googleapis.com.evil.example/":    false,
	} {
		u, _ := url.Parse(raw)
		if g.allowed(u) != want {
			t.Errorf("%s: allowed=%t", raw, !want)
		}
	}
}

func TestDriveDiagnoseAndHealth(t *testing.T) {
	_, cfg, tg, _ := driveHarness(t)
	d := cfg.Diagnose(context.Background(), tg, nil)
	names := []string{}
	for _, s := range d.Steps {
		names = append(names, s.Name+":"+string(s.Status))
	}
	// The fake root is a plain folder without a subject: write is a warning.
	want := "credential:ok token:ok root:ok basepath:ok write:warn"
	if strings.Join(names, " ") != want {
		t.Fatalf("steps = %v", names)
	}
	if d.Health.State != HealthOK && d.Health.State != HealthSlow {
		t.Fatalf("health %s", d.Health.State)
	}
	cfg.Drive = false
	if _, err := cfg.Open(context.Background(), tg, nil); !errors.Is(err, ErrDriveDisabled) {
		t.Fatalf("disabled: %v", err)
	}
}

func newLocal(t *testing.T) *Local {
	t.Helper()
	return &Local{Fs: afero.NewBasePathFs(afero.NewOsFs(), t.TempDir()), Check: func(string) bool { return true }, FileMode: 0o644, DirMode: 0o755}
}

func writeLocal(t *testing.T, l *Local, p, content string) {
	t.Helper()
	if err := l.Fs.MkdirAll(path.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := afero.WriteFile(l.Fs, p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readLocal(t *testing.T, l *Local, p string) string {
	t.Helper()
	b, err := afero.ReadFile(l.Fs, p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
