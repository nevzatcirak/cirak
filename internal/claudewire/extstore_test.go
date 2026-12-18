package claudewire

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

func extStore(t *testing.T) ExtensionStore {
	t.Helper()
	base := t.TempDir()
	return ExtensionStore{Dir: filepath.Join(base, "ext"), UID: os.Geteuid()}
}

func TestExtensionStoreRoundTripAndModes(t *testing.T) {
	st := extStore(t)
	set := claudecode.ExtensionSet{Version: 1, Plugins: []string{"design", "design", "a"}, MCP: []string{"claude.ai Gmail"}}
	if got, found, err := st.Load("w", false); err != nil || found || len(got.Plugins) != 0 {
		t.Fatalf("missing store: %v %v %v", got, found, err)
	}
	if err := st.Save("w", false, set); err != nil {
		t.Fatal(err)
	}
	got, found, err := st.Load("w", false)
	if err != nil || !found || strings.Join(got.Plugins, ",") != "a,design" || len(got.MCP) != 1 {
		t.Fatalf("load: %v %v %v", got, found, err)
	}
	if fi, _ := os.Stat(st.Dir); fi.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v", fi.Mode().Perm())
	}
	if fi, _ := os.Stat(filepath.Join(st.Dir, "w.json")); fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode %v", fi.Mode().Perm())
	}
	if ents, _ := os.ReadDir(st.Dir); len(ents) != 1 {
		t.Errorf("a temporary file was left behind: %v", ents)
	}
	// the observed list is a separate file and never the approved one
	if err := st.Save("w", true, claudecode.ExtensionSet{Version: 1, Plugins: []string{"zzz"}}); err != nil {
		t.Fatal(err)
	}
	if a, _, _ := st.Load("w", false); len(a.Plugins) != 2 {
		t.Errorf("observed write changed the approved set: %v", a)
	}
}

func TestExtensionStoreRefusesUnusableFiles(t *testing.T) {
	good := `{"version":1,"plugins":["a"],"mcp":[]}`
	cases := map[string]func(t *testing.T, st ExtensionStore){
		"wrong file mode": func(t *testing.T, st ExtensionStore) { writeExt(t, st, good, 0o644) },
		"unknown field": func(t *testing.T, st ExtensionStore) {
			writeExt(t, st, `{"version":1,"plugins":[],"mcp":[],"x":1}`, 0o600)
		},
		"bad version":   func(t *testing.T, st ExtensionStore) { writeExt(t, st, `{"version":9,"plugins":[],"mcp":[]}`, 0o600) },
		"trailing data": func(t *testing.T, st ExtensionStore) { writeExt(t, st, good+` {}`, 0o600) },
		"not json":      func(t *testing.T, st ExtensionStore) { writeExt(t, st, `nope`, 0o600) },
		"bad name": func(t *testing.T, st ExtensionStore) {
			writeExt(t, st, `{"version":1,"plugins":["a\u0000b"],"mcp":[]}`, 0o600)
		},
		"too large": func(t *testing.T, st ExtensionStore) {
			writeExt(t, st, `{"version":1,"plugins":["`+strings.Repeat("a", 70000)+`"],"mcp":[]}`, 0o600)
		},
		"symlink": func(t *testing.T, st ExtensionStore) {
			writeExt(t, st, good, 0o600)
			target := filepath.Join(st.Dir, "real")
			if err := os.Rename(filepath.Join(st.Dir, "w.json"), target); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(st.Dir, "w.json")); err != nil {
				t.Fatal(err)
			}
		},
		"wrong dir mode": func(t *testing.T, st ExtensionStore) {
			writeExt(t, st, good, 0o600)
			if err := os.Chmod(st.Dir, 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"wrong owner": func(t *testing.T, st ExtensionStore) {
			writeExt(t, st, good, 0o600)
			st.UID = os.Geteuid() + 1
			mustFail(t, st)
		},
	}
	for name, mk := range cases {
		st := extStore(t)
		mk(t, st)
		if name == "wrong owner" {
			continue
		}
		if _, _, err := st.Load("w", false); err == nil {
			t.Errorf("%s: loaded", name)
		}
	}
	// a worker name that is not <w> never becomes a path
	st := extStore(t)
	for _, w := range []string{"", "../x", "a/b", "UPPER", "toolongname1"} {
		if _, _, err := st.Load(w, false); err == nil {
			t.Errorf("worker %q accepted", w)
		}
		if err := st.Save(w, false, claudecode.ExtensionSet{Version: 1}); err == nil {
			t.Errorf("save for worker %q accepted", w)
		}
	}
}

func mustFail(t *testing.T, st ExtensionStore) {
	t.Helper()
	if _, _, err := st.Load("w", false); err == nil {
		t.Error("wrong owner: loaded")
	}
}

func writeExt(t *testing.T, st ExtensionStore, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(st.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(st.Dir, "w.json")
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

// #1263 P3-3: an error from Stat of the opened file is a refusal, never a nil dereference.
func TestExtensionStoreStatErrorIsARefusal(t *testing.T) {
	st := extStore(t)
	writeExt(t, st, `{"version":1,"plugins":["a"],"mcp":[]}`, 0o600)
	old := statOpened
	defer func() { statOpened = old }()
	statOpened = func(*os.File) (os.FileInfo, error) { return nil, errors.New("stat failed") }
	_, _, err := st.Load("w", false)
	if !errors.Is(err, claudecode.ErrExtensionStore) {
		t.Errorf("Load with a failing Stat: %v", err)
	}
}

// The same class in checkDir: an Lstat error that is not "does not exist" (a parent that cannot be searched) is a refusal, not a nil dereference.
func TestExtensionStoreUnsearchableParentIsARefusal(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can search every directory")
	}
	parent := t.TempDir()
	st := ExtensionStore{Dir: filepath.Join(parent, "ext"), UID: os.Geteuid()}
	if err := os.Chmod(parent, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(parent, 0o700)
	if _, _, err := st.Load("w", false); !errors.Is(err, claudecode.ErrExtensionStore) {
		t.Errorf("Load under an unsearchable parent: %v", err)
	}
}
