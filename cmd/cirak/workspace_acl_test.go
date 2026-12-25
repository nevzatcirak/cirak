package main

import (
	"context"
	"errors"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// W7-ACL (task #1659, D103): the Bridge's side of the access lists: the state directory's file system must hold them (a clear refusal at start and in `config check`), a state
// directory that exists must be exactly the pinned one, and a session directory the Bridge makes must inherit exactly the work directory's default list.

func aclStartup(t *testing.T, mod func(f *cmdFS, state string)) error {
	t.Helper()
	uid := os.Geteuid()
	state := filepath.Join(realDir(t), "state")
	env, sock := dockerStartupEnv(t, state, filepath.Join(realDir(t), "overlay"))
	fs := goodSocketFS(sock, 1005)
	mod(&fs, state)
	_, err := workspaceStartupWith(env, uid, workspaceDeps{fs: fs, procNet: netFor("", "")})
	return err
}

func TestAStateDirectoryOnAFileSystemWithoutAccessListsIsRefusedClearlyAtStartAndInConfigCheck(t *testing.T) {
	err := aclStartup(t, func(f *cmdFS, _ string) { f.aclErr = errors.New("ENOTSUP") })
	if err == nil || !strings.Contains(err.Error(), "workspace.state_dir") || !strings.Contains(err.Error(), "POSIX access lists") {
		t.Fatalf("start: %v", err)
	}
	if strings.Contains(err.Error(), "ENOTSUP") {
		t.Errorf("the refusal carries the system's text: %v", err)
	}
	// `cirak config check` reports the same function's refusal
	uid := os.Geteuid()
	state := filepath.Join(realDir(t), "state")
	env, sock := dockerStartupEnv(t, state, filepath.Join(realDir(t), "overlay"))
	fs := goodSocketFS(sock, 1005)
	fs.aclErr = errors.New("ENOTSUP")
	var out strings.Builder
	rep := &report{out: &out}
	checkWorkspaceWith(rep, env, uid, workspaceDeps{fs: fs, procNet: netFor("", "")})
	if rep.refused != 1 || !strings.Contains(out.String(), "POSIX access lists") {
		t.Fatalf("config check: refused %d: %q", rep.refused, out.String())
	}
}

func TestAStateDirectoryThatExistsMustBeExactlyThePinnedOne(t *testing.T) {
	bridge := uint32(os.Geteuid())
	good := docker.FileInfo{Mode: os.ModeDir | 0o710, UID: bridge, GID: bridge, Access: docker.TraverseACL(1005)}
	if err := aclStartup(t, func(f *cmdFS, state string) { f.files[state] = good }); err != nil {
		t.Fatalf("the pinned state directory: %v", err)
	}
	if err := aclStartup(t, func(f *cmdFS, state string) {}); err != nil {
		t.Fatalf("a state directory that does not exist yet (the first create's PinDirs refuses it if it is not made): %v", err)
	}
	extra := append(docker.TraverseACL(1005), docker.ACLEntry{Tag: docker.ACLUser, Perm: docker.PermX, ID: 4242})
	group := append(docker.TraverseACL(1005), docker.ACLEntry{Tag: docker.ACLGroup, Perm: docker.PermX, ID: 2000})
	for name, bad := range map[string]docker.FileInfo{
		"the old private mode, no list":   {Mode: os.ModeDir | 0o700, UID: bridge, GID: bridge},
		"the old group mode":              {Mode: os.ModeDir | os.ModeSetgid | 0o770, UID: bridge, GID: 2000},
		"the daemon may write":            {Mode: os.ModeDir | 0o710, UID: bridge, GID: bridge, Access: docker.WorkACL(1005, 437680)},
		"another user named as well":      {Mode: os.ModeDir | 0o710, UID: bridge, GID: bridge, Access: extra},
		"a group named":                   {Mode: os.ModeDir | 0o710, UID: bridge, GID: bridge, Access: group},
		"another owner":                   {Mode: os.ModeDir | 0o710, UID: 4242, GID: 4242, Access: docker.TraverseACL(1005)},
		"a list that could not be read":   {Mode: os.ModeDir | 0o710, UID: bridge, GID: bridge, ACLUnknown: true},
		"the list of another daemon user": {Mode: os.ModeDir | 0o710, UID: bridge, GID: bridge, Access: docker.TraverseACL(1006)},
	} {
		err := aclStartup(t, func(f *cmdFS, state string) { f.files[state] = bad })
		if err == nil || !strings.Contains(err.Error(), "workspace.state_dir") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func realACLDir(t *testing.T) string {
	t.Helper()
	d := realDir(t)
	if err := docker.OSFS().ACLSupported(d); err != nil {
		aclSkip(t, "the temporary directory's file system holds no POSIX access lists: %v", err)
	}
	return d
}

// A session directory the Bridge makes inherits the work directory's default list, whatever the umask; the Bridge checks it did, on the open directory.
func TestASubdirectoryMustInheritExactlyTheWorkDirectorysList(t *testing.T) {
	bridge, daemon, cont := uint32(os.Geteuid()), uint32(4242), uint32(437680)
	fs := docker.OSFS()
	e := newWorkspaceEnsurer(newFakeWS(), "b1", "/x", nil)
	e.useACL(bridge, func(context.Context, workspace.ID) (uint32, error) { return cont, nil })
	want := docker.WorkDefaultACL(bridge, cont)
	mkWork := func(def docker.ACL) string {
		w := filepath.Join(realACLDir(t), "work")
		if err := os.Mkdir(w, 0o700); err != nil {
			t.Fatal(err)
		}
		if def != nil {
			if err := fs.SetACL(w, true, def); err != nil {
				aclSkip(t, "this process cannot set a list here: %v", err)
			}
		}
		return w
	}
	// the pinned default list: the directory is made, with exactly the inherited list, at every depth
	w := mkWork(docker.WorkDefaultACL(bridge, cont))
	if err := e.mkSub(w, "proj/sub", want); err != nil {
		t.Fatalf("the pinned work directory: %v", err)
	}
	for _, p := range []string{"proj", "proj/sub"} {
		i, err := fs.Lstat(filepath.Join(w, p))
		if err != nil || !i.Access.Equal(docker.WorkDefaultACL(bridge, cont)) || !i.Default.Equal(docker.WorkDefaultACL(bridge, cont)) || i.Mode&os.ModeSetgid != 0 {
			t.Errorf("%s: %+v %v", p, i, err)
		}
	}
	// a directory that exists is not made again and is not checked (it may be the container's)
	if err := e.mkSub(w, "proj/sub", want); err != nil {
		t.Errorf("again: %v", err)
	}
	// every other default list refuses what is made: none, an extra user, a group, the daemon only
	grp := append(docker.WorkDefaultACL(bridge, cont), docker.ACLEntry{Tag: docker.ACLGroup, Perm: docker.PermR, ID: 2000})
	usr := append(docker.WorkDefaultACL(bridge, cont), docker.ACLEntry{Tag: docker.ACLUser, Perm: docker.PermR, ID: 4343})
	onlyDaemon := docker.ACL{{Tag: docker.ACLUserObj, Perm: 7}, {Tag: docker.ACLUser, Perm: 7, ID: daemon}, {Tag: docker.ACLGroupObj}, {Tag: docker.ACLMask, Perm: 7}, {Tag: docker.ACLOther}}
	for name, def := range map[string]docker.ACL{"no default list": nil, "an extra user": usr, "a named group": grp, "the Bridge not named": onlyDaemon} {
		w := mkWork(def)
		if err := e.mkSub(w, "p", want); err == nil {
			t.Errorf("%s: a directory was accepted", name)
		}
	}
	// an ensurer that was never given the daemon's user refuses to make anything
	if err := newWorkspaceEnsurer(newFakeWS(), "b1", "/x", nil).mkSub(mkWork(docker.WorkDefaultACL(bridge, cont)), "p", want); err == nil {
		t.Error("an ensurer without the daemon's uid made a directory")
	}
}

// F1667-FIX (review #1672 P3-4): the profile tests' file system reports a disk with room, so none of them would notice a low disk; this one does: a create on a nearly full disk is
// refused with workspace_quota whatever the rest of the rig says (the watermark itself is tested in the docker package).
func TestTheWatermarkStillRefusesACreateThroughTheRunningProvider(t *testing.T) {
	r := newWP1Rig(t, false)
	*r.fs.free = 1 << 20
	_, err := r.p.Create(context.Background(), workspace.Spec{ID: wp1ID, Root: filepath.Join(r.state, "root"), Template: "plain"})
	if wp1Reason(err) != workspace.ReasonQuota {
		t.Fatalf("a create on a disk with 1 MiB free: %v", err)
	}
}
