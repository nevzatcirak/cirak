package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// SETTINGS-S1 (2/3): the floor of D200 (8), RED first with the families of 3.1 and the symlink and ".." cases. A fake fakeTree under a temporary directory; nothing outside it is touched.

type fakeTree struct {
	t    *testing.T
	base string
	env  map[string]string
}

func newFakeTree(t *testing.T) *fakeTree {
	t.Helper()
	b, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &fakeTree{t: t, base: b, env: map[string]string{}}
}

func (tr *fakeTree) mk(rel string, mode os.FileMode) string {
	tr.t.Helper()
	p := filepath.Join(tr.base, rel)
	if err := os.MkdirAll(p, 0o755); err != nil {
		tr.t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		tr.t.Fatal(err)
	}
	return p
}

func (tr *fakeTree) file(rel string) string {
	tr.t.Helper()
	p := filepath.Join(tr.base, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		tr.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		tr.t.Fatal(err)
	}
	return p
}

func (tr *fakeTree) set(key, val string) *fakeTree { tr.env[keyEnv(key)] = val; return tr }

func (tr *fakeTree) check(home, cfg string) []FloorViolation {
	return CheckFloor(FloorInput{Get: func(n string) string { return tr.env[n] }, ConfigFile: cfg, Home: home})
}

func find(vs []FloorViolation, key, place, reason string) bool {
	for _, v := range vs {
		if v.Key == key && v.Place == place && v.Reason == reason {
			return true
		}
	}
	return false
}

func TestEveryKeyTheFloorNamesIsAKeyOfTheSchema(t *testing.T) {
	var all []string
	all = append(all, rootKeys...)
	all = append(all, protectedFiles...)
	all = append(all, protectedDirs...)
	all = append(all, protectedSockets...)
	all = append(all, "workspace.docker.host", "lifecycle.config_file")
	for _, k := range all {
		if keyEnv(k) == "" {
			t.Errorf("the floor names %s and the schema has no such key", k)
		}
	}
}

func TestACleanConfigurationHasNoViolation(t *testing.T) {
	tr := newFakeTree(t)
	tr.set("acl.roots", tr.mk("work/a", 0o755)).set("token.file", tr.file("keys/token")).set("workspace.state_dir", tr.mk("state", 0o700))
	if vs := tr.check(tr.mk("home", 0o755), ""); len(vs) != 0 {
		t.Errorf("%v", vs)
	}
	if vs := tr.check("", ""); len(vs) != 0 {
		t.Errorf("no home: %v", vs)
	}
}

func TestARootOverTheFilesAndTheStateOfCirakIsRefusedWhicheverRootKeyGivesIt(t *testing.T) {
	for _, rootKey := range []string{"acl.roots", "harness.claude.path", "harness.claude.worker_roots", "projects.clone_root"} {
		for _, c := range []struct {
			name, key, setup, root, place, reason string
		}{
			{"a root that holds the token", "token.file", "keys/token", "keys", "token.file", FloorRootHoldsProtected},
			{"a root that is the token's open directory", "token.file", "keys/token", "keys", "token.file (its directory)", FloorRootIsProtected},
			{"a root over the TLS key", "server.tls.key_file", "tls/key.pem", "", "server.tls.key_file", FloorRootHoldsProtected},
			{"a root over the lifecycle config", "lifecycle.config_file", "life/c.json", "life", "lifecycle.config_file", FloorRootHoldsProtected},
			{"a root over the state dir", "workspace.state_dir", "state/", "", "workspace.state_dir", FloorRootHoldsProtected},
			{"a root inside the state dir", "workspace.state_dir", "state/", "state/work", "workspace.state_dir", FloorRootInsideProtected},
			{"a root that is the overlay's dir", "overlay.dir", "ov/", "ov", "overlay.dir", FloorRootIsProtected},
			{"a root over a socket's directory", "writer.admin_socket", "run/admin.sock", "run", "writer.admin_socket (its directory)", FloorRootIsProtected},
			{"a root over the password dir", "console.password_dir", "pw/", "pw", "console.password_dir", FloorRootIsProtected},
			{"a root over the history store", "harness.claude.history_dir", "hist/", "", "harness.claude.history_dir", FloorRootHoldsProtected},
		} {
			tr := newFakeTree(t)
			val := ""
			if strings.HasSuffix(c.setup, "/") {
				val = tr.mk(strings.TrimSuffix(c.setup, "/"), 0o755)
			} else {
				val = tr.file(c.setup)
			}
			tr.set(c.key, val)
			root := tr.base
			if c.root != "" {
				root = tr.mk(c.root, 0o755)
			}
			tr.set(rootKey, root)
			vs := tr.check("", "")
			if !find(vs, rootKey, c.place, c.reason) {
				t.Errorf("%s via %s: %v, want %s %s %s", c.name, rootKey, vs, rootKey, c.place, c.reason)
			}
		}
	}
}

