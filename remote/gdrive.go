package remote

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/jwt"
)

// Google Drive targets. A target is a folder or shared drive (DriveRoot) that
// a service account has been given access to; the admin uploads the
// service-account JSON key, which is sealed like every other secret.
//
// Drive is ID-addressed and allows duplicate names, so driveTree presents it
// as a path-addressed Tree:
//
//   - names are sanitised ("/" → "_") and duplicates in one folder are made
//     unique deterministically: the oldest keeps its name, later ones become
//     "name (~abc123).ext" using their ID prefix. Lookup uses the same rule.
//   - native Google Docs/Sheets/Slides are listed with their export
//     extension ("Budget" → "Budget.xlsx"), are exported on read and are
//     read-only. Other native types (Forms, Sites, …) are irregular files:
//     listed, never read.
//   - shortcuts are reported as symlinks, so the jail refuses to follow them.
//   - uploads use Drive's resumable protocol: the file only appears when the
//     final chunk lands, which gives Put its atomicity for free.
//   - deletes move items to Drive's trash (recoverable for 30 days).

const (
	driveScope       = "https://www.googleapis.com/auth/drive"
	driveFolderMime  = "application/vnd.google-apps.folder"
	driveShortcut    = "application/vnd.google-apps.shortcut"
	driveNativeMime  = "application/vnd.google-apps."
	driveListTTL     = 15 * time.Second
	driveMaxChildren = 20000
	driveOpTimeout   = 60 * time.Second
	driveMaxRetries  = 4
	maxServiceKey    = 16 << 10
	driveFileFields  = "id,name,mimeType,size,modifiedTime,createdTime,md5Checksum,shortcutDetails/targetId"
)

// driveChunk is the resumable-upload chunk size: a multiple of 256 KiB, as
// Drive requires. A variable only so tests can exercise multi-chunk uploads.
var driveChunk = 8 << 20

var (
	// ErrDriveDisabled means Drive targets are not enabled by the operator.
	ErrDriveDisabled = errors.New("remote: Google Drive targets are disabled (set FB_REMOTES_GDRIVE=true)")
	// ErrDriveAuth means Google rejected the service account (bad or revoked
	// key, or domain-wide delegation not granted for the subject).
	ErrDriveAuth = errors.New("remote: Google rejected the service-account credentials")
	// ErrReadOnly refuses writing over a native Google document.
	ErrReadOnly = errors.New("remote: Google Docs, Sheets and Slides are read-only here; save under a different name")
)

// driveEndpoints are the only hosts a Drive target ever talks to. Tests
// replace them with an httptest server.
type driveEndpoints struct {
	API, Upload, Token string
	hosts              []string // exact hosts, or ".suffix" entries
	allowHTTP          bool
}

var googleEndpoints = &driveEndpoints{
	API:    "https://www.googleapis.com/drive/v3",
	Upload: "https://www.googleapis.com/upload/drive/v3",
	// The token URL is fixed here and never taken from the key file's
	// token_uri: a crafted key must not be able to send signed assertions
	// (or anything else) to a host of its choosing.
	Token: "https://oauth2.googleapis.com/token",
	hosts: []string{"www.googleapis.com", "oauth2.googleapis.com", ".googleusercontent.com"},
}

func (c *Config) driveEP() *driveEndpoints {
	if c.drive != nil {
		return c.drive
	}
	return googleEndpoints
}

