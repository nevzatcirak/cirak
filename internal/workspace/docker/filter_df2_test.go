package docker

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// DOCKER-1 / DF-2 (task #2472, ADR-038 A17 2.4): the Bridge accepts the filter's socket by who holds it (the peer credential) and by what answers on it (the filter's identity request), not by
// access lists; the identity says the daemon behind is rootless and whose it is.

const (
	dfFilterUID = 1007
	dfDaemonUID = 1005
	dfBridgeUID = 1000
)

func dfFS(path string, owner uint32) *fakeFS {
	f := newFakeFS()
	dir := filepath.Dir(path)
	f.files[path] = FileInfo{Mode: os.ModeSocket | 0o660, UID: owner, GID: 4242}
	f.files[dir] = FileInfo{Mode: os.ModeDir | 0o750, UID: owner, GID: 4242}
	for d := filepath.Dir(dir); ; d = filepath.Dir(d) {
		f.files[d] = FileInfo{Mode: os.ModeDir | 0o755}
		if d == "/" || d == "." {
			break
		}
	}
	return f
}

func TestTheFilterSocketIsAcceptedByItsOwnerAndNotByAnAccessList(t *testing.T) {
	const path = "/run/cirak-filter/docker.sock"
	f := dfFS(path, dfFilterUID)
	if uid, err := CheckFilterSocket(f, path, dfBridgeUID); err != nil || uid != dfFilterUID {
		t.Fatalf("a filter's socket: %d %v", uid, err)
	}
	// the rootless daemon's own check still wants its access list: this socket has none
	if _, err := CheckSocketOwner(f, path, dfBridgeUID); err == nil {
		t.Error("the daemon's check accepted a socket with no access list")
	}
	for name, mod := range map[string]func(*fakeFS){
		"root's": func(f *fakeFS) {
			f.files[path] = FileInfo{Mode: os.ModeSocket | 0o660, UID: 0}
			f.files[filepath.Dir(path)] = FileInfo{Mode: os.ModeDir | 0o750, UID: 0} // the directory is its owner's too, so only the socket's own owner is wrong
		},
		"the Bridge's own": func(f *fakeFS) {
			f.files[path] = FileInfo{Mode: os.ModeSocket | 0o660, UID: dfBridgeUID}
			f.files[filepath.Dir(path)] = FileInfo{Mode: os.ModeDir | 0o750, UID: dfBridgeUID}
		},
		"open to others": func(f *fakeFS) { f.files[path] = FileInfo{Mode: os.ModeSocket | 0o666, UID: dfFilterUID} },
		"a link": func(f *fakeFS) {
			f.files[path] = FileInfo{Mode: os.ModeSymlink | os.ModeSocket | 0o660, UID: dfFilterUID}
		},
		"not a socket":         func(f *fakeFS) { f.files[path] = FileInfo{Mode: 0o660, UID: dfFilterUID} },
		"missing":              func(f *fakeFS) { delete(f.files, path) },
		"a writable directory": func(f *fakeFS) { f.files[filepath.Dir(path)] = FileInfo{Mode: os.ModeDir | 0o777, UID: dfFilterUID} },
		"another owner's dir":  func(f *fakeFS) { f.files[filepath.Dir(path)] = FileInfo{Mode: os.ModeDir | 0o750, UID: 4000} },
	} {
		g := dfFS(path, dfFilterUID)
		mod(g)
		if _, err := CheckFilterSocket(g, path, dfBridgeUID); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for _, p := range []string{"/var/run/docker.sock", "/run/docker.sock", "relative.sock", "/run/cirak-filter/../docker.sock"} {
		if _, err := CheckFilterSocket(dfFS(p, dfFilterUID), p, dfBridgeUID); err == nil {
			t.Errorf("%s: accepted", p)
		}
	}
}

// the filter answers GET /_cirak/filter itself: it is a filter, the daemon behind is rootless or not, and whose it is
func filterOverFakeDaemon(t *testing.T) (filterSock string, daemonUID uint32) {
	t.Helper()
	d := newFakeDaemon(t)
	filterSock = filepath.Join(t.TempDir(), "filter.sock")
	serveProofFilter(t, filterSock, d.Socket, NewFilter(state, "", ""))
	fi, err := os.Stat(d.Socket)
	if err != nil || fi == nil {
		t.Fatal(err)
	}
	return filterSock, uint32(os.Getuid())
}

func peerIs(uid uint32) func(net.Conn) (uint32, error) {
	return func(net.Conn) (uint32, error) { return uid, nil }
}

func TestTheFilterAnswersItsOwnIdentityRequestAndTheDaemonDoesNot(t *testing.T) {
	sock, want := filterOverFakeDaemon(t)
	eng := NewEngine(sock, peerCheck(peerIs(dfFilterUID), dfBridgeUID, dfFilterUID))
	id, err := eng.FilterIdentity(context.Background())
	if err != nil || !id.Filter || id.V != 1 || !id.Rootless || id.DaemonUID != want {
		t.Fatalf("identity %+v %v (daemon uid want %d)", id, err, want)
	}
	// a daemon (no filter in front) answers that path with its own 404: not a filter
	plain, _ := countingUpstream(t)
	if id, err := NewEngine(plain, peerCheck(peerIs(dfFilterUID), dfBridgeUID, dfFilterUID)).FilterIdentity(context.Background()); err == nil && id.Filter {
		t.Errorf("a daemon answered as a filter: %+v", id)
	}
}

func TestAFilteredProviderNeedsTheFilterAndTakesTheDaemonsUIDFromIt(t *testing.T) {
	sock, daemonUID := filterOverFakeDaemon(t)
	fs := dfFS(sock, dfFilterUID)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got, filterUID, err := ResolveFilteredDaemon(ctx, fs, sock, dfBridgeUID, daemonUID, peerIs(dfFilterUID))
	if err != nil || got != daemonUID || filterUID != dfFilterUID {
		t.Fatalf("resolve: daemon %d filter %d %v", got, filterUID, err)
	}
	// a peer that is not the socket's owner is refused before any byte
	if _, _, err := ResolveFilteredDaemon(ctx, fs, sock, dfBridgeUID, daemonUID, peerIs(4999)); err == nil {
		t.Error("a connection whose peer is not the filter's uid was accepted")
	}
	// the daemon's own socket in filtered mode is refused: nothing answers the identity request
	plain, _ := countingUpstream(t)
	dfs := dfFS(plain, dfFilterUID)
	if _, _, err := ResolveFilteredDaemon(ctx, dfs, plain, dfBridgeUID, daemonUID, peerIs(dfFilterUID)); err == nil {
		t.Error("the daemon's own socket was accepted as a filter")
	}
	_ = workspace.CodeForbidden
	_ = http.StatusOK
}

func filteredConfig(t *testing.T, sock string, fs FS, filtered bool, peer uint32) Config {
	t.Helper()
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":1,"templates":{"go-worker":{"image":"` + image + `","harnesses":["opencode"],"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20}}}`))
	if err != nil {
		t.Fatal(err)
	}
	return Config{UIDMap: testUIDMap, Socket: sock, BridgeID: bridg, StateDir: state, BridgeUID: dfBridgeUID, Templates: ts, Registry: workspace.NewRegistry(&memState{}),
		CheckRoot: func(context.Context, string) error { return nil }, MaxWorkspaces: 8, FS: fs, Peer: peerIs(peer), Filtered: filtered}
}

// The provider in filtered mode takes the daemon's uid from the filter (the user the state directory's lists name), accepts the filter's socket with no access list, and refuses the
// socket of anything that does not answer as a filter; in the plain mode the same filter socket is refused (it has no access list).
func TestTheProviderInFilteredModeTakesTheDaemonsUIDFromTheFilter(t *testing.T) {
	sock, daemonUID := filterOverFakeDaemon(t)
	fs := dfFS(sock, dfFilterUID)
	cfg := filteredConfig(t, sock, fs, true, dfFilterUID)
	cfg.DaemonUID = daemonUID
	p, err := New(cfg)
	if err != nil {
		t.Fatalf("filtered: %v", err)
	}
	if p.DaemonUID() != daemonUID || p.DaemonUID() == dfFilterUID {
		t.Errorf("the daemon's uid is %d, want %d (the filter's is %d)", p.DaemonUID(), daemonUID, dfFilterUID)
	}
	if _, err := New(filteredConfig(t, sock, fs, false, dfFilterUID)); err == nil {
		t.Error("the plain mode accepted a socket with no access list")
	}
	plain, _ := countingUpstream(t)
	if _, err := New(filteredConfig(t, plain, dfFS(plain, dfFilterUID), true, dfFilterUID)); err == nil {
		t.Error("filtered mode accepted a socket that does not answer as a filter")
	}
}

// A socket given to a group is 0660 with that group; without one it stays 0600. The group is the filter's own here (a file may be given to a group its maker is in without any capability).
func TestTheFilterSocketCanBeGivenToTheBridgesGroup(t *testing.T) {
	up, _ := countingUpstream(t)
	for _, gid := range []int{-1, os.Getgid()} {
		listen := filepath.Join(t.TempDir(), "f.sock")
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- ServeFilter(ctx, listen, up, NewFilter(state, "", ""), gid) }()
		var fi os.FileInfo
		for i := 0; i < 1000; i++ {
			var err error
			if fi, err = os.Stat(listen); err == nil && fi.Mode().Perm() != 0o755 && fi.Mode()&os.ModeSocket != 0 {
				if want := map[bool]os.FileMode{true: 0o600, false: 0o660}[gid < 0]; fi.Mode().Perm() == want {
					break
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
		want := os.FileMode(0o600)
		if gid >= 0 {
			want = 0o660
		}
		if fi == nil || fi.Mode().Perm() != want {
			t.Errorf("gid %d: mode %v, want %v", gid, fi.Mode().Perm(), want)
		}
		cancel()
		if err := <-done; err != nil {
			t.Errorf("gid %d: %v", gid, err)
		}
	}
	if err := ServeFilter(context.Background(), filepath.Join(t.TempDir(), "g.sock"), up, NewFilter(state, "", ""), 987654); err == nil {
		t.Error("a group the filter is not in was accepted")
	}
}

// a stand-in that answers every path with one fixed body: what a daemon, or a filter that is wrong, might say to the identity request
func fixedAnswer(t *testing.T, body string) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "fixed.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) })}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock
}

// Each thing the identity answer must say has its own refusal: that it is a filter, version 1, nothing more than the known fields, a rootless daemon, a daemon user that is neither root nor
// the Bridge.
func TestEachPartOfTheIdentityAnswerHasItsOwnRefusal(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	good := `{"filter":true,"v":1,"rootless":true,"daemon_uid":1005}`
	sock := fixedAnswer(t, good)
	if daemon, filter, err := ResolveFilteredDaemon(ctx, dfFS(sock, dfFilterUID), sock, dfBridgeUID, 1005, peerIs(dfFilterUID)); err != nil || daemon != 1005 || filter != dfFilterUID {
		t.Fatalf("the good answer: %d %d %v", daemon, filter, err)
	}
	for name, body := range map[string]string{
		"not a filter":     `{"filter":false,"v":1,"rootless":true,"daemon_uid":1005}`,
		"another version":  `{"filter":true,"v":2,"rootless":true,"daemon_uid":1005}`,
		"an unknown field": `{"filter":true,"v":1,"rootless":true,"daemon_uid":1005,"extra":1}`,
		"a rootful daemon": `{"filter":true,"v":1,"rootless":false,"daemon_uid":1005}`,
		"root's daemon":    `{"filter":true,"v":1,"rootless":true,"daemon_uid":0}`,
		"the Bridge's":     `{"filter":true,"v":1,"rootless":true,"daemon_uid":1000}`,
		"a second answer":  good + good,
		"nothing":          ``,
	} {
		s := fixedAnswer(t, body)
		if _, _, err := ResolveFilteredDaemon(ctx, dfFS(s, dfFilterUID), s, dfBridgeUID, 1005, peerIs(dfFilterUID)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// FIX-2454-2 (review #2487 P2-1, the part that follows the record): the daemon's user is never the filter's own uid (A17 2.4 and CONTRACTS: two uids).
func TestTheDaemonsUIDIsNeverTheFiltersOwn(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	same := fixedAnswer(t, `{"filter":true,"v":1,"rootless":true,"daemon_uid":1007}`)
	if _, _, err := ResolveFilteredDaemon(ctx, dfFS(same, dfFilterUID), same, dfBridgeUID, 1007, peerIs(dfFilterUID)); err == nil {
		t.Error("a daemon whose uid is the filter's own was accepted")
	}
	other := fixedAnswer(t, `{"filter":true,"v":1,"rootless":true,"daemon_uid":1005}`)
	if d, _, err := ResolveFilteredDaemon(ctx, dfFS(other, dfFilterUID), other, dfBridgeUID, 1005, peerIs(dfFilterUID)); err != nil || d != 1005 {
		t.Errorf("another uid: %d %v", d, err)
	}
}

// FIX-2454-2 (review #2487 P3-3): the identity is asked once and passed on: a provider given the daemon's uid does not ask the filter again, and refuses a uid that is root's, the Bridge's or the
// filter's own.
func TestAProviderGivenTheDaemonsUIDDoesNotAskTheFilterAgain(t *testing.T) {
	plain, asked := countingUpstream(t) // answers every call with {}: a second identity request would be refused, and would be counted
	fs := dfFS(plain, dfFilterUID)
	cfg := filteredConfig(t, plain, fs, true, dfFilterUID)
	cfg.DaemonUID = dfDaemonUID
	p, err := New(cfg)
	if err != nil {
		t.Fatalf("with the daemon's uid given: %v", err)
	}
	if p.DaemonUID() != dfDaemonUID || *asked != 0 {
		t.Errorf("daemon uid %d, the filter was asked %d times", p.DaemonUID(), *asked)
	}
	for name, uid := range map[string]uint32{"root's": 0, "the Bridge's": dfBridgeUID, "the filter's": dfFilterUID} {
		cfg.DaemonUID = uid
		if uid == 0 {
			cfg.DaemonUID = 0 // zero means "not given": the provider asks, and the plain answer is refused
		}
		if _, err := New(cfg); err == nil {
			t.Errorf("a daemon uid of %s was accepted", name)
		}
	}
}

// D189 (DQ-R2482-1): the daemon's uid is the operator's configuration, never the filter's own word. The resolver returns the configured uid; a filter that reports another uid is refused (it is a
// cross-check); a configured uid of root, the Bridge or the filter is refused before the filter is asked; a filtered provider with no uid given is refused (it does not learn one).
func TestTheDaemonsUIDIsTheOperatorsAndTheFiltersWordIsOnlyACrossCheck(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sock := fixedAnswer(t, `{"filter":true,"v":1,"rootless":true,"daemon_uid":1005}`)
	fs := dfFS(sock, dfFilterUID)
	if d, f, err := ResolveFilteredDaemon(ctx, fs, sock, dfBridgeUID, 1005, peerIs(dfFilterUID)); err != nil || d != 1005 || f != dfFilterUID {
		t.Fatalf("the configured uid the filter confirms: %d %d %v", d, f, err)
	}
	for name, configured := range map[string]uint32{"another uid than the filter says": 1006, "none": 0, "root": 0, "the Bridge": dfBridgeUID, "the filter": dfFilterUID} {
		if _, _, err := ResolveFilteredDaemon(ctx, fs, sock, dfBridgeUID, configured, peerIs(dfFilterUID)); err == nil {
			t.Errorf("%s (%d): accepted", name, configured)
		}
	}
	// a filter that says root, with root configured: still refused (root is never the daemon's user here)
	rootSock := fixedAnswer(t, `{"filter":true,"v":1,"rootless":true,"daemon_uid":0}`)
	if _, _, err := ResolveFilteredDaemon(ctx, dfFS(rootSock, dfFilterUID), rootSock, dfBridgeUID, 0, peerIs(dfFilterUID)); err == nil {
		t.Error("root's daemon was accepted")
	}
	cfg := filteredConfig(t, sock, fs, true, dfFilterUID) // no DaemonUID given
	if _, err := New(cfg); err == nil {
		t.Error("a filtered provider with no configured daemon uid was accepted")
	}
}
