package claudecode

import (
	"testing"
)

// WIRE-1e-2 (task #1621, D101 item 3 = DQ-14 of #1587): the CLI in a Docker workspace runs with its cwd under /work, so the names it writes under projects/ encode the
// CONTAINER path (`-work-...`). A workspace's discovery maps such a name back to the same path under the workspace's host work directory, for that workspace only: the walk
// starts at the host work directory, never at "/", and a name that does not start with the encoded container directory is not admitted.

const (
	mState  = "/var/lib/cirak/ws"
	mWork   = mState + "/ws_aaaaaaaaaaaaaaaaaaaaaaaaaa/work"
	mClaude = mState + "/ws_aaaaaaaaaaaaaaaaaaaaaaaaaa/claude"
)

// mountWorld is a workspace's claude directory with one transcript per (container directory, uuid) and the real host directories.
func mountWorld(t *testing.T, sessions map[string]string, realDirs ...string) *fakeTree {
	t.Helper()
	f := newFakeTree()
	f.dir(mClaude + "/projects")
	f.dir(mWork)
	for _, d := range realDirs {
		f.dir(d)
	}
	for u, d := range sessions {
		f.file(mClaude + "/projects/" + encodeName(d) + "/" + u + ".jsonl")
	}
	return f
}

func mountDisc(f *fakeTree) *Discovery {
	return &Discovery{FS: f, Home: dHome, Roots: []string{mWork}, ConfigRoot: mClaude, Mount: &DiscoveryMount{Container: "/work", Host: mWork}}
}

func TestAWorkspaceDiscoveryMapsTheContainerNameToTheHostWorkDirectory(t *testing.T) {
	f := mountWorld(t, map[string]string{dUUID1: "/work/sub", dUUID2: "/work", dUUID3: "/work/a/b"}, mWork+"/sub", mWork+"/a/b")
	d := mountDisc(f)
	for u, want := range map[string]string{dUUID1: mWork + "/sub", dUUID2: mWork, dUUID3: mWork + "/a/b"} {
		a, err := d.Resolve(t.Context(), u)
		if err != nil || a.Dir != want {
			t.Fatalf("%s: %+v %v, want %s", u, a, err, want)
		}
		if wantT := mClaude + "/projects/" + encodeName(map[string]string{dUUID1: "/work/sub", dUUID2: "/work", dUUID3: "/work/a/b"}[u]) + "/" + u + ".jsonl"; a.Transcript != wantT {
			t.Errorf("%s: transcript %q, want %q", u, a.Transcript, wantT)
		}
	}
	list, err := d.List(t.Context())
	if err != nil || len(list) != 3 {
		t.Fatalf("list %+v %v", list, err)
	}
}

func TestAWorkspaceDiscoveryAdmitsOnlyTheContainerForm(t *testing.T) {
	// a name of the host path of the work directory is what no container CLI writes: not admitted, though it resolves under the root
	f := mountWorld(t, map[string]string{dUUID1: mWork + "/sub"}, mWork+"/sub")
	notAdmitted(t, mountDisc(f), dUUID1, "the host spelling of a workspace directory")
	// a lookalike of the container directory
	f = mountWorld(t, map[string]string{dUUID1: "/workx/sub"}, mWork+"/sub")
	notAdmitted(t, mountDisc(f), dUUID1, "a lookalike of /work")
	// a directory the work tree does not have
	f = mountWorld(t, map[string]string{dUUID1: "/work/gone"})
	notAdmitted(t, mountDisc(f), dUUID1, "a directory that is not there")
	// a link in the work tree is never followed
	f = mountWorld(t, map[string]string{dUUID1: "/work/ln"})
	f.symlink(mWork + "/ln")
	notAdmitted(t, mountDisc(f), dUUID1, "a link in the work tree")
	// the work directory itself is a link
	f = mountWorld(t, map[string]string{dUUID1: "/work"})
	f.remove(mWork)
	f.symlink(mWork)
	notAdmitted(t, mountDisc(f), dUUID1, "a work directory that is a link")
	// a collision inside the work tree is refused as on the host
	f = mountWorld(t, map[string]string{dUUID1: "/work/a/b"}, mWork+"/a-b", mWork+"/a/b")
	notAdmitted(t, mountDisc(f), dUUID1, "a collision in the work tree")
}

func TestAMountThatIsNotTheFixedShapeAdmitsNothing(t *testing.T) {
	for _, m := range []DiscoveryMount{{Container: "", Host: mWork}, {Container: "/work", Host: ""}, {Container: "work", Host: mWork}, {Container: "/work/", Host: mWork},
		{Container: "/work", Host: mWork + "/"}, {Container: "/", Host: mWork}, {Container: "/work", Host: "/"}} {
		f := mountWorld(t, map[string]string{dUUID1: "/work/sub"}, mWork+"/sub")
		d := mountDisc(f)
		m := m
		d.Mount = &m
		notAdmitted(t, d, dUUID1, "mount "+m.Container+" "+m.Host)
	}
}

func TestWithoutAMountTheHostDiscoveryIsUnchanged(t *testing.T) {
	f := world(t, map[string]string{dUUID1: dRoot + "/sub"}, dRoot+"/sub")
	admitOK(t, newDisc(f), dUUID1, dRoot+"/sub")
}