// native export formats: Google type suffix → extension and MIME type.
var driveExports = map[string]struct{ ext, mime string }{
	"document":     {"docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
	"spreadsheet":  {"xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"},
	"presentation": {"pptx", "application/vnd.openxmlformats-officedocument.presentationml.presentation"},
	"drawing":      {"png", "image/png"},
}

// ───────────────────────── service account ─────────────────────────

// ServiceAccount is the subset of a Google service-account key we use.
type ServiceAccount struct {
	Type         string `json:"type"`
	ProjectID    string `json:"project_id"`
	ClientEmail  string `json:"client_email"`
	PrivateKeyID string `json:"private_key_id"`
	PrivateKey   string `json:"private_key"`
}

// ParseServiceAccount validates a service-account JSON key.
func ParseServiceAccount(b []byte) (*ServiceAccount, error) {
	if len(b) == 0 || len(b) > maxServiceKey {
		return nil, invalid("the service-account key must be a JSON file under 16 KB")
	}
	var sa ServiceAccount
	if err := json.Unmarshal(b, &sa); err != nil {
		return nil, invalid("the service-account key is not valid JSON")
	}
	if sa.Type != "service_account" {
		return nil, invalid("this is not a service-account key (type must be \"service_account\")")
	}
	sa.ClientEmail = strings.TrimSpace(sa.ClientEmail)
	if !strings.HasSuffix(sa.ClientEmail, ".gserviceaccount.com") || strings.ContainsAny(sa.ClientEmail, " <>") {
		return nil, invalid("client_email is not a service-account address")
	}
	block, _ := pem.Decode([]byte(sa.PrivateKey))
	if block == nil {
		return nil, invalid("private_key is not PEM")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		k1, err1 := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err1 != nil {
			return nil, invalid("private_key cannot be parsed")
		}
		key = k1
	}
	if _, ok := key.(*rsa.PrivateKey); !ok {
		return nil, invalid("private_key must be an RSA key")
	}
	return &sa, nil
}

// ───────────────────────── HTTP plumbing ─────────────────────────

// hostGuard refuses any request (including redirects) to a host outside the
// Drive endpoint list, so a compromised response can't steer the client.
type hostGuard struct {
	next      http.RoundTripper
	hosts     []string
	allowHTTP bool
}

func (g hostGuard) allowed(u *url.URL) bool {
	if u.Scheme != "https" && !(g.allowHTTP && u.Scheme == "http") {
		return false
	}
	h := strings.ToLower(u.Host)
	for _, a := range g.hosts {
		if h == a || (strings.HasPrefix(a, ".") && strings.HasSuffix(h, a)) {
			return true
		}
	}
	return false
}

func (g hostGuard) RoundTrip(r *http.Request) (*http.Response, error) {
	if !g.allowed(r.URL) {
		return nil, fmt.Errorf("%w: %s is not a Google Drive endpoint", ErrNotAllowed, r.URL.Host)
	}
	return g.next.RoundTrip(r)
}

func (ep *driveEndpoints) baseClient() *http.Client {
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConnsPerHost:   4,
		ForceAttemptHTTP2:     true,
	}
	return &http.Client{
		Transport: hostGuard{next: tr, hosts: ep.hosts, allowHTTP: ep.allowHTTP},
		// Only downloads may follow redirects; a 308 on an upload session
		// is protocol ("resume incomplete"), not a redirect.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.Method != http.MethodGet || len(via) >= 5 {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
}

// driveError is a non-2xx answer from the Drive API.
type driveError struct {
	Status  int
	Reason  string
	Message string
}

func (e *driveError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = http.StatusText(e.Status)
	}
	return fmt.Sprintf("drive: %s (HTTP %d)", msg, e.Status)
}

func (e *driveError) Unwrap() error {
	switch {
	case e.Status == http.StatusNotFound:
		return fs.ErrNotExist
	case e.Status == http.StatusUnauthorized:
		return ErrDriveAuth
	case e.Status == http.StatusForbidden && !e.rateLimited():
		return fs.ErrPermission
	}
	return nil
}

func (e *driveError) rateLimited() bool {
	return e.Status == http.StatusTooManyRequests ||
		(e.Status == http.StatusForbidden && (e.Reason == "userRateLimitExceeded" || e.Reason == "rateLimitExceeded"))
}

func readDriveError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var env struct {
		Error struct {
			Message string `json:"message"`
			Errors  []struct {
				Reason string `json:"reason"`
			} `json:"errors"`
		} `json:"error"`
	}
	de := &driveError{Status: resp.StatusCode}
	if json.Unmarshal(body, &env) == nil {
		de.Message = env.Error.Message
		if len(env.Error.Errors) > 0 {
			de.Reason = env.Error.Errors[0].Reason
		}
	}
	return de
}

// tokenError maps OAuth token failures to ErrDriveAuth with Google's reason.
func tokenError(err error) error {
	var re *oauth2.RetrieveError
	if errors.As(err, &re) {
		reason := re.ErrorDescription
		if reason == "" {
			reason = re.ErrorCode
		}
		return fmt.Errorf("%w: %s", ErrDriveAuth, reason)
	}
	return err
}

// ───────────────────────── files ─────────────────────────

type dfile struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	MimeType        string    `json:"mimeType"`
	Size            int64     `json:"size,string,omitempty"`
	ModifiedTime    time.Time `json:"modifiedTime"`
	CreatedTime     time.Time `json:"createdTime"`
	MD5             string    `json:"md5Checksum,omitempty"`
	DriveID         string    `json:"driveId,omitempty"`
	ShortcutDetails *struct {
		TargetID string `json:"targetId"`
	} `json:"shortcutDetails,omitempty"`

	display string // unique, sanitised name inside its folder
}

