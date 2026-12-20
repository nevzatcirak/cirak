//go:build linux

package docker

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

// The named forwarder is the same private, peer-checked socket as OpenCode's, under its own name.
func TestTheCodeForwarderCarriesBytesOnItsOwnSocketForTheBridgesUid(t *testing.T) {
	dir := privDir(t)
	var dials atomic.Int32
	f, err := ListenForwarderAs(dir, CodeSocketName, me(), OSPeerUID, echoDial(&dials))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if f.Path() != filepath.Join(dir, "code.sock") {
		t.Fatalf("path %q", f.Path())
	}
	if i, err := os.Lstat(f.Path()); err != nil || i.Mode()&os.ModeSocket == 0 || i.Mode().Perm() != 0o600 {
		t.Fatalf("the socket is %v %v, want a 0600 socket", i, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "opencode.sock")); err == nil {
		t.Error("the code forwarder made OpenCode's socket")
	}
	c, err := net.Dial("unix", f.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("hi")); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 16)
	n, _ := io.ReadAtLeast(c, b, 1)
	if n == 0 || dials.Load() != 1 {
		t.Fatalf("read %d bytes, %d dials", n, dials.Load())
	}
	// another uid's connection is closed before anything is dialled
	var d2 atomic.Int32
	dir2 := privDir(t)
	f2, err := ListenForwarderAs(dir2, CodeSocketName, me()+1, OSPeerUID, echoDial(&d2))
	if err == nil {
		f2.Close()
		t.Error("a directory of another owner was accepted")
	}
}

// A forwarder may only be opened under one of the two known names, and never under a path.
func TestOnlyTheTwoKnownSocketNamesAreForwarderNames(t *testing.T) {
	for _, name := range []string{"", "x.sock", "../code.sock", "a/code.sock", "code.sock/", "CODE.SOCK", "code.socket", "opencode.sock.", ".code.sock", "/code.sock"} {
		if f, err := ListenForwarderAs(privDir(t), name, me(), OSPeerUID, func(context.Context) (net.Conn, error) { return nil, nil }); err == nil {
			f.Close()
			t.Errorf("the name %q was accepted", name)
		}
	}
	for _, name := range []string{CodeSocketName, OpenCodeSocketName} {
		f, err := ListenForwarderAs(privDir(t), name, me(), OSPeerUID, func(context.Context) (net.Conn, error) { return nil, nil })
		if err != nil {
			t.Errorf("the name %q: %v", name, err)
			continue
		}
		f.Close()
	}
}
