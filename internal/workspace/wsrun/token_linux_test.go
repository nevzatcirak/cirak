//go:build linux

package wsrun

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// ADR-038 A2 HP3 (option A): the wrapper reads the token file and puts the value in the child's environment only. The Bridge's exec body carries the PATH of the file
// (the one allowed), never the value.

const tokCanary = "sk-ant-oat01-CANARY0123456789abcdefghij_-NEVER-SEEN"

func startArgv(t *testing.T, mode string, argv []string, o Options) *wrun {
	t.Helper()
	pr, pw := io.Pipe()
	r := &wrun{in: pw, stdout: &out{}, stderr: &out{}, code: make(chan int, 1)}
	o.Env = append([]string{"WSRUN_HELPER=" + mode}, o.Env...)
	o.Stdin, o.Stdout, o.Stderr = pr, r.stdout, r.stderr
	o.Grace, o.GroupWait = 300*time.Millisecond, 2*time.Second
	go func() { r.code <- Run(argv, o) }()
	t.Cleanup(func() { _ = pw.Close() })
	return r
}

func tokenFile(t *testing.T, content string, perm os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "claude_oauth_token")
	if err := os.WriteFile(p, []byte(content), perm); err != nil {
		t.Fatal(err)
	}
	return p
}

func tokArgv(string) []string {
	return []string{"run", "--deadline-seconds", "60", "--claude-token-file", ClaudeTokenFile, "--", os.Args[0]}
}

func TestTheTokenIsInTheChildsEnvironmentAndNowhereTheWrapperWrites(t *testing.T) {
	for name, content := range map[string]string{"plain": tokCanary, "newline": tokCanary + "\n"} {
		p := tokenFile(t, content, 0o600)
		r := startArgv(t, "tokenenv", tokArgv(p), Options{TokenFile: p})
		r.send(t, FrameEOF, nil)
		code, res := r.wait(t, 10*time.Second)
		if code != 0 || res.Code != 0 || !res.GroupEmpty {
			t.Fatalf("%s: code %d %+v", name, code, res)
		}
		if got := r.stdout.String(); got != "tok="+tokCanary+"\nn=1\n" {
			t.Errorf("%s: the child saw %q", name, got)
		}
		if strings.Contains(r.stderr.String(), tokCanary) || strings.Contains(r.stderr.String(), p) {
			t.Errorf("%s: the wrapper's stderr holds the value or the path: %q", name, r.stderr.String())
		}
	}
}

func TestWithoutTheFlagTheChildHasNoToken(t *testing.T) {
	p := tokenFile(t, tokCanary, 0o600)
	r := startArgv(t, "tokenenv", []string{"run", "--deadline-seconds", "60", "--", os.Args[0]}, Options{TokenFile: p})
	r.send(t, FrameEOF, nil)
	if code, _ := r.wait(t, 10*time.Second); code != 0 {
		t.Fatalf("code %d", code)
	}
	if got := r.stdout.String(); got != "tok=\nn=0\n" {
		t.Errorf("the child saw %q", got)
	}
}

// Every way the file or the line is not exactly right refuses the whole run (125, nothing started, no marker) and the message holds neither the value nor the path.
func TestAnUnusableTokenFileRefusesTheRunBeforeAnythingStarts(t *testing.T) {
	dir := t.TempDir()
	good := tokenFile(t, tokCanary, 0o600)
	link := filepath.Join(dir, "link")
	_ = os.Symlink(good, link)
	type tcase struct {
		argv []string
		o    Options
	}
	tf := func(content string) tcase {
		p := tokenFile(t, content, 0o600)
		return tcase{tokArgv(p), Options{TokenFile: p}}
	}
	cases := map[string]tcase{
		"missing":         {tokArgv(""), Options{TokenFile: filepath.Join(dir, "none")}},
		"a link":          {tokArgv(""), Options{TokenFile: link}},
		"a directory":     {tokArgv(""), Options{TokenFile: dir}},
		"empty":           tf(""),
		"only a newline":  tf("\n"),
		"too short":       tf("abc"),
		"too long":        tf(strings.Repeat("a", 4097)),
		"a space":         tf("sk-ant-oat01-has space-0123456789"),
		"two lines":       tf(tokCanary + "\nsecond\n"),
		"a quote":         tf(`sk-ant-oat01-"quote"-0123456789`),
		"a control char":  tf("sk-ant-oat01-\x01-0123456789abcdef"),
		"not the allowed": {[]string{"run", "--deadline-seconds", "60", "--claude-token-file", good, "--", os.Args[0]}, Options{TokenFile: good}},
		"given twice":     {[]string{"run", "--deadline-seconds", "60", "--claude-token-file", ClaudeTokenFile, "--claude-token-file", ClaudeTokenFile, "--", os.Args[0]}, Options{TokenFile: good}},
		"empty value":     {[]string{"run", "--deadline-seconds", "60", "--claude-token-file", "", "--", os.Args[0]}, Options{TokenFile: good}},
		"no path":         {[]string{"run", "--deadline-seconds", "60", "--claude-token-file", "--", os.Args[0]}, Options{TokenFile: good}},
		"already in env":  {tokArgv(""), Options{TokenFile: good, Env: []string{"CLAUDE_CODE_OAUTH_TOKEN=other"}}},
	}
	for name, c := range cases {
		r := startArgv(t, "tokenenv", c.argv, c.o)
		select {
		case code := <-r.code:
			if code != 125 {
				t.Errorf("%s: exit %d", name, code)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: the wrapper did not exit", name)
		}
		if r.stdout.String() != "" || strings.IndexByte(r.stderr.String(), Sep) >= 0 {
			t.Errorf("%s: something started: stdout %q stderr %q", name, r.stdout.String(), r.stderr.String())
		}
		for _, bad := range []string{tokCanary, "second", c.argv[4]} {
			if bad != "" && strings.Contains(r.stderr.String(), bad) && bad != "--claude-token-file" {
				t.Errorf("%s: the message holds %q: %q", name, bad, r.stderr.String())
			}
		}
	}
}

// The production default is the one path of A2 section 2.2; nothing else is accepted when TokenFile is empty.
func TestTheDefaultTokenPathIsTheSecretsFileOfA2(t *testing.T) {
	if ClaudeTokenFile != "/run/secrets/claude_oauth_token" {
		t.Errorf("path %q", ClaudeTokenFile)
	}
	p := tokenFile(t, tokCanary, 0o600)
	r := startArgv(t, "tokenenv", tokArgv(p), Options{}) // TokenFile empty: the file read is ClaudeTokenFile itself, which does not exist here
	select {
	case code := <-r.code:
		if code != 125 {
			t.Errorf("exit %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no exit")
	}
}

// A named pipe at the token path that holds a well-formed token is still refused: only a regular file is a token file (C P3-2: kills the removed IsRegular check).
func TestAPipeAtTheTokenPathIsRefusedEvenWithAWellFormedTokenInIt(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "tok")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip("no fifo here:", err)
	}
	w, err := os.OpenFile(fifo, os.O_RDWR|syscall.O_NONBLOCK, 0) // the test holds the pipe open and fills it, so a reader finds the token
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := w.WriteString(tokCanary + "\n"); err != nil {
		t.Fatal(err)
	}
	r := startArgv(t, "tokenenv", tokArgv(""), Options{TokenFile: fifo})
	select {
	case code := <-r.code:
		if code != 125 {
			t.Errorf("exit %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the wrapper did not exit")
	}
	if r.stdout.String() != "" || strings.Contains(r.stderr.String(), tokCanary) {
		t.Errorf("stdout %q stderr %q", r.stdout.String(), r.stderr.String())
	}
}