func (f *dfile) isFolder() bool   { return f.MimeType == driveFolderMime }
func (f *dfile) isShortcut() bool { return f.MimeType == driveShortcut }
func (f *dfile) isNative() bool {
	return strings.HasPrefix(f.MimeType, driveNativeMime) && !f.isFolder() && !f.isShortcut()
}

func (f *dfile) export() (ext, mimeType string, ok bool) {
	if !f.isNative() {
		return "", "", false
	}
	x, ok := driveExports[strings.TrimPrefix(f.MimeType, driveNativeMime)]
	return x.ext, x.mime, ok
}

// ExportFormat implements the exporter interface FS uses for Entry.Export.
func (f *dfile) ExportFormat() string {
	ext, _, _ := f.export()
	return ext
}

// driveInfo adapts a dfile to os.FileInfo.
type driveInfo struct{ f *dfile }

func (i driveInfo) Name() string       { return i.f.display }
func (i driveInfo) Size() int64        { return i.f.Size }
func (i driveInfo) ModTime() time.Time { return i.f.ModifiedTime }
func (i driveInfo) IsDir() bool        { return i.f.isFolder() }
func (i driveInfo) Sys() any           { return i.f }
func (i driveInfo) Mode() os.FileMode {
	switch {
	case i.f.isFolder():
		return os.ModeDir | 0o755
	case i.f.isShortcut():
		return os.ModeSymlink | 0o777
	case i.f.isNative():
		if _, _, ok := i.f.export(); ok {
			return 0o444
		}
		return os.ModeIrregular | 0o444
	}
	return 0o644
}

// sanitizeName makes a Drive name usable as one path component.
func sanitizeName(n string) string {
	n = strings.Map(func(r rune) rune {
		switch {
		case r == '/' || r == '\\':
			return '_'
		case unicode.IsControl(r):
			return -1
		}
		return r
	}, n)
	if n == "" || n == "." || n == ".." {
		n = "_" + n
	}
	return n
}

// assignDisplayNames gives every item in one folder a unique path component.
// The rule must be deterministic: lookups recompute it on every listing.
func assignDisplayNames(items []*dfile) {
	byName := map[string][]*dfile{}
	for _, f := range items {
		n := sanitizeName(f.Name)
		if ext, _, ok := f.export(); ok && !strings.HasSuffix(strings.ToLower(n), "."+ext) {
			n += "." + ext
		}
		f.display = n
		byName[n] = append(byName[n], f)
	}
	for n, group := range byName {
		if len(group) < 2 {
			continue
		}
		sort.Slice(group, func(i, j int) bool {
			if !group[i].CreatedTime.Equal(group[j].CreatedTime) {
				return group[i].CreatedTime.Before(group[j].CreatedTime)
			}
			return group[i].ID < group[j].ID
		})
		ext := path.Ext(n)
		stem := strings.TrimSuffix(n, ext)
		if stem == "" {
			stem, ext = n, ""
		}
		for _, f := range group[1:] {
			f.display = fmt.Sprintf("%s (~%s)%s", stem, f.ID[:min(6, len(f.ID))], ext)
		}
	}
}

// ───────────────────────── connection ─────────────────────────

type driveConn struct{ t *driveTree }

func (c *driveConn) Tree() Tree   { return c.t }
func (c *driveConn) Close() error { return nil }

// ConnectDrive authenticates the target's service account and resolves its
// root folder. The returned connection is bound to ctx.
func (c *Config) ConnectDrive(ctx context.Context, t *Target) (Conn, error) {
	if !c.Enabled {
		return nil, ErrDisabled
	}
	if !c.Drive {
		return nil, ErrDriveDisabled
	}
	tree, err := c.newDriveTree(ctx, t)
	if err != nil {
		return nil, err
	}
	if err := tree.loadRoot(); err != nil {
		return nil, err
	}
	return &driveConn{t: tree}, nil
}

// newDriveTree builds an authenticated client without contacting Google.
func (c *Config) newDriveTree(ctx context.Context, t *Target) (*driveTree, error) {
	if c.sealer == nil {
		return nil, ErrDisabled
	}
	raw, err := c.sealer.Open(t.ID, fieldSecret, t.SecretBox)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, ErrNoCredential
	}
	sa, err := ParseServiceAccount(raw)
	if err != nil {
		return nil, err
	}
	ep := c.driveEP()
	base := ep.baseClient()
	jc := &jwt.Config{
		Email:        sa.ClientEmail,
		PrivateKey:   []byte(sa.PrivateKey),
		PrivateKeyID: sa.PrivateKeyID,
		Scopes:       []string{driveScope},
		TokenURL:     ep.Token,
		Subject:      t.Subject,
	}
	tctx := context.WithValue(ctx, oauth2.HTTPClient, base)
	ts := oauth2.ReuseTokenSource(nil, jc.TokenSource(tctx))
	hc := &http.Client{
		Transport:     &oauth2.Transport{Source: ts, Base: base.Transport},
		CheckRedirect: base.CheckRedirect,
	}
	return &driveTree{
		ctx: ctx, hc: hc, ts: ts, ep: ep, rootID: t.DriveRoot, email: sa.ClientEmail,
		cache: map[string]dirCache{},
	}, nil
}

