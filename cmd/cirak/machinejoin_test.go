package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/machine"
)

// ADR-042 M1.2: `cirak machine join` against a library hub on loopback. Fake keys, a temporary state directory.

type joinRig struct {
	h    *machine.Hub
	p    *machine.Pairing
	key  *machine.ServerKey
	reg  *machine.FileRegistry
	addr string
}

func newJoinRig(t *testing.T) *joinRig {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	reg, err := machine.OpenFileRegistry(filepath.Join(dir, "registry.json"), true)
	if err != nil {
		t.Fatal(err)
	}
	key, _ := machine.NewServerKey()
	h := machine.NewHub(reg, nil)
	addr, err := h.Serve("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	return &joinRig{h: h, p: h.EnablePairing(key, reg, "nodes.test"), key: key, reg: reg, addr: addr}
}

func noEnv(string) string { return "" }

func TestMachineJoinPairsAfterTheOwnersApprovalAndSavesAPrivateIdentity(t *testing.T) {
	r := newJoinRig(t)
	code, _, _ := r.p.NewCode("default")
	state := filepath.Join(t.TempDir(), "state")
	var out, errb bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- runMachineJoin(context.Background(), []string{"nodes.test", "--code", code, "--server-key", r.key.Fingerprint(), "--name", "laptop", "--dial", r.addr, "--state-dir", state}, noEnv, &out, &errb, func(o *machine.JoinOptions) { o.Poll = 10 * time.Millisecond })
	}()
	for i := 0; i < 300 && len(r.p.Pending("default")) == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Join(state, "machine.json")); err == nil {
		t.Fatal("an identity was saved before the owner approved")
	}
	if err := r.p.Approve("default", "laptop"); err != nil {
		t.Fatal(err)
	}
	if c := <-done; c != 0 {
		t.Fatalf("exit %d: %s", c, errb.String())
	}
	if !strings.Contains(out.String(), "joined as \"laptop\"") || !strings.Contains(out.String(), r.key.Fingerprint()) {
		t.Fatalf("%q", out.String())
	}
	if strings.Contains(out.String()+errb.String(), code) {
		t.Fatal("the code was printed")
	}
	j, err := machine.LoadJoined(state)
	if err != nil || j.ID != "laptop" {
		t.Fatalf("%+v %v", j, err)
	}
	if fi, _ := os.Stat(filepath.Join(state, "machine.json")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	// a second join into the same directory does not replace the identity
	out.Reset()
	errb.Reset()
	if c := runMachineJoin(context.Background(), []string{"nodes.test", "--code", code, "--server-key", r.key.Fingerprint(), "--name", "laptop", "--dial", r.addr, "--state-dir", state}, noEnv, &out, &errb, nil); c == 0 || !strings.Contains(errb.String(), "already holds") {
		t.Fatalf("exit %d: %s", c, errb.String())
	}
}

func TestMachineJoinWithAnotherFingerprintStopsBeforeTheCodeAndSavesNothing(t *testing.T) {
	r := newJoinRig(t)
	code, _, _ := r.p.NewCode("default")
	other, _ := machine.NewServerKey()
	state := filepath.Join(t.TempDir(), "state")
	var out, errb bytes.Buffer
	c := runMachineJoin(context.Background(), []string{"nodes.test", "--code", code, "--server-key", other.Fingerprint(), "--name", "laptop", "--dial", r.addr, "--state-dir", state}, noEnv, &out, &errb, nil)
	if c == 0 || !strings.Contains(errb.String(), "NOT the one in the join command") || !strings.Contains(errb.String(), "Nothing derived from the code was sent") {
		t.Fatalf("exit %d: %s", c, errb.String())
	}
	if _, err := os.Stat(state); err == nil {
		t.Fatal("a state directory was made for a refused join")
	}
	if len(r.p.Pending("default")) != 0 {
		t.Fatal("the server saw a join")
	}
}

func TestMachineJoinUsageAndTheDefaultStateDirectory(t *testing.T) {
	var out, errb bytes.Buffer
	if c := runMachine(nil, noEnv, &out, &errb); c != 2 {
		t.Fatalf("%d", c)
	}
	if c := runMachineJoin(context.Background(), []string{"--code", "x"}, noEnv, &out, &errb, nil); c != 2 {
		t.Fatalf("a missing host: %d", c)
	}
	env := func(k string) string {
		return map[string]string{"HOME": "/home/x", "XDG_STATE_HOME": ""}[k]
	}
	if d := machineStateDir(env); d != "/home/x/.local/state/cirak/machine" {
		t.Fatal(d)
	}
	if d := machineStateDir(func(k string) string { return map[string]string{"XDG_STATE_HOME": "/s"}[k] }); d != "/s/cirak/machine" {
		t.Fatal(d)
	}
	if machineStateDir(noEnv) != "" || machineStateDir(func(k string) string { return map[string]string{"HOME": "rel"}[k] }) != "" {
		t.Fatal("a state directory without an absolute HOME")
	}
	if sanitizeMachineName("My-Laptop.local") != "my-laptop-local" || sanitizeMachineName("..x") != "x" || len(sanitizeMachineName(strings.Repeat("a", 80))) != 32 {
		t.Fatal("sanitize")
	}
}
