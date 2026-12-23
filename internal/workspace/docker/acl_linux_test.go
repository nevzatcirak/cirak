//go:build linux

package docker

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// W7-ACL (task #1659, D103): real access lists on a temporary directory. They are skipped, with the reason, where the file system holds none; the fake file system of acl_test.go
// carries the same cases everywhere.

func aclDir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	if err := OSFS().ACLSupported(d); err != nil {
		t.Skipf("the temporary directory's file system holds no POSIX access lists: %v", err)
	}
	return d
}

func TestTheKernelEncodingOfAnAccessListRoundTrips(t *testing.T) {
	a := WorkDefaultACL(1000, 1005)
	b := a.Encode()
	// the kernel's own value: version 2, then eight bytes per entry (tag, permission, id; ACL_UNDEFINED_ID for an entry that names nobody), ordered by tag and id
	ff := []byte{0xff, 0xff, 0xff, 0xff}
	want := append([]byte{2, 0, 0, 0}, append([]byte{1, 0, 7, 0}, append(ff, append([]byte{2, 0, 7, 0, 0xe8, 3, 0, 0, 2, 0, 7, 0, 0xed, 3, 0, 0, 4, 0, 0, 0}, append(ff, append([]byte{0x10, 0, 7, 0}, append(ff, append([]byte{0x20, 0, 0, 0}, ff...)...)...)...)...)...)...)...)
	if string(b) != string(want) {
		t.Fatalf("encoding %v, want %v", b, want)
	}
	got, err := DecodeACL(b)
	if err != nil || !got.Equal(a) {
		t.Fatalf("decode %+v %v", got, err)
	}
	// the order the caller wrote them in does not matter
	rev := ACL{a[5], a[4], a[3], a[2], a[1], a[0]}
	if !rev.Equal(a) || string(rev.Encode()) != string(b) {
		t.Error("an unordered list does not encode as the ordered one")
	}
}

func TestAnAccessListThatIsNotAListIsRefusedAtTheDecoder(t *testing.T) {
	good := TraverseACL(1005).Encode()
	bad := map[string][]byte{
		"empty":                 nil,
		"a short header":        good[:3],
		"a half entry":          good[:len(good)-3],
		"version 1":             append([]byte{1, 0, 0, 0}, good[4:]...),
		"an unknown tag":        append(append([]byte{}, good[:4]...), 0x40, 0, 7, 0, 0, 0, 0, 0),
		"a permission bit of 8": append(append([]byte{}, good[:4]...), 1, 0, 8, 0, 0, 0, 0, 0),
		"more than the bound":   append(append([]byte{}, good[:4]...), make([]byte, 33*8)...),
	}
	for name, b := range bad {
		if a, err := DecodeACL(b); err == nil {
			t.Errorf("%s: decoded as %+v", name, a)
		}
	}
	// a list with an entry twice is equal to nothing, not even to itself minus the repeat
	dup := append(TraverseACL(1005), ACLEntry{ACLUser, PermX, 1005})
	if dup.Equal(TraverseACL(1005)) || TraverseACL(1005).Equal(dup) || dup.Equal(dup) {
		t.Error("a list with a repeated entry equals something")
	}
}