type dirCache struct {
	at    time.Time
	items []*dfile
}

// driveTree implements Tree over the Drive v3 REST API.
type driveTree struct {
	ctx    context.Context
	hc     *http.Client
	ts     oauth2.TokenSource
	ep     *driveEndpoints
	rootID string
	email  string

	root      *dfile
	canWrite  bool // root.capabilities.canAddChildren
	sharedDrv bool

	mu    sync.Mutex
	cache map[string]dirCache
}

var (
	_ Tree        = (*driveTree)(nil)
	_ TreeRemover = (*driveTree)(nil)
)

// token fetches (or reuses) an access token; used by diagnostics.
func (d *driveTree) token() error {
	_, err := d.ts.Token()
	return tokenError(err)
}

func (d *driveTree) opCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(d.ctx, driveOpTimeout)
}

// call performs one JSON API request with retry on rate limits and, for
// idempotent methods, server errors. out may be nil.
func (d *driveTree) call(method, u string, body any, out any) error {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return err
		}
	}
	idempotent := method == http.MethodGet || method == http.MethodPatch
	for attempt := 0; ; attempt++ {
		ctx, cancel := d.opCtx()
		var rd io.Reader
		if payload != nil {
			rd = bytes.NewReader(payload)
		}
		req, err := http.NewRequestWithContext(ctx, method, u, rd)
		if err != nil {
			cancel()
			return err
		}
		if payload != nil {
			req.Header.Set("Content-Type", "application/json; charset=utf-8")
		}
		resp, err := d.hc.Do(req)
		if err != nil {
			cancel()
			return tokenError(err)
		}
		if resp.StatusCode/100 == 2 {
			if out != nil {
				err = json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(out)
			}
			resp.Body.Close()
			cancel()
			return err
		}
		derr := readDriveError(resp).(*driveError)
		resp.Body.Close()
		cancel()
		retry := derr.rateLimited() || (idempotent && derr.Status >= 500)
		if !retry || attempt >= driveMaxRetries-1 {
			return derr
		}
		if err := d.backoff(attempt); err != nil {
			return err
		}
	}
}

func (d *driveTree) backoff(attempt int) error {
	delay := time.Duration(500<<attempt)*time.Millisecond + time.Duration(rand.IntN(250))*time.Millisecond
	select {
	case <-time.After(delay):
		return nil
	case <-d.ctx.Done():
		return d.ctx.Err()
	}
}

func (d *driveTree) fileURL(id string, q url.Values) string {
	if q == nil {
		q = url.Values{}
	}
	q.Set("supportsAllDrives", "true")
	return d.ep.API + "/files/" + url.PathEscape(id) + "?" + q.Encode()
}

// loadRoot resolves DriveRoot: a folder ID, or a shared drive's ID.
func (d *driveTree) loadRoot() error {
	var f struct {
		dfile
		Capabilities struct {
			CanAddChildren bool `json:"canAddChildren"`
		} `json:"capabilities"`
	}
	err := d.call(http.MethodGet, d.fileURL(d.rootID, url.Values{"fields": {driveFileFields + ",driveId,capabilities/canAddChildren"}}), nil, &f)
	if errors.Is(err, fs.ErrNotExist) {
		// Maybe a shared drive ID that the files endpoint does not expose.
		var drv struct {
			ID           string `json:"id"`
			Name         string `json:"name"`
			Capabilities struct {
				CanAddChildren bool `json:"canAddChildren"`
			} `json:"capabilities"`
		}
		if derr := d.call(http.MethodGet, d.ep.API+"/drives/"+url.PathEscape(d.rootID)+"?fields=id,name,capabilities/canAddChildren", nil, &drv); derr == nil {
			d.root = &dfile{ID: drv.ID, Name: drv.Name, MimeType: driveFolderMime, DriveID: drv.ID, display: "/"}
			d.canWrite, d.sharedDrv = drv.Capabilities.CanAddChildren, true
			return nil
		}
		return fmt.Errorf("%w: the Drive folder %s was not found, or %s has no access to it", fs.ErrNotExist, d.rootID, d.email)
	}
	if err != nil {
		return err
	}
	if !f.isFolder() {
		return invalid("driveRoot %s is a file, not a folder", d.rootID)
	}
	root := f.dfile
	root.display = "/"
	d.root, d.canWrite, d.sharedDrv = &root, f.Capabilities.CanAddChildren, root.DriveID != ""
	return nil
}

