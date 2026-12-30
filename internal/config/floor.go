package config

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// The floor of D200 (8) (docs/SETTINGS-INVENTORY.md section 3.1, D202 DQ-SETTINGS-4): no folder that holds Cirak's own keys, settings or state, or the system's, may be given to agents, by
// nobody. One function, used by `cirak config check` and at every start, so that a hand-edited file gets no further than the console does. It looks at the MERGED result, both ways round:
// a new root over the place of a key, and the place of a key moved into a root, are the same collision, and both name the two keys.
//
// A folder is "given to agents" by acl.roots, the roots of the lifecycle configuration, harness.claude.path, harness.claude.worker_roots and projects.clone_root. A root is refused when it, after
// every symbolic link and every "..", is, contains or lies inside a protected place. The message names keys and a closed reason, never a value.

// Closed reasons of the floor.
const (
	FloorRootIsProtected     = "root_is_protected"     // the root is the protected place itself
	FloorRootHoldsProtected  = "root_holds_protected"  // the root contains the protected place (the key's place moved into a root is this too)
	FloorRootInsideProtected = "root_inside_protected" // the root lies inside a protected folder
	FloorRootNotAbsolute     = "root_not_absolute"
	FloorRootUnresolvable    = "root_unresolvable" // a link loop, or too many links: nothing can be said of where it goes
	FloorRootsUnreadable     = "roots_unreadable"  // the lifecycle configuration cannot be read or parsed: the roots it names are not known
)

// FloorViolation is one collision. Key is the key that gives the folder to agents, Place the protected key (or the name of a family of the system's) it collides with.
type FloorViolation struct {
	Key    string
	Place  string
	Reason string
}

// String is the line of a refusal: keys and a closed reason.
func (v FloorViolation) String() string {
	if v.Place == "" {
		return v.Key + ": " + v.Reason
	}
	return v.Key + ": " + v.Reason + " (" + v.Place + ")"
}

// FloorInput is what the floor reads: the effective settings by the name the runtime reads, the file in use, and the file system through two probes a test can replace.
type FloorInput struct {
	Get        func(string) string
	ConfigFile string // the operator's file in use, "" for the environment only
	Home       string // the home directory ("" holds none of its .claude)
	ReadFile   func(string) ([]byte, error)
	Lstat      func(string) (os.FileInfo, error)
	Readlink   func(string) (string, error)
}

// rootKeys are the keys that give a folder to agents; lifecycle roots are read from lifecycle.config_file.
var rootKeys = []string{"acl.roots", "harness.claude.path", "harness.claude.worker_roots", "projects.clone_root"}

// protectedFiles are the keys whose value is a file of Cirak's own: keys, secrets and settings (3.1 items 1 and 2). The file itself is held, and its directory when the mode does not close it.
var protectedFiles = []string{"token.file", "server.tls.key_file", "harness.opencode.password_file", "console.tls_key", "console.gate_secret_file", "machines.server_key_file",
	"projects.credential_file", "projects.credential_helper", "publish.credential_file", "publish.credential_helper", "auth.oauth_store", "lifecycle.config_file",
	"workspace.templates_file", "console.login_settings_file", "console.login_state_file", "machines.registry_file", "harness.claude.sessions_file"}

// protectedDirs are the keys whose value is a folder of Cirak's own state (3.1 items 1 and 3).
var protectedDirs = []string{"console.password_dir", "workspace.state_dir", "workspace.artifact_dir", "workspace.apps_dir", "node.state_dir", "projects.registry_dir", "writer.lock_dir",
	"overlay.dir", "settings.dir", "harness.claude.history_dir"}

// protectedSockets are the keys whose value is a socket: the directory it lies in is held (3.1 item 3).
var protectedSockets = []string{"writer.admin_socket", "dashboard.socket", "console.socket", "console.projects_socket", "console.extensions_socket", "console.profiles_socket",
	"console.workers_socket", "console.login_socket", "console.workspaces_socket", "console.settings_socket", "machines.pair_socket"}

// systemPlaces are the system's own (3.1 item 4). "/" itself is held only as itself: every root lies inside it.
var systemPlaces = []string{"/proc", "/sys", "/dev", "/boot", "/etc", "/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/libx32", "/var/lib/systemd", "/run"}

type place struct {
	key   string
	path  string
	exact bool // held as itself only
	dir   bool // the folder of a file or a socket: held when it is the root or lies inside one (the files in it could be replaced), not when a root lies inside it
}

