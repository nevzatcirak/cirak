//go:build linux

package admin

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// FIX-SECOND-SERVE (incident #2315): a socket that a running process answers on is never removed: the second start refuses, names it in plain words, and the live
// listener keeps the same file and keeps answering. Every socket of the Bridge but the dashboard's (the admin, projects, extensions, profiles, workspaces, login and
// workers sockets) is opened through Listen.
func TestListenRefusesASocketThatAProcessAnswersOn(t *testing.T) {
	path := filepath.Join(privateDir(t), "a.sock")
	live, err := Listen(path, os.Geteuid())
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	go func() {
		for {
			c, err := live.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	var before syscall.Stat_t
	if err := syscall.Lstat(path, &before); err != nil {
		t.Fatal(err)
	}
	ln, err := Listen(path, os.Geteuid())
	if err == nil {
		ln.Close()
		t.Fatal("a socket a process answers on was replaced")
	}
	if !errors.Is(err, ErrSocketInUse) || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "already running") || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("the refusal does not say what runs there: %v", err)
	}
	var after syscall.Stat_t
	if err := syscall.Lstat(path, &after); err != nil || after.Ino != before.Ino {
		t.Fatalf("the live socket file changed: %v", err)
	}
	c, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		t.Fatalf("the live socket no longer answers: %v", err)
	}
	c.Close()
}

// A listener whose accept queue is full (a running process that is busy) is still a running process: it is not removed either.
func TestListenRefusesASocketWhoseListenerIsBusy(t *testing.T) {
	path := filepath.Join(privateDir(t), "a.sock")
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	if err := syscall.Bind(fd, &syscall.SockaddrUnix{Name: path}); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Listen(fd, 0); err != nil { // never accepts: the queue fills at once
		t.Fatal(err)
	}
	defer os.Remove(path)
	var held []net.Conn
	defer func() {
		for _, c := range held {
			c.Close()
		}
	}()
	for i := 0; i < 4; i++ { // fill the queue; a further connect is refused with EAGAIN
		if c, err := net.DialTimeout("unix", path, 100*time.Millisecond); err == nil {
			held = append(held, c)
		}
	}
	ln, err := Listen(path, os.Geteuid())
	if err == nil {
		ln.Close()
		t.Fatal("the socket of a busy listener was replaced")
	}
	if !errors.Is(err, ErrSocketInUse) {
		t.Fatalf("not refused as in use: %v", err)
	}
}

// A crash leaves the socket file and nobody answers on it: the next start removes it and listens (a clean restart and an upgrade's restart remove their socket
// themselves; TestListenStaleSocket covers a file left without its listener the same way).
func TestListenReplacesASocketThatNobodyAnswersOn(t *testing.T) {
	path := filepath.Join(privateDir(t), "a.sock")
	first, err := Listen(path, os.Geteuid())
	if err != nil {
		t.Fatal(err)
	}
	first.(*net.UnixListener).SetUnlinkOnClose(false)
	first.Close() // the process is gone, its file is not
	second, err := Listen(path, os.Geteuid())
	if err != nil {
		t.Fatalf("a socket file nobody answers on was not replaced: %v", err)
	}
	second.Close()
}

// FIX-2324 (#2320 P3-1): a connection that sends nothing and closes (a second start that asks "is anybody here?") is answered by nobody and audited by nobody: the
// live Bridge's audit gains no refused guard_release line from a probe. A connection that sends a partial request is still refused and audited.
func TestAnEmptyConnectionIsNotAuditedAndAPartialOneIs(t *testing.T) {
	h := start(t, os.Geteuid(), &stubReleaser{})
	c, err := net.DialTimeout("unix", h.socket, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	time.Sleep(300 * time.Millisecond)
	if s := h.logs.String(); s != "" {
		t.Fatalf("an empty connection was audited: %s", s)
	}
	c, err = net.DialTimeout("unix", h.socket, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c.Write([]byte(`{"op":`))
	_ = c.(*net.UnixConn).CloseWrite()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	b := make([]byte, 512)
	n, _ := c.Read(b)
	c.Close()
	if !strings.Contains(string(b[:n]), "INVALID_INPUT") {
		t.Fatalf("a partial request was not refused: %q", b[:n])
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(h.logs.String(), "refused") {
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(h.logs.String(), `"outcome":"refused"`) {
		t.Fatalf("a partial request was not audited: %s", h.logs.String())
	}
}