func (d *driveTree) invalidate(folderIDs ...string) {
	d.mu.Lock()
	for _, id := range folderIDs {
		delete(d.cache, id)
	}
	d.mu.Unlock()
}

// children lists a folder (cached briefly, invalidated on every mutation
// made through this tree).
func (d *driveTree) children(folderID string) ([]*dfile, error) {
	d.mu.Lock()
	if c, ok := d.cache[folderID]; ok && time.Since(c.at) < driveListTTL {
		d.mu.Unlock()
		return c.items, nil
	}
	d.mu.Unlock()

	q := url.Values{
		// folderID passed driveIDRe (or came from Drive itself), so it
		// cannot break out of the quoted query literal.
		"q":                         {fmt.Sprintf("'%s' in parents and trashed = false", folderID)},
		"fields":                    {"nextPageToken,files(" + driveFileFields + ")"},
		"pageSize":                  {"1000"},
		"supportsAllDrives":         {"true"},
		"includeItemsFromAllDrives": {"true"},
		"orderBy":                   {"folder,name"},
	}
	if d.sharedDrv && d.root.DriveID != "" {
		q.Set("corpora", "drive")
		q.Set("driveId", d.root.DriveID)
	}
	var items []*dfile
	for {
		var page struct {
			NextPageToken string   `json:"nextPageToken"`
			Files         []*dfile `json:"files"`
		}
		if err := d.call(http.MethodGet, d.ep.API+"/files?"+q.Encode(), nil, &page); err != nil {
			return nil, err
		}
		items = append(items, page.Files...)
		if page.NextPageToken == "" || len(items) >= driveMaxChildren {
			break
		}
		q.Set("pageToken", page.NextPageToken)
	}
	assignDisplayNames(items)

	d.mu.Lock()
	d.cache[folderID] = dirCache{at: time.Now(), items: items}
	d.mu.Unlock()
	return items, nil
}

func (d *driveTree) child(folderID, name string) (*dfile, error) {
	kids, err := d.children(folderID)
	if err != nil {
		return nil, err
	}
	for _, k := range kids {
		if k.display == name {
			return k, nil
		}
	}
	return nil, nil
}

// lookup resolves an absolute path to the item and its parent folder.
func (d *driveTree) lookup(p string) (f, parent *dfile, err error) {
	p = path.Clean("/" + p)
	if p == "/" {
		return d.root, nil, nil
	}
	segs := strings.Split(p[1:], "/")
	cur := d.root
	for i, seg := range segs {
		if !cur.isFolder() {
			return nil, nil, &fs.PathError{Op: "lookup", Path: p, Err: fs.ErrNotExist}
		}
		next, err := d.child(cur.ID, seg)
		if err != nil {
			return nil, nil, err
		}
		if next == nil {
			return nil, nil, &fs.PathError{Op: "lookup", Path: p, Err: fs.ErrNotExist}
		}
		if next.isShortcut() && i < len(segs)-1 {
			return nil, nil, invalid("path goes through a Drive shortcut")
		}
		parent, cur = cur, next
	}
	return cur, parent, nil
}

func (d *driveTree) folder(p string) (*dfile, error) {
	f, _, err := d.lookup(p)
	if err != nil {
		return nil, err
	}
	if !f.isFolder() {
		return nil, &fs.PathError{Op: "open", Path: p, Err: fs.ErrNotExist}
	}
	return f, nil
}

func splitName(p string) (dir, name string, err error) {
	p = path.Clean("/" + p)
	dir, name = path.Split(p)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
		return "", "", invalid("invalid file name")
	}
	return dir, name, nil
}

// ───────────────────────── Tree ─────────────────────────

// RealPath: Drive paths contain no links that lookup would follow, so the
// lexical path is the real path once every component exists.
func (d *driveTree) RealPath(p string) (string, error) {
	f, _, err := d.lookup(p)
	if err != nil {
		return "", err
	}
	if f.isShortcut() {
		return "", ErrIsSymlink
	}
	return path.Clean("/" + p), nil
}

func (d *driveTree) Stat(p string) (os.FileInfo, error) { return d.Lstat(p) }

func (d *driveTree) Lstat(p string) (os.FileInfo, error) {
	f, _, err := d.lookup(p)
	if err != nil {
		return nil, err
	}
	return driveInfo{f}, nil
}

