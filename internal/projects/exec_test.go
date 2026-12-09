package projects

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ADR-033 S2: the real runner starts git itself, never a shell, with exactly the environment it is given, and kills the whole process group on a timeout.
// A shell script stands in for git so nothing here touches a network.

func fakeGit(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "fakegit")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestExecRunnerPassesArgvVerbatimAndTheClosedEnvironment(t *testing.T) {
	out := t.TempDir()
	t.Setenv("SECRET_CANARY", "CANARY-VALUE")
	t.Setenv("GIT_DIR", "/evil")
	t.Setenv("HTTPS_PROXY", "http://proxy.invalid")
	git := fakeGit(t, "for a in \"$@\"; do printf '%s\\n' \"$a\"; done > "+out+"/argv\nenv > "+out+"/env\npwd > "+out+"/pwd\nexit 0\n")
	r := &ExecRunner{Path: git}
	evil := "a b;touch " + out + "/pwned"
	res, err := r.Run(context.Background(), RunSpec{Argv: []string{"git", "clone", "--", evil}, Env: []string{"HOME=/priv", "LC_ALL=C", "PATH=/usr/bin:/bin"}, Dir: out})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("run: %+v %v", res, err)
	}
	argv, _ := os.ReadFile(filepath.Join(out, "argv"))
	if string(argv) != "clone\n--\n"+evil+"\n" {
		t.Fatalf("argv arrived as %q: git's arguments are passed verbatim, no shell parses them", argv)
	}
	if _, err := os.Stat(filepath.Join(out, "pwned")); err == nil {
		t.Fatal("a shell interpreted an argument")
	}
	env, _ := os.ReadFile(filepath.Join(out, "env"))
	for _, bad := range []string{"SECRET_CANARY", "CANARY-VALUE", "GIT_DIR", "HTTPS_PROXY", "/evil"} {
		if strings.Contains(string(env), bad) {
			t.Errorf("the environment of git holds %q:\n%s", bad, env)
		}
	}
	if !strings.Contains(string(env), "HOME=/priv") {
		t.Errorf("the given environment did not arrive:\n%s", env)
	}
	if pwd, _ := os.ReadFile(filepath.Join(out, "pwd")); strings.TrimSpace(string(pwd)) != out {
		t.Errorf("working directory %q", pwd)
	}
}

func TestExecRunnerReportsTheExitCodeAndNotStarted(t *testing.T) {
	r := &ExecRunner{Path: fakeGit(t, "exit 128\n")}
	res, err := r.Run(context.Background(), RunSpec{Argv: []string{"git", "clone"}, Env: []string{"PATH=/usr/bin:/bin"}, Dir: t.TempDir()})
	if err != nil || res.ExitCode != 128 {
		t.Fatalf("exit code: %+v %v", res, err)
	}
	r = &ExecRunner{Path: filepath.Join(t.TempDir(), "no-such-git")}
	if _, err := r.Run(context.Background(), RunSpec{Argv: []string{"git", "clone"}, Env: nil, Dir: t.TempDir()}); !errors.Is(err, ErrNotStarted) {
		t.Fatalf("a missing git is ErrNotStarted: %v", err)
	}
	r = &ExecRunner{}
	if _, err := r.Run(context.Background(), RunSpec{Argv: []string{"git"}}); !errors.Is(err, ErrNotStarted) {
		t.Fatalf("no path configured: %v", err)
	}
}

// A timeout kills the whole process group: a child that git started does not survive, and Run returns the context error promptly.
func TestExecRunnerKillsTheProcessGroupOnTimeout(t *testing.T) {
	out := t.TempDir()
	git := fakeGit(t, "sleep 30 &\necho $! > "+out+"/child\nwait\n")
	r := &ExecRunner{Path: git}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := r.Run(ctx, RunSpec{Argv: []string{"git", "clone"}, Env: []string{"PATH=/usr/bin:/bin"}, Dir: out})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout: %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("Run returned after %v", d)
	}
	pid, _ := os.ReadFile(filepath.Join(out, "child"))
	if len(strings.TrimSpace(string(pid))) == 0 {
		t.Fatal("the fake git never started its child")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat("/proc/" + strings.TrimSpace(string(pid))); err != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the child %s of git survived the timeout", strings.TrimSpace(string(pid)))
}

// The output of git is read through a size cap and never kept: a chatty git cannot grow memory and nothing of it reaches the result.
func TestExecRunnerDiscardsAndBoundsTheOutput(t *testing.T) {
	r := &ExecRunner{Path: fakeGit(t, "head -c 20000000 /dev/zero | tr '\\0' 'x'\necho TOKEN-IN-OUTPUT >&2\nexit 0\n")}
	res, err := r.Run(context.Background(), RunSpec{Argv: []string{"git", "clone"}, Env: []string{"PATH=/usr/bin:/bin"}, Dir: t.TempDir()})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("chatty git: %+v %v", res, err)
	}
}
