package docker

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// TRIAL-FIX-4 (#3106): the filter tells "I could not ask the daemon" from "the daemon is not rootless"; an access list that is not the expected one says which entry differs.

// a filter whose daemon cannot be asked (no socket there, or one that answers 500) says Unreachable; one whose daemon answers but is not rootless says only that
func TestAFilterThatCouldNotAskTheDaemonSaysSoAndIsNotTakenForOneOverARootfulDaemon(t *testing.T) {
	ask := func(upstream string) FilterIdentity {
		t.Helper()
		sock := filepath.Join(t.TempDir(), "filter.sock")
		serveProofFilter(t, sock, upstream, NewFilter(state, "", ""))
		id, err := NewEngine(sock, peerCheck(peerIs(dfFilterUID), dfBridgeUID, dfFilterUID)).FilterIdentity(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	// nothing listens behind the filter
	if id := ask(filepath.Join(t.TempDir(), "none.sock")); !id.Unreachable || id.Rootless {
		t.Errorf("no daemon: %+v", id)
	}
	// a daemon that answers /info with an error
	bad := filepath.Join(t.TempDir(), "bad.sock")
	ln, err := net.Listen("unix", bad)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	if id := ask(bad); !id.Unreachable || id.Rootless {
		t.Errorf("a daemon that answers 500: %+v", id)
	}
	// a daemon that answers and says nothing of rootless (an answer with no security options): it WAS asked, and it is not rootless
	plain, _ := countingUpstream(t)
	if id := ask(plain); id.Unreachable || id.Rootless {
		t.Errorf("a daemon that answered and is not rootless: %+v", id)
	}
	// a rootless one
	sock, _ := filterOverFakeDaemon(t)
	if id, err := NewEngine(sock, peerCheck(peerIs(dfFilterUID), dfBridgeUID, dfFilterUID)).FilterIdentity(context.Background()); err != nil || id.Unreachable || !id.Rootless {
		t.Errorf("a rootless daemon: %+v %v", id, err)
	}
}

func TestTheBridgeTellsACouldNotAskFromAnIsNotRootless(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for name, c := range map[string]struct{ body, reason string }{
		"could not ask":      {`{"filter":true,"v":1,"rootless":false,"unreachable":true,"daemon_uid":0}`, workspace.ReasonDaemonUnreachable},
		"not rootless":       {`{"filter":true,"v":1,"rootless":false,"daemon_uid":1005}`, workspace.ReasonDaemonNotRootless},
		"asked and rootless": {`{"filter":true,"v":1,"rootless":true,"daemon_uid":1005}`, ""},
	} {
		s := fixedAnswer(t, c.body)
		_, _, err := ResolveFilteredDaemon(ctx, dfFS(s, dfFilterUID), s, dfBridgeUID, 1005, peerIs(dfFilterUID))
		if got := reasonOf(err); got != c.reason || (c.reason == "" && err != nil) {
			t.Errorf("%s: reason %q (%v), want %q", name, got, err, c.reason)
		}
	}
}

func TestAnAccessListThatIsNotTheExpectedOneSaysWhichEntryDiffers(t *testing.T) {
	want := TraverseACL(1002)
	// the desk's trial: install -m 0710 and setfacl -m u:D:x left group::--x
	got := ACL{{ACLUserObj, PermR | PermW | PermX, 0}, {ACLUser, PermX, 1002}, {ACLGroupObj, PermX, 0}, {ACLMask, PermX, 0}, {ACLOther, 0, 0}}
	if d := got.Diff(want); d != "group:: is --x, wanted ---" {
		t.Errorf("the group entry: %q", d)
	}
	for name, c := range map[string]struct {
		got  ACL
		want string
	}{
		"equal":                      {want, ""},
		"a named user more":          {append(append(ACL(nil), want...), ACLEntry{ACLUser, PermX, 4242}), "user:4242: is there (--x) and must not be"},
		"a named group":              {append(append(ACL(nil), want...), ACLEntry{ACLGroup, PermR, 77}), "group:77: is there (r--) and must not be"},
		"the daemon's entry missing": {ACL{{ACLUserObj, PermR | PermW | PermX, 0}, {ACLGroupObj, 0, 0}, {ACLMask, PermX, 0}, {ACLOther, 0, 0}}, "user:1002: is missing (wanted --x)"},
		"another daemon":             {TraverseACL(1003), "user:1002: is missing (wanted --x); user:1003: is there (--x) and must not be"},
		"others may read":            {ACL{{ACLUserObj, PermR | PermW | PermX, 0}, {ACLUser, PermX, 1002}, {ACLGroupObj, 0, 0}, {ACLMask, PermX, 0}, {ACLOther, PermR, 0}}, "other:: is r--, wanted ---"},
	} {
		if d := c.got.Diff(want); d != c.want {
			t.Errorf("%s: %q, want %q", name, d, c.want)
		}
	}
}

func TestTheSentenceOfAStateDirectoryThatIsNotRightNamesWhatIsWrongAndTheMendingLine(t *testing.T) {
	const dir, daemon, bridge = "/var/lib/cirak-data", 1002, 65532
	right := FileInfo{Mode: os.ModeDir | 0o710, UID: bridge, Access: TraverseACL(daemon)}
	mk := func(mod func(*FileInfo)) string {
		f := newFakeFS()
		i := right
		mod(&i)
		f.files[dir] = i
		return StateDirWhy(f, dir, daemon, bridge)
	}
	if got := mk(func(*FileInfo) {}); got != "" {
		t.Errorf("a right directory: %q", got)
	}
	for name, c := range map[string]struct {
		mod  func(*FileInfo)
		want []string
	}{
		"the group entry (the trial's)": {func(i *FileInfo) {
			i.Access = ACL{{ACLUserObj, PermR | PermW | PermX, 0}, {ACLUser, PermX, daemon}, {ACLGroupObj, PermX, 0}, {ACLMask, PermX, 0}, {ACLOther, 0, 0}}
		}, []string{"group:: is --x, wanted ---", "setfacl -m u:1002:x,g::--- " + dir}},
		"the mode":       {func(i *FileInfo) { i.Mode = os.ModeDir | 0o750 }, []string{"its mode is 0750, wanted 0710"}},
		"the owner":      {func(i *FileInfo) { i.UID = 0 }, []string{"owned by uid 0", "(65532)"}},
		"unreadable":     {func(i *FileInfo) { i.ACLUnknown = true }, []string{"could not be read"}},
		"a default list": {func(i *FileInfo) { i.Default = TraverseACL(daemon) }, []string{"default access list"}},
	} {
		got := mk(c.mod)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: %q lacks %q", name, got, w)
			}
		}
	}
}