func (d *driveTree) ReadDir(p string) ([]os.FileInfo, error) {
	dir, err := d.folder(p)
	if err != nil {
		return nil, err
	}
	kids, err := d.children(dir.ID)
	if err != nil {
		return nil, err
	}
	out := make([]os.FileInfo, len(kids))
	for i, k := range kids {
		out[i] = driveInfo{k}
	}
	return out, nil
}

// Open streams a file's content, exporting native documents.
func (d *driveTree) Open(p string) (io.ReadCloser, error) {
	f, _, err := d.lookup(p)
	if err != nil {
		return nil, err
	}
	var u string
	switch {
	case f.isFolder():
		return nil, invalid("%s is a folder", p)
	case f.isShortcut():
		return nil, ErrIsSymlink
	case f.isNative():
		_, mt, ok := f.export()
		if !ok {
			return nil, invalid("this kind of Google file (%s) cannot be downloaded", strings.TrimPrefix(f.MimeType, driveNativeMime))
		}
		u = d.ep.API + "/files/" + url.PathEscape(f.ID) + "/export?" + url.Values{"mimeType": {mt}}.Encode()
	default:
		u = d.fileURL(f.ID, url.Values{"alt": {"media"}})
	}
	req, err := http.NewRequestWithContext(d.ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := d.hc.Do(req)
	if err != nil {
		return nil, tokenError(err)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return nil, readDriveError(resp)
	}
	return resp.Body, nil
}

func uploadMime(name string) string {
	if t := mime.TypeByExtension(path.Ext(name)); t != "" && !strings.HasPrefix(t, driveNativeMime) {
		return t
	}
	return "application/octet-stream"
}

type driveMeta struct {
	Name         string   `json:"name,omitempty"`
	MimeType     string   `json:"mimeType,omitempty"`
	Parents      []string `json:"parents,omitempty"`
	ModifiedTime string   `json:"modifiedTime,omitempty"`
	Trashed      bool     `json:"trashed,omitempty"`
}

// Put uploads r to p with the resumable protocol (atomic: the file appears,
// or is updated, only when the last chunk is accepted).
func (d *driveTree) Put(p string, r io.Reader, limit int64, replace bool, mtime time.Time) error {
	dir, name, err := splitName(p)
	if err != nil {
		return err
	}
	parent, err := d.folder(dir)
	if err != nil {
		return err
	}
	existing, err := d.child(parent.ID, name)
	if err != nil {
		return err
	}
	meta := driveMeta{}
	if !mtime.IsZero() {
		meta.ModifiedTime = mtime.UTC().Format(time.RFC3339Nano)
	}
	var initURL, method string
	q := url.Values{"uploadType": {"resumable"}, "supportsAllDrives": {"true"}, "fields": {driveFileFields}}
	if existing != nil {
		switch {
		case !replace || existing.isFolder() || existing.isShortcut():
			return ErrExists
		case existing.isNative():
			return ErrReadOnly
		}
		method, initURL = http.MethodPatch, d.ep.Upload+"/files/"+url.PathEscape(existing.ID)+"?"+q.Encode()
	} else {
		meta.Name, meta.Parents = name, []string{parent.ID}
		method, initURL = http.MethodPost, d.ep.Upload+"/files?"+q.Encode()
	}

	session, err := d.startUpload(method, initURL, meta, uploadMime(name))
	if err != nil {
		return err
	}
	src := r
	if limit >= 0 {
		src = io.LimitReader(r, limit+1)
	}
	if err := d.sendChunks(session, bufio.NewReaderSize(src, 64<<10), limit); err != nil {
		d.abortUpload(session)
		return err
	}
	d.invalidate(parent.ID)
	return nil
}

func (d *driveTree) startUpload(method, u string, meta driveMeta, contentType string) (string, error) {
	payload, _ := json.Marshal(meta)
	for attempt := 0; ; attempt++ {
		ctx, cancel := d.opCtx()
		req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(payload))
		if err != nil {
			cancel()
			return "", err
		}
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		req.Header.Set("X-Upload-Content-Type", contentType)
		resp, err := d.hc.Do(req)
		if err != nil {
			cancel()
			return "", tokenError(err)
		}
		if resp.StatusCode == http.StatusOK {
			loc := resp.Header.Get("Location")
			resp.Body.Close()
			cancel()
			lu, err := url.Parse(loc)
			if loc == "" || err != nil {
				return "", errors.New("drive: upload session has no location")
			}
			// The session URL must be on a Drive host, like everything else.
			if !(hostGuard{hosts: d.ep.hosts, allowHTTP: d.ep.allowHTTP}).allowed(lu) {
				return "", fmt.Errorf("%w: upload session on %s", ErrNotAllowed, lu.Host)
			}
			return loc, nil
		}
		derr := readDriveError(resp).(*driveError)
		resp.Body.Close()
		cancel()
		if !(derr.rateLimited() || derr.Status >= 500) || attempt >= driveMaxRetries-1 {
			return "", derr
		}
		if err := d.backoff(attempt); err != nil {
			return "", err
		}
	}
}

