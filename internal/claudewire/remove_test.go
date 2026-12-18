//go:build unix

package claudewire

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

const (
	rmUUID1 = "11111111-1111-4111-8111-111111111111"
	rmUUID2 = "22222222-2222-4222-8222-222222222222"
)

// rmEncode is the CLI's project-directory name rule (claudecode's encode): every byte outside [A-Za-z0-9] becomes '-'.
func rmEncode(s string) string {
	b := []byte(s)
	for i, c := range b {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			b[i] = '-'
		}
	}
	return string(b)
}

// ADR-036 S2 over a REAL temporary HOME (never the service user's): the five documented targets go, everything else stays, every unlink is
// recorded and lies under the configuration directory, and a symlinked component refuses the whole removal before anything is unlinked.

type rmTree struct {
	t                *testing.T
	base, home, cfg  string
	nameDir, outside string
	adm              claudecode.Admitted
	unlinked         []string
}

func newRmTree(t *testing.T) *rmTree {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := &rmTree{t: t, base: base, home: filepath.Join(base, "home"), outside: filepath.Join(base, "outside")}
	r.cfg = filepath.Join(r.home, ".claude")
	root := filepath.Join(base, "srv", "app")
	r.nameDir = filepath.Join(r.cfg, "projects", rmEncode(root))
	files := map[string]string{
		filepath.Join(r.nameDir, rmUUID1+".jsonl"):                          "transcript",
		filepath.Join(r.nameDir, rmUUID1, "subagents", "agent-1.jsonl"):     "sub",
		filepath.Join(r.nameDir, rmUUID1, "tool-results", "deep", "a", "b"): "deep",
		filepath.Join(r.cfg, "file-history", rmUUID1, "f1@v1"):              "fh",
		filepath.Join(r.cfg, "uploads", rmUUID1, "img.png"):                 "up",
		filepath.Join(r.cfg, "dev-mods", rmUUID1, "m.json"):                 "dm",
		// kept: the other session, the unverified and undocumented paths, and a sentinel outside the configuration directory
		filepath.Join(r.nameDir, rmUUID2+".jsonl"):               "other",
		filepath.Join(r.nameDir, rmUUID2, "subagents", "x"):      "other",
		filepath.Join(r.cfg, "file-history", rmUUID2, "f"):       "other",
		filepath.Join(r.cfg, "session-env", rmUUID1, "env"):      "kept",
		filepath.Join(r.cfg, "shell-snapshots", "snap-"+rmUUID1): "kept",
		filepath.Join(r.cfg, "history.jsonl"):                    rmUUID1,
		filepath.Join(r.outside, "secret"):                       "sentinel",
		filepath.Join(root, "repo.go"):                           "repo",
	}
	for p, body := range files {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d := &claudecode.Discovery{FS: claudecode.OSTree{}, Home: r.home, Roots: []string{root}}
	if r.adm, err = d.Resolve(t.Context(), rmUUID1); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	return r
}

func (r *rmTree) exists(rel ...string) bool {
	_, err := os.Lstat(filepath.Join(rel...))
	return err == nil
}

func (r *rmTree) remove() (claudecode.Removal, error) {
	return RemoveSession(r.adm, func(p string) { r.unlinked = append(r.unlinked, p) })
}

// kept checks every path that is never removed.
func (r *rmTree) kept() {
	r.t.Helper()
	for _, p := range []string{
		filepath.Join(r.nameDir, rmUUID2+".jsonl"), filepath.Join(r.nameDir, rmUUID2, "subagents", "x"), filepath.Join(r.cfg, "file-history", rmUUID2, "f"),
		filepath.Join(r.cfg, "session-env", rmUUID1, "env"), filepath.Join(r.cfg, "shell-snapshots", "snap-"+rmUUID1), filepath.Join(r.cfg, "history.jsonl"),
		filepath.Join(r.outside, "secret"), filepath.Join(r.base, "srv", "app", "repo.go"),
	} {
		if !r.exists(p) {
			r.t.Errorf("%s was removed", p)
		}
	}
	for _, u := range r.unlinked {
		if !strings.HasPrefix(u, r.cfg+"/") {
			r.t.Errorf("an unlink outside the configuration directory: %s", u)
		}
	}
}

func TestRemoveSessionRemovesTheFiveTargetsAndNothingElse(t *testing.T) {
	r := newRmTree(t)
	if err := CheckRemoval(r.adm); err != nil {
		t.Fatalf("check: %v", err)
	}
	res, err := r.remove()
	if err != nil || res.Present != 0 || res.ConfigRoot != r.cfg {
		t.Fatalf("remove: %+v %v", res, err)
	}
	sort.Strings(res.Removed)
	want := []string{"dev-mods/" + rmUUID1, "file-history/" + rmUUID1, "projects/" + filepath.Base(r.nameDir) + "/" + rmUUID1, "projects/" + filepath.Base(r.nameDir) + "/" + rmUUID1 + ".jsonl", "uploads/" + rmUUID1}
	sort.Strings(want)
	if strings.Join(res.Removed, ",") != strings.Join(want, ",") {
		t.Fatalf("removed %v, want %v", res.Removed, want)
	}
	for _, p := range []string{filepath.Join(r.nameDir, rmUUID1+".jsonl"), filepath.Join(r.nameDir, rmUUID1), filepath.Join(r.cfg, "file-history", rmUUID1), filepath.Join(r.cfg, "uploads", rmUUID1), filepath.Join(r.cfg, "dev-mods", rmUUID1)} {
		if r.exists(p) {
			t.Errorf("%s is still present", p)
		}
	}
	// the parents stay
	for _, p := range []string{r.nameDir, filepath.Join(r.cfg, "file-history"), filepath.Join(r.cfg, "uploads"), filepath.Join(r.cfg, "dev-mods")} {
		if !r.exists(p) {
			t.Errorf("the parent %s was removed", p)
		}
	}
	if len(r.unlinked) < 10 || r.unlinked[len(r.unlinked)-1] != filepath.Join(r.nameDir, rmUUID1+".jsonl") {
		t.Fatalf("unlinks %v: the transcript must be the last", r.unlinked)
	}
	r.kept()
}

func TestRemoveSessionWithoutTheOptionalDirectories(t *testing.T) {
	r := newRmTree(t)
	for _, d := range []string{filepath.Join(r.cfg, "uploads", rmUUID1), filepath.Join(r.cfg, "dev-mods")} {
		if err := os.RemoveAll(d); err != nil {
			t.Fatal(err)
		}
	}
	if res, err := r.remove(); err != nil || res.Present != 0 || len(res.Removed) != 3 {
		t.Fatalf("remove: %+v %v", res, err)
	}
	r.kept()
}

func TestRemoveSessionRefusesASymlinkedComponent(t *testing.T) {
	victim := func(r *rmTree) string { // a directory outside the store that a symlink points at
		d := filepath.Join(r.outside, "victim")
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "keep"), []byte("k"), 0o600); err != nil {
			t.Fatal(err)
		}
		return d
	}
	swap := func(r *rmTree, p string) { // p becomes a symlink to the victim
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim(r), p); err != nil {
			t.Fatal(err)
		}
	}
	for name, at := range map[string]func(*rmTree) string{
		"file-history/<uuid>":      func(r *rmTree) string { return filepath.Join(r.cfg, "file-history", rmUUID1) },
		"uploads (a parent)":       func(r *rmTree) string { return filepath.Join(r.cfg, "uploads") },
		"projects/<name>/<uuid>/":  func(r *rmTree) string { return filepath.Join(r.nameDir, rmUUID1) },
		"dev-mods/<uuid> (a file)": nil,
	} {
		t.Run(name, func(t *testing.T) {
			r := newRmTree(t)
			if at != nil {
				swap(r, at(r))
			} else { // a regular file where a directory belongs
				p := filepath.Join(r.cfg, "dev-mods", rmUUID1)
				_ = os.RemoveAll(p)
				if err := os.WriteFile(p, []byte("f"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := CheckRemoval(r.adm); !errors.Is(err, claudecode.ErrUnsafeComponent) {
				t.Fatalf("check: %v, want claudecode.ErrUnsafeComponent", err)
			}
			res, err := r.remove()
			if !errors.Is(err, claudecode.ErrUnsafeComponent) || len(res.Removed) != 0 || len(r.unlinked) != 0 {
				t.Fatalf("remove: %+v %v (unlinked %v), want a refusal before any unlink", res, err, r.unlinked)
			}
			if !r.exists(r.adm.Transcript) || (at != nil && !r.exists(filepath.Join(r.outside, "victim", "keep"))) {
				t.Fatal("a refused removal removed something")
			}
			r.kept()
		})
	}
}

func TestRemoveSessionUnlinksASymlinkEntryWithoutFollowingIt(t *testing.T) {
	r := newRmTree(t)
	link := filepath.Join(r.cfg, "uploads", rmUUID1, "link")
	if err := os.Symlink(filepath.Join(r.outside, "secret"), link); err != nil {
		t.Fatal(err)
	}
	dlink := filepath.Join(r.nameDir, rmUUID1, "dirlink")
	if err := os.Symlink(r.outside, dlink); err != nil {
		t.Fatal(err)
	}
	if res, err := r.remove(); err != nil || res.Present != 0 {
		t.Fatalf("remove: %+v %v", res, err)
	}
	if r.exists(link) || r.exists(dlink) {
		t.Fatal("a symlink entry is still present")
	}
	r.kept() // the targets of the links (the sentinel and the outside directory) are untouched
}

func TestRemoveSessionRefusesAChangedChain(t *testing.T) {
	r := newRmTree(t)
	tr := r.adm.Transcript
	if err := os.WriteFile(tr+".new", []byte("replaced"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tr+".new", tr); err != nil { // same path, another inode (the old one is still allocated when the new one is made)
		t.Fatal(err)
	}
	if err := CheckRemoval(r.adm); !errors.Is(err, claudecode.ErrChainChanged) {
		t.Fatalf("check: %v, want claudecode.ErrChainChanged", err)
	}
	if _, err := r.remove(); !errors.Is(err, claudecode.ErrChainChanged) || len(r.unlinked) != 0 {
		t.Fatalf("remove: %v (unlinked %v)", err, r.unlinked)
	}
	if !r.exists(tr) || !r.exists(r.cfg, "file-history", rmUUID1, "f1@v1") {
		t.Fatal("a refused removal removed something")
	}
	if _, err := RemoveSession(claudecode.Admitted{UUID: rmUUID1}, nil); err == nil {
		t.Fatal("an admission without a chain was accepted")
	}
}

func TestRemoveSessionRefusesOverItsBound(t *testing.T) {
	r := newRmTree(t)
	deep := filepath.Join(r.cfg, "uploads", rmUUID1)
	for i := 0; i < claudecode.RemoveMaxDepth+1; i++ {
		deep = filepath.Join(deep, "d")
	}
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := r.remove(); !errors.Is(err, claudecode.ErrRemovalBound) || len(r.unlinked) != 0 {
		t.Fatalf("remove over the depth bound: %v (unlinked %d)", err, len(r.unlinked))
	}
	r.kept()
}

// The production Harness carries the removal delete_session needs (the MCP layer asserts these methods on the adapter).
func TestHarnessHasTheRemoval(t *testing.T) {
	var h any = (*Harness)(nil)
	if _, ok := h.(interface {
		CheckRemoval(claudecode.Admitted) error
		RemoveSession(claudecode.Admitted, func(string)) (claudecode.Removal, error)
		ReserveLifecycle(string) (func(), error)
	}); !ok {
		t.Fatal("the Harness lacks the removal, or the lifecycle reservation")
	}
}

// A directory of the chain replaced at the same path (a new inode, the same contents) is a changed chain: nothing is removed.
func TestRemoveSessionRefusesAReplacedChainDirectory(t *testing.T) {
	r := newRmTree(t)
	old := r.nameDir + ".old"
	if err := os.Rename(r.nameDir, old); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(r.nameDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{rmUUID1 + ".jsonl", rmUUID1, rmUUID2 + ".jsonl", rmUUID2} {
		if err := os.Rename(filepath.Join(old, n), filepath.Join(r.nameDir, n)); err != nil {
			t.Fatal(err)
		}
	}
	if err := CheckRemoval(r.adm); !errors.Is(err, claudecode.ErrChainChanged) {
		t.Fatalf("check: %v, want ErrChainChanged", err)
	}
	if _, err := r.remove(); !errors.Is(err, claudecode.ErrChainChanged) || len(r.unlinked) != 0 {
		t.Fatalf("remove: %v (unlinked %v)", err, r.unlinked)
	}
}
