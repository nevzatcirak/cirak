//go:build linux

package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// HOTFIX-HOLDER (#1930), RED first with REAL processes: an agent built from this tree scans the real /proc. The real `cirak-ws-run idle` (the container's main process) and a real relay run
// from the same bin directory and count as no Claude; a stand-in at <volume>/bin/claude does. The fakes of the Docker provider had no main process, so this was never seen before a host.

func build(t *testing.T, pkg, out string) {
	t.Helper()
	cmd := exec.Command("go", "build", "-o", out, pkg)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build %s: %v\n%s", pkg, err, b)
	}
}

func holders(t *testing.T, agent, vol, dir string) string {
	t.Helper()
	cmd := exec.Command(agent, "holders", dir, "0123456789abcdef0123456789abcdef")
	cmd.Env = []string{envAppsMount + "=" + vol}
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("the agent: %v (%s)", err, out.String())
	}
	return out.String()
}

func TestTheRealAgentCountsTheStandInClaudeButNotTheWrappersIdleMainProcessOrRelay(t *testing.T) {
	if testing.Short() {
		t.Skip("builds two binaries")
	}
	vol := t.TempDir()
	if err := os.Chmod(vol, 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(vol, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	agent, wrapper := filepath.Join(bin, "cirak-ws-agent"), filepath.Join(bin, "cirak-ws-run")
	build(t, ".", agent)
	build(t, "../cirak-ws-run", wrapper)
	work := t.TempDir()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	start := func(name string, args ...string) *exec.Cmd {
		c := exec.CommandContext(ctx, name, args...)
		c.Dir = work // the container's main process and a relay run in /work or /
		c.Env = []string{}
		c.Stdin = nil
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cancel(); _ = c.Wait() })
		return c
	}
	idle := start(wrapper, "idle")
	// a relay needs a listener on one of its ports and a stdin that stays open
	if ln, err := net.Listen("tcp", "127.0.0.1:4096"); err == nil {
		defer ln.Close()
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				go func() { _, _ = io.Copy(io.Discard, c) }()
			}
		}()
		pr, pw := io.Pipe()
		defer pw.Close()
		r := exec.CommandContext(ctx, wrapper, "relay", "4096")
		r.Dir, r.Env, r.Stdin = work, []string{}, pr
		if err := r.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cancel(); _ = r.Wait() })
	} else {
		t.Log("port 4096 is taken on this machine: no relay in this run")
	}
	time.Sleep(300 * time.Millisecond) // both have exec'd
	if _, err := os.Stat("/proc/" + strconv.Itoa(idle.Process.Pid) + "/exe"); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(holders(t, agent, vol, work)); !strings.Contains(got, `"verdict":"none"`) {
		t.Fatalf("the wrapper's idle main process (and relay) counted as a Claude: %s", got)
	}

	// a stand-in at <volume>/bin/claude, the one file of the family: found
	sleeper, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep")
	}
	b, err := os.ReadFile(sleeper)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "claude"), b, 0o755); err != nil {
		t.Fatal(err)
	}
	start(filepath.Join(bin, "claude"), "300")
	time.Sleep(300 * time.Millisecond)
	if got := strings.TrimSpace(holders(t, agent, vol, work)); !strings.Contains(got, `"verdict":"found"`) {
		t.Fatalf("a Claude at bin/claude was not found: %s", got)
	}
}
