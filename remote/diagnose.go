package remote

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// StepStatus is the outcome of one diagnostic step.
type StepStatus string

const (
	StepOK      StepStatus = "ok"
	StepWarn    StepStatus = "warn"
	StepFail    StepStatus = "fail"
	StepSkipped StepStatus = "skipped"
)

// Step names, stable for the UI.
const (
	StepResolve   = "resolve"
	StepTCP       = "tcp"
	StepHandshake = "handshake"
	StepAuth      = "auth"
	StepSFTP      = "sftp"
	StepBasePath  = "basepath"
)

// DiagStep is one stage of a connectivity check.
type DiagStep struct {
	Name   string     `json:"name"`
	Status StepStatus `json:"status"`
	Detail string     `json:"detail"`
	Ms     int64      `json:"ms"`
}

// Diagnosis is the full step-by-step result, plus the health it implies.
type Diagnosis struct {
	TargetID uint       `json:"targetId"`
	Steps    []DiagStep `json:"steps"`
	Health   Health     `json:"health"`
}

func (d *Diagnosis) add(name string, st StepStatus, ms int64, format string, a ...any) {
	d.Steps = append(d.Steps, DiagStep{Name: name, Status: st, Ms: ms, Detail: fmt.Sprintf(format, a...)})
}

func (d *Diagnosis) skipRest(after string, reason string) {
	d.skipAfter([]string{StepResolve, StepTCP, StepHandshake, StepAuth, StepSFTP, StepBasePath}, after, reason)
}

func (d *Diagnosis) skipAfter(order []string, after string, reason string) {
	past := false
	for _, n := range order {
		if past {
			d.add(n, StepSkipped, 0, "%s", reason)
		}
		if n == after {
			past = true
		}
	}
}