func (in *FloorInput) lstat(p string) (os.FileInfo, error) {
	if in.Lstat != nil {
		return in.Lstat(p)
	}
	return os.Lstat(p)
}

func (in *FloorInput) readlink(p string) (string, error) {
	if in.Readlink != nil {
		return in.Readlink(p)
	}
	return os.Readlink(p)
}

// maxLinks bounds the links followed for one path.
const maxLinks = 40

// realpath is where a path goes after every symbolic link and every "..": the parts that exist are resolved, the rest is kept as written below the resolved part when it does not exist. An error is a link loop or a part that cannot be looked at.
func (in *FloorInput) realpath(p string) (string, error) {
	links := 0
	var walk func(prefix string, comps []string) (string, error)
	walk = func(prefix string, comps []string) (string, error) {
		for i, c := range comps {
			switch c {
			case "", ".":
				continue
			case "..":
				prefix = filepath.Dir(prefix)
				continue
			}
			next := filepath.Join(prefix, c)
			fi, err := in.lstat(next)
			if err != nil {
				if !errors.Is(err, fs.ErrNotExist) { // FIX-2680 (R2680-A P2-2): a part that cannot be looked at (no permission, not a directory) says nothing of where the path goes: refuse
					return "", err
				}
				rest := append([]string{c}, comps[i+1:]...) // does not exist: what is left stays as written, ".." lexical
				return filepath.Join(prefix, filepath.Join(rest...)), nil
			}
			if fi.Mode()&os.ModeSymlink != 0 {
				if links++; links > maxLinks {
					return "", errors.New("too many links")
				}
				to, err := in.readlink(next)
				if err != nil {
					return "", err
				}
				base := prefix
				if filepath.IsAbs(to) {
					base = "/"
				}
				return walk(base, append(strings.Split(to, "/"), comps[i+1:]...))
			}
			prefix = next
		}
		return prefix, nil
	}
	return walk("/", strings.Split(p, "/"))
}

// closedDir says the mode of the directory already keeps others out (and it is a directory, not a link).
func closedDir(in *FloorInput, dir string) bool {
	fi, err := in.lstat(dir)
	return err == nil && fi.IsDir() && fi.Mode().Perm()&0o077 == 0
}

func contains(a, b string) bool { // a is b, or b lies below a
	if a == "/" {
		return true
	}
	return a == b || strings.HasPrefix(b, a+"/")
}

