package releasecheck

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
)

// NOTES-29 (task #2758): the rc.29 part of docs/RELEASE_NOTES.md is written for a person. Its first duty is the way up: since the floor of the folders given to agents a start refuses a folder that is,
// holds or lies inside a place of Cirak's own or of the system, and the program that performs the upgrade to rc.29 is rc.28, which does not ask the new program first. So the notes give the check to run
// with the new program BEFORE the swap, what a refusal looks like, which layouts are refused and what to change; the walk-up below asks the floor itself about each layout the notes name, so a sentence
// that stops being true fails here.

func rc29Part(t *testing.T) string {
	t.Helper()
	src := read(t, releaseNotes)
	i, j := strings.Index(src, "\n## v0.1.0-rc.29"), strings.Index(src, "\n## v0.1.0-rc.28")
	if i < 0 || j < i {
		t.Fatal("the rc.29 part must come before rc.28")
	}
	return src[i:j]
}

func TestTheRc29PartIsForAPersonAndSaysTheCheckBeforeTheSwapFirst(t *testing.T) {
	part := rc29Part(t)
	for _, h := range []string{"### Before you upgrade", "### What you will see", "### What is off in this release", "### Going back to rc.28", "### Known limits"} {
		if !strings.Contains(part, h) {
			t.Errorf("the rc.29 part lacks %q", h)
		}
	}
	if strings.Index(part, "### Before you upgrade") > strings.Index(part, "### What you will see") {
		t.Error("the way up comes first")
	}
	up := part[strings.Index(part, "### Before you upgrade"):strings.Index(part, "### What you will see")]
	for _, w := range []string{
		// FIX-2771: the mode of the file, a line that begins REFUSED (the folder ones say config floor), the place in parentheses, a refusal that is not the floor.
		"`config file ... must have mode 0600`", "a line that begins `REFUSED`; the ones about folders begin `REFUSED  config floor`", "in parentheses, what it meets", "a configuration without `writer.lock_dir`",
		"From rc.28, `cirak upgrade --channel rc` works", "Check your folders first. This one matters.", "a start REFUSES, and so does `cirak config check`",
		"The program that performs this upgrade is rc.28, and rc.28 does not ask the new program first", "ask the new program yourself before you upgrade",
		"`./cirak config check --config <your configuration file>`", "`./cirak config check --from-unit cirak`", "Exit 0 is clean, 1 has warnings, 2 is a refusal", "`REFUSED  config floor`",
		"Layouts that are refused", "What to change", "`cirak upgrade` runs this check with the new program itself before it replaces anything",
		"**Nothing else.**",
	} {
		if !strings.Contains(up, w) {
			t.Errorf("the way up does not say %q", w)
		}
	}
	for _, w := range []string{
		"**Home when nothing waits.**", "**Who is signed in, and the account page.**", "**Days and dates in your own way.**", "**The counts in Projects.**", "**The page of an agent in a stopped workspace.**",
		"**Minutes of a working agent.**", "**The GitHub page.**", "**Why a clone failed.**", "**The VS Code button only where it can open.**", "The editor is not set up for this workspace",
		"**Several users**", "**Kubernetes workspaces**", "**The first install in Docker**", "**Settings written from the console**", "**Your own machines**",
		"`workspace.kubernetes.parts_copy`", "`workspace.kubernetes.storage_class`", "rc.28 does not have the check above",
		// FIX-2771 (C's findings in #2783): the fourth failed clone, the key for reading private projects and its page, a workspace made before the download cache, the step of a failed removal.
		"It was fetched, but its files could not be written here", "**A key for reading private projects.**", "\"Reading private projects\"", "\"Not set\"", "\"Cannot be used: set it again\"", "with no restart",
		"**A workspace made before the download cache can be removed.**", "\"No export could be made\"", "\"Sessions did not archive\"", "\"The record was not written\"",
	} {
		if !strings.Contains(part, w) {
			t.Errorf("the rc.29 part does not say %q", w)
		}
	}
	src := read(t, releaseNotes)
	if !strings.Contains(src, "## v0.1.0-rc.28 (released 30 December)") || strings.Contains(src, "rc.28 (not cut yet") {
		t.Error("rc.28 is released: its heading says so")
	}
	// NOTES-31: rc.29 and rc.30 are cut (tags v0.1.0-rc.29 at 4f1643cc, v0.1.0-rc.30 at 1181efba); the part that is not cut yet is rc.31's
	if strings.Count(src, "(not cut yet") != 1 || !strings.Contains(src, "## v0.1.0-rc.29 (released 30 December)") || !strings.Contains(src, "## v0.1.0-rc.30 (released 31 December)") || !strings.Contains(src, "## v0.1.0-rc.32 (released 1 January)") || !strings.Contains(src, "## v0.1.0-rc.33 (released 2 January)") || !strings.Contains(src, "## v0.1.0-rc.34 (not cut yet") || !strings.Contains(src, "## v0.1.0-rc.31 (released 31 December)") {
		t.Error("exactly one part is not cut yet, and it is rc.34; rc.29 to rc.33 are released")
	}
}