// Diagnose checks connectivity to t one stage at a time, stopping at the first
// failure. Credentials are offered only after the server has presented the
// pinned host key; an unpinned target stops after the handshake.
func (c *Config) Diagnose(ctx context.Context, t *Target, kp *KeyProfile) *Diagnosis {
	d := &Diagnosis{TargetID: t.ID, Steps: []DiagStep{}}
	now := time.Now().UTC()
	d.Health = Health{TargetID: t.ID, CheckedAt: &now}
	if !c.Enabled {
		d.add(StepResolve, StepFail, 0, "%s", ErrDisabled.Error())
		d.skipRest(StepResolve, "not run")
		d.Health.State, d.Health.Error = HealthDown, ErrDisabled.Error()
		return d
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout+15*time.Second)
	defer cancel()
	if t.IsDrive() {
		c.diagnoseDrive(ctx, t, d)
		return d
	}

	// 1. Allowlist + DNS.
	start := time.Now()
	ap, err := c.Allow.Resolve(ctx, defaultResolver, t.Host, t.Port)
	ms := time.Since(start).Milliseconds()
	if err != nil {
		state := HealthDown
		if errors.Is(err, ErrNotAllowed) {
			state = HealthBlocked
		}
		d.add(StepResolve, StepFail, ms, "%s", err.Error())
		d.skipRest(StepResolve, "not run: previous step failed")
		d.Health.State, d.Health.Error = state, err.Error()
		return d
	}
	d.add(StepResolve, StepOK, ms, "%s:%d → %s (allowed)", t.Host, t.Port, ap)

	// 2. TCP.
	start = time.Now()
	conn, err := (&net.Dialer{Timeout: dialTimeout}).DialContext(ctx, "tcp", ap.String())
	ms = time.Since(start).Milliseconds()
	if err != nil {
		d.add(StepTCP, StepFail, ms, "%s", err.Error())
		d.skipRest(StepTCP, "not run: previous step failed")
		d.Health.State, d.Health.Error = HealthDown, err.Error()
		return d
	}
	d.add(StepTCP, StepOK, ms, "port %d is open", t.Port)

	// 3. SSH handshake, aborted before authentication to read the host key.
	start = time.Now()
	var fp, algo string
	cfg := &ssh.ClientConfig{
		User:          t.Username,
		ClientVersion: clientVersion,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			fp, algo = Fingerprint(key), key.Type()
			return errScanDone
		},
	}
	_, _, _, herr := handshake(ctx, conn, ap.String(), cfg)
	conn.Close()
	ms = time.Since(start).Milliseconds()
	switch {
	case fp == "":
		msg := "server did not complete an SSH handshake"
		if herr != nil {
			msg = herr.Error()
		}
		d.add(StepHandshake, StepFail, ms, "%s", msg)
		d.skipRest(StepHandshake, "not run: previous step failed")
		d.Health.State, d.Health.Error = HealthDown, msg
		return d
	case t.HostKey == "":
		d.add(StepHandshake, StepWarn, ms, "host key %s (%s) is not pinned yet", fp, algo)
		d.skipRest(StepHandshake, "skipped: verify and pin the host key first, so credentials are never sent to an unverified server")
		d.Health.State = HealthUnverified
		return d
	case fp != t.HostKey:
		d.add(StepHandshake, StepFail, ms, "server presents %s but %s is pinned", fp, t.HostKey)
		d.skipRest(StepHandshake, "skipped: host key mismatch")
		d.Health.State, d.Health.Error = HealthHostKey, ErrHostKeyMismatch.Error()
		return d
	}
	d.add(StepHandshake, StepOK, ms, "host key matches pin (%s)", algo)

	// 4–5. Authenticate and start SFTP (one Connect; errors tell them apart).
	start = time.Now()
	sess, err := c.Connect(ctx, t, kp)
	ms = time.Since(start).Milliseconds()
	if err != nil {
		state := classify(err)
		if strings.Contains(err.Error(), "sftp subsystem") {
			d.add(StepAuth, StepOK, ms, "authenticated as %s", t.Username)
			d.add(StepSFTP, StepFail, 0, "%s", err.Error())
			d.skipRest(StepSFTP, "not run: previous step failed")
			state = HealthDown
		} else {
			d.add(StepAuth, StepFail, ms, "%s", authHint(t, err))
			d.skipRest(StepAuth, "not run: previous step failed")
		}
		d.Health.State, d.Health.Error = state, err.Error()
		return d
	}
	defer sess.Close()
	d.add(StepAuth, StepOK, ms, "authenticated as %s with %s", t.Username, credentialName(t, kp))
	d.add(StepSFTP, StepOK, 0, "SFTP subsystem ready")
	d.Health.LatencyMs = ms

	// 6. Base folder.
	start = time.Now()
	fi, err := sess.SFTP.Stat(t.BasePath)
	ms = time.Since(start).Milliseconds()
	switch {
	case err != nil:
		d.add(StepBasePath, StepWarn, ms, "%s: %s", t.BasePath, err.Error())
	case !fi.IsDir():
		d.add(StepBasePath, StepWarn, ms, "%s exists but is not a folder", t.BasePath)
	default:
		d.add(StepBasePath, StepOK, ms, "%s is a folder", t.BasePath)
		d.Health.BasePathExists = true
	}

	d.Health.State = HealthOK
	if time.Duration(d.Health.LatencyMs)*time.Millisecond > slowThreshold {
		d.Health.State = HealthSlow
	}
	return d
}

func credentialName(t *Target, kp *KeyProfile) string {
	switch t.AuthType {
	case AuthProfile:
		if kp != nil {
			return "key \"" + kp.Name + "\""
		}
		return "key profile"
	case AuthPassword:
		return "password"
	default:
		return "embedded key"
	}
}

// authHint turns common auth failures into actionable text.
func authHint(t *Target, err error) string {
	switch {
	case errors.Is(err, ErrNoProfile):
		return err.Error() + " — choose another key in the server settings"
	case strings.Contains(err.Error(), "unable to authenticate"):
		if t.AuthType == AuthPassword {
			return "the server rejected the password for " + t.Username
		}
		return "the server rejected the key for " + t.Username + " — is its public key in ~/.ssh/authorized_keys?"
	}
	return err.Error()
}

// Record stores an externally computed health result (e.g. from Diagnose).
func (m *Monitor) Record(h Health) {
	if h.State == HealthUnverified || h.State == HealthPending {
		m.Forget(h.TargetID)
		return
	}
	m.mu.Lock()
	m.results[h.TargetID] = h
	m.mu.Unlock()
}

