package remote

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// ───────────── config ─────────────

func envOf(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestConfigDisabledByDefault(t *testing.T) {
	cfg, err := configFrom(envOf(nil), os.ReadFile)
	if err != nil || cfg.Enabled {
		t.Fatalf("want disabled without error, got enabled=%v err=%v", cfg.Enabled, err)
	}
}

func TestConfigEnabledRequiresAllowlistAndKey(t *testing.T) {
	key := make([]byte, 32)
	read := func(string) ([]byte, error) { return []byte(hex.EncodeToString(key)), nil }

	cases := map[string]map[string]string{
		"no allowlist": {envEnable: "true", envSecretKeyFile: "/k"},
		"no key file":  {envEnable: "true", envAllow: "10.0.0.0/8"},
		"bad conc":     {envEnable: "true", envAllow: "10.0.0.0/8", envSecretKeyFile: "/k", envMaxConcurrent: "99"},
		"wildcard":     {envEnable: "true", envAllow: "*.corp", envSecretKeyFile: "/k"},
	}
	for name, env := range cases {
		cfg, err := configFrom(envOf(env), read)
		if err == nil || cfg.Enabled {
			t.Errorf("%s: want error and disabled, got enabled=%v err=%v", name, cfg.Enabled, err)
		}
	}

	cfg, err := configFrom(envOf(map[string]string{envEnable: "1", envAllow: "10.0.0.0/8", envSecretKeyFile: "/k"}), read)
	if err != nil || !cfg.Enabled || cfg.Sealer() == nil || cfg.MaxConcurrent != defaultMaxConcurrent {
		t.Fatalf("valid config rejected: %+v %v", cfg, err)
	}
}

func TestDecodeKeyFormats(t *testing.T) {
	k := make([]byte, 32)
	for i := range k {
		k[i] = byte(i)
	}
	for _, in := range [][]byte{k, []byte(hex.EncodeToString(k) + "\n"), []byte(base64.StdEncoding.EncodeToString(k))} {
		got, err := decodeKey(in)
		if err != nil || string(got) != string(k) {
			t.Fatalf("decodeKey(%q) = %v, %v", in, got, err)
		}
	}
	if _, err := decodeKey([]byte("short")); err == nil {
		t.Fatal("short key accepted")
	}
}

// ───────────── sealer ─────────────

func testSealer(t *testing.T) *Sealer {
	t.Helper()
	s, err := NewSealer(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSealRoundTripAndBinding(t *testing.T) {
	s := testSealer(t)
	blob, err := s.Seal(7, fieldSecret, []byte("hunter2"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(blob), "hunter2") {
		t.Fatal("plaintext visible in blob")
	}
	pt, err := s.Open(7, fieldSecret, blob)
	if err != nil || string(pt) != "hunter2" {
		t.Fatalf("round trip: %q %v", pt, err)
	}
	// Moved to another target, or into another field: must not decrypt.
	if _, err := s.Open(8, fieldSecret, blob); !errors.Is(err, ErrUnseal) {
		t.Fatalf("cross-target open: %v", err)
	}
	if _, err := s.Open(7, fieldPassphrase, blob); !errors.Is(err, ErrUnseal) {
		t.Fatalf("cross-field open: %v", err)
	}
	blob[len(blob)-1] ^= 1
	if _, err := s.Open(7, fieldSecret, blob); !errors.Is(err, ErrUnseal) {
		t.Fatalf("tampered open: %v", err)
	}
	other, _ := NewSealer(append(make([]byte, 31), 1))
	good, _ := s.Seal(7, fieldSecret, []byte("x"))
	if _, err := other.Open(7, fieldSecret, good); !errors.Is(err, ErrUnseal) {
		t.Fatalf("wrong key open: %v", err)
	}
}

// ───────────── allowlist ─────────────

type fakeResolver map[string][]netip.Addr

func (f fakeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if a, ok := f[host]; ok {
		return a, nil
	}
	return nil, errors.New("nxdomain")
}

func addrs(ss ...string) []netip.Addr {
	out := make([]netip.Addr, len(ss))
	for i, s := range ss {
		out[i] = netip.MustParseAddr(s)
	}
	return out
}

func TestAllowlistResolve(t *testing.T) {
	a, err := ParseAllowlist("10.10.102.0/24, 192.168.1.5, app01.internal:22, backup.internal")
	if err != nil {
		t.Fatal(err)
	}
	res := fakeResolver{
		"app01.internal":  addrs("172.16.0.9"),
		"backup.internal": addrs("172.16.0.10"),
		"in-cidr.example": addrs("10.10.102.7"),
		"rebind.example":  addrs("10.10.102.7", "169.254.169.254"),
		"mapped.example":  addrs("::ffff:10.10.102.8"),
	}
	ctx := context.Background()
	ok := []struct {
		host string
		port int
		want string
	}{
		{"10.10.102.80", 22, "10.10.102.80:22"},
		{"192.168.1.5", 2222, "192.168.1.5:2222"},
		{"APP01.internal.", 22, "172.16.0.9:22"},
		{"backup.internal", 2200, "172.16.0.10:2200"},
		{"in-cidr.example", 22, "10.10.102.7:22"},
		{"mapped.example", 22, "10.10.102.8:22"},
	}
	for _, c := range ok {
		got, err := a.Resolve(ctx, res, c.host, c.port)
		if err != nil || got.String() != c.want {
			t.Errorf("Resolve(%s:%d) = %v, %v; want %s", c.host, c.port, got, err, c.want)
		}
	}
	deny := []struct {
		host string
		port int
	}{
		{"10.10.103.1", 22},      // outside CIDR
		{"169.254.169.254", 80},  // metadata endpoint
		{"app01.internal", 2222}, // host entry pinned to :22
		{"rebind.example", 22},   // one address outside: whole name rejected
		{"127.0.0.1", 22},
	}
	for _, c := range deny {
		if _, err := a.Resolve(ctx, res, c.host, c.port); !errors.Is(err, ErrNotAllowed) {
			t.Errorf("Resolve(%s:%d) err = %v; want ErrNotAllowed", c.host, c.port, err)
		}
	}
	if _, err := a.Resolve(ctx, res, "10.10.102.1", 0); err == nil {
		t.Error("port 0 accepted")
	}
}

// ───────────── path jail ─────────────

func TestJailPath(t *testing.T) {
	cases := []struct{ base, in, want string }{
		{"/srv/backup", "", "/srv/backup"},
		{"/srv/backup", "/", "/srv/backup"},
		{"/srv/backup", "a/b", "/srv/backup/a/b"},
		{"/srv/backup", "../../etc/passwd", "/srv/backup/etc/passwd"},
		{"/srv/backup", "/a/../../..//x", "/srv/backup/x"},
		{"/srv/backup", `..\..\etc`, "/srv/backup/etc"},
		{"/", "../etc", "/etc"},
	}
	for _, c := range cases {
		got, err := JailPath(c.base, c.in)
		if err != nil || got != c.want {
			t.Errorf("JailPath(%q,%q) = %q, %v; want %q", c.base, c.in, got, err, c.want)
		}
	}
	if _, err := JailPath("/srv", "a\x00b"); err == nil {
		t.Error("NUL accepted")
	}
	if RelPath("/srv/backup", "/srv/backup/a/b") != "/a/b" || RelPath("/srv/backup", "/srv/backup") != "/" {
		t.Error("RelPath wrong")
	}
	if underBase("/srv/backup", "/srv/backupx/a") {
		t.Error("prefix sibling treated as inside base")
	}
}

// ───────────── keys ─────────────

func TestGenerateAndParseKey(t *testing.T) {
	priv, pub, err := GenerateKey("filebrowser-test")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(pub, "ssh-ed25519 ") || !strings.HasSuffix(pub, " filebrowser-test") {
		t.Fatalf("authorized line %q", pub)
	}
	signer, pub2, err := ParseKey(priv, nil, "filebrowser-test")
	if err != nil || pub2 != pub || signer.PublicKey().Type() != ssh.KeyAlgoED25519 {
		t.Fatalf("parse generated key: %v %q", err, pub2)
	}
	if _, _, err := ParseKey([]byte("not a key"), nil, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("garbage key: %v", err)
	}
	if _, _, err := ParseKey(make([]byte, maxKeyPEM+1), nil, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversize key: %v", err)
	}
}

func TestValidateCredentials(t *testing.T) {
	priv, _, _ := GenerateKey("")
	if err := ValidateCredentials(AuthKey, Credentials{PrivateKey: priv}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateCredentials(AuthKey, Credentials{}); err == nil {
		t.Fatal("empty key creds accepted")
	}
	if err := ValidateCredentials(AuthPassword, Credentials{}); err == nil {
		t.Fatal("empty password accepted")
	}
}

// ───────────── target validation ─────────────

func TestTargetNormalize(t *testing.T) {
	tg := &Target{Name: " prod ", Host: "App01.Internal.", Username: "backup", AuthType: AuthKey, BasePath: "/srv//data/"}
	if err := tg.Normalize(); err != nil {
		t.Fatal(err)
	}
	if tg.Port != 22 || tg.Host != "app01.internal" || tg.BasePath != "/srv/data" || tg.Name != "prod" {
		t.Fatalf("normalized: %+v", tg)
	}
	bad := []Target{
		{Name: "x", Host: "h:22", Username: "u", AuthType: AuthKey},
		{Name: "x", Host: "h", Username: "u@h", AuthType: AuthKey},
		{Name: "x", Host: "h", Username: "u", AuthType: "agent"},
		{Name: "x", Host: "h", Username: "u", AuthType: AuthKey, BasePath: "rel"},
		{Name: "", Host: "h", Username: "u", AuthType: AuthKey},
	}
	for i := range bad {
		if err := bad[i].Normalize(); !errors.Is(err, ErrInvalid) {
			t.Errorf("case %d accepted: %+v", i, bad[i])
		}
	}
	v := (&Target{SecretBox: []byte{1}, HostKey: "SHA256:x"}).View()
	if !v.HasSecret || !v.Pinned {
		t.Fatal("view flags wrong")
	}
	b, _ := json.Marshal(v)
	if strings.Contains(strings.ToLower(string(b)), "box") {
		t.Fatalf("View leaks sealed fields: %s", b)
	}
}

// ───────────── conflict policy ─────────────

type fi struct {
	name string
	mod  time.Time
	mode fs.FileMode
}

func (f fi) Name() string       { return f.name }
func (f fi) Size() int64        { return 1 }
func (f fi) Mode() fs.FileMode  { return f.mode }
func (f fi) ModTime() time.Time { return f.mod }
func (f fi) IsDir() bool        { return f.mode.IsDir() }
func (f fi) Sys() any           { return nil }

func TestResolveConflict(t *testing.T) {
	old, now := time.Unix(1000, 0), time.Unix(2000, 0)
	existing := map[string]fs.FileInfo{
		"/d/a.txt":     fi{name: "a.txt", mod: old},
		"/d/a (1).txt": fi{name: "a (1).txt", mod: old},
		"/d/dir":       fi{name: "dir", mod: old, mode: fs.ModeDir},
		"/d/link":      fi{name: "link", mod: old, mode: fs.ModeSymlink},
	}
	exists := func(p string) (os.FileInfo, error) {
		if f, ok := existing[p]; ok {
			return f, nil
		}
		return nil, fs.ErrNotExist
	}
	src := fi{name: "a.txt", mod: now}
	var sk errSkip

	if got, rep, err := resolveConflict("/d/new.txt", src, ConflictSkip, exists); err != nil || got != "/d/new.txt" || rep {
		t.Fatalf("fresh: %q %v %v", got, rep, err)
	}
	if _, _, err := resolveConflict("/d/a.txt", src, ConflictSkip, exists); !errors.As(err, &sk) {
		t.Fatalf("skip: %v", err)
	}
	if got, rep, _ := resolveConflict("/d/a.txt", src, ConflictOverwrite, exists); got != "/d/a.txt" || !rep {
		t.Fatal("overwrite")
	}
	if got, _, _ := resolveConflict("/d/a.txt", src, ConflictRename, exists); got != "/d/a (2).txt" {
		t.Fatalf("rename got %q", got)
	}
	if got, rep, _ := resolveConflict("/d/a.txt", src, ConflictNewer, exists); got != "/d/a.txt" || !rep {
		t.Fatal("newer should overwrite older dest")
	}
	if _, _, err := resolveConflict("/d/a.txt", fi{mod: old.Add(-time.Hour)}, ConflictNewer, exists); !errors.As(err, &sk) {
		t.Fatal("newer should skip when dest is newer")
	}
	for _, p := range []string{"/d/dir", "/d/link"} {
		if _, _, err := resolveConflict(p, src, ConflictOverwrite, exists); !errors.As(err, &sk) {
			t.Errorf("%s: overwrite of dir/symlink must be skipped, got %v", p, err)
		}
	}
	if renamedCandidate("/d/.env", 1) != "/d/.env (1)" || renamedCandidate("/d/a.tar.gz", 3) != "/d/a.tar (3).gz" {
		t.Error("renamedCandidate")
	}
	if _, err := ParseConflict("delete"); err == nil {
		t.Error("unknown conflict accepted")
	}
}
