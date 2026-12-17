//go:build linux

package docker

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

// The production peer check reads SO_PEERCRED of a real Unix connection: the uid of the process that listens is the process's own.
func TestOSPeerUIDReadsTheUidOfTheOtherEnd(t *testing.T) {
	dir, err := os.MkdirTemp("", "pc")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	ln, err := net.Listen("unix", filepath.Join(dir, "s.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		if c, err := ln.Accept(); err == nil {
			c.Close()
		}
	}()
	c, err := net.Dial("unix", filepath.Join(dir, "s.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	got, err := OSPeerUID(c)
	if err != nil || got != uint32(os.Geteuid()) {
		t.Fatalf("peer uid %d %v, want %d", got, err, os.Geteuid())
	}
	// not a Unix connection: refused, never a guess
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if _, err := OSPeerUID(a); err == nil {
		t.Fatal("a pipe has no peer credentials and was accepted")
	}
}
