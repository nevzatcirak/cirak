//go:build linux

package main

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// CONTAINER-UID (#1763): the daemon's map is read from the process the kernel says listens on the socket (SO_PEERCRED), in a proc directory a test points at a fixture. The listener here
// is this test process, so its pid names the fixture directory.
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
		if err := os.WriteFile(filepath.Join(proc, strconv.Itoa(os.Getpid()), "uid_map"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return sock, proc
}

func TestTheUIDMapIsReadFromTheProcessThatListensOnTheSocket(t *testing.T) {
	sock, proc := uidMapFixture(t, "         0       1005          1\n         1     427680      65536\n")
	m, err := readUIDMapOf(sock, proc)
	if err != nil || len(m) != 2 || m[1].Outside != 427680 || m[1].Count != 65536 {
		t.Fatalf("%+v %v", m, err)
	}
	// the real /proc of this process is readable too and parses (the identity map of an unprivileged process, or whatever this namespace has)
	if _, err := readUIDMapOf(sock, "/proc"); err != nil {
		t.Errorf("the real /proc: %v", err)
	}
}

func TestTheUIDMapRefusesWhatCannotBeReadOrUnderstood(t *testing.T) {
	sock, proc := uidMapFixture(t, "")
	if _, err := readUIDMapOf(sock, proc); err == nil {
		t.Error("a process with no uid_map file")
	}
	sock, proc = uidMapFixture(t, "not a map\n")
	if _, err := readUIDMapOf(sock, proc); err == nil {
		t.Error("a map that is not numbers")
	}
	sock, proc = uidMapFixture(t, strings.Repeat("1 1 1\n", 4000))
	if _, err := readUIDMapOf(sock, proc); err == nil {
		t.Error("a map past the bound")
	}
	if _, err := readUIDMapOf(filepath.Join(t.TempDir(), "none.sock"), "/proc"); err == nil {
		t.Error("a socket nobody listens on")
	}
}
