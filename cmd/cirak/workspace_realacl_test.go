package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/workspace/docker/dockerfake"
)

// W7-ACL follow-up (review #1672 P1-1, task #1675): a state directory made as the runbook says (the Bridge's, mode 0710, exactly one `--x` entry for the daemon's user) must be one
// the whole Bridge accepts, not only the check at start. These tests use REAL access lists on a real temporary directory (not a fake `Lstat`), so that every check that looks at
// the directory itself (the overlay store's, the ensurer bridge-id file's, PinDirs') sees what the kernel says. They are skipped, with the reason, where the file system has no lists.

// realListFS is the real file system with only what a test machine cannot be: the daemon's socket and the directories above it (the daemon user's, the Bridge's entry on them), and a
// disk with room. Every list is the real one.
type realListFS struct {
	docker.FS
	sock   string
	bridge uint32
}

func (f realListFS) Lstat(p string) (docker.FileInfo, error) {
	switch {
	case p == f.sock:
		return docker.FileInfo{Mode: os.ModeSocket | 0o660, UID: wp1Daemon, GID: wp1Daemon, Access: docker.SocketACL(f.bridge)}, nil
	case p == filepath.Dir(f.sock):
		return docker.FileInfo{Mode: os.ModeDir | 0o710, UID: wp1Daemon, GID: wp1Daemon, Access: docker.SocketDirACL(f.bridge)}, nil
	case strings.HasPrefix(f.sock, strings.TrimSuffix(p, "/")+"/"):
		return docker.FileInfo{Mode: os.ModeDir | 0o755}, nil
	}
	return f.FS.Lstat(p)
}
func (realListFS) FreeBytes(string) (uint64, error) { return 200 << 30, nil }