// sendChunks streams src in driveChunk pieces. Each chunk is held in memory,
// so a failed chunk can be resent from the offset Drive confirms.
func (d *driveTree) sendChunks(session string, src *bufio.Reader, limit int64) error {
	buf := make([]byte, driveChunk)
	var off int64
	for {
		n, rerr := io.ReadFull(src, buf)
		last := false
		switch {
		case rerr == io.EOF || rerr == io.ErrUnexpectedEOF:
			last = true
		case rerr != nil:
			return rerr
		default:
			if _, perr := src.Peek(1); perr == io.EOF {
				last = true
			} else if perr != nil {
				return perr
			}
		}
		if limit >= 0 && off+int64(n) > limit {
			return ErrTooLarge
		}
		total := int64(-1)
		if last {
			total = off + int64(n)
		}
		if err := d.putChunk(session, buf[:n], off, total); err != nil {
			return err
		}
		off += int64(n)
		if last {
			return nil
		}
	}
}

func contentRange(off int64, n int, total int64) string {
	tot := "*"
	if total >= 0 {
		tot = strconv.FormatInt(total, 10)
	}
	if n == 0 {
		return "bytes */" + tot
	}
	return fmt.Sprintf("bytes %d-%d/%s", off, off+int64(n)-1, tot)
}

// putChunk sends chunk at off; total < 0 means "more follows". On a network
// or 5xx failure it asks Drive how much arrived and resends the rest.
func (d *driveTree) putChunk(session string, chunk []byte, off, total int64) error {
	sent := 0
	for attempt := 0; ; attempt++ {
		part := chunk[sent:]
		status, rng, err := d.chunkRequest(session, part, off+int64(sent), total)
		switch {
		case err == nil && (status == http.StatusOK || status == http.StatusCreated):
			return nil
		case err == nil && status == http.StatusPermanentRedirect && total < 0:
			// Resume Incomplete: Drive has everything it confirms in Range.
			if got := confirmed(rng); got >= off+int64(len(chunk)) {
				return nil
			} else if got > off+int64(sent) {
				sent = int(got - off)
			}
			if attempt >= driveMaxRetries-1 {
				return errors.New("drive: upload stalled")
			}
			continue
		case err != nil && !errors.Is(err, errRetryChunk):
			return err
		}
		if attempt >= driveMaxRetries-1 {
			return errors.New("drive: upload failed after retries")
		}
		if err := d.backoff(attempt); err != nil {
			return err
		}
		// Ask how much of the stream Drive actually has.
		status, rng, err = d.chunkRequest(session, nil, -1, total)
		if err != nil && !errors.Is(err, errRetryChunk) {
			return err
		}
		if status == http.StatusOK || status == http.StatusCreated {
			return nil
		}
		if got := confirmed(rng); got > off {
			sent = int(min(got-off, int64(len(chunk))))
		} else {
			sent = 0
		}
	}
}

var errRetryChunk = errors.New("drive: retryable chunk failure")

// chunkRequest PUTs one chunk (off < 0 = status query) and returns the HTTP
// status and Range header. Retryable failures wrap errRetryChunk.
func (d *driveTree) chunkRequest(session string, part []byte, off, total int64) (int, string, error) {
	ctx, cancel := context.WithTimeout(d.ctx, 10*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, session, bytes.NewReader(part))
	if err != nil {
		return 0, "", err
	}
	req.ContentLength = int64(len(part))
	if off < 0 {
		req.Header.Set("Content-Range", contentRange(0, 0, total))
	} else {
		req.Header.Set("Content-Range", contentRange(off, len(part), total))
	}
	resp, err := d.hc.Do(req)
	if err != nil {
		if d.ctx.Err() != nil {
			return 0, "", d.ctx.Err()
		}
		return 0, "", fmt.Errorf("%w: %v", errRetryChunk, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK, resp.StatusCode == http.StatusCreated, resp.StatusCode == http.StatusPermanentRedirect:
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return resp.StatusCode, resp.Header.Get("Range"), nil
	case resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests:
		return resp.StatusCode, "", fmt.Errorf("%w: HTTP %d", errRetryChunk, resp.StatusCode)
	default:
		return resp.StatusCode, "", readDriveError(resp)
	}
}

// confirmed parses "bytes=0-N" into N+1 (bytes Drive holds); 0 if absent.
func confirmed(rng string) int64 {
	_, after, ok := strings.Cut(rng, "-")
	if !ok {
		return 0
	}
	n, err := strconv.ParseInt(after, 10, 64)
	if err != nil {
		return 0
	}
	return n + 1
}

func (d *driveTree) abortUpload(session string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, session, nil)
	if err != nil {
		return
	}
	if resp, err := d.hc.Do(req); err == nil {
		resp.Body.Close()
	}
}