// A directory whose mode already keeps others out is not held for its own sake: a root inside it is not a violation (it cannot be reached), a root over it still holds the file.
func TestAClosedDirectoryOfAKeyIsNotHeldButTheKeyItselfIs(t *testing.T) {
	tr := newFakeTree(t)
	tr.set("token.file", tr.file("keys/token"))
	if err := os.Chmod(filepath.Join(tr.base, "keys"), 0o700); err != nil {
		t.Fatal(err)
	}
	tr.mk("keys/inner", 0o700)
	tr.set("acl.roots", filepath.Join(tr.base, "keys", "inner"))
	if vs := tr.check("", ""); len(vs) != 0 {
		t.Errorf("a root inside a closed directory: %v", vs)
	}
	tr.set("acl.roots", tr.base)
	if vs := tr.check("", ""); !find(vs, "acl.roots", "token.file", FloorRootHoldsProtected) {
		t.Errorf("a root over the closed directory: %v", vs)
	}
}

func TestTheSystemsOwnPlacesAndTheHomesKeysAreHeld(t *testing.T) {
	tr := newFakeTree(t)
	home := tr.mk("home/u", 0o755)
	tr.mk("home/u/.claude", 0o700)
	tr.mk("home/u/.config/anthropic", 0o700)
	run := tr.mk("run/user/1000", 0o700)
	tr.env["XDG_RUNTIME_DIR"] = run
	for _, c := range []struct{ root, place, reason string }{
		{"/", "/", FloorRootIsProtected},
		{"/etc", "the system's /etc", FloorRootIsProtected},
		{"/etc/ssh", "the system's /etc", FloorRootInsideProtected},
		{"/usr/local", "the system's /usr", FloorRootInsideProtected},
		{"/proc/1", "the system's /proc", FloorRootInsideProtected},
		{"/var", "the system's /var/lib/systemd", FloorRootHoldsProtected},
		{home, "~/.claude", FloorRootHoldsProtected},
		{home, "~/.config/anthropic", FloorRootHoldsProtected},
		{filepath.Join(home, ".claude", "projects"), "~/.claude", FloorRootInsideProtected},
		{run, "$XDG_RUNTIME_DIR", FloorRootIsProtected},
		{filepath.Join(home, ".local", "state", "cirak"), "$XDG_STATE_HOME/cirak", FloorRootIsProtected},
		{filepath.Join(home, ".config", "cirak", "x"), "$XDG_CONFIG_HOME/cirak", FloorRootInsideProtected},
		{"/etc/cirak", "/etc/cirak", FloorRootIsProtected},
	} {
		tr.set("acl.roots", c.root)
		if vs := tr.check(home, ""); !find(vs, "acl.roots", c.place, c.reason) {
			t.Errorf("root %s: %v, want %s %s", c.root, vs, c.place, c.reason)
		}
	}
	// a root that is only beside the system's places is fine
	tr.set("acl.roots", tr.mk("work", 0o755))
	if vs := tr.check(home, ""); len(vs) != 0 {
		t.Errorf("a root beside them: %v", vs)
	}
}

