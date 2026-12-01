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
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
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
	must(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	must(t, os.Chmod(dir, 0o700))
	p := func(n string) string { return filepath.Join(dir, n) }

	hubPin := field(run(t, hubBin, "keygen", "--key", p("hub.key")), "hub pin:")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	addr := ln.Addr().String()
	_ = ln.Close()
	cfg := fmt.Sprintf("key = %q\nlisten = %q\nallow = [\"127.0.0.0/8\"]\nstate = %q\nheartbeat_secs = 1\n"+
		"[control]\nsocket = %q\nallow_uids = [%d]\nadmin_uids = [%d]\n", p("hub.key"), addr, p("state.json"), p("c.sock"), os.Getuid(), os.Getuid())
	must(t, os.WriteFile(p("hub.toml"), []byte(cfg), 0o600))
	hub := exec.Command(hubBin, "run", "--config", p("hub.toml"))
	must(t, hub.Start())
	t.Cleanup(func() { _ = hub.Process.Kill(); _ = hub.Wait() })
	waitFor(t, "control socket", func() bool { _, err := os.Stat(p("c.sock")); return err == nil })

	c, err := Dial(p("c.sock"))
	must(t, err)
	defer c.Close()
	ctx := context.Background()

	st, err := c.Status(ctx)
	failIf(t, err != nil || st.HubPin != hubPin, "Status = %+v, %v (want pin %s)", st, err, hubPin)

	// Real hub errors map onto the right kinds.
	if _, err := c.IssueToken(ctx, "bad name", "", 0); kindOf(err) != KindInvalid {
		t.Fatalf("invalid name: %v", err)
	}
	iss, err := c.IssueToken(ctx, "web-1", "", 0)
	failIf(t, err != nil || !strings.HasPrefix(iss.Enrollment, "fbe1."+iss.TokenID+".") || !ValidTokenID(iss.TokenID), "IssueToken = %+v, %v", iss, err)
	if _, err := c.IssueToken(ctx, "web-1", "", 0); kindOf(err) != KindExists {
		t.Fatalf("duplicate name: %v", err)
	}
	spare, err := c.IssueToken(ctx, "spare", "", 60)
	must(t, err)
	if was, err := c.CancelToken(ctx, spare.TokenID); err != nil || !was {
		t.Fatalf("CancelToken = %t, %v", was, err)
	}

	// Enroll with the real agent binary.
	out := run(t, agentBin, "enroll", iss.Enrollment, "--key", p("a.key"), "--config", p("agent.toml"))
	id, fp := field(out, "agent id:"), field(out, "fingerprint:")
	failIf(t, !ValidAgentID(id) || !ValidPin(fp), "enroll output:\n%s", out)
	recs, toks, err := c.Enrollments(ctx)
	failIf(t, err != nil || len(recs) != 1 || recs[0].AgentID != id || recs[0].State != StatePending || len(toks) != 0, "Enrollments = %+v %+v, %v", recs, toks, err)

	if _, err := c.Approve(ctx, id, hubPin); kindOf(err) != KindConflict {
		t.Fatalf("approve with the wrong fingerprint: %v", err)
	}
	if _, err := c.Approve(ctx, "aaaaaaaaaaaaaaaaaaaaaaaaaa", fp); kindOf(err) != KindNotFound {
		t.Fatalf("approve unknown agent: %v", err)
	}
	rec, err := c.Approve(ctx, id, fp)
	failIf(t, err != nil || rec.State != StateActive || rec.Name != "web-1", "Approve = %+v, %v", rec, err)

	// P2: export a root, with a deny glob and a symlink out of it.
	data := p("data")
	must(t, os.MkdirAll(filepath.Join(data, "sub"), 0o755))
	big := make([]byte, 700_000)
	for i := range big {
		big[i] = byte(i % 251)
	}
	must(t, os.WriteFile(filepath.Join(data, "sub", "big.bin"), big, 0o644))
	must(t, os.WriteFile(filepath.Join(data, "id.pem"), []byte("nope"), 0o644))
	must(t, os.WriteFile(p("outside.txt"), []byte("SECRET"), 0o644))
	must(t, os.Symlink(p("outside.txt"), filepath.Join(data, "escape")))
	f, err := os.OpenFile(p("agent.toml"), os.O_APPEND|os.O_WRONLY, 0)
	must(t, err)
	up, gate := p("up"), p("gate")
	must(t, os.MkdirAll(up, 0o755))
	must(t, os.MkdirAll(gate, 0o755))
	must(t, os.WriteFile(filepath.Join(gate, "g.txt"), []byte("old"), 0o644))
	must(t, os.WriteFile(filepath.Join(gate, "h.txt"), []byte("hhh"), 0o644))
	pk := newTestPasskey(t)
	_, err = fmt.Fprintf(f, "\n[[roots]]\nname = \"data\"\npath = %q\n"+
		"\n[[roots]]\nname = \"up\"\npath = %q\nmode = \"rw\"\nchmod = true\nmax_file_bytes = 1000\n"+
		"\n[[roots]]\nname = \"gate\"\npath = %q\nmode = \"rw\"\noverwrite = \"passkey\"\nrename = \"passkey\"\n%s",
		data, up, gate, pk.approverTOML(t))
	_ = f.Close()
	must(t, err)

	agent := exec.Command(agentBin, "run", "--config", p("agent.toml"))
	must(t, agent.Start())
	exited := make(chan error, 1)
	go func() { exited <- agent.Wait() }()
	t.Cleanup(func() { _ = agent.Process.Kill() })

	live := func() bool {
		ss, err := c.Sessions(ctx)
		return err == nil && len(ss) == 1 && ss[0].AgentID == id && ss[0].LastHeartbeatUnixMs > 0
	}
	waitFor(t, "session with heartbeat", live)

	ss, _ := c.Sessions(ctx)
	if pol := ss[0].Policy; pol == nil || len(pol.Roots) != 3 || pol.Roots[0].Name != "data" || pol.Roots[0].Mode != "ro" || pol.Roots[1].Mode != "rw" || !pol.Roots[1].Chmod || pol.Roots[1].MaxFileBytes != 1000 ||
		pol.Roots[1].Overwrite != "allow" || pol.Roots[2].Overwrite != "passkey" || pol.Roots[2].Rename != "passkey" {
		t.Fatalf("policy = %+v", ss[0].Policy)
	}
	fctx := WithCaller(ctx, "admin", "it-1")
	top, err := c.ReadDir(fctx, id, "/")
	failIf(t, err != nil || len(top.Entries) != 3, "ReadDir / = %+v, %v", top, err)
	ls, err := c.ReadDir(fctx, id, "/data")
	names := map[string]FileKind{}
	for _, e := range ls.Entries {
		names[e.Name] = e.Kind
	}
	failIf(t, err != nil || names["sub"] != KindDir || names["escape"] != KindSymlink || len(names) != 2, "ReadDir /data = %+v, %v (the .pem must be hidden)", ls, err)
	for path, want := range map[string]Kind{"/data/escape": KindDenied, "/data/id.pem": KindDenied, "/data/nope": KindNotFound, "/nope": KindNotFound} {
		if _, err := c.Stat(fctx, id, path); kindOf(err) != want {
			t.Fatalf("Stat %s: %v (want kind %d)", path, err, want)
		}
	}
	if _, err := c.Stat(fctx, id, "/data/../outside.txt"); kindOf(err) != KindInvalid {
		t.Fatalf("traversal reached the agent: %v", err)
	}
	rd, err := c.Open(fctx, id, "/data/sub/big.bin", 0, 0)
	must(t, err)
	got, err := io.ReadAll(rd)
	failIf(t, err != nil || !bytes.Equal(got, big), "Open read %d bytes, %v", len(got), err)
	tree := NewTree(fctx, c, id)
	rc, err := tree.Open("/data/sub/big.bin")
	must(t, err)
	if n, err := io.Copy(io.Discard, rc); err != nil || n != int64(len(big)) {
		t.Fatalf("tree open: %d, %v", n, err)
	}
	if _, err := tree.Open("/data/escape"); err == nil {
		t.Fatal("symlink out of the root opened through the tree")
	}
	realWrites(t, tree, up)
	realApprovals(fctx, t, c, id, gate, pk)

	if was, err := c.Disconnect(ctx, id); err != nil || !was {
		t.Fatalf("Disconnect = %t, %v", was, err)
	}
	waitFor(t, "reconnect", live)

	// P4: rotate the agent's key. Its ID follows the key; the old key is
	// retired and the key file on the target now holds the new one.
	oldID := id
	rot, err := c.RotateKey(ctx, id)
	failIf(t, err != nil || !rot.Completed || rot.NewAgentID == oldID || !ValidAgentID(rot.NewAgentID), "RotateKey = %+v, %v", rot, err)
	id = rot.NewAgentID
	if got := field(run(t, agentBin, "fingerprint", "--key", p("a.key")), "agent id:"); got != id {
		t.Fatalf("key file holds %s, want %s", got, id)
	}
	waitFor(t, "session under the new key", live)
	recs, _, _ = c.Enrollments(ctx)
	failIf(t, len(recs) != 1 || recs[0].AgentID != id || recs[0].RotatedUnixMs == 0 || recs[0].RotationPending, "after rotation: %+v", recs)
	if _, err := c.RotateKey(ctx, oldID); kindOf(err) != KindUnavailable {
		t.Fatalf("rotating the retired ID: %v", err)
	}

	rec, was, err := c.Revoke(ctx, id)
	failIf(t, err != nil || !was || rec.State != StateRevoked, "Revoke = %+v %t, %v", rec, was, err)
	select {
	case err := <-exited:
		ee, ok := err.(*exec.ExitError)
		failIf(t, !ok || ee.Sys().(syscall.WaitStatus).ExitStatus() != 3, "agent exit = %v, want status 3", err)
	case <-time.After(15 * time.Second):
		t.Fatal("agent kept running after revoke")
	}
	if _, err := os.Stat(p("a.key")); !os.IsNotExist(err) {
		t.Fatalf("revoked key still on disk: %v", err)
	}
	if _, _, err := c.Revoke(ctx, id); kindOf(err) != KindConflict {
		t.Fatalf("second revoke: %v", err)
	}

	uid, other := fmt.Sprintf("[%d]", os.Getuid()), fmt.Sprintf("[%d]", os.Getuid()+1)
	restart := func(conf string) *Client {
		_ = hub.Process.Kill()
		_ = hub.Wait()
		_ = os.Remove(p("c.sock"))
		must(t, os.WriteFile(p("hub.toml"), []byte(conf), 0o600))
		hub = exec.Command(hubBin, "run", "--config", p("hub.toml"))
		must(t, hub.Start())
		h := hub
		t.Cleanup(func() { _ = h.Process.Kill(); _ = h.Wait() })
		waitFor(t, "control socket", func() bool { _, err := os.Stat(p("c.sock")); return err == nil })
		c, err := Dial(p("c.sock"))
		must(t, err)
		t.Cleanup(func() { c.Close() })
		return c
	}

	// B3: filebrowser's uid without admin_uids (the default) reads, but
	// can't change the fleet; fbhub says how to do it instead.
	plain := restart(strings.Replace(cfg, "admin_uids = "+uid, "admin_uids = "+other, 1))
	_, err = plain.Status(ctx)
	must(t, err)
	_, err = plain.IssueToken(ctx, "web-9", "", 60)
	e, ok := AsError(err)
	failIf(t, !ok || e.Kind != KindDenied || !strings.Contains(e.Msg, "fbhub admin"), "non-admin issue: %v", err)

	// A hub that doesn't list our uid drops the connection before any
	// HTTP/2 byte; the admin gets the actionable hint, not transport noise.
	c2 := restart(strings.ReplaceAll(cfg, uid, other))
	_, err = c2.Status(ctx)
	e, ok = AsError(err)
	failIf(t, !ok || e.Kind != KindUnavailable || !strings.Contains(e.Msg, "allow_uids"), "uid not allowed: %v", err)
}