func TestTheRc29PartHoldsNoInnerName(t *testing.T) {
	part := rc29Part(t)
	for _, re := range []string{`ADR-\d+`, `\bD\d{2,3}\b`, `(?i)task #\d+`, `#\d{3,5}`, `internal/`, `\.go:\d+`, `UNVERIFIED`, `\bHP\d\b`, `\bS\d[ab]?\b`, `\b(MRG|MSG|NODE|FIT|DF|K8S|DOCKER|CLONE-KEY|SETTINGS)-\d\b`} {
		if m := regexp.MustCompile(re).FindString(part); m != "" {
			t.Errorf("the rc.29 part holds an inner name: %q", m)
		}
	}
}

func TestTheRc29PartNamesOnlyKeysThatExist(t *testing.T) {
	part := rc29Part(t)
	paths := map[string]bool{}
	for _, k := range config.Keys {
		paths[k.Path] = true
	}
	n := 0
	for _, m := range regexp.MustCompile("`((?:acl|projects|lifecycle|overlay|writer|token|machines|workspace|console|server|auth|harness|publish|node)\\.[a-z_.]+)`").FindAllStringSubmatch(part, -1) {
		n++
		if !paths[m[1]] {
			t.Errorf("the rc.29 part names a key that does not exist: %s", m[1])
		}
	}
	if n < 15 {
		t.Errorf("the rc.29 part names %d keys; the folders and the Kubernetes keys are named", n)
	}
}

// The three words of a refusal in the notes are the floor's own.
func TestTheRc29PartNamesTheThreeWordsOfARefusalAsTheFloorHasThem(t *testing.T) {
	part := rc29Part(t)
	for _, w := range []string{config.FloorRootIsProtected, config.FloorRootHoldsProtected, config.FloorRootInsideProtected} {
		if !strings.Contains(part, "`"+w+"`") {
			t.Errorf("the notes do not name %s", w)
		}
	}
}

// The walk-up of the layouts: the usual one passes the floor and each layout the notes call refused is refused, by the floor itself (the function `config check` and the start both ask), over a
// tree made in a temporary directory that has the same shape as /opt, /var/lib/cirak and the home. Nothing outside the temporary directory is written.
type walkTree struct {
	t    *testing.T
	base string
	env  map[string]string
}