func (d *driveTree) create(meta driveMeta) (*dfile, error) {
	var f dfile
	q := url.Values{"supportsAllDrives": {"true"}, "fields": {driveFileFields}}
	if err := d.call(http.MethodPost, d.ep.API+"/files?"+q.Encode(), meta, &f); err != nil {
		return nil, err
	}
	return &f, nil
}

func (d *driveTree) CreateExcl(p string) error {
	dir, name, err := splitName(p)
	if err != nil {
		return err
	}
	parent, err := d.folder(dir)
	if err != nil {
		return err
	}
	if ex, err := d.child(parent.ID, name); err != nil {
		return err
	} else if ex != nil {
		return ErrExists
	}
	_, err = d.create(driveMeta{Name: name, MimeType: uploadMime(name), Parents: []string{parent.ID}})
	d.invalidate(parent.ID)
	return err
}

func (d *driveTree) MkdirAll(p string) error {
	p = path.Clean("/" + p)
	if p == "/" {
		return nil
	}
	cur := d.root
	for _, seg := range strings.Split(p[1:], "/") {
		if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, "\\\x00") {
			return invalid("invalid folder name")
		}
		next, err := d.child(cur.ID, seg)
		if err != nil {
			return err
		}
		if next == nil {
			next, err = d.create(driveMeta{Name: seg, MimeType: driveFolderMime, Parents: []string{cur.ID}})
			d.invalidate(cur.ID)
			if err != nil {
				return err
			}
		} else if !next.isFolder() {
			return fmt.Errorf("%w: %s is not a folder", ErrExists, seg)
		}
		cur = next
	}
	return nil
}

func (d *driveTree) Rename(from, to string, replace bool) error {
	f, oldParent, err := d.lookup(from)
	if err != nil {
		return err
	}
	if oldParent == nil || f.ID == d.root.ID {
		return invalid("cannot rename the Drive root")
	}
	dir, name, err := splitName(to)
	if err != nil {
		return err
	}
	newParent, err := d.folder(dir)
	if err != nil {
		return err
	}
	if ex, err := d.child(newParent.ID, name); err != nil {
		return err
	} else if ex != nil && ex.ID != f.ID {
		if !replace || ex.isFolder() {
			return ErrExists
		}
		if err := d.trash(ex); err != nil {
			return err
		}
	} else if ex != nil && newParent.ID == oldParent.ID {
		return nil // same name, same folder
	}
	realName := name
	if ext, _, ok := f.export(); ok {
		realName = strings.TrimSuffix(name, "."+ext) // keep native names extension-free
	}
	q := url.Values{"fields": {"id"}}
	if newParent.ID != oldParent.ID {
		q.Set("addParents", newParent.ID)
		q.Set("removeParents", oldParent.ID)
	}
	err = d.call(http.MethodPatch, d.fileURL(f.ID, q), driveMeta{Name: realName}, nil)
	d.invalidate(oldParent.ID, newParent.ID)
	return err
}

func (d *driveTree) trash(f *dfile) error {
	if f.ID == d.root.ID {
		return invalid("cannot delete the Drive root")
	}
	return d.call(http.MethodPatch, d.fileURL(f.ID, url.Values{"fields": {"id"}}), driveMeta{Trashed: true}, nil)
}

func (d *driveTree) remove(p string) error {
	f, parent, err := d.lookup(p)
	if err != nil {
		return err
	}
	err = d.trash(f)
	if parent != nil {
		d.invalidate(parent.ID, f.ID)
	}
	return err
}

func (d *driveTree) Remove(p string) error    { return d.remove(p) }
func (d *driveTree) RemoveDir(p string) error { return d.remove(p) }

// RemoveAll moves a whole subtree to Drive's trash in one call.
func (d *driveTree) RemoveAll(p string) (int, error) {
	if err := d.remove(p); err != nil {
		return 0, err
	}
	return 1, nil
}

func (d *driveTree) Chmod(string, os.FileMode) error { return nil }
