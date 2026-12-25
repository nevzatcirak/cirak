//go:build linux

package wsrun

import (
	"bytes"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// ADR-038 A1 CS2: `cirak-ws-run serve-code <idle-seconds>`. The tests give the wrapper a stand-in for code-server (a shell script that execs this test binary as a small TCP
// server), a Dial of their own that maps 127.0.0.1:8080 to the stand-in's real port, and a counter of connections: no real port 8080, no real code-server.

// codeStandIn is the stand-in server (helper mode "code-standin" of TestMain): it listens, publishes its port, and ends on SIGTERM.
func codeStandIn() int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 3
	}
	_ = os.WriteFile(os.Getenv("CODE_STANDIN_PORTFILE"), []byte(strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)), 0o600)
	for {
		c, err := ln.Accept()
		if err != nil {
			return 0
		}
		_ = c.Close()
	}
}

type codeRig struct {
	dir, portfile, bin, argsFile, envFile string
	started                               atomic.Int32
	conns                                 atomic.Int32
	out, errb                             bytes.Buffer
}

// newCodeRig makes the stand-in script: it records its arguments and its environment, then becomes the stand-in server (this test binary).
func newCodeRig(t *testing.T, body string) *codeRig {
	t.Helper()
	d := t.TempDir()
	r := &codeRig{dir: d, portfile: filepath.Join(d, "port"), bin: filepath.Join(d, "code-server"), argsFile: filepath.Join(d, "args"), envFile: filepath.Join(d, "env")}
	script := "#!/bin/sh\n" + `printf '%s\n' "$@" > ` + r.argsFile + "\n/usr/bin/env > " + r.envFile + "\n" + body + "\n"
	if body == "" {
		script = "#!/bin/sh\n" + `printf '%s\n' "$@" > ` + r.argsFile + "\n/usr/bin/env > " + r.envFile + "\nWSRUN_HELPER=code-standin CODE_STANDIN_PORTFILE=" + r.portfile + " exec " + os.Args[0] + "\n"
	}
	if err := os.WriteFile(r.bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *codeRig) port() string {
	b, err := os.ReadFile(r.portfile)
	if err != nil {
		return ""
	}
	return string(b)
}

func (r *codeRig) opts() Options {
	return Options{
		Stdout: &r.out, Stderr: &r.errb, Env: []string{"PATH=/x", "SECRET_TOKEN=CANARY", "HTTPS_PROXY=http://cirak-px-ws:3128", "https_proxy=http://cirak-px-ws:3128", "CLAUDE_CODE_OAUTH_TOKEN=CANARY2"},
		Dir: r.dir, CodeBin: r.bin, CodeTick: 20 * time.Millisecond, CodeStartBound: 3 * time.Second, CodeIdleScale: 0.001,
		CodeEstablished: func(port int) (int, error) {
			if port != 8080 {
				return 0, errors.New("a port that is not code-server's")
			}
			return int(r.conns.Load()), nil
		},
		Dial: func(network, addr string) (net.Conn, error) {
			p := r.port()
			if network != "tcp" || addr != "127.0.0.1:8080" || p == "" {
				return nil, errors.New("no route")
			}
			return net.Dial("tcp", "127.0.0.1:"+p)
		},
	}
}

type safeBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *safeBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func standInAlive(r *codeRig) bool {
	p := r.port()
	if p == "" {
		return false
	}
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+p, time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func TestServeCodeRefusesEveryCommandLineButTheOneAndStartsNothing(t *testing.T) {
	for _, argv := range [][]string{{"serve-code"}, {"serve-code", "299"}, {"serve-code", "28801"}, {"serve-code", "0"}, {"serve-code", "-300"}, {"serve-code", "0300"}, {"serve-code", "+300"},
		{"serve-code", "300", "--auth", "none"}, {"serve-code", "3e2"}, {"serve-code", ""}, {"serve-code", "300 "}} {
		r := newCodeRig(t, "touch "+filepath.Join(t.TempDir(), "x")+"; touch STARTED")
		o := r.opts()
		if code := Run(argv, o); code != 125 {
			t.Errorf("%q: exit %d, want 125", argv, code)
		}
		if _, err := os.Stat(r.argsFile); err == nil {
			t.Errorf("%q: the program was started", argv)
		}
		if r.out.Len() != 0 {
			t.Errorf("%q: printed %q", argv, r.out.String())
		}
	}
}

func TestServeCodeStartsTheFixedProgramWithTheFixedArgumentsAndAClosedEnvironment(t *testing.T) {
	r := newCodeRig(t, "")
	o := r.opts()
	out := &safeBuf{}
	o.Stdout = out
	done := make(chan int, 1)
	r.conns.Store(1) // an editor is open: it must not stop
	go func() { done <- Run([]string{"serve-code", "300"}, o) }()
	waitFor(t, func() bool { return strings.Contains(out.String(), "ready\n") }, "the ready line")
	if out.String() != "ready\n" {
		t.Fatalf("stdout %q", out.String())
	}
	args, _ := os.ReadFile(r.argsFile)
	if strings.Split(strings.TrimSpace(string(args)), "\n")[0] != "--bind-addr" || strings.TrimSpace(string(args)) != strings.Join(CodeServerArgs(), "\n") {
		t.Fatalf("arguments %q", args)
	}
	for _, bad := range []string{"password", "0.0.0.0", "--port", "--host"} {
		if strings.Contains(string(args), bad) {
			t.Errorf("an argument names %q", bad)
		}
	}
	env, _ := os.ReadFile(r.envFile)
	got := map[string]bool{}
	for _, l := range strings.Fields(string(env)) {
		k := strings.SplitN(l, "=", 2)[0]
		if k == "PWD" || k == "OLDPWD" || k == "SHLVL" || k == "_" { // set by the stand-in's own shell, not by the wrapper
			continue
		}
		got[k] = true
	}
	for _, want := range []string{"PATH", "HOME", "LANG", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "HTTPS_PROXY", "https_proxy"} {
		if !got[want] {
			t.Errorf("the environment lacks %s: %s", want, env)
		}
	}
	if len(got) != 7 || strings.Contains(string(env), "CANARY") || strings.Contains(string(env), "PATH=/x") {
		t.Errorf("the environment is not the closed list: %s", env)
	}
	// stop: nothing connected for the (shortened) idle time
	r.conns.Store(0)
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("an idle code-server was not stopped")
	}
	waitFor(t, func() bool { return !standInAlive(r) }, "the stand-in to be gone")
}

func TestAnOpenConnectionKeepsCodeServerAndIdlenessStopsIt(t *testing.T) {
	r := newCodeRig(t, "")
	o := r.opts()
	out := &safeBuf{}
	o.Stdout = out
	done := make(chan int, 1)
	r.conns.Store(1) // ONE connection is an open editor (review #1745 P3-1): never idle
	go func() { done <- Run([]string{"serve-code", "300"}, o) }()
	waitFor(t, func() bool { return strings.Contains(out.String(), "ready") }, "ready")
	select {
	case <-done:
		t.Fatal("code-server stopped with a connection open")
	case <-time.After(600 * time.Millisecond): // twice the shortened idle time
	}
	if !standInAlive(r) {
		t.Fatal("the stand-in is gone with a connection open")
	}
	r.conns.Store(0)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("not stopped when idle")
	}
}

