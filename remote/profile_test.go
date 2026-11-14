package remote

import (
	"context"
	"errors"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/filebrowser/filebrowser/v2/remote/remotetest"
)

func profileHarness(t *testing.T) (*Config, *KeyProfile, *Target, *remotetest.Server) {
	t.Helper()
	allow, _ := ParseAllowlist("127.0.0.1/32")
	cfg, err := NewConfig(allow, make([]byte, 32), 2)
	if err != nil {
		t.Fatal(err)
	}
	kp := &KeyProfile{ID: 7, Name: "backup-key"}
	if err := cfg.ApplyKey(kp, KeyInput{Generate: true}); err != nil {
		t.Fatal(err)
	}
	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(kp.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	srv := remotetest.Start(t)
	srv.Authorized.Store(&pub)

	tg := &Target{ID: 7, Name: "vault", Host: "127.0.0.1", Port: srv.Port, Username: "backup",
		AuthType: AuthProfile, KeyProfileID: kp.ID, BasePath: "/v", HostKey: Fingerprint(srv.HostKey)}
	if err := tg.Normalize(); err != nil {
		t.Fatal(err)
	}
	return cfg, kp, tg, srv
}

func TestProfileAuthConnects(t *testing.T) {
	cfg, kp, tg, _ := profileHarness(t)
	if kp.Fingerprint == "" || kp.Algorithm != ssh.KeyAlgoED25519 || !kp.Generated {
		t.Fatalf("profile metadata: %+v", kp)
	}
	sess, err := cfg.Connect(context.Background(), tg, kp)
	if err != nil {
		t.Fatal(err)
	}
	sess.Close()

	if _, err := cfg.Connect(context.Background(), tg, nil); !errors.Is(err, ErrNoProfile) {
		t.Fatalf("missing profile: %v", err)
	}
	other := *kp
	other.ID = 99
	if _, err := cfg.Connect(context.Background(), tg, &other); !errors.Is(err, ErrNoProfile) {
		t.Fatalf("mismatched profile: %v", err)
	}
}

// A profile's sealed key must not open under a target's field names, even
// with the same numeric ID: the AAD separates the two namespaces.
func TestProfileSealSeparatedFromTargets(t *testing.T) {
	cfg, kp, _, _ := profileHarness(t)
	if _, err := cfg.Sealer().Open(kp.ID, fieldSecret, kp.KeyBox); !errors.Is(err, ErrUnseal) {
		t.Fatalf("profile blob opened as target secret: %v", err)
	}
	if _, err := cfg.Sealer().Open(kp.ID, fieldProfileKey, kp.KeyBox); err != nil {
		t.Fatalf("profile blob should open with its own field: %v", err)
	}
	if b, _ := cfg.Sealer().Open(kp.ID, fieldProfileKey, kp.KeyBox); len(b) == 0 {
		t.Fatal("empty key")
	}
	v := kp.View(nil)
	if v.UsedBy == nil || v.Fingerprint != kp.Fingerprint {
		t.Fatalf("view: %+v", v)
	}
}

func TestProfileRotationRekeys(t *testing.T) {
	cfg, kp, tg, _ := profileHarness(t)
	oldFP := kp.Fingerprint
	if err := cfg.ApplyKey(kp, KeyInput{Generate: true}); err != nil {
		t.Fatal(err)
	}
	if kp.Fingerprint == oldFP {
		t.Fatal("rotation kept the old key")
	}
	// The server still only trusts the old public key: auth must now fail.
	_, err := cfg.Connect(context.Background(), tg, kp)
	if err == nil || classify(err) != HealthAuth {
		t.Fatalf("rotated key should be rejected as auth failure, got %v (%s)", err, classify(err))
	}
}

func TestProfileValidation(t *testing.T) {
	if err := ValidateKeyInput(KeyInput{}); !errors.Is(err, ErrInvalid) {
		t.Fatal("empty key input accepted")
	}
	if err := ValidateKeyInput(KeyInput{PrivateKey: []byte("junk")}); !errors.Is(err, ErrInvalid) {
		t.Fatal("junk key accepted")
	}
	if err := (&KeyProfile{Name: "  "}).Normalize(); !errors.Is(err, ErrInvalid) {
		t.Fatal("blank name accepted")
	}
	tg := &Target{Name: "x", Host: "h", Username: "u", AuthType: AuthProfile}
	if err := tg.Normalize(); !errors.Is(err, ErrInvalid) {
		t.Fatal("profile auth without a profile accepted")
	}
	pw := &Target{Name: "x", Host: "h", Username: "u", AuthType: AuthPassword, KeyProfileID: 3}
	if err := pw.Normalize(); err != nil || pw.KeyProfileID != 0 {
		t.Fatal("non-profile auth must clear KeyProfileID")
	}
}

func TestMonitorStates(t *testing.T) {
	cfg, kp, tg, srv := profileHarness(t)
	unpinned := *tg
	unpinned.ID, unpinned.HostKey = 8, ""
	wrongPin := *tg
	wrongPin.ID, wrongPin.HostKey = 9, "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	orphan := *tg
	orphan.ID, orphan.KeyProfileID = 10, 404

	targets := []*Target{tg, &unpinned, &wrongPin, &orphan}
	m := NewMonitor(cfg, func() ([]*Target, map[uint]*KeyProfile, error) {
		return targets, map[uint]*KeyProfile{kp.ID: kp}, nil
	}, 0)

	before := srv.AuthAttempts()
	m.CheckAll(context.Background())
	got := map[uint]HealthState{}
	for _, h := range m.Snapshot(targets) {
		got[h.TargetID] = h.State
	}
	want := map[uint]HealthState{7: HealthOK, 8: HealthUnverified, 9: HealthHostKey, 10: HealthAuth}
	for id, st := range want {
		if got[id] != st {
			t.Errorf("target %d: %s, want %s", id, got[id], st)
		}
	}
	// Only the healthy target authenticated: unverified is never contacted and a
	// wrong pin aborts before credentials are offered.
	if n := srv.AuthAttempts() - before; n > 2 { // one key query + one signature
		t.Errorf("unexpected auth attempts: %d", n)
	}

	m.Forget(7)
	if s := m.Snapshot([]*Target{tg}); s[0].State != HealthPending {
		t.Fatalf("after Forget: %s", s[0].State)
	}
	// Deleted targets drop out on the next sweep.
	targets = []*Target{tg}
	m.CheckAll(context.Background())
	m.mu.RLock()
	_, stale := m.results[9]
	m.mu.RUnlock()
	if stale {
		t.Fatal("result for deleted target kept")
	}
}

func TestConfigHealthInterval(t *testing.T) {
	read := func(string) ([]byte, error) { return make([]byte, 32), nil }
	base := map[string]string{envEnable: "true", envAllow: "10.0.0.0/8", envSecretKeyFile: "/k"}
	for v, ok := range map[string]bool{"": true, "0": true, "30s": true, "5s": false, "bogus": false, "48h": false} {
		env := map[string]string{envHealth: v}
		for k, x := range base {
			env[k] = x
		}
		_, err := configFrom(envOf(env), read)
		if (err == nil) != ok {
			t.Errorf("%s=%q: err=%v, want ok=%v", envHealth, v, err, ok)
		}
	}
}