func TestTheOperatorsConfigFileAndItsDirectoryAreHeld(t *testing.T) {
	tr := newFakeTree(t)
	cfg := tr.file("etc/cirak/config.json")
	tr.set("acl.roots", filepath.Dir(cfg))
	if vs := tr.check("", cfg); !find(vs, "acl.roots", "the operator's config directory", FloorRootIsProtected) {
		t.Errorf("an open directory: %v", vs)
	}
	if err := os.Chmod(filepath.Dir(cfg), 0o700); err != nil { // a closed directory is held through the file in it, not for its own sake
		t.Fatal(err)
	}
	tr.set("acl.roots", tr.mk("etc/cirak/work", 0o755))
	if vs := tr.check("", cfg); len(vs) != 0 {
		t.Errorf("a root inside a closed config directory: %v", vs)
	}
	if err := os.Chmod(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	tr.set("acl.roots", filepath.Dir(cfg))
	vs := tr.check("", cfg)
	if !find(vs, "acl.roots", "the operator's config directory", FloorRootIsProtected) || !find(vs, "acl.roots", "the operator's config file", FloorRootHoldsProtected) {
		t.Errorf("%v", vs)
	}
}

// Both ways round (D202): a new root over a key's place and a key's place moved into a root are the same collision, with the same two keys named.
func TestARootOverAKeyAndAKeyIntoARootAreTheSameViolation(t *testing.T) {
	a := newFakeTree(t)
	root := a.mk("work", 0o755)
	tokenIn := a.file("work/sub/token")
	a.set("token.file", tokenIn)
	a.set("acl.roots", root) // the root is the one that moved over the key
	vsRoot := a.check("", "")

	b := newFakeTree(t)
	b.base = a.base
	b.env = map[string]string{}
	b.set("acl.roots", root)
	vsBefore := b.check("", "")
	b.set("token.file", tokenIn) // the key's place is the one that moved into the root
	vsKey := b.check("", "")

	if len(vsBefore) != 0 {
		t.Fatalf("the root alone is clean: %v", vsBefore)
	}
	if !reflect.DeepEqual(vsRoot, vsKey) || !find(vsKey, "acl.roots", "token.file", FloorRootHoldsProtected) {
		t.Errorf("not the same:\n%v\n%v", vsRoot, vsKey)
	}
}

func TestSymbolicLinksAndDotDotAreFollowedBeforeTheComparison(t *testing.T) {
	tr := newFakeTree(t)
	tr.set("token.file", tr.file("keys/token"))
	tr.mk("keys/sub", 0o755)
	// a link to the folder that holds the token
	link := filepath.Join(tr.base, "innocent")
	if err := os.Symlink(filepath.Join(tr.base, "keys"), link); err != nil {
		t.Fatal(err)
	}
	tr.set("acl.roots", link)
	if vs := tr.check("", ""); !find(vs, "acl.roots", "token.file (its directory)", FloorRootIsProtected) {
		t.Errorf("a link to the keys' folder: %v", vs)
	}
	// "link/..": a link to keys/sub, then up: the real parent is keys, not the folder the link lies in
	up := filepath.Join(tr.base, "up")
	if err := os.Symlink(filepath.Join(tr.base, "keys", "sub"), up); err != nil {
		t.Fatal(err)
	}
	tr.set("acl.roots", up+"/..")
	if vs := tr.check("", ""); !find(vs, "acl.roots", "token.file", FloorRootHoldsProtected) {
		t.Errorf("link/..: %v", vs)
	}
	// a plain ".." that leaves a clean folder for a held one
	tr.set("acl.roots", filepath.Join(tr.base, "work", "..", "keys"))
	if vs := tr.check("", ""); !find(vs, "acl.roots", "token.file (its directory)", FloorRootIsProtected) {
		t.Errorf("work/../keys: %v", vs)
	}
	// a root that does not exist yet, below the folder of a file, holds nothing of it: the file is not exposed
	tr.set("acl.roots", filepath.Join(tr.base, "keys", "new", "deeper"))
	if vs := tr.check("", ""); len(vs) != 0 {
		t.Errorf("not yet existing, beside the file: %v", vs)
	}
	// but below a state folder it is inside it
	tr.set("workspace.state_dir", tr.mk("st", 0o700)).set("acl.roots", filepath.Join(tr.base, "st", "new", "deeper"))
	if vs := tr.check("", ""); !find(vs, "acl.roots", "workspace.state_dir", FloorRootInsideProtected) {
		t.Errorf("not yet existing, inside state: %v", vs)
	}
	// the key's own place is a link into the root's folder
	other := tr.mk("other", 0o755)
	tok2 := tr.file("other/real-token")
	lt := filepath.Join(tr.base, "keys", "linked-token")
	if err := os.Symlink(tok2, lt); err != nil {
		t.Fatal(err)
	}
	tr.set("token.file", lt).set("acl.roots", other)
	if vs := tr.check("", ""); !find(vs, "acl.roots", "token.file", FloorRootHoldsProtected) {
		t.Errorf("a key that is a link into the root: %v", vs)
	}
}

func TestALinkLoopAndARelativeRootAreRefusedNotGuessed(t *testing.T) {
	tr := newFakeTree(t)
	a, b := filepath.Join(tr.base, "a"), filepath.Join(tr.base, "b")
	if err := os.Symlink(b, a); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(a, b); err != nil {
		t.Fatal(err)
	}
	tr.set("acl.roots", a)
	if vs := tr.check("", ""); !find(vs, "acl.roots", "", FloorRootUnresolvable) {
		t.Errorf("loop: %v", vs)
	}
	tr.set("acl.roots", "relative/dir")
	if vs := tr.check("", ""); !find(vs, "acl.roots", "", FloorRootNotAbsolute) {
		t.Errorf("relative: %v", vs)
	}
}

func TestTheRootsOfTheLifecycleConfigurationAreRootsToo(t *testing.T) {
	tr := newFakeTree(t)
	state := tr.mk("state", 0o700)
	tr.set("workspace.state_dir", state)
	cfg := tr.file("life/config.json")
	if err := os.WriteFile(cfg, []byte(`{"roots":[{"path":"`+state+`/work"},{"path":"`+tr.mk("fine", 0o755)+`"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	tr.set("lifecycle.config_file", cfg)
	vs := tr.check("", "")
	if !find(vs, "lifecycle.roots", "workspace.state_dir", FloorRootInsideProtected) || len(vs) < 1 {
		t.Errorf("%v", vs)
	}
	for _, v := range vs {
		if v.Key == "lifecycle.roots" && strings.Contains(v.Place, "fine") {
			t.Errorf("a clean root is named: %v", v)
		}
	}
	// a configuration that cannot be read or parsed: the roots are not known, so it is a refusal
	if err := os.WriteFile(cfg, []byte(`{not json`), 0o600); err != nil {
		t.Fatal(err)
	}
	if vs := tr.check("", ""); !find(vs, "lifecycle.config_file", "", FloorRootsUnreadable) {
		t.Errorf("unparsable: %v", vs)
	}
	tr.set("lifecycle.config_file", filepath.Join(tr.base, "missing.json"))
	if vs := tr.check("", ""); !find(vs, "lifecycle.config_file", "", FloorRootsUnreadable) {
		t.Errorf("missing: %v", vs)
	}
}

func TestAViolationNamesKeysAndAReasonNeverAValue(t *testing.T) {
	tr := newFakeTree(t)
	secretish := tr.file("very-secret-dir-name/token")
	tr.set("token.file", secretish).set("acl.roots", tr.base)
	for _, v := range tr.check("", "") {
		if s := v.String(); strings.Contains(s, "very-secret-dir-name") || strings.Contains(s, tr.base) {
			t.Errorf("a value in %q", s)
		}
	}
	if (FloorViolation{Key: "acl.roots", Reason: FloorRootNotAbsolute}).String() != "acl.roots: root_not_absolute" {
		t.Error("the form without a place")
	}
	if got := (FloorViolation{Key: "acl.roots", Place: "token.file", Reason: FloorRootHoldsProtected}).String(); got != "acl.roots: root_holds_protected (token.file)" {
		t.Error(got)
	}
}

func TestAChainOfLinksIsFollowedUpToABoundAndNoFurther(t *testing.T) {
	tr := newFakeTree(t)
	target := tr.mk("keys", 0o755)
	tr.set("token.file", tr.file("keys/token"))
	prev := target
	for i := 0; i < 10; i++ {
		l := filepath.Join(tr.base, "l"+string(rune('a'+i)))
		if err := os.Symlink(prev, l); err != nil {
			t.Fatal(err)
		}
		prev = l
	}
	tr.set("acl.roots", prev)
	if vs := tr.check("", ""); !find(vs, "acl.roots", "token.file (its directory)", FloorRootIsProtected) {
		t.Errorf("ten links: %v", vs)
	}
	for i := 10; i < 45; i++ {
		l := filepath.Join(tr.base, "m"+string(rune('A'+i)))
		if err := os.Symlink(prev, l); err != nil {
			t.Fatal(err)
		}
		prev = l
	}
	tr.set("acl.roots", prev)
	if vs := tr.check("", ""); !find(vs, "acl.roots", "", FloorRootUnresolvable) {
		t.Errorf("forty-five links: %v", vs)
	}
}

// FIX-2680 (A's P2-1 in #2691): a key whose value is a link inside a root that points outside it is held where it lives, not only where it goes.
func TestAKeyThatIsALinkInsideARootIsHeldWhereItLives(t *testing.T) {
	for _, kind := range []struct {
		name string
		keys []string
		file bool
	}{{"the state dirs", protectedDirs, false}, {"the file keys", protectedFiles, true}} {
		for _, key := range kind.keys {
			tr := newFakeTree(t)
			root := tr.mk("R", 0o755)
			outside := tr.mk("outside", 0o700)
			target := outside
			if kind.file {
				target = filepath.Join(outside, "f")
				if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			link := filepath.Join(root, "key-link")
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			if key == "lifecycle.config_file" {
				continue // its file is read as JSON for the roots: the link case is the file keys' own below
			}
			tr.set(key, link).set("acl.roots", root)
			if vs := tr.check("", ""); !find(vs, "acl.roots", key, FloorRootHoldsProtected) {
				t.Errorf("%s %s: a link inside the root is not held where it lives: %v", kind.name, key, vs)
			}
		}
	}
}

func TestASocketWhoseDirectoryIsALinkInsideARootIsHeldWhereItLives(t *testing.T) {
	for _, key := range protectedSockets {
		tr := newFakeTree(t)
		root := tr.mk("R", 0o755)
		outside := tr.mk("outside", 0o700)
		link := filepath.Join(root, "dir-link")
		if err := os.Symlink(outside, link); err != nil {
			t.Fatal(err)
		}
		tr.set(key, filepath.Join(link, "s.sock")).set("acl.roots", root)
		if vs := tr.check("", ""); !find(vs, "acl.roots", key+" (its directory)", FloorRootHoldsProtected) {
			t.Errorf("%s: %v", key, vs)
		}
	}
}

// the link itself is a file in the directory that holds it: a root that is that open directory is a violation (the link could be replaced), as for the file keys
func TestAKeysLinkHoldsTheDirectoryItLivesInWhenThatIsNotClosed(t *testing.T) {
	tr := newFakeTree(t)
	root := tr.mk("R", 0o755)
	outside := tr.mk("outside", 0o700)
	link := filepath.Join(root, "state-link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	tr.set("workspace.state_dir", link).set("acl.roots", root)
	if vs := tr.check("", ""); !find(vs, "acl.roots", "workspace.state_dir (its link's directory)", FloorRootIsProtected) {
		t.Errorf("%v", vs)
	}
	// the root below the link's directory is not a violation by that place (the link is not in it)
	tr.set("acl.roots", tr.mk("R/work", 0o755))
	for _, v := range tr.check("", "") {
		if strings.Contains(v.Place, "link's directory") {
			t.Errorf("a root inside the link's directory: %v", v)
		}
	}
}

// FIX-2680 (A's P2-2): a part of the path that cannot be looked at refuses; only "does not exist" lets the rest stand as written.
func TestAnUnreadablePartOfARootsPathRefusesAndAMissingOneDoesNot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every directory")
	}
	tr := newFakeTree(t)
	h := tr.mk("H", 0o755)
	if err := os.Symlink("/etc", filepath.Join(h, "etclink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(h, 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(h, 0o755)
	tr.set("acl.roots", filepath.Join(h, "etclink"))
	if vs := tr.check("", ""); !find(vs, "acl.roots", "", FloorRootUnresolvable) {
		t.Errorf("an unreadable directory in the path: %v", vs)
	}
	os.Chmod(h, 0o755)
	tr.set("acl.roots", filepath.Join(h, "not-yet", "deeper"))
	if vs := tr.check("", ""); len(vs) != 0 {
		t.Errorf("a path that does not exist yet: %v", vs)
	}
	// a file in the middle of the path is not a directory: not resolvable either
	f := tr.file("H/afile")
	tr.set("acl.roots", filepath.Join(f, "below"))
	if vs := tr.check("", ""); !find(vs, "acl.roots", "", FloorRootUnresolvable) {
		t.Errorf("a path through a file: %v", vs)
	}
}

// FIX-2680 (A's P3-2): /run is a place of the system, pinned.
func TestRunIsASystemPlace(t *testing.T) {
	tr := newFakeTree(t)
	for _, root := range []string{"/run", "/run/user/1000/x"} {
		tr.set("acl.roots", root)
		if vs := tr.check("", ""); len(vs) == 0 || !(find(vs, "acl.roots", "the system's /run", FloorRootIsProtected) || find(vs, "acl.roots", "the system's /run", FloorRootInsideProtected)) {
			t.Errorf("%s: %v", root, vs)
		}
	}
}
