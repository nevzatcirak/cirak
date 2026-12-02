//go:build unix

package claudecode

import (
	"os"
	"path/filepath"
	"testing"
)

// R784-FIX-2 (#791 F1, #792 P3-3): List never shows a uuid that Resolve refuses as a duplicate, over the PRODUCTION OSTree:
// Resolve counts every projects/<name>/<uuid>.jsonl that lstat finds (an intermediate symlink is followed by the kernel), so
// List counts every name, including a name that cannot be opened as a directory and an entry that was itself refused.

type dupWorld struct {
	t               *testing.T
	home, root, prj string
}

func newDupWorld(t *testing.T) *dupWorld {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &dupWorld{t: t, home: filepath.Join(base, "home"), root: filepath.Join(base, "srv", "app")}
	w.prj = filepath.Join(w.home, ".claude", "projects")
	for _, d := range []string{w.prj, w.root} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

// session creates a real project directory under the root and its transcript.
func (w *dupWorld) session(dir, uuid string) string {
	w.t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		w.t.Fatal(err)
	}
	nd := filepath.Join(w.prj, encode(dir))
	if err := os.MkdirAll(nd, 0o700); err != nil {
		w.t.Fatal(err)
	}
	tr := filepath.Join(nd, uuid+".jsonl")
	if err := os.WriteFile(tr, []byte("never read"), 0o600); err != nil {
		w.t.Fatal(err)
	}
	return tr
}

func (w *dupWorld) disc() *Discovery {
	return &Discovery{FS: OSTree{}, Home: w.home, Roots: []string{w.root}}
}

func (w *dupWorld) listed(d *Discovery) map[string]bool {
	w.t.Helper()
	got, err := d.List(w.t.Context())
	if err != nil {
		w.t.Fatalf("List: %v", err)
	}
	m := map[string]bool{}
	for _, a := range got {
		m[a.UUID] = true
	}
	return m
}

func (w *dupWorld) refused(d *Discovery, uuid string) {
	w.t.Helper()
	if a, err := d.Resolve(w.t.Context(), uuid); err == nil {
		w.t.Fatalf("Resolve admitted %s: %+v", uuid, a)
	}
}

// (a) a project name that is a SYMLINK to a directory holding the same transcript: O_NOFOLLOW cannot read it, the kernel
// still follows it for Resolve's lstat.
func TestDiscoveryListCountsASymlinkedProjectNameThatResolveCounts(t *testing.T) {
	w := newDupWorld(t)
	w.session(filepath.Join(w.root, "sub"), dUUID1)
	w.session(filepath.Join(w.root, "other"), dUUID2)
	elsewhere := filepath.Join(filepath.Dir(w.root), "elsewhere")
	if err := os.MkdirAll(elsewhere, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(elsewhere, dUUID1+".jsonl"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(w.prj, "-zz-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.prj, "-zz-file"), []byte("stray"), 0o600); err != nil { // a stray file holds nothing
		t.Fatal(err)
	}
	d := w.disc()
	w.refused(d, dUUID1)
	got := w.listed(d)
	if got[dUUID1] {
		t.Error("List shows a uuid that Resolve refuses (the same transcript under a symlinked project name)")
	}
	if !got[dUUID2] {
		t.Error("List dropped an unrelated session")
	}
}

// (b) two admitted names; the second holds a symlink entry <uuid1>.jsonl to the first's transcript and another session of
// its own: the entry is refused by the per-name listing, but it IS an entry under a second name.
func TestDiscoveryListCountsAnEntryUnderAnAdmittedNameThatContributedAnotherSession(t *testing.T) {
	w := newDupWorld(t)
	trA := w.session(filepath.Join(w.root, "a"), dUUID1)
	w.session(filepath.Join(w.root, "b"), dUUID2)
	if err := os.Symlink(trA, filepath.Join(w.prj, encode(filepath.Join(w.root, "b")), dUUID1+".jsonl")); err != nil {
		t.Fatal(err)
	}
	d := w.disc()
	w.refused(d, dUUID1)
	got := w.listed(d)
	if got[dUUID1] {
		t.Error("List shows a uuid that Resolve refuses (a symlinked entry under a second admitted name)")
	}
	if !got[dUUID2] {
		t.Error("List dropped the second name's own session")
	}
}
