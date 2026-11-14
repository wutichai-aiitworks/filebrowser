package remote

import (
	"context"
	"testing"
)

func stepMap(d *Diagnosis) map[string]StepStatus {
	m := map[string]StepStatus{}
	for _, s := range d.Steps {
		m[s.Name] = s.Status
	}
	return m
}

func TestDiagnoseHealthyTarget(t *testing.T) {
	cfg, kp, tg, _ := profileHarness(t)
	d := cfg.Diagnose(context.Background(), tg, kp)
	if len(d.Steps) != 6 {
		t.Fatalf("want 6 steps, got %+v", d.Steps)
	}
	got := stepMap(d)
	for _, n := range []string{StepResolve, StepTCP, StepHandshake, StepAuth, StepSFTP} {
		if got[n] != StepOK {
			t.Errorf("%s = %s, want ok (%+v)", n, got[n], d.Steps)
		}
	}
	// In-memory server starts empty: base folder missing is a warning, not a failure.
	if got[StepBasePath] != StepWarn || d.Health.State != HealthOK {
		t.Fatalf("basepath=%s health=%s", got[StepBasePath], d.Health.State)
	}
}

func TestDiagnoseUnpinnedNeverAuthenticates(t *testing.T) {
	cfg, kp, tg, srv := profileHarness(t)
	tg.HostKey = ""
	before := srv.AuthAttempts()
	d := cfg.Diagnose(context.Background(), tg, kp)
	got := stepMap(d)
	if got[StepHandshake] != StepWarn || got[StepAuth] != StepSkipped || d.Health.State != HealthUnverified {
		t.Fatalf("unpinned: %+v health=%s", d.Steps, d.Health.State)
	}
	if srv.AuthAttempts() != before {
		t.Fatal("credentials were offered to an unpinned server")
	}
}

func TestDiagnoseFailures(t *testing.T) {
	cfg, kp, tg, srv := profileHarness(t)

	wrong := *tg
	wrong.HostKey = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	before := srv.AuthAttempts()
	d := cfg.Diagnose(context.Background(), &wrong, kp)
	if stepMap(d)[StepHandshake] != StepFail || d.Health.State != HealthHostKey || srv.AuthAttempts() != before {
		t.Fatalf("host key mismatch: %+v", d.Steps)
	}

	blocked := *tg
	blocked.Host = "10.9.9.9"
	d = cfg.Diagnose(context.Background(), &blocked, kp)
	if stepMap(d)[StepResolve] != StepFail || d.Health.State != HealthBlocked || stepMap(d)[StepTCP] != StepSkipped {
		t.Fatalf("blocked: %+v", d.Steps)
	}

	closed := *tg
	closed.Port = 1 // nothing listens on 127.0.0.1:1
	d = cfg.Diagnose(context.Background(), &closed, kp)
	if stepMap(d)[StepTCP] != StepFail || d.Health.State != HealthDown {
		t.Fatalf("closed port: %+v", d.Steps)
	}

	d = cfg.Diagnose(context.Background(), tg, nil) // profile missing
	if stepMap(d)[StepAuth] != StepFail || d.Health.State != HealthAuth {
		t.Fatalf("missing profile: %+v", d.Steps)
	}

	if err := cfg.ApplyKey(kp, KeyInput{Generate: true}); err != nil { // server still trusts the old key
		t.Fatal(err)
	}
	d = cfg.Diagnose(context.Background(), tg, kp)
	if stepMap(d)[StepAuth] != StepFail || d.Health.State != HealthAuth {
		t.Fatalf("rejected key: %+v", d.Steps)
	}
}

func TestSnapshotShowsUnreachableUnpinned(t *testing.T) {
	cfg, kp, tg, _ := profileHarness(t)
	tg.HostKey, tg.Port = "", 1 // unpinned and nothing listening
	m := NewMonitor(cfg, nil, 0)
	m.Record(cfg.Diagnose(context.Background(), tg, kp).Health)
	if st := m.Snapshot([]*Target{tg})[0].State; st != HealthDown {
		t.Fatalf("unpinned unreachable target shows %s, want down", st)
	}
	tg.Port = 22 // reachable-or-not unknown, never authenticated → unverified
	m.Forget(tg.ID)
	if st := m.Snapshot([]*Target{tg})[0].State; st != HealthUnverified {
		t.Fatalf("unpinned unchecked target shows %s", st)
	}
}