func splitList(v string) []string {
	var out []string
	for _, s := range strings.Split(v, string(os.PathListSeparator)) {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func keyEnv(path string) string {
	for _, k := range Keys {
		if k.Path == path {
			return k.Env
		}
	}
	return ""
}

// CheckFloor is the floor of D200 (8) on the merged result: every violation, sorted, and none when the settings keep every folder given to agents clear of Cirak's own and the system's.
func CheckFloor(in FloorInput) []FloorViolation {
	get := in.Get
	if get == nil {
		get = func(string) string { return "" }
	}
	val := func(key string) string { return get(keyEnv(key)) }
	var out []FloorViolation

	// the roots: where they come from
	type root struct{ key, path string }
	var roots []root
	for _, k := range rootKeys {
		for _, p := range splitList(val(k)) {
			roots = append(roots, root{k, p})
		}
	}
	if lc := val("lifecycle.config_file"); lc != "" {
		rf := in.ReadFile
		if rf == nil {
			rf = os.ReadFile
		}
		b, err := rf(lc)
		var doc struct {
			Roots []struct {
				Path *string `json:"path"`
			} `json:"roots"`
		}
		if err != nil || json.Unmarshal(b, &doc) != nil {
			out = append(out, FloorViolation{Key: "lifecycle.config_file", Reason: FloorRootsUnreadable})
		}
		for _, r := range doc.Roots {
			if r.Path != nil {
				roots = append(roots, root{"lifecycle.roots", *r.Path})
			}
		}
	}

	// the protected places
	var places []place
	var addDir func(key, p string)
	add := func(key, p string, exact bool) {
		if p == "" {
			return
		}
		lit := filepath.Clean(p)
		rp, err := in.realpath(p)
		if err != nil {
			rp = lit
		}
		places = append(places, place{key: key, path: rp, exact: exact})
		// FIX-2680 (R2680-A P2-1): a value that is, or passes through, a link is held where it LIVES as well as where it goes: a link inside a root that points outside it is in the root
		if lit != rp && filepath.IsAbs(lit) {
			places = append(places, place{key: key, path: lit, exact: exact})
		}
	}
	addDir = func(key, p string) {
		n := len(places)
		add(key, p, false)
		for i := n; i < len(places); i++ {
			places[i].dir = true
		}
	}
	// addKey holds a key's value, and, where the value itself is a link, the directory the link lives in as well (the link could be replaced there), unless that directory is closed
	addKey := func(key, p string) {
		add(key, p, false)
		if lit := filepath.Clean(p); p != "" && filepath.IsAbs(lit) {
			if fi, err := in.lstat(lit); err == nil && fi.Mode()&os.ModeSymlink != 0 {
				if d := filepath.Dir(lit); !closedDir(&in, d) {
					addDir(key+" (its link's directory)", d)
				}
			}
		}
	}
	closed := func(dir string) bool { return closedDir(&in, dir) }
	for _, k := range protectedFiles {
		if v := val(k); v != "" && filepath.IsAbs(v) {
			addKey(k, v)
			if d := filepath.Dir(v); !closed(d) {
				addDir(k+" (its directory)", d)
			}
		}
	}
	for _, k := range protectedDirs {
		if v := val(k); v != "" && filepath.IsAbs(v) {
			addKey(k, v)
		}
	}
	for _, k := range protectedSockets {
		if v := val(k); v != "" && filepath.IsAbs(v) {
			addDir(k+" (its directory)", filepath.Dir(v))
		}
	}
	if h := strings.TrimPrefix(val("workspace.docker.host"), "unix://"); strings.HasPrefix(h, "/") {
		addDir("workspace.docker.host (its directory)", filepath.Dir(h))
	}
	add("the operator's config file", in.ConfigFile, false)
	if d := filepath.Dir(in.ConfigFile); in.ConfigFile != "" && !closed(d) { // as for a key's file: a directory whose mode keeps others out is not held for its own sake
		addDir("the operator's config directory", d)
	}
	add("/etc/cirak", "/etc/cirak", false)
	add("$XDG_RUNTIME_DIR", get("XDG_RUNTIME_DIR"), false)
	xdgState, xdgConfig := get("XDG_STATE_HOME"), get("XDG_CONFIG_HOME")
	if xdgState == "" && in.Home != "" {
		xdgState = filepath.Join(in.Home, ".local", "state")
	}
	if xdgConfig == "" && in.Home != "" {
		xdgConfig = filepath.Join(in.Home, ".config")
	}
	if xdgState != "" {
		add("$XDG_STATE_HOME/cirak", filepath.Join(xdgState, "cirak"), false)
	}
	if xdgConfig != "" {
		add("$XDG_CONFIG_HOME/cirak", filepath.Join(xdgConfig, "cirak"), false)
		add("~/.config/systemd", filepath.Join(xdgConfig, "systemd"), false)
	}
	if in.Home != "" {
		add("~/.claude", filepath.Join(in.Home, ".claude"), false)
		add("~/.config/anthropic", filepath.Join(in.Home, ".config", "anthropic"), false)
	}
	add("/", "/", true)
	for _, s := range systemPlaces {
		add("the system's "+s, s, false)
	}

	// both ways round: the same collision whichever side moved
	for _, r := range roots {
		if !filepath.IsAbs(r.path) {
			out = append(out, FloorViolation{Key: r.key, Reason: FloorRootNotAbsolute})
			continue
		}
		rp, err := in.realpath(r.path)
		if err != nil {
			out = append(out, FloorViolation{Key: r.key, Reason: FloorRootUnresolvable})
			continue
		}
		for _, pl := range places {
			switch {
			case rp == pl.path:
				out = append(out, FloorViolation{Key: r.key, Place: pl.key, Reason: FloorRootIsProtected})
			case pl.exact:
			case contains(rp, pl.path):
				out = append(out, FloorViolation{Key: r.key, Place: pl.key, Reason: FloorRootHoldsProtected})
			case pl.dir:
			case contains(pl.path, rp):
				out = append(out, FloorViolation{Key: r.key, Place: pl.key, Reason: FloorRootInsideProtected})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Key != out[j].Key {
			return out[i].Key < out[j].Key
		}
		if out[i].Place != out[j].Place {
			return out[i].Place < out[j].Place
		}
		return out[i].Reason < out[j].Reason
	})
	return out
}
