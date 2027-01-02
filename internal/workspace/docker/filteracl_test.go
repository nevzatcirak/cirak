package docker

import (
	"strings"
	"testing"
)

// TRIAL-FIX-9: the filter's user walks the state tree to look at what it must judge (Lstat of each component of a bind source). It gets a search entry on the folders it walks and nothing more.

const tFilter = uint32(65533)

func TestTheFilterGetsSearchOnTheFoldersItWalksAndNothingElse(t *testing.T) {
	f := newFakeFS()
	st := f.files[state]
	st.Access = TraverseACL(tDaemon, tFilter) // the operator's line: setfacl -m u:D:x,u:65533:x,g::---
	f.files[state] = st
	if err := PinDirs(f, state, wsA, tDaemon, tBridge, tCont, tFilter); err != nil {
		t.Fatal(err)
	}
	if !f.files[workID()].Access.Equal(TraverseACL(tDaemon, tFilter)) {
		t.Errorf("the workspace folder: %+v", f.files[workID()].Access)
	}
	for _, d := range []string{"work", "opencode", "code", "cache"} { // bind sources themselves: looked at from the workspace folder, never entered
		if i, ok := f.files[workID()+"/"+d]; ok && !i.Access.Equal(WorkACL(tDaemon, tCont)) {
			t.Errorf("%s has an entry for the filter: %+v", d, i.Access)
		}
	}
	if !f.files[workID()+"/claude"].Access.Equal(WorkACL(tDaemon, tCont, tFilter)) { // the folder whose files are bind sources
		t.Errorf("claude: %+v", f.files[workID()+"/claude"].Access)
	}
	// the entry is search only, for the filter's user alone, never a group, never write
	for _, a := range []ACL{TraverseACL(tDaemon, tFilter), WorkACL(tDaemon, tCont, tFilter)} {
		n := 0
		for _, e := range a {
			if e.Tag == ACLUser && e.ID == tFilter {
				n++
				if e.Perm != PermX {
					t.Errorf("the filter's entry is %v, want --x", e.Perm)
				}
			}
		}
		if n != 1 || hasNamedGroup(a) {
			t.Errorf("entries of the filter: %d", n)
		}
	}
	// a state folder without its entry is refused in the filtered mode (the old line is not enough), and is the same as before in every other mode
	g := newFakeFS()
	if err := PinDirs(g, state, wsA, tDaemon, tBridge, tCont, tFilter); err == nil {
		t.Error("a state directory without the filter's entry was taken")
	}
	if err := CheckStateDir(newFakeFS(), state, tDaemon, tBridge); err != nil {
		t.Errorf("the rootless mode: %v", err)
	}
	if err := CheckStateDir(newFakeFS(), state, tDaemon, tBridge, tFilter); err == nil {
		t.Error("CheckStateDir takes a state directory with no entry for the filter")
	}
	why := StateDirWhy(newFakeFS(), state, tDaemon, tBridge, tFilter)
	if !strings.Contains(why, "setfacl -m u:1005:x,u:65533:x,g::---") {
		t.Errorf("the mending line: %q", why)
	}
}

func TestTheFilterIsNeverAnEntryForTheDaemonOrTheContainerUser(t *testing.T) {
	if !TraverseACL(tDaemon, tDaemon).Equal(TraverseACL(tDaemon)) || !WorkACL(tDaemon, tCont, tCont).Equal(WorkACL(tDaemon, tCont)) || !TraverseACL(tDaemon, 0).Equal(TraverseACL(tDaemon)) {
		t.Error("the same uid twice, or 0, made an entry")
	}
}