// Drive step names.
const (
	StepCredential = "credential"
	StepToken      = "token"
	StepRoot       = "root"
	StepWrite      = "write"
)

var driveSteps = []string{StepCredential, StepToken, StepRoot, StepBasePath, StepWrite}

// diagnoseDrive checks a Drive target: key → OAuth token → root folder →
// base path → write access.
func (c *Config) diagnoseDrive(ctx context.Context, t *Target, d *Diagnosis) {
	fail := func(step string, state HealthState, err error, detail string) {
		d.add(step, StepFail, 0, "%s", detail)
		d.skipAfter(driveSteps, step, "not run: previous step failed")
		d.Health.State, d.Health.Error = state, err.Error()
	}
	if !c.Drive {
		fail(StepCredential, HealthBlocked, ErrDriveDisabled, ErrDriveDisabled.Error())
		return
	}
	tree, err := c.newDriveTree(ctx, t)
	if err != nil {
		fail(StepCredential, HealthAuth, err, err.Error())
		return
	}
	who := tree.email
	if t.Subject != "" {
		who += " acting as " + t.Subject
	}
	d.add(StepCredential, StepOK, 0, "service account %s", tree.email)

	start := time.Now()
	if err := tree.token(); err != nil {
		hint := err.Error()
		if t.Subject != "" {
			hint += " — is domain-wide delegation granted for the Drive scope?"
		}
		d.Steps = append(d.Steps, DiagStep{Name: StepToken, Status: StepFail, Ms: time.Since(start).Milliseconds(), Detail: hint})
		d.skipAfter(driveSteps, StepToken, "not run: previous step failed")
		d.Health.State, d.Health.Error = classify(err), err.Error()
		return
	}
	d.add(StepToken, StepOK, time.Since(start).Milliseconds(), "Google issued an access token for %s", who)

	start = time.Now()
	err = tree.loadRoot()
	ms := time.Since(start).Milliseconds()
	d.Health.LatencyMs = ms
	if err != nil {
		hint := err.Error()
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
			hint += " — share the folder (or add the shared drive member) " + tree.email
		}
		d.Steps = append(d.Steps, DiagStep{Name: StepRoot, Status: StepFail, Ms: ms, Detail: hint})
		d.skipAfter(driveSteps, StepRoot, "not run: previous step failed")
		d.Health.State, d.Health.Error = HealthDown, err.Error()
		if errors.Is(err, fs.ErrPermission) {
			d.Health.State = HealthAuth
		}
		return
	}
	kind := "folder"
	if tree.sharedDrv {
		kind = "shared drive"
	}
	d.add(StepRoot, StepOK, ms, "%s %q", kind, tree.root.Name)

	start = time.Now()
	fi, err := tree.Stat(t.BasePath)
	ms = time.Since(start).Milliseconds()
	switch {
	case err != nil:
		d.add(StepBasePath, StepWarn, ms, "%s: %s", t.BasePath, err.Error())
	case !fi.IsDir():
		d.add(StepBasePath, StepWarn, ms, "%s exists but is not a folder", t.BasePath)
	default:
		d.add(StepBasePath, StepOK, ms, "%s is a folder", t.BasePath)
		d.Health.BasePathExists = true
	}

	switch {
	case !tree.canWrite:
		d.add(StepWrite, StepWarn, 0, "read-only: %s cannot add files here (give it Content manager / Editor)", who)
	case !tree.sharedDrv && t.Subject == "":
		// Service accounts have no storage quota of their own, so uploads
		// into a My Drive folder fail even with Editor access.
		d.add(StepWrite, StepWarn, 0, "uploads will likely fail: service accounts cannot own files outside a shared drive — use a shared drive or set an impersonated user")
	default:
		d.add(StepWrite, StepOK, 0, "can add files")
	}

	d.Health.State = HealthOK
	if time.Duration(d.Health.LatencyMs)*time.Millisecond > slowThreshold {
		d.Health.State = HealthSlow
	}
}