// realWrites drives P3 writes through the real binaries: the "up" root is
// rw with chmod and a 1000-byte cap; "data" is read-only.
func realWrites(t *testing.T, tree *Tree, up string) {
	t.Helper()
	body := strings.Repeat("x", 600)
	mtime := time.UnixMilli(1_600_000_000_000)
	if err := tree.MkdirAll("/up/a/b"); err != nil {
		t.Fatal(err)
	}
	if err := tree.Put("/up/a/b/f.txt", strings.NewReader(body), -1, false, mtime); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(up, "a/b/f.txt"))
	st, _ := os.Stat(filepath.Join(up, "a/b/f.txt"))
	if err != nil || string(got) != body || !st.ModTime().Equal(mtime) {
		t.Fatalf("uploaded file: %d bytes, %v, mtime %v", len(got), err, st.ModTime())
	}
	if err := tree.Put("/up/a/b/f.txt", strings.NewReader("no"), -1, false, time.Time{}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("overwrite without replace: %v", err)
	}
	if err := tree.Put("/up/a/b/f.txt", strings.NewReader("yes"), -1, true, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := tree.Put("/up/big", strings.NewReader(strings.Repeat("y", 1001)), -1, false, time.Time{}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over max_file_bytes: %v", err)
	}
	if err := tree.CreateExcl("/up/empty"); err != nil {
		t.Fatal(err)
	}
	if err := tree.Rename("/up/empty", "/up/a/moved", false); err != nil {
		t.Fatal(err)
	}
	if err := tree.Chmod("/up/a/moved", 0o600); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(up, "a/moved")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("chmod: %v %v", st, err)
	}
	if err := tree.Put("/data/x", strings.NewReader("x"), -1, false, time.Time{}); kindOf(err) != KindDenied {
		t.Fatalf("write to a read-only root: %v", err)
	}
	if err := tree.Remove("/up/a/moved"); !errors.Is(err, ErrNoDelete) {
		t.Fatalf("delete: %v", err)
	}
	entries, _ := os.ReadDir(up)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".fbagent-put-") || e.Name() == "big" {
			t.Fatalf("left behind: %s", e.Name())
		}
	}
}