// FIX-3109 (P3-1 of #3114): in volume mode too, a filter that could not ask its daemon is refused as such: "could not ask" is not "is root's" (the answer has daemon_uid 0 and rootless false, the
// same as an asked root daemon's).
func TestAFilterThatCouldNotAskIsRefusedInVolumeModeToo(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for name, c := range map[string]struct{ body, reason string }{
		"could not ask, volume mode": {`{"filter":true,"v":1,"rootless":false,"unreachable":true,"daemon_uid":0,"volume_mode":true}`, workspace.ReasonDaemonUnreachable},
		"a root daemon, asked":       {`{"filter":true,"v":1,"rootless":false,"daemon_uid":0,"volume_mode":true}`, ""},
		"a rootless daemon, asked":   {`{"filter":true,"v":1,"rootless":true,"daemon_uid":1005,"volume_mode":true}`, ""},
	} {
		s := fixedAnswer(t, c.body)
		_, _, err := ResolveFilteredDaemonMode(ctx, dfFS(s, dfFilterUID), s, dfBridgeUID, 0, peerIs(dfFilterUID), true)
		if got := reasonOf(err); got != c.reason || (c.reason == "" && err != nil) {
			t.Errorf("%s: reason %q (%v), want %q", name, got, err, c.reason)
		}
	}
}
