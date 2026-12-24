//go:build linux

package docker

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

const maxForwardConns = 64

type forwarder struct {
	path   string
	ln     net.Listener
	peer   func(net.Conn) (uint32, error)
	uid    uint32
	dial   func(context.Context) (net.Conn, error)
	ctx    context.Context
	cancel context.CancelFunc
	sem    chan struct{}
	wg     sync.WaitGroup
	once   sync.Once
	mu     sync.Mutex
	live   map[net.Conn]struct{}
	sock   os.FileInfo // the socket file this forwarder made: Close removes the path only while it is still this file
}

func (f *forwarder) Path() string { return f.path }

// ListenForwarder listens on `<dir>/opencode.sock` (7.4). The directory must be a clean absolute path, not a link, 0700 (or the workspace directory's 0710 with its one search entry) and the Bridge's own (it is the workspace's private
// directory); a path at the socket that is not a socket is never replaced; the socket is made 0600; and every connection must come from the Bridge's own uid (SO_PEERCRED),
// else it is closed before anything is dialled. At most 64 connections are served at once.
func ListenForwarder(dir string, bridgeUID uint32, peer func(net.Conn) (uint32, error), dial func(context.Context) (net.Conn, error)) (Forwarder, error) {
	return ListenForwarderAs(dir, OpenCodeSocketName, bridgeUID, peer, dial)
}

// ListenForwarderAs is ListenForwarder for one of the two socket names a workspace's directory may hold (OpenCodeSocketName, CodeSocketName: ADR-038 A1 CS1). Every other name,
// a path included, is refused, so the socket's place is never a value anybody chooses.
func ListenForwarderAs(dir, name string, bridgeUID uint32, peer func(net.Conn) (uint32, error), dial func(context.Context) (net.Conn, error)) (Forwarder, error) {
	bad := errors.New("the forwarder cannot be opened")
	if name != OpenCodeSocketName && name != CodeSocketName {
		return nil, bad
	}
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || peer == nil || dial == nil || bridgeUID == 0 {
		return nil, bad
	}
	di, err := os.Lstat(dir)
	if err != nil || di.Mode()&os.ModeSymlink != 0 || !di.IsDir() || !forwarderDirShape(dir) {
		return nil, bad
	}
	if st, ok := di.Sys().(*syscall.Stat_t); !ok || st.Uid != bridgeUID {
		return nil, bad
	}
	path := filepath.Join(dir, name)
	if li, err := os.Lstat(path); err == nil {
		if li.Mode()&os.ModeSocket == 0 {
			return nil, bad
		}
		if os.Remove(path) != nil {
			return nil, bad
		}
	} else if !os.IsNotExist(err) {
		return nil, bad
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, bad
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(path)
		return nil, bad
	}
	i, err := os.Lstat(path)
	if err != nil || i.Mode()&os.ModeSocket == 0 || i.Mode().Perm() != 0o600 {
		_ = ln.Close()
		_ = os.Remove(path)
		return nil, bad
	}
	// the listener must not unlink the path itself: by the time it is closed the path may be a newer forwarder's socket (review #1169 F3)
	if ul, ok := ln.(*net.UnixListener); ok {
		ul.SetUnlinkOnClose(false)
	}
	ctx, cancel := context.WithCancel(context.Background())
	f := &forwarder{path: path, ln: ln, peer: peer, uid: bridgeUID, dial: dial, ctx: ctx, cancel: cancel, sem: make(chan struct{}, maxForwardConns), live: map[net.Conn]struct{}{}, sock: i}
	f.wg.Add(1)
	go f.accept()
	return f, nil
}

func (f *forwarder) accept() {
	defer f.wg.Done()
	for {
		c, err := f.ln.Accept()
		if err != nil {
			return
		}
		select {
		case f.sem <- struct{}{}:
		default:
			_ = c.Close()
			continue
		}
		f.wg.Add(1)
		go func() {
			defer f.wg.Done()
			defer func() { <-f.sem }()
			f.serve(c)
		}()
	}
}

func (f *forwarder) track(c net.Conn) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ctx.Err() != nil {
		return false
	}
	f.live[c] = struct{}{}
	return true
}

func (f *forwarder) untrack(c net.Conn) {
	f.mu.Lock()
	delete(f.live, c)
	f.mu.Unlock()
	_ = c.Close()
}

func (f *forwarder) serve(c net.Conn) {
	if !f.track(c) {
		_ = c.Close()
		return
	}
	defer f.untrack(c)
	if uid, err := f.peer(c); err != nil || uid != f.uid {
		return
	}
	dctx, cancel := context.WithTimeout(f.ctx, 10*time.Second)
	u, err := f.dial(dctx)
	cancel()
	if err != nil || u == nil {
		return
	}
	if !f.track(u) {
		_ = u.Close()
		return
	}
	defer f.untrack(u)
	done := make(chan struct{}, 2)
	cp := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		done <- struct{}{}
	}
	go cp(u, c)
	go cp(c, u)
	<-done // one side ended: both are closed by the deferred untrack calls, which ends the other copy
}

// Close stops listening, removes the socket, ends every live connection and waits for them. Closing twice is fine.
func (f *forwarder) Close() error {
	f.once.Do(func() {
		f.cancel()
		// remove the path only while it is still our socket (checked before the listener is closed: an open socket keeps its inode, so the number cannot have been reused)
		if cur, err := os.Lstat(f.path); err == nil && os.SameFile(f.sock, cur) {
			_ = os.Remove(f.path)
		}
		_ = f.ln.Close()
		f.mu.Lock()
		for c := range f.live {
			_ = c.Close()
		}
		f.mu.Unlock()
		f.wg.Wait()
	})
	return nil
}

// forwarderDirShape is the shape of the directory that holds a forwarder's socket: the Bridge's own private directory (0700, no list), or a workspace's directory as PinDirs leaves
// it (W7-ACL, D103): 0710 with exactly one named user, `--x`, and nothing else, no default list. The daemon has to search that directory to bind the socket into the container;
// PinDirs has already checked the user is the daemon's: this check takes the shape of the one named user and does not know its uid (ListenForwarder has no daemon parameter), so the
// pin of whose entry it is stays PinDirs' (review #1673 P3-1; the socket itself is 0600 and the Bridge's, and only the Bridge can change this directory).
func forwarderDirShape(dir string) bool {
	i, err := OSFS().Lstat(dir)
	if err != nil || i.ACLUnknown {
		return false
	}
	switch i.Mode.Perm() {
	case 0o700:
		return len(i.Access) == 0 && len(i.Default) == 0
	case 0o710:
		for _, e := range i.Access {
			if e.Tag == ACLUser {
				return len(i.Default) == 0 && i.Access.Equal(TraverseACL(e.ID))
			}
		}
	}
	return false
}