func newWalkTree(t *testing.T) *walkTree {
	t.Helper()
	b, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &walkTree{t: t, base: b, env: map[string]string{}}
	for _, d := range []string{"opt/work/a", "opt/work/b", "opt/work/c", "var/lib/cirak/state", "var/lib/cirak/artifacts", "var/lib/cirak/apps", "var/lib/cirak/registry", "var/lib/cirak/run",
		"home/.config/cirak", "home/overlay", "home/locks", "home/.claude"} {
		if err := os.MkdirAll(filepath.Join(b, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{"home/locks", "var/lib/cirak/state"} {
		if err := os.Chmod(filepath.Join(b, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for f, body := range map[string]string{"home/.config/cirak/lifecycle.json": `{"roots":[]}`, "home/.config/cirak/workspaces.json": `{}`, "home/.config/cirak/token": "x"} {
		if err := os.WriteFile(filepath.Join(b, f), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p := w.p
	w.set("acl.roots", p("opt/work/a")+":"+p("opt/work/b")+":"+p("opt/work/c")).set("harness.claude.worker_roots", p("opt/work/a")).
		set("workspace.state_dir", p("var/lib/cirak/state")).set("workspace.artifact_dir", p("var/lib/cirak/artifacts")).set("workspace.apps_dir", p("var/lib/cirak/apps")).
		set("projects.registry_dir", p("var/lib/cirak/registry")).set("lifecycle.config_file", p("home/.config/cirak/lifecycle.json")).
		set("workspace.templates_file", p("home/.config/cirak/workspaces.json")).set("token.file", p("home/.config/cirak/token")).
		set("overlay.dir", p("home/overlay")).set("writer.lock_dir", p("home/locks")).set("writer.admin_socket", p("var/lib/cirak/run/admin.sock"))
	return w
}

func (w *walkTree) p(rel string) string { return filepath.Join(w.base, rel) }

func (w *walkTree) set(key, val string) *walkTree {
	for _, k := range config.Keys {
		if k.Path == key {
			w.env[k.Env] = val
			return w
		}
	}
	w.t.Fatalf("no such key %s", key)
	return w
}

func (w *walkTree) floor() []config.FloorViolation {
	return config.CheckFloor(config.FloorInput{Get: func(n string) string { return w.env[n] }, Home: w.p("home")})
}

func TestTheUsualLayoutPassesTheFloorAndEachLayoutTheNotesCallRefusedIsRefused(t *testing.T) {
	if vs := newWalkTree(t).floor(); len(vs) != 0 {
		t.Fatalf("the usual layout (three roots below /opt, the state below /var/lib/cirak, the settings below ~/.config/cirak): %v", vs)
	}
	for name, mod := range map[string]func(w *walkTree){
		"your home folder as a root":           func(w *walkTree) { w.set("acl.roots", w.p("home")) },
		"~/.config as a root":                  func(w *walkTree) { w.set("acl.roots", w.p("home/.config")) },
		"~/.config/cirak as a root":            func(w *walkTree) { w.set("acl.roots", w.p("home/.config/cirak")) },
		"/var/lib/cirak as a root":             func(w *walkTree) { w.set("acl.roots", w.p("var/lib/cirak")) },
		"/var/lib as a root":                   func(w *walkTree) { w.set("acl.roots", w.p("var/lib")) },
		"the state folder as a root":           func(w *walkTree) { w.set("acl.roots", w.p("var/lib/cirak/state")) },
		"a root inside the state folder":       func(w *walkTree) { w.set("acl.roots", w.p("var/lib/cirak/state/w")) },
		"a root that holds the token":          func(w *walkTree) { w.set("acl.roots", w.p("home/.config/cirak")) },
		"a root that is a socket's folder":     func(w *walkTree) { w.set("acl.roots", w.p("var/lib/cirak/run")) },
		"the lock folder inside a root":        func(w *walkTree) { w.set("writer.lock_dir", w.p("opt/work/a/locks")) },
		"the overlay folder inside a root":     func(w *walkTree) { w.set("overlay.dir", w.p("opt/work/a/ov")) },
		"~/.claude as a root":                  func(w *walkTree) { w.set("acl.roots", w.p("home/.claude")) },
		"/ as a root":                          func(w *walkTree) { w.set("acl.roots", "/") },
		"/etc as a root":                       func(w *walkTree) { w.set("acl.roots", "/etc") },
		"/usr as a root":                       func(w *walkTree) { w.set("acl.roots", "/usr") },
		"/run as a root":                       func(w *walkTree) { w.set("acl.roots", "/run") },
		"worker roots over the home folder":    func(w *walkTree) { w.set("harness.claude.worker_roots", w.p("home")) },
		"a clone root that is the registry":    func(w *walkTree) { w.set("projects.clone_root", w.p("var/lib/cirak/registry")) },
		"a clone root that holds the registry": func(w *walkTree) { w.set("projects.clone_root", w.p("var/lib/cirak")) },
	} {
		w := newWalkTree(t)
		mod(w)
		known := map[string]bool{config.FloorRootIsProtected: true, config.FloorRootHoldsProtected: true, config.FloorRootInsideProtected: true}
		n := 0
		for _, v := range w.floor() {
			if known[v.Reason] {
				n++
			}
		}
		if n == 0 {
			t.Errorf("%s is not refused by the floor", name)
		}
		// the places of the system are named as themselves: another held place in the same folder (/etc/cirak) must not stand in for them
		if place, ok := map[string]string{"/ as a root": "/", "/etc as a root": "the system's /etc", "/usr as a root": "the system's /usr", "/run as a root": "the system's /run", "~/.claude as a root": "~/.claude"}[name]; ok {
			found := false
			for _, v := range w.floor() {
				if v.Place == place {
					found = true
				}
			}
			if !found {
				t.Errorf("%s is refused, but not for the place %s", name, place)
			}
		}
	}
}
