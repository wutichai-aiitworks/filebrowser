package agents

// Cross-language contract test: this Go client against the real Rust fbhub
// and filebrowser-agent binaries (hyper/filebrowser-agent). Build them with
// `cargo build` there, then:
//
//	FBHUB_BIN=…/target/debug/fbhub FBAGENT_BIN=…/target/debug/filebrowser-agent \
//	  go test ./agents/ -run TestRealFbhub -v
//
// Skipped when the variables are unset.

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func field(out, label string) string {
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		if l := sc.Text(); strings.HasPrefix(l, label) {
			f := strings.Fields(l)
			return f[len(f)-1]
		}
	}
	return ""
}

func run(t *testing.T, bin string, args ...string) string {
	t.Helper()
	out, err := exec.Command(bin, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", filepath.Base(bin), args, err, out)
	}
	return string(out)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func kindOf(err error) Kind {
	if e, ok := AsError(err); ok {
		return e.Kind
	}
	return -1
}

func TestRealFbhub(t *testing.T) {
	hubBin, agentBin := os.Getenv("FBHUB_BIN"), os.Getenv("FBAGENT_BIN")
	if hubBin == "" || agentBin == "" {
		t.Skip("set FBHUB_BIN and FBAGENT_BIN to run against the real binaries")
	}
	dir, err := os.MkdirTemp("", "fbhub")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := func(n string) string { return filepath.Join(dir, n) }

	hubPin := field(run(t, hubBin, "keygen", "--key", p("hub.key")), "hub pin:")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	cfg := fmt.Sprintf("key = %q\nlisten = %q\nallow = [\"127.0.0.0/8\"]\nstate = %q\nheartbeat_secs = 1\n"+
		"[control]\nsocket = %q\nallow_uids = [%d]\n", p("hub.key"), addr, p("state.json"), p("c.sock"), os.Getuid())
	if err := os.WriteFile(p("hub.toml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	hub := exec.Command(hubBin, "run", "--config", p("hub.toml"))
	if err := hub.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hub.Process.Kill(); _ = hub.Wait() })
	waitFor(t, "control socket", func() bool { _, err := os.Stat(p("c.sock")); return err == nil })

	c, err := Dial(p("c.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx := context.Background()

	st, err := c.Status(ctx)
	if err != nil || st.HubPin != hubPin {
		t.Fatalf("Status = %+v, %v (want pin %s)", st, err, hubPin)
	}

	// Real hub errors map onto the right kinds.
	if _, err := c.IssueToken(ctx, "bad name", "", 0); kindOf(err) != KindInvalid {
		t.Fatalf("invalid name: %v", err)
	}
	iss, err := c.IssueToken(ctx, "web-1", "", 0)
	if err != nil || !strings.HasPrefix(iss.Enrollment, "fbe1."+iss.TokenID+".") || !ValidTokenID(iss.TokenID) {
		t.Fatalf("IssueToken = %+v, %v", iss, err)
	}
	if _, err := c.IssueToken(ctx, "web-1", "", 0); kindOf(err) != KindConflict {
		t.Fatalf("duplicate name: %v", err)
	}
	spare, err := c.IssueToken(ctx, "spare", "", 60)
	if err != nil {
		t.Fatal(err)
	}
	if was, err := c.CancelToken(ctx, spare.TokenID); err != nil || !was {
		t.Fatalf("CancelToken = %t, %v", was, err)
	}

	// Enroll with the real agent binary.
	out := run(t, agentBin, "enroll", iss.Enrollment, "--key", p("a.key"), "--config", p("agent.toml"))
	id, fp := field(out, "agent id:"), field(out, "fingerprint:")
	if !ValidAgentID(id) || !ValidPin(fp) {
		t.Fatalf("enroll output:\n%s", out)
	}
	recs, toks, err := c.Enrollments(ctx)
	if err != nil || len(recs) != 1 || recs[0].AgentID != id || recs[0].State != StatePending || len(toks) != 0 {
		t.Fatalf("Enrollments = %+v %+v, %v", recs, toks, err)
	}

	if _, err := c.Approve(ctx, id, hubPin); kindOf(err) != KindConflict {
		t.Fatalf("approve with the wrong fingerprint: %v", err)
	}
	if _, err := c.Approve(ctx, "aaaaaaaaaaaaaaaaaaaaaaaaaa", fp); kindOf(err) != KindNotFound {
		t.Fatalf("approve unknown agent: %v", err)
	}
	rec, err := c.Approve(ctx, id, fp)
	if err != nil || rec.State != StateActive || rec.Name != "web-1" {
		t.Fatalf("Approve = %+v, %v", rec, err)
	}

	agent := exec.Command(agentBin, "run", "--config", p("agent.toml"))
	if err := agent.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- agent.Wait() }()
	t.Cleanup(func() { _ = agent.Process.Kill() })

	live := func() bool {
		ss, err := c.Sessions(ctx)
		return err == nil && len(ss) == 1 && ss[0].AgentID == id && ss[0].LastHeartbeatUnixMs > 0
	}
	waitFor(t, "session with heartbeat", live)
	if was, err := c.Disconnect(ctx, id); err != nil || !was {
		t.Fatalf("Disconnect = %t, %v", was, err)
	}
	waitFor(t, "reconnect", live)

	rec, was, err := c.Revoke(ctx, id)
	if err != nil || !was || rec.State != StateRevoked {
		t.Fatalf("Revoke = %+v %t, %v", rec, was, err)
	}
	select {
	case err := <-exited:
		ee, ok := err.(*exec.ExitError)
		if !ok || ee.Sys().(syscall.WaitStatus).ExitStatus() != 3 {
			t.Fatalf("agent exit = %v, want status 3", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("agent kept running after revoke")
	}
	if _, err := os.Stat(p("a.key")); !os.IsNotExist(err) {
		t.Fatalf("revoked key still on disk: %v", err)
	}
	if _, _, err := c.Revoke(ctx, id); kindOf(err) != KindConflict {
		t.Fatalf("second revoke: %v", err)
	}

	// A hub that doesn't list our uid drops the connection before any
	// HTTP/2 byte; the admin gets the actionable hint, not transport noise.
	_ = hub.Process.Kill()
	_ = hub.Wait()
	_ = os.Remove(p("c.sock"))
	locked := strings.Replace(cfg, fmt.Sprintf("allow_uids = [%d]", os.Getuid()), fmt.Sprintf("allow_uids = [%d]", os.Getuid()+1), 1)
	if err := os.WriteFile(p("hub.toml"), []byte(locked), 0o600); err != nil {
		t.Fatal(err)
	}
	hub2 := exec.Command(hubBin, "run", "--config", p("hub.toml"))
	if err := hub2.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hub2.Process.Kill(); _ = hub2.Wait() })
	waitFor(t, "control socket", func() bool { _, err := os.Stat(p("c.sock")); return err == nil })
	c2, err := Dial(p("c.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	_, err = c2.Status(ctx)
	e, ok := AsError(err)
	if !ok || e.Kind != KindUnavailable || !strings.Contains(e.Msg, "allow_uids") {
		t.Fatalf("uid not allowed: %v", err)
	}
}
