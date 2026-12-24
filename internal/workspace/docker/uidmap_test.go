package docker

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// testUIDMap is the map of a rootless daemon of user 1005 with the subordinate range 427680..493215: container uid 0 is 1005, container uid N is 427680+N-1 (10001 is tCont).
func testUIDMap(string, uint32) ([]IDRange, error) {
	return []IDRange{{0, 1005, 1}, {1, 427680, 65536}}, nil
}

// CONTAINER-UID (task #1763): the container's own uid is told from the daemon's map, the lists name it, and the daemon keeps only the search.

func TestParseUIDMapReadsTheKernelsTextAndNothingElse(t *testing.T) {
	m, err := ParseUIDMap([]byte("         0       1005          1\n         1     427680      65536\n"))
	if err != nil || len(m) != 2 || m[1] != (IDRange{1, 427680, 65536}) {
		t.Fatalf("%+v %v", m, err)
	}
	for name, bad := range map[string]string{"empty": "", "two fields": "0 1005\n", "four fields": "0 1005 1 2\n", "a sign": "0 +1005 1\n", "a leading zero": "0 01005 1\n",
		"a letter": "0 1005 x\n", "a zero count": "0 1005 0\n", "a negative": "0 -1 1\n", "past 2^32": "0 4294967295 2\n", "an id past 2^32": "0 4294967296 1\n", "hex": "0 0x10 1\n"} {
		if _, err := ParseUIDMap([]byte(bad)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	var many strings.Builder
	for i := 0; i < 341; i++ {
		many.WriteString("1 1 1\n")
	}
	if _, err := ParseUIDMap([]byte(many.String())); err == nil {
		t.Error("341 lines accepted")
	}
}

func TestContainerUIDIsTheDaemonsMappedUIDAndRefusesWhatCouldBeAnotherAccount(t *testing.T) {
	good := []IDRange{{0, 1005, 1}, {1, 427680, 65536}}
	for user, want := range map[string]uint32{"10001": 437680, "10001:10001": 437680, "1": 427680, "65536": 493215} {
		if got, err := ContainerUID(good, user, 1000, 1005); err != nil || got != want {
			t.Errorf("%s: %d %v, want %d", user, got, err, want)
		}
	}
	hostile := map[string]struct {
		m    []IDRange
		user string
	}{
		"root":                         {good, "0"},
		"a name":                       {good, "ws"},
		"a leading zero":               {good, "010001"},
		"a user the map does not hold": {good, "70000"},
		"the daemon's own id":          {[]IDRange{{0, 1005, 1}, {1, 1005, 65536}}, "1"},
		"a range holding the Bridge":   {[]IDRange{{0, 1005, 1}, {1, 900, 200000}}, "10001"},
		"a host account":               {[]IDRange{{0, 1005, 1}, {1, 1000, 65536}}, "10001"},
		"just under the floor":         {[]IDRange{{0, 1005, 1}, {1, MinMappedUID - 5, 65536}}, "2"},
		"the identity map":             {[]IDRange{{0, 0, 4294967295}}, "10001"},
		"no map":                       {nil, "10001"},
	}
	// the Bridge's or the daemon's uid reached through a map that does not put it below the floor, and a root user mapped away from the daemon
	hostile["the Bridge's uid is the container's"] = struct {
		m    []IDRange
		user string
	}{good, "10001"}
	for name, c := range hostile {
		bridge, daemon := uint32(1000), uint32(1005)
		switch name {
		case "the Bridge's uid is the container's":
			bridge = 437680
		}
		got, err := ContainerUID(c.m, c.user, bridge, daemon)
		var we *workspace.Error
		if err == nil || !errors.As(err, &we) || we.Reason != workspace.ReasonUIDMap {
			t.Errorf("%s: %d %v", name, got, err)
		}
	}
}

func TestContainerUIDRefusesADaemonInsideTheRangeAndRootMappedElsewhere(t *testing.T) {
	good := []IDRange{{0, 1005, 1}, {1, 427680, 65536}}
	if got, err := ContainerUID(good, "10001", 1000, 430000); err == nil {
		t.Errorf("a daemon inside the container's range: %d", got)
	}
	if got, err := ContainerUID([]IDRange{{0, 70000, 1}}, "0", 1000, 1005); err == nil {
		t.Errorf("root is never the container's user: %d", got)
	}
}

// The lists are checked here against literals, not against the functions that make them.
func TestTheListsAreTheLiteralsOfTheADR(t *testing.T) {
	const c = 437680
	wantAccess := ACL{{ACLUserObj, 7, 0}, {ACLUser, 1, tDaemon}, {ACLUser, 7, c}, {ACLGroupObj, 0, 0}, {ACLMask, 7, 0}, {ACLOther, 0, 0}}
	wantDefault := ACL{{ACLUserObj, 7, 0}, {ACLUser, 7, tBridge}, {ACLUser, 7, c}, {ACLGroupObj, 0, 0}, {ACLMask, 7, 0}, {ACLOther, 0, 0}}
	wantFile := ACL{{ACLUserObj, 6, 0}, {ACLUser, 4, c}, {ACLGroupObj, 0, 0}, {ACLMask, 4, 0}, {ACLOther, 0, 0}}
	if !WorkACL(tDaemon, c).Equal(wantAccess) || !WorkDefaultACL(tBridge, c).Equal(wantDefault) || !FileACL(c, false).Equal(wantFile) {
		t.Errorf("%+v\n%+v\n%+v", WorkACL(tDaemon, c), WorkDefaultACL(tBridge, c), FileACL(c, false))
	}
}

func TestTheListsNameTheContainersUIDAndTheDaemonOnlySearches(t *testing.T) {
	r := newRig(t, nil)
	if _, err := r.p.Create(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	work := state + "/" + string(wsA) + "/work"
	for _, d := range []string{"work", "claude", "opencode"} {
		i := r.fs.files[state+"/"+string(wsA)+"/"+d]
		if !i.Access.Equal(WorkACL(tDaemon, tCont)) || !i.Default.Equal(WorkDefaultACL(tBridge, tCont)) || i.Mode.Perm() != 0o770 {
			t.Errorf("%s: %+v", d, i)
		}
		for _, e := range append(append(ACL{}, i.Access...), i.Default...) {
			if e.Tag == ACLUser && e.ID == tDaemon && e.Perm != PermX {
				t.Errorf("%s: the daemon has more than the search: %+v", d, e)
			}
			if e.Tag == ACLGroup {
				t.Errorf("%s: a named group", d)
			}
		}
		for _, e := range i.Default {
			if e.Tag == ACLUser && e.ID == tDaemon {
				t.Errorf("%s: the daemon is in the default list", d)
			}
		}
	}
	_ = work
	if i := r.fs.files[state+"/"+string(wsA)+"/claude/settings.json"]; i.Mode.Perm() != 0o640 || !i.Access.Equal(FileACL(tCont, false)) {
		t.Errorf("settings.json: %+v", i)
	}
}

func TestAWorkspaceIsRefusedWhenTheContainersUIDCannotBeToldAndNothingIsMade(t *testing.T) {
	for name, src := range map[string]UIDMapSource{
		"no source":              nil,
		"a source that fails":    func(string, uint32) ([]IDRange, error) { return nil, errors.New("no process") },
		"a map without the user": func(string, uint32) ([]IDRange, error) { return []IDRange{{0, 1005, 1}}, nil },
		"a host account":         func(string, uint32) ([]IDRange, error) { return []IDRange{{0, 1005, 1}, {1, 2000, 65536}}, nil },
	} {
		r := newRig(t, func(c *Config) { c.UIDMap = src })
		_, err := r.p.Create(context.Background(), spec)
		wantErr(t, err, workspace.CodeUpstream, workspace.ReasonUIDMap)
		if _, made := r.fs.files[state+"/"+string(wsA)]; made || r.d.Count("POST", "/containers/create") != 0 || r.d.Count("POST", "/networks/create") != 0 || len(r.st.recs) != 0 {
			t.Errorf("%s: something was made", name)
		}
	}
}

func TestAChangedRangeRefusesAWorkspaceMadeBeforeIt(t *testing.T) {
	ctx := context.Background()
	changed := false
	r := newRig(t, func(c *Config) {
		c.UIDMap = func(string, uint32) ([]IDRange, error) {
			if changed {
				return []IDRange{{0, 1005, 1}, {1, 527680, 65536}}, nil // another subordinate range: the same image user is another host uid
			}
			return testUIDMap("", 0)
		}
	})
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	changed = true
	// a second create of the same workspace is idempotent and answers from the record, but the directories are pinned for the old uid: any check of them refuses
	if err := PinDirs(r.fs, state, wsA, tDaemon, tBridge, 537679); err == nil {
		t.Fatal("the pin accepted lists made for another uid")
	}
	if err := r.p.checkSettings(ctx, wsA); err == nil {
		t.Fatal("the pinned settings.json of the old range was accepted")
	}
}

func TestPinDirsRefusesAContainerUIDThatIsRootTheDaemonOrTheBridge(t *testing.T) {
	for _, c := range []uint32{0, tDaemon, tBridge} {
		wantErrNamed(t, "container uid", PinDirs(newFakeFS(), state, wsA, tDaemon, tBridge, c))
	}
}
