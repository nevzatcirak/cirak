//go:build linux

package main

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// CONTAINER-UID (#1763): the daemon's map is read from the process the kernel says listens on the socket (SO_PEERCRED), in a proc directory a test points at a fixture. The listener here
// is this test process, so its pid names the fixture directory.
var me = uint32(os.Getuid())

// fixtureProcess writes the stat and status files of this process in a fixture proc directory: the command has spaces and parentheses, the start time is field 22.
func fixtureProcess(t *testing.T, proc, start string) {
	t.Helper()
	d := filepath.Join(proc, strconv.Itoa(os.Getpid()))
	stat := strconv.Itoa(os.Getpid()) + " (a (weird) name) S 1 1 1 0 -1 4194560 100 0 0 0 1 1 0 0 20 0 1 0 " + start + " 1000 100 18446744073709551615\n"
	if err := os.WriteFile(filepath.Join(d, "stat"), []byte(stat), 0o644); err != nil {
		t.Fatal(err)
	}
	status := "Name:\tx\nUid:\t" + strconv.Itoa(os.Getuid()) + "\t" + strconv.Itoa(os.Getuid()) + "\t0\t0\n"
	if err := os.WriteFile(filepath.Join(d, "status"), []byte(status), 0o644); err != nil {
		t.Fatal(err)
	}
}

func uidMapFixture(t *testing.T, text string) (sock, proc string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "uidmap")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock = filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skip("no unix socket here:", err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()
	proc = filepath.Join(dir, "proc")
	if text != "" {
		if err := os.MkdirAll(filepath.Join(proc, strconv.Itoa(os.Getpid())), 0o755); err != nil {
			t.Fatal(err)
		}
		fixtureProcess(t, proc, "12345")
		if err := os.WriteFile(filepath.Join(proc, strconv.Itoa(os.Getpid()), "uid_map"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return sock, proc
}

func TestTheUIDMapIsReadFromTheProcessThatListensOnTheSocket(t *testing.T) {
	sock, proc := uidMapFixture(t, "         0       1005          1\n         1     427680      65536\n")
	m, err := readUIDMapOf(sock, proc, me)
	if err != nil || len(m) != 2 || m[1].Outside != 427680 || m[1].Count != 65536 {
		t.Fatalf("%+v %v", m, err)
	}
	// the real /proc of this process is readable too and parses (the identity map of an unprivileged process, or whatever this namespace has)
	if _, err := readUIDMapOf(sock, "/proc", me); err != nil {
		t.Errorf("the real /proc: %v", err)
	}
}

// Reviews #1772 P3-1 and #1773 P3-1 (task #1777): the process on the socket must be the daemon's user, and the same process when the map has been read.
func TestTheUIDMapRefusesAPeerThatIsNotTheDaemonsUserOrChangedWhileRead(t *testing.T) {
	text := "0 1005 1\n1 427680 65536\n"
	sock, proc := uidMapFixture(t, text)
	if _, err := readUIDMapOf(sock, proc, me+1); err == nil {
		t.Error("a peer that is another user than the daemon's")
	}
	// the status file names another real uid
	if err := os.WriteFile(filepath.Join(proc, strconv.Itoa(os.Getpid()), "status"), []byte("Uid:\t"+strconv.Itoa(os.Getuid()+1)+"\t0\t0\t0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readUIDMapOf(sock, proc, me); err == nil {
		t.Error("a process whose real uid is another")
	}
	// a pid reused while the map was read: the start time differs the second time
	sock, proc = uidMapFixture(t, text)
	uidMapAfterRead = func() { fixtureProcess(t, proc, "99999") }
	defer func() { uidMapAfterRead = nil }()
	if _, err := readUIDMapOf(sock, proc, me); err == nil {
		t.Error("a process that changed while its map was read")
	}
	uidMapAfterRead = nil
	// no stat, no status: not understood
	for _, f := range []string{"stat", "status"} {
		sock, proc = uidMapFixture(t, text)
		if err := os.Remove(filepath.Join(proc, strconv.Itoa(os.Getpid()), f)); err != nil {
			t.Fatal(err)
		}
		if _, err := readUIDMapOf(sock, proc, me); err == nil {
			t.Errorf("a process without %s", f)
		}
	}
}

func TestCheckPeerRefusesWhatTheKernelDidNotSayClearly(t *testing.T) {
	good := &syscall.Ucred{Pid: 42, Uid: 1005, Gid: 1005}
	if err := checkPeer(good, nil, 1005); err != nil {
		t.Errorf("a good peer: %v", err)
	}
	for name, c := range map[string]struct {
		cred *syscall.Ucred
		err  error
		uid  uint32
	}{
		"no credentials": {nil, nil, 1005},
		"an error":       {good, errors.New("x"), 1005},
		"pid 0":          {&syscall.Ucred{Pid: 0, Uid: 1005}, nil, 1005},
		"a negative pid": {&syscall.Ucred{Pid: -1, Uid: 1005}, nil, 1005},
		"another user":   {good, nil, 1006},
		"the root user":  {&syscall.Ucred{Pid: 42, Uid: 0}, nil, 1005},
	} {
		if err := checkPeer(c.cred, c.err, c.uid); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

// Review #1773 P3-6: the production wiring that no other test sees. The default map source of the runtime is the real one, and the wrapper binary names the transcript tree it repairs.
func TestTheProductionWiringOfTheUIDMapAndTheRepairIsPinned(t *testing.T) {
	if reflect.ValueOf(uidMapOf(workspaceDeps{})).Pointer() != reflect.ValueOf(procUIDMap).Pointer() {
		t.Error("the default uid map source is not procUIDMap")
	}
	b, err := os.ReadFile("../cirak-ws-run/main.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "RepairDir: wsrun.ClaudeProjectsDir") {
		t.Error("cmd/cirak-ws-run no longer sets RepairDir: wsrun.ClaudeProjectsDir")
	}
}

func TestTheUIDMapRefusesWhatCannotBeReadOrUnderstood(t *testing.T) {
	sock, proc := uidMapFixture(t, "")
	if _, err := readUIDMapOf(sock, proc, me); err == nil {
		t.Error("a process with no uid_map file")
	}
	sock, proc = uidMapFixture(t, "not a map\n")
	if _, err := readUIDMapOf(sock, proc, me); err == nil {
		t.Error("a map that is not numbers")
	}
	sock, proc = uidMapFixture(t, strings.Repeat("1 1 1\n", 4000))
	if _, err := readUIDMapOf(sock, proc, me); err == nil {
		t.Error("a map past the bound")
	}
	if _, err := readUIDMapOf(filepath.Join(t.TempDir(), "none.sock"), "/proc", me); err == nil {
		t.Error("a socket nobody listens on")
	}
}
