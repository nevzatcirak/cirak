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
	"time"
)

// The forwarder is the only path into a workspace (7.4): a Unix socket in the workspace's own 0700 directory, whose every connection must come from the Bridge's own uid.

func privDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "fw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	if err := os.Chmod(d, 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

func me() uint32 { return uint32(os.Geteuid()) }

// an upstream that echoes with a prefix, and counts the dials
func echoDial(n *atomic.Int32) func(context.Context) (net.Conn, error) {
	return func(context.Context) (net.Conn, error) {
		n.Add(1)
		a, b := net.Pipe()
		go func() {
			defer b.Close()
			buf := make([]byte, 64)
			for {
				k, err := b.Read(buf)
				if k > 0 {
					_, _ = b.Write(append([]byte("echo:"), buf[:k]...))
				}
				if err != nil {
					return
				}
			}
		}()
		return a, nil
	}
}

func TestTheForwarderCarriesBytesBothWaysForTheBridgesOwnUid(t *testing.T) {
	dir := privDir(t)
	var dials atomic.Int32
	f, err := ListenForwarder(dir, me(), OSPeerUID, echoDial(&dials))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if f.Path() != filepath.Join(dir, "opencode.sock") {
		t.Fatalf("path %q", f.Path())
	}
	i, err := os.Lstat(f.Path())
	if err != nil || i.Mode()&os.ModeSocket == 0 || i.Mode().Perm() != 0o600 {
		t.Fatalf("the socket is %v %v: it must be a socket, 0600", i, err)
	}
	c, err := net.Dial("unix", f.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	n, err := c.Read(buf)
	if err != nil || string(buf[:n]) != "echo:hello" {
		t.Fatalf("answer %q %v", buf[:n], err)
	}
	if dials.Load() != 1 {
		t.Fatalf("dials %d", dials.Load())
	}
}

func TestAConnectionFromAnotherUidIsClosedAndNothingIsDialled(t *testing.T) {
	for name, peer := range map[string]func(net.Conn) (uint32, error){
		"another user":                   func(net.Conn) (uint32, error) { return me() + 1, nil },
		"root":                           func(net.Conn) (uint32, error) { return 0, nil },
		"unreadable":                     func(net.Conn) (uint32, error) { return 0, os.ErrInvalid },
		"unreadable, with the right uid": func(net.Conn) (uint32, error) { return me(), os.ErrInvalid },
	} {
		dir := privDir(t)
		var dials atomic.Int32
		f, err := ListenForwarder(dir, me(), peer, echoDial(&dials))
		if err != nil {
			t.Fatal(err)
		}
		c, err := net.Dial("unix", f.Path())
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = c.Write([]byte("x"))
		if _, err := c.Read(make([]byte, 8)); err != io.EOF && err == nil {
			t.Errorf("%s: an answer came back", name)
		}
		c.Close()
		f.Close()
		if dials.Load() != 0 {
			t.Errorf("%s: the upstream was dialled", name)
		}
	}
}

func TestTheForwarderRefusesADirectoryThatIsNotThePrivateOneAndAPathThatIsNotASocket(t *testing.T) {
	var dials atomic.Int32
	// not 0700
	d1 := privDir(t)
	_ = os.Chmod(d1, 0o750)
	if f, err := ListenForwarder(d1, me(), OSPeerUID, echoDial(&dials)); err == nil {
		f.Close()
		t.Error("a 0750 directory was accepted")
	}
	// not owned by the Bridge's uid
	d2 := privDir(t)
	if f, err := ListenForwarder(d2, me()+1, OSPeerUID, echoDial(&dials)); err == nil {
		f.Close()
		t.Error("a directory of another owner was accepted")
	}
	// a link to a good directory
	d3 := privDir(t)
	l := d3 + "-link"
	if err := os.Symlink(d3, l); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(l)
	if f, err := ListenForwarder(l, me(), OSPeerUID, echoDial(&dials)); err == nil {
		f.Close()
		t.Error("a link was accepted as the directory")
	}
	// relative and unclean paths
	for _, p := range []string{"rel/dir", d3 + "/../" + filepath.Base(d3), ""} {
		if f, err := ListenForwarder(p, me(), OSPeerUID, echoDial(&dials)); err == nil {
			f.Close()
			t.Errorf("path %q was accepted", p)
		}
	}
	// a regular file where the socket goes is never replaced; a link there either
	d4 := privDir(t)
	sock := filepath.Join(d4, "opencode.sock")
	if err := os.WriteFile(sock, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if f, err := ListenForwarder(d4, me(), OSPeerUID, echoDial(&dials)); err == nil {
		f.Close()
		t.Error("a regular file was replaced")
	}
	if b, _ := os.ReadFile(sock); string(b) != "keep" {
		t.Errorf("the file was changed: %q", b)
	}
	d5 := privDir(t)
	if err := os.Symlink("/etc/passwd", filepath.Join(d5, "opencode.sock")); err != nil {
		t.Fatal(err)
	}
	if f, err := ListenForwarder(d5, me(), OSPeerUID, echoDial(&dials)); err == nil {
		f.Close()
		t.Error("a link at the socket path was accepted")
	}
	if _, err := os.Lstat("/etc/passwd"); err != nil {
		t.Fatal(err)
	}
}

func TestAStaleSocketIsReplacedAndCloseRemovesTheSocket(t *testing.T) {
	dir := privDir(t)
	var dials atomic.Int32
	f1, err := ListenForwarder(dir, me(), OSPeerUID, echoDial(&dials))
	if err != nil {
		t.Fatal(err)
	}
	// the process "died": the file is left behind by closing only the listener's accept side is not possible, so we leave a stale socket file by listening and closing directly
	_ = f1.Close()
	ln, err := net.Listen("unix", filepath.Join(dir, "opencode.sock"))
	if err != nil {
		t.Fatal(err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = ln.Close()
	if _, err := os.Lstat(filepath.Join(dir, "opencode.sock")); err != nil {
		t.Fatal("no stale socket to replace")
	}
	f2, err := ListenForwarder(dir, me(), OSPeerUID, echoDial(&dials))
	if err != nil {
		t.Fatalf("a stale socket was not replaced: %v", err)
	}
	if err := f2.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "opencode.sock")); !os.IsNotExist(err) {
		t.Fatalf("the socket stayed after Close: %v", err)
	}
	if _, err := net.Dial("unix", filepath.Join(dir, "opencode.sock")); err == nil {
		t.Fatal("a closed forwarder accepts")
	}
	// Close twice is fine
	if err := f2.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
}

func TestACloseEndsTheLiveConnectionsAndAFailedUpstreamClosesTheClient(t *testing.T) {
	dir := privDir(t)
	var dials atomic.Int32
	f, err := ListenForwarder(dir, me(), OSPeerUID, echoDial(&dials))
	if err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("unix", f.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = c.Write([]byte("a"))
	_, _ = c.Read(make([]byte, 16))
	_ = f.Close()
	if _, err := c.Read(make([]byte, 16)); err == nil {
		t.Fatal("a live connection survived Close")
	}
	// an upstream that cannot be reached
	d2 := privDir(t)
	f2, err := ListenForwarder(d2, me(), OSPeerUID, func(context.Context) (net.Conn, error) { return nil, os.ErrInvalid })
	if err != nil {
		t.Fatal(err)
	}
	defer f2.Close()
	c2, err := net.Dial("unix", f2.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	_ = c2.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c2.Read(make([]byte, 8)); err != io.EOF {
		t.Fatalf("the client of a failed upstream must be closed at once (EOF), got %v", err)
	}
}

func TestTheForwarderHoldsAtMostSixtyFourConnectionsAtOnce(t *testing.T) {
	dir := privDir(t)
	var dials atomic.Int32
	f, err := ListenForwarder(dir, me(), OSPeerUID, echoDial(&dials))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var conns []net.Conn
	defer func() {
		for _, c := range conns {
			c.Close()
		}
	}()
	for i := 0; i < 64; i++ {
		c, err := net.Dial("unix", f.Path())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = c.Write([]byte("a"))
		if _, err := c.Read(make([]byte, 16)); err != nil {
			t.Fatalf("connection %d: %v", i, err)
		}
	}
	extra, err := net.Dial("unix", f.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer extra.Close()
	_ = extra.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = extra.Write([]byte("a"))
	if _, err := extra.Read(make([]byte, 16)); err == nil {
		t.Fatal("the 65th connection was served")
	}
}

// F3 (P3): closing an old forwarder never removes a newer forwarder's socket: a second ListenForwarder in the same directory replaces the socket file, and the first one's Close
// (which Go's listener would answer with an unlink of the path) must leave the new one alone.
func TestClosingAnOldForwarderLeavesTheNewOnesSocket(t *testing.T) {
	dir := privDir(t)
	var dials atomic.Int32
	a, err := ListenForwarder(dir, me(), OSPeerUID, echoDial(&dials))
	if err != nil {
		t.Fatal(err)
	}
	b, err := ListenForwarder(dir, me(), OSPeerUID, echoDial(&dials))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "opencode.sock")); err != nil {
		t.Fatalf("the old forwarder's Close removed the new one's socket: %v", err)
	}
	c, err := net.Dial("unix", b.Path())
	if err != nil {
		t.Fatalf("the new forwarder cannot be reached: %v", err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = c.Write([]byte("x"))
	buf := make([]byte, 16)
	if n, err := c.Read(buf); err != nil || string(buf[:n]) != "echo:x" {
		t.Fatalf("answer %q %v", buf[:n], err)
	}
	// closing the new one removes its socket
	_ = b.Close()
	if _, err := os.Lstat(filepath.Join(dir, "opencode.sock")); !os.IsNotExist(err) {
		t.Fatalf("the socket stayed after the owner's Close: %v", err)
	}
}

// F6: the real file system reports the link count.
func TestTheRealFileSystemReportsTheLinkCount(t *testing.T) {
	dir := privDir(t)
	f := filepath.Join(dir, "a")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	i, err := OSFS().Lstat(f)
	if err != nil || i.Nlink != 1 {
		t.Fatalf("one link: %+v %v", i, err)
	}
	if err := os.Link(f, filepath.Join(dir, "b")); err != nil {
		t.Fatal(err)
	}
	if i, err = OSFS().Lstat(f); err != nil || i.Nlink != 2 {
		t.Fatalf("two links: %+v %v", i, err)
	}
}