// realPinnedState makes the state directory as the runbook's 2.2 does, on a real file system: 0700 cirak:cirak, then `setfacl -m u:<daemon>:--x`.
func realPinnedState(t *testing.T) (state string, fs realListFS, d *dockerfake.Daemon, env func(string) string) {
	t.Helper()
	d = dockerfake.New(t, dockerfake.Paths{APIVersion: docker.APIVersion, WrapperPath: docker.WrapperPath, ClaudePath: docker.ClaudePath, AgentPath: docker.AgentPath, AppsMount: docker.AppsMount})
	d.ImageStays = true // this template has no Cirak part, so no main process of ours: the image's own command is what stays up (IDLE-MAIN)
	tf := filepath.Join(realDir(t), "templates.json")
	if err := os.WriteFile(tf, []byte(`{"formatVersion":2,"templates":{"go-worker":`+wp1Tpl("")+`}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	env, state, _ = wireEnv(t, map[string]string{"CIRAK_WORKSPACE_DOCKER_HOST": "unix://" + d.Socket, "CIRAK_WORKSPACE_TEMPLATES_FILE": tf})
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	fs = realListFS{FS: docker.OSFS(), sock: d.Socket, bridge: uint32(os.Geteuid())}
	if err := fs.ACLSupported(state); err != nil {
		aclSkip(t, "the temporary directory's file system holds no POSIX access lists: %v", err)
	}
	if err := fs.SetACL(state, false, docker.TraverseACL(wp1Daemon)); err != nil {
		aclSkip(t, "this process cannot set a list here: %v", err)
	}
	return state, fs, d, env
}

func TestTheRuntimeOpensOnARealStateDirectoryMadeAsTheRunbookSays(t *testing.T) {
	state, fs, _, env := realPinnedState(t)
	if i, err := fs.Lstat(state); err != nil || i.Mode.Perm() != 0o710 {
		t.Fatalf("the directory as the kernel shows it: %+v %v", i, err)
	}
	deps := workspaceDeps{fs: fs, procNet: netFor("", ""), uidMap: wp1UIDMap, peer: func(net.Conn) (uint32, error) { return wp1Daemon, nil }}
	uid := os.Geteuid()
	s, ts, err := workspaceStartupFull(env, uid, deps)
	if err != nil {
		t.Fatalf("the start check on the pinned directory: %v", err)
	}
	rt, err := openWorkspaceRuntime(env, uid, s, ts, deps)
	if err != nil {
		t.Fatalf("the runtime on the pinned directory (the overlay store, the identity file, the ensurer): %v", err)
	}
	defer rt.Close()
	// and a workspace is made on it, with its real lists, and a session directory inside it inherits the list
	var root string
	for r := range rt.Ensurer().roots {
		root = r
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	dir, id, err := rt.Ensurer().WorkDir(context.Background(), root, "proj/sub")
	if err != nil {
		t.Fatalf("a workspace and its session directory on the real lists: %v", err)
	}
	for _, p := range []string{dir, filepath.Dir(dir)} {
		i, lerr := fs.Lstat(p)
		if lerr != nil || !i.Access.Equal(docker.WorkDefaultACL(uint32(uid), wp1Container)) {
			t.Errorf("%s: %+v %v", p, i, lerr)
		}
	}
	if !strings.HasPrefix(dir, filepath.Join(state, string(id), "work")) {
		t.Errorf("the session directory %q", dir)
	}
	_ = workspace.ID("")
}

// A state directory that is not the pinned shape is still refused by the store: the old private mode (no list), a wider list, another user's entry.
func TestTheRuntimeStillRefusesAStateDirectoryThatIsNotThePinnedOne(t *testing.T) {
	for name, setup := range map[string]func(fs realListFS, state string){
		"the old private mode, no list": func(fs realListFS, state string) { _ = fs.SetACL(state, false, nil) },
		"the daemon may write": func(fs realListFS, state string) {
			_ = fs.SetACL(state, false, docker.WorkACL(wp1Daemon, wp1Container))
		},
		"another user named as well": func(fs realListFS, state string) {
			_ = fs.SetACL(state, false, append(docker.TraverseACL(wp1Daemon), docker.ACLEntry{Tag: docker.ACLUser, Perm: docker.PermX, ID: 4242}))
		},
		"a default list as well": func(fs realListFS, state string) {
			_ = fs.SetACL(state, true, docker.WorkDefaultACL(uint32(os.Geteuid()), wp1Container))
		},
		"the list of another daemon uid": func(fs realListFS, state string) { _ = fs.SetACL(state, false, docker.TraverseACL(wp1Daemon+1)) },
		// #1681 P3-1 and #1682 P3-2 (task #1694): the right list with a special bit or another mode is still refused at runtime, not only at start.
		"setgid":    func(_ realListFS, state string) { _ = os.Chmod(state, 0o710|os.ModeSetgid) },
		"sticky":    func(_ realListFS, state string) { _ = os.Chmod(state, 0o710|os.ModeSticky) },
		"mode 0711": func(_ realListFS, state string) { _ = os.Chmod(state, 0o711) },
	} {
		state, fs, _, env := realPinnedState(t)
		deps := workspaceDeps{fs: fs, procNet: netFor("", ""), uidMap: wp1UIDMap, peer: func(net.Conn) (uint32, error) { return wp1Daemon, nil }}
		uid := os.Geteuid()
		s, ts, err := workspaceStartupFull(env, uid, deps)
		if err != nil {
			t.Fatalf("%s: the start check is the pinned one before the change: %v", name, err)
		}
		setup(fs, state)
		if name == "the old private mode, no list" {
			_ = os.Chmod(state, 0o700)
		}
		if rt, err := openWorkspaceRuntime(env, uid, s, ts, deps); err == nil {
			rt.Close()
			t.Errorf("%s: the runtime opened", name)
		}
	}
}

// pinState makes a state directory the way the runbook's 2.2 does, with the REAL list (D103), because the overlay store reads the directory itself: the rigs' in-memory lists cannot
// stand in for it (review #1672 P1-1: tests that only faked `Lstat` let the contradiction through). Where the file system holds no lists the test is skipped, with the reason.
func pinState(t *testing.T, state string) {
	t.Helper()
	fs := docker.OSFS()
	if err := fs.ACLSupported(state); err != nil {
		aclSkip(t, "the temporary directory's file system holds no POSIX access lists: %v", err)
	}
	if err := fs.SetACL(state, false, docker.TraverseACL(wp1Daemon)); err != nil {
		aclSkip(t, "this process cannot set a list here: %v", err)
	}
}