func TestRealListsAreWrittenReadBackAndInheritedByWhatIsMadeInside(t *testing.T) {
	root := aclDir(t)
	me := uint32(os.Geteuid())
	const daemon = uint32(4242) // a uid no account needs to have: an entry can name any
	state := filepath.Join(root, "state")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	fs := OSFS()
	if err := fs.SetACL(state, false, TraverseACL(daemon)); err != nil {
		t.Skipf("this process cannot set a list here: %v", err)
	}
	if i, err := fs.Lstat(state); err != nil || i.Mode.Perm() != 0o710 || !i.Access.Equal(TraverseACL(daemon)) || len(i.Default) != 0 || i.ACLUnknown {
		t.Fatalf("the state directory reads back as %+v %v (the kernel moves the group bits to the mask: 0710)", i, err)
	}
	if err := PinDirs(fs, state, wsA, daemon, me); err != nil {
		t.Fatal(err)
	}
	if err := PinDirs(fs, state, wsA, daemon, me); err != nil { // a second call only verifies
		t.Fatal(err)
	}
	work := filepath.Join(state, string(wsA), "work")
	i, err := fs.Lstat(work)
	if err != nil || i.Mode.Perm() != 0o770 || i.Mode&os.ModeSetgid != 0 || !i.Access.Equal(WorkACL(daemon)) || !i.Default.Equal(WorkDefaultACL(me, daemon)) {
		t.Fatalf("work: %+v %v", i, err)
	}
	// a file and a directory made inside, by anybody, carry the Bridge's and the daemon's entries and no group: the default list, whatever the umask
	for _, umask := range []int{0o022, 0o077} {
		old := setUmask(umask)
		sub := filepath.Join(work, "made")
		_ = os.Remove(filepath.Join(sub, "f"))
		_ = os.Remove(sub)
		if err := os.Mkdir(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sub, "f"), []byte("x"), 0o666); err != nil {
			t.Fatal(err)
		}
		setUmask(old)
		d, _ := fs.Lstat(sub)
		f, _ := fs.Lstat(filepath.Join(sub, "f"))
		for name, got := range map[string]FileInfo{"directory": d, "file": f} {
			named := 0
			for _, e := range got.Access {
				switch e.Tag {
				case ACLGroup:
					t.Errorf("umask %o: a made %s names a group: %+v", umask, name, got.Access)
				case ACLUser:
					named++
					if e.ID != me && e.ID != daemon {
						t.Errorf("umask %o: a made %s names user %d", umask, name, e.ID)
					}
				case ACLOther:
					if e.Perm != 0 {
						t.Errorf("umask %o: a made %s lets others %d", umask, name, e.Perm)
					}
				}
			}
			if named != 2 {
				t.Errorf("umask %o: a made %s carries %d named entries, want the Bridge's and the daemon's: %+v", umask, name, named, got.Access)
			}
		}
	}
	// a changed list is seen: an extra user on the work directory is refused by the pin
	extra := append(WorkACL(daemon), ACLEntry{ACLUser, PermR, 4343})
	if err := fs.SetACL(work, false, extra); err != nil {
		t.Fatal(err)
	}
	wantErrNamed(t, "an extra user on the real work directory", PinDirs(fs, state, wsA, daemon, me))
	// and a state directory made with the old private mode, no list, is refused too
	old := filepath.Join(root, "old")
	if err := os.Mkdir(old, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := CheckStateDir(fs, old, daemon, me); err == nil {
		t.Error("a 0700 state directory with no list was accepted")
	}
	if err := CheckStateDir(fs, filepath.Join(root, "absent"), daemon, me); err != nil {
		t.Errorf("an absent state directory: %v", err)
	}
	_ = workspace.ID("")
}

// A forwarder's socket lives in the workspace directory, which the daemon must search to bind it: the forwarder accepts the Bridge's private 0700 directory and the pinned 0710 one
// (exactly one named user, --x), and nothing in between.
func TestAForwarderOpensInThePinnedWorkspaceDirectoryAndInNoOtherShape(t *testing.T) {
	root := aclDir(t)
	fs := OSFS()
	mk := func(mode os.FileMode) string {
		d, err := os.MkdirTemp(root, "d")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(d, mode); err != nil {
			t.Fatal(err)
		}
		return d
	}
	priv := mk(0o700)
	if !forwarderDirShape(priv) {
		t.Error("the private 0700 directory was refused")
	}
	pinned := mk(0o700)
	if err := fs.SetACL(pinned, false, TraverseACL(4242)); err != nil {
		t.Skipf("this process cannot set a list here: %v", err)
	}
	if !forwarderDirShape(pinned) {
		t.Error("the pinned 0710 workspace directory was refused")
	}
	for name, setup := range map[string]func(d string){
		"the daemon may write": func(d string) { _ = fs.SetACL(d, false, WorkACL(4242)) },
		"two named users":      func(d string) { _ = fs.SetACL(d, false, append(TraverseACL(4242), ACLEntry{ACLUser, PermX, 4343})) },
		"a named group":        func(d string) { _ = fs.SetACL(d, false, append(TraverseACL(4242), ACLEntry{ACLGroup, PermX, 2000})) },
		"a default list as well": func(d string) {
			_ = fs.SetACL(d, false, TraverseACL(4242))
			_ = fs.SetACL(d, true, WorkDefaultACL(1, 4242))
		},
		"0710 with no list": func(d string) { _ = os.Chmod(d, 0o710) },
		"0700 with a list":  func(d string) { _ = fs.SetACL(d, false, TraverseACL(4242)); _ = os.Chmod(d, 0o700) },
		"world-searchable":  func(d string) { _ = os.Chmod(d, 0o701) },
	} {
		d := mk(0o700)
		setup(d)
		if forwarderDirShape(d) {
			t.Errorf("%s: accepted", name)
		}
	}
}