// a table that cannot be read is use, never idleness
func TestAnUnreadableTableIsUseAndNeverIdleness(t *testing.T) {
	r := newCodeRig(t, "")
	o := r.opts()
	o.CodeEstablished = func(int) (int, error) { return 0, os.ErrNotExist }
	out := &safeBuf{}
	o.Stdout = out
	done := make(chan int, 1)
	go func() { done <- Run([]string{"serve-code", "300"}, o) }()
	waitFor(t, func() bool { return strings.Contains(out.String(), "ready") }, "ready")
	select {
	case <-done:
		t.Fatal("stopped on an unreadable table")
	case <-time.After(600 * time.Millisecond):
	}
	killStandIn(t, r) // the supervisor ends when code-server does
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("did not end after code-server died")
	}
}

// killStandIn ends the stand-in server (the test binary the script started), found by its own environment.
func killStandIn(t *testing.T, r *codeRig) {
	t.Helper()
	ents, _ := os.ReadDir("/proc")
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		env, err := os.ReadFile("/proc/" + e.Name() + "/environ")
		if err == nil && strings.Contains(string(env), "CODE_STANDIN_PORTFILE="+r.portfile) {
			_ = syscall.Kill(pid, syscall.SIGTERM)
		}
	}
}

func TestACodeServerThatCannotStartOrNeverAnswersIsOneFixedLineAndNoReady(t *testing.T) {
	r := newCodeRig(t, "exit 7")
	o := r.opts()
	if code := Run([]string{"serve-code", "300"}, o); code != 1 || strings.Contains(r.out.String(), "ready") {
		t.Fatalf("a program that exits: %d %q", code, r.out.String())
	}
	if !strings.Contains(r.errb.String(), "code-server did not start") || strings.Contains(r.errb.String(), "7") {
		t.Errorf("stderr %q", r.errb.String())
	}
	// a program that runs and never listens: bounded, killed
	r2 := newCodeRig(t, "exec /bin/sleep 30")
	o2 := r2.opts()
	o2.CodeStartBound = 300 * time.Millisecond
	t0 := time.Now()
	if code := Run([]string{"serve-code", "300"}, o2); code != 1 || strings.Contains(r2.out.String(), "ready") || time.Since(t0) > 8*time.Second {
		t.Fatalf("a program that never answers: %d %q after %v", code, r2.out.String(), time.Since(t0))
	}
	// a program that is not there
	r3 := newCodeRig(t, "")
	o3 := r3.opts()
	o3.CodeBin = filepath.Join(r3.dir, "missing")
	if code := Run([]string{"serve-code", "300"}, o3); code != 1 {
		t.Errorf("a missing program: %d", code)
	}
}

func TestACodeServerThatAlreadyAnswersIsAttachedToNotStartedAgain(t *testing.T) {
	r := newCodeRig(t, "touch "+filepath.Join(t.TempDir(), "never"))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	_ = os.WriteFile(r.portfile, []byte(strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)), 0o600)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	o := r.opts()
	out := &safeBuf{}
	o.Stdout = out
	done := make(chan int, 1)
	go func() { done <- Run([]string{"serve-code", "300"}, o) }()
	waitFor(t, func() bool { return out.String() == "ready\n" }, "ready")
	if _, err := os.Stat(r.argsFile); err == nil {
		t.Fatal("a second code-server was started")
	}
	select {
	case <-done:
		t.Fatal("the attached exec ended while code-server answers")
	case <-time.After(200 * time.Millisecond):
	}
	ln.Close()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the attached exec did not end with code-server")
	}
}

func TestTheEstablishedCounterReadsTheKernelsTable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	if n, err := established(port); err != nil || n != 0 {
		t.Fatalf("no connection: %d %v", n, err)
	}
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s, _ := ln.Accept()
	defer s.Close()
	if n, err := established(port); err != nil || n < 1 {
		t.Fatalf("one connection (two ends in the table, the client's is the other port): %d %v", n, err)
	}
	c.Close()
	s.Close()
	waitFor(t, func() bool { n, _ := established(port); return n == 0 }, "the count to fall")
}

func waitFor(t *testing.T, f func() bool, what string) {
	t.Helper()
	for i := 0; i < 1000; i++ {
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}
