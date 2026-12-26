package docker

import (
	"os"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// W7-ACL (task #1659, D103, ADR-038 7.1): the workspace plane is reached through named access-list entries. The daemon's user is 1005 (the owner of its socket) and the Bridge's 1000
// in these tests. Each shape the Bridge refuses has its own case: an extra user or group, a missing entry, a wider mask, a list where none belongs, an unreadable list.

const (
	tDaemon = uint32(1005)
	tBridge = uint32(1000)
	// tCont is the container user's mapped host uid: image user 10001 through the map `1 427680 65536` of testUIDMap (CONTAINER-UID, #1763)
	tCont = uint32(437680)
)

func workID() string { return state + "/" + string(wsA) }

// pinnedFS is a fake file system on which PinDirs has run.
func pinnedFS(t *testing.T) *fakeFS {
	t.Helper()
	f := newFakeFS()
	if err := PinDirs(f, state, wsA, tDaemon, tBridge, tCont); err != nil {
		t.Fatal(err)
	}
	f.setACLs = nil
	return f
}

func hasNamedGroup(a ACL) bool {
	for _, e := range a {
		if e.Tag == ACLGroup {
			return true
		}
	}
	return false
}

func TestPinDirsMakesTheDirectoriesWithExactlyTheExpectedLists(t *testing.T) {
	f := newFakeFS()
	if err := PinDirs(f, state, wsA, tDaemon, tBridge, tCont); err != nil {
		t.Fatal(err)
	}
	root := f.files[workID()]
	if !root.Mode.IsDir() || root.Mode.Perm() != 0o710 || !root.Access.Equal(TraverseACL(tDaemon)) || len(root.Default) != 0 || root.UID != tBridge {
		t.Errorf("the workspace directory: %+v", root)
	}
	for _, d := range []string{"work", "claude", "opencode", "cache"} {
		i, ok := f.files[workID()+"/"+d]
		if !ok || !i.Mode.IsDir() || i.Mode.Perm() != 0o770 || i.Mode&os.ModeSetgid != 0 || !i.Access.Equal(WorkACL(tDaemon, tCont)) || !i.Default.Equal(WorkDefaultACL(tBridge, tCont)) {
			t.Errorf("%s: %+v", d, i)
		}
		if hasNamedGroup(i.Access) || hasNamedGroup(i.Default) {
			t.Errorf("%s names a group", d)
		}
	}
	if i := f.files[workID()+"/claude/settings.json"]; !i.Mode.IsRegular() || i.Mode.Perm() != 0o640 || !i.Access.Equal(FileACL(tCont, false)) {
		t.Errorf("settings.json: %+v", i)
	}
	// a second call changes nothing: no list is written again on what exists
	f.setACLs, f.chmods = nil, nil
	if err := PinDirs(f, state, wsA, tDaemon, tBridge, tCont); err != nil {
		t.Fatal(err)
	}
	if len(f.setACLs)+len(f.chmods) != 0 {
		t.Fatalf("an existing directory was changed: %v %v", f.setACLs, f.chmods)
	}
}

func TestPinDirsRefusesEveryShapeThatIsNotExactlyThePinnedOne(t *testing.T) {
	work := workID() + "/work"
	withExtra := func(a ACL, e ACLEntry) ACL { return append(append(ACL(nil), a...), e) }
	replace := func(a ACL, tag ACLTag, perm uint16) ACL {
		out := ACL{}
		for _, e := range a {
			if e.Tag == tag && (tag != ACLUser || e.ID == tDaemon) {
				e.Perm = perm
			}
			out = append(out, e)
		}
		return out
	}
	without := func(a ACL, tag ACLTag, id uint32) ACL {
		out := ACL{}
		for _, e := range a {
			if e.Tag == tag && e.ID == id {
				continue
			}
			out = append(out, e)
		}
		return out
	}
	type mod func(*fakeFS)
	set := func(path string, f func(i *FileInfo)) mod {
		return func(fs *fakeFS) { i := fs.files[path]; f(&i); fs.files[path] = i }
	}
	cases := map[string]mod{
		// the work directory
		"work: an extra named user":            set(work, func(i *FileInfo) { i.Access = withExtra(i.Access, ACLEntry{ACLUser, PermR, 4242}) }),
		"work: a named group":                  set(work, func(i *FileInfo) { i.Access = withExtra(i.Access, ACLEntry{ACLGroup, PermR, 2000}) }),
		"work: the daemon entry missing":       set(work, func(i *FileInfo) { i.Access = without(i.Access, ACLUser, tDaemon) }),
		"work: the daemon entry narrower":      set(work, func(i *FileInfo) { i.Access = replace(i.Access, ACLUser, PermR|PermX) }),
		"work: group:: not empty":              set(work, func(i *FileInfo) { i.Access = replace(i.Access, ACLGroupObj, PermR) }),
		"work: other:: not empty":              set(work, func(i *FileInfo) { i.Access = replace(i.Access, ACLOther, PermR) }),
		"work: no mask":                        set(work, func(i *FileInfo) { i.Access = without(i.Access, ACLMask, 0) }),
		"work: no default list":                set(work, func(i *FileInfo) { i.Default = nil }),
		"work: default without the Bridge":     set(work, func(i *FileInfo) { i.Default = without(i.Default, ACLUser, tBridge) }),
		"work: default with an extra user":     set(work, func(i *FileInfo) { i.Default = withExtra(i.Default, ACLEntry{ACLUser, PermR, 4242}) }),
		"work: default with a named group":     set(work, func(i *FileInfo) { i.Default = withExtra(i.Default, ACLEntry{ACLGroup, PermR, 2000}) }),
		"work: default with other:: not empty": set(work, func(i *FileInfo) { i.Default = replace(i.Default, ACLOther, PermR) }),
		"work: a list that could not be read":  set(work, func(i *FileInfo) { i.ACLUnknown = true }),
		"work: the setgid bit":                 set(work, func(i *FileInfo) { i.Mode |= os.ModeSetgid }),
		"work: a wider mode":                   set(work, func(i *FileInfo) { i.Mode = os.ModeDir | 0o775 }),
		"work: another owner":                  set(work, func(i *FileInfo) { i.UID = 4242 }),
		"work: a link":                         set(work, func(i *FileInfo) { i.Mode = os.ModeSymlink | 0o777 }),
		"work: a file":                         set(work, func(i *FileInfo) { i.Mode = 0o770 }),
		"work: a duplicate entry":              set(work, func(i *FileInfo) { i.Access = withExtra(i.Access, ACLEntry{ACLUser, PermR | PermW | PermX, tDaemon}) }),
		// the workspace directory and the state directory
		"id: the daemon may do more than search": set(workID(), func(i *FileInfo) { i.Access = replace(i.Access, ACLUser, PermR|PermX) }),
		"id: an extra user":                      set(workID(), func(i *FileInfo) { i.Access = withExtra(i.Access, ACLEntry{ACLUser, PermX, 4242}) }),
		"id: a default list":                     set(workID(), func(i *FileInfo) { i.Default = WorkDefaultACL(tBridge, tCont) }),
		"id: no list at all":                     set(workID(), func(i *FileInfo) { i.Access, i.Mode = nil, os.ModeDir|0o700 }),
		"id: another owner":                      set(workID(), func(i *FileInfo) { i.UID = 4242 }),
		"state: the daemon may write":            set(state, func(i *FileInfo) { i.Access = replace(i.Access, ACLUser, PermR|PermW|PermX) }),
		"state: a named group":                   set(state, func(i *FileInfo) { i.Access = withExtra(i.Access, ACLEntry{ACLGroup, PermX, 2000}) }),
		"state: no list (the old private mode)":  set(state, func(i *FileInfo) { i.Access, i.Mode = nil, os.ModeDir|0o700 }),
		"state: the old group mode":              set(state, func(i *FileInfo) { i.Access, i.Mode = nil, os.ModeDir|os.ModeSetgid|0o770 }),
		"state: a default list":                  set(state, func(i *FileInfo) { i.Default = WorkDefaultACL(tBridge, tCont) }),
		"state: another owner":                   set(state, func(i *FileInfo) { i.UID = 4242 }),
		"state: a list that could not be read":   set(state, func(i *FileInfo) { i.ACLUnknown = true }),
		// settings.json
		"settings: the daemon may write":    set(workID()+"/claude/settings.json", func(i *FileInfo) { i.Access = FileACL(tCont, true); i.Mode = 0o660 }),
		"settings: a named group":           set(workID()+"/claude/settings.json", func(i *FileInfo) { i.Access = withExtra(i.Access, ACLEntry{ACLGroup, PermR, 2000}) }),
		"settings: no list":                 set(workID()+"/claude/settings.json", func(i *FileInfo) { i.Access, i.Mode = nil, 0o600 }),
		"settings: a list for another user": set(workID()+"/claude/settings.json", func(i *FileInfo) { i.Access = FileACL(4242, false) }),
		"settings: another owner":           set(workID()+"/claude/settings.json", func(i *FileInfo) { i.UID = 4242 }),
		"settings: a link":                  set(workID()+"/claude/settings.json", func(i *FileInfo) { i.Mode = os.ModeSymlink | 0o777 }),
	}
	for name, m := range cases {
		f := pinnedFS(t)
		m(f)
		wantErrNamed(t, name, PinDirs(f, state, wsA, tDaemon, tBridge, tCont))
		if len(f.setACLs) != 0 || len(f.chmods) != 0 {
			t.Errorf("%s: an existing path was repaired: %v %v", name, f.setACLs, f.chmods)
		}
	}
	// the daemon is nobody, or the Bridge itself
	for _, d := range []uint32{0, tBridge} {
		wantErrNamed(t, "daemon uid", PinDirs(newFakeFS(), state, wsA, d, tBridge, tCont))
	}
	// a list that cannot be written refuses, whichever it is
	for _, p := range []string{workID(), workID() + "/work", workID() + "/claude/settings.json"} {
		f := newFakeFS()
		f.setACLErr = map[string]error{p: os.ErrPermission}
		wantErrNamed(t, "SetACL fails on "+p, PinDirs(f, state, wsA, tDaemon, tBridge, tCont))
	}
}

func wantErrNamed(t *testing.T, name string, err error) {
	t.Helper()
	var e *workspace.Error
	if err == nil || !asWorkspaceError(err, &e) || e.Code != workspace.CodeForbidden || e.Reason != workspace.ReasonOwnership {
		t.Errorf("%s: %v, want FORBIDDEN ownership", name, err)
	}
}

func asWorkspaceError(err error, e **workspace.Error) bool {
	x, ok := err.(*workspace.Error)
	if ok {
		*e = x
	}
	return ok
}

func TestTheSocketCheckNeedsExactlyTheBridgesEntryOnTheSocketAndItsDirectory(t *testing.T) {
	const sock = "/run/user/1005/docker.sock"
	dir := "/run/user/1005"
	if err := CheckSocket(newFakeFS(), sock, tBridge); err != nil {
		t.Fatalf("the expected layout: %v", err)
	}
	extra := func(a ACL, e ACLEntry) ACL { return append(append(ACL(nil), a...), e) }
	for name, mod := range map[string]func(*fakeFS){
		"the socket has no list (the old group layout)": func(f *fakeFS) { i := f.files[sock]; i.Access = nil; f.files[sock] = i },
		"the socket names another user": func(f *fakeFS) {
			i := f.files[sock]
			i.Access = extra(i.Access, ACLEntry{ACLUser, PermR, 4242})
			f.files[sock] = i
		},
		"the socket names a group": func(f *fakeFS) {
			i := f.files[sock]
			i.Access = extra(i.Access, ACLEntry{ACLGroup, PermR, 2000})
			f.files[sock] = i
		},
		"the Bridge may only read":            func(f *fakeFS) { i := f.files[sock]; i.Access = SocketACL(tBridge)[:0]; f.files[sock] = i },
		"the socket carries a default list":   func(f *fakeFS) { i := f.files[sock]; i.Default = SocketACL(tBridge); f.files[sock] = i },
		"the socket's list could not be read": func(f *fakeFS) { i := f.files[sock]; i.ACLUnknown = true; f.files[sock] = i },
		"the directory has no list":           func(f *fakeFS) { i := f.files[dir]; i.Access = nil; f.files[dir] = i },
		"the directory names another user": func(f *fakeFS) {
			i := f.files[dir]
			i.Access = extra(i.Access, ACLEntry{ACLUser, PermX, 4242})
			f.files[dir] = i
		},
		"the directory names a group": func(f *fakeFS) {
			i := f.files[dir]
			i.Access = extra(i.Access, ACLEntry{ACLGroup, PermX, 2000})
			f.files[dir] = i
		},
		"the directory lets the Bridge write": func(f *fakeFS) { i := f.files[dir]; i.Access = SocketACL(tBridge); f.files[dir] = i },
	} {
		f := newFakeFS()
		mod(f)
		if err := CheckSocket(f, sock, tBridge); err == nil {
			t.Errorf("%s: accepted", name)
		} else if !strings.Contains(err.Error(), "daemon") && err.Error() == "" {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// FIX-CS2-3 (task #1802, review #1793 P2-1): the code/ directory of CS2 (code-server's settings and extensions) is pinned like work/, claude/ and opencode/ with the container user's
// MAPPED uid: the daemon may only search it, the container user reads and writes it, the default list names the Bridge and the container user, and nothing else (no group, no other
// user). code-server runs as the container user, so it reaches exactly what it reached before CONTAINER-UID: its own directory, no wider.
func TestTheCodeDirectoryIsPinnedWithTheMappedContainerUidAndNothingWider(t *testing.T) {
	f := newFakeFS()
	if err := PinDirs(f, state, wsA, tDaemon, tBridge, tCont); err != nil {
		t.Fatal(err)
	}
	i, ok := f.files[workID()+"/code"]
	if !ok || !i.Mode.IsDir() || i.Mode.Perm() != 0o770 || i.Mode&os.ModeSetgid != 0 || i.UID != tBridge {
		t.Fatalf("code/: %+v", i)
	}
	if !i.Access.Equal(WorkACL(tDaemon, tCont)) || !i.Default.Equal(WorkDefaultACL(tBridge, tCont)) {
		t.Errorf("code/ lists: %v / %v", i.Access, i.Default)
	}
	if hasNamedGroup(i.Access) || hasNamedGroup(i.Default) {
		t.Error("code/ names a group")
	}
	for _, l := range []ACL{i.Access, i.Default} {
		for _, e := range l {
			if e.Tag == ACLUser && e.ID != tDaemon && e.ID != tBridge && e.ID != tCont {
				t.Errorf("an unexpected user %d in code/", e.ID)
			}
			if e.Tag == ACLUser && e.ID == tDaemon && e.Perm != PermX {
				t.Errorf("the daemon has more than search on code/: %v", e)
			}
		}
	}
	// the list is the same as work/'s: code/ is not a wider directory than the others
	w := f.files[workID()+"/work"]
	if !i.Access.Equal(w.Access) || !i.Default.Equal(w.Default) {
		t.Error("code/ differs from work/")
	}
	// a code/ that a pre-CONTAINER-UID Bridge made (the daemon named with write, no container user) is refused, never repaired
	f.files[workID()+"/code"] = FileInfo{Mode: i.Mode, UID: tBridge, Access: ACL{{ACLUserObj, PermR | PermW | PermX, 0}, {ACLUser, PermR | PermW | PermX, tDaemon}, {ACLGroupObj, 0, 0}, {ACLMask, PermR | PermW | PermX, 0}, {ACLOther, 0, 0}}, Default: i.Default}
	f.setACLs = nil
	wantErrNamed(t, "a code/ of the old layout", PinDirs(f, state, wsA, tDaemon, tBridge, tCont))
	if len(f.setACLs) != 0 {
		t.Errorf("the old directory was repaired: %v", f.setACLs)
	}
}

// Review #2018 P3-3: PinCheck says which check of PinDirs refuses, as a closed word and never a path.
func TestPinCheckNamesTheFirstCheckThatRefuses(t *testing.T) {
	ok := pinnedFS(t)
	if w := PinCheck(ok, state, wsA, tDaemon, tBridge, tCont); w != "" {
		t.Fatalf("a pinned workspace: %q", w)
	}
	if w := PinCheck(ok, state, wsA, tBridge, tBridge, tCont); w != "uids" { // the daemon's user is the Bridge's own
		t.Errorf("the daemon is the Bridge: %q", w)
	}
	work := state + "/" + string(wsA) + "/work"
	idDir := state + "/" + string(wsA)
	cases := []struct {
		name, want string
		spoil      func(f *fakeFS)
	}{
		{"the same uid for daemon and container", "uids", nil},
		{"state dir of another mode", "state_dir_mode", func(f *fakeFS) { i := f.files[state]; i.Mode = os.ModeDir | 0o755; f.files[state] = i }},
		{"id dir of another owner", "id_dir_owner", func(f *fakeFS) { i := f.files[idDir]; i.UID = 4242; f.files[idDir] = i }},
		{"work of another owner", "dir_work_owner", func(f *fakeFS) { i := f.files[work]; i.UID = 4242; f.files[work] = i }},
		{"work of another mode", "dir_work_mode", func(f *fakeFS) { i := f.files[work]; i.Mode = os.ModeDir | 0o755; f.files[work] = i }},
		{"work a link", "dir_work_type", func(f *fakeFS) { i := f.files[work]; i.Mode |= os.ModeSymlink; f.files[work] = i }},
		{"work with another access list", "dir_work_access_acl", func(f *fakeFS) { i := f.files[work]; i.Access = TraverseACL(tDaemon); f.files[work] = i }},
		{"work with no default list", "dir_work_default_acl", func(f *fakeFS) { i := f.files[work]; i.Default = nil; f.files[work] = i }},
	}
	for _, c := range cases {
		f := pinnedFS(t)
		daemon := uint32(tDaemon)
		if c.spoil == nil {
			daemon = tCont
		} else {
			c.spoil(f)
		}
		if w := PinCheck(f, state, wsA, daemon, tBridge, tCont); w != c.want {
			t.Errorf("%s: %q, want %q", c.name, w, c.want)
		}
	}
}
