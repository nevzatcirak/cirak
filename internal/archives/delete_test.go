package archives

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// ARCHIVE-DELETE (task #2723, PR 2): one export is removed, nothing else, and only when it verifies.

func TestDeleteRemovesTheExportAndItsEntryAndNothingElse(t *testing.T) {
	dir, a, _ := archived(t)
	res2 := exportFor(t, dir, wsA, t0.Add(2*3600e9), "x.bundle", "OTHER")
	b, err := AppendArchive(dir, entryOf(res2, wsA, "kindi"))
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, string(wsA), "keep.txt") // a neighbour that is not an export
	_ = os.WriteFile(other, []byte("k"), 0o600)
	if err := Delete(dir, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(a.Dir(dir)); err == nil {
		t.Error("the export directory is still there")
	}
	if _, ok := FindArchive(dir, a.ID); ok {
		t.Error("the entry is still listed")
	}
	if _, ok := FindArchive(dir, b.ID); !ok {
		t.Error("another archive's entry was removed")
	}
	if _, err := os.Lstat(b.Dir(dir)); err != nil {
		t.Errorf("another export was touched: %v", err)
	}
	if _, err := os.Lstat(other); err != nil {
		t.Error("a neighbour file was removed")
	}
	if err := Delete(dir, a.ID); !errors.Is(err, ErrDeleteUnknown) {
		t.Errorf("a second delete: %v", err)
	}
}

func TestDeleteRefusesAnExportThatDoesNotVerifyAndRemovesNothing(t *testing.T) {
	for name, hurt := range map[string]func(dir string, a Archive){
		"a changed file": func(d string, a Archive) {
			_ = os.WriteFile(filepath.Join(a.Dir(d), "work.bundle"), []byte("BUNDLE-BYTEZ"), 0o600)
		},
		"an extra file": func(d string, a Archive) { _ = os.WriteFile(filepath.Join(a.Dir(d), "extra"), []byte("x"), 0o600) },
		"a link": func(d string, a Archive) {
			p := filepath.Join(a.Dir(d), "working-tree.diff")
			_ = os.Remove(p)
			_ = os.Symlink("/etc/hostname", p)
		},
	} {
		dir, a, _ := archived(t)
		hurt(dir, a)
		if err := Delete(dir, a.ID); !errors.Is(err, ErrDeleteUnverified) {
			t.Errorf("%s: %v", name, err)
		}
		if _, ok := FindArchive(dir, a.ID); !ok {
			t.Errorf("%s: the entry was removed", name)
		}
		if _, err := os.Lstat(filepath.Join(a.Dir(dir), "manifest.json")); err != nil {
			t.Errorf("%s: the export was touched", name)
		}
	}
}

func TestDeleteWaitsForNoDownloadAndTakesNoPathFromItsCaller(t *testing.T) {
	dir, a, _ := archived(t)
	d, err := PrepareDownload(dir, a, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if err := Delete(dir, a.ID); !errors.Is(err, ErrDeleteBusy) {
		t.Errorf("during a download: %v", err)
	}
	d.Close()
	for _, id := range []string{"", "../x", "ffffffffffff", string(wsA)} {
		if err := Delete(dir, id); !errors.Is(err, ErrDeleteUnknown) {
			t.Errorf("%q: %v", id, err)
		}
	}
	if _, err := os.Lstat(a.Dir(dir)); err != nil {
		t.Error("an unknown id removed something")
	}
}

// HOME-WORDS: the function the Bridge set is told of an archive that was deleted, once, with the entry that went; a refused or unknown delete tells nobody.
func TestDeleteTellsTheAfterDeleteFunctionOnlyOfWhatWasDeleted(t *testing.T) {
	var told []Archive
	SetAfterDelete(func(a Archive) { told = append(told, a) })
	t.Cleanup(func() { SetAfterDelete(nil) })
	dir, a, _ := archived(t)
	if err := Delete(dir, "nope-not-an-id"); err == nil || len(told) != 0 {
		t.Fatalf("unknown: %v, told %d", err, len(told))
	}
	if err := Delete(dir, a.ID); err != nil {
		t.Fatal(err)
	}
	if len(told) != 1 || told[0].ID != a.ID || told[0].Workspace != a.Workspace || told[0].Agent != a.Agent {
		t.Fatalf("told %+v", told)
	}
	if err := Delete(dir, a.ID); err == nil || len(told) != 1 {
		t.Fatalf("a second delete: %v, told %d", err, len(told))
	}
}
