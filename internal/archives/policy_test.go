package archives

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// ARCHIVE-POLICY (task #2723, D214): "Delete by itself": never, 90 days or a year; default never.

func TestThePolicyDefaultsToNeverAndOnlyTheThreeChoicesAreKept(t *testing.T) {
	dir := tmp(t)
	if d, err := ReadPolicy(dir); err != nil || d != 0 {
		t.Fatalf("default %d %v", d, err)
	}
	for _, days := range []int{90, 365, 0} {
		if err := WritePolicy(dir, days); err != nil {
			t.Fatal(err)
		}
		if d, err := ReadPolicy(dir); err != nil || d != days {
			t.Errorf("%d: read %d %v", days, d, err)
		}
	}
	for _, bad := range []int{-1, 1, 30, 89, 91, 366, 1 << 30} {
		if WritePolicy(dir, bad) == nil {
			t.Errorf("%d was accepted", bad)
		}
	}
	if fi, err := os.Lstat(filepath.Join(dir, PolicyFile)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("file %v %v", fi, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, PolicyFile+".tmp")); err == nil {
		t.Error("a temporary file was left")
	}
}

func TestAPolicyFileThatIsNotExactlyTheShapeIsAnErrorAndSweepsNothing(t *testing.T) {
	dir, a, _ := archived(t)
	p := filepath.Join(dir, PolicyFile)
	for name, c := range map[string]string{"unknown field": `{"v":1,"keep_days":90,"x":1}`, "other days": `{"v":1,"keep_days":30}`, "version": `{"v":2,"keep_days":90}`, "trailing": `{"v":1,"keep_days":90} {}`, "text": `ninety`} {
		_ = os.Remove(p)
		_ = os.WriteFile(p, []byte(c), 0o600)
		if _, err := ReadPolicy(dir); err == nil {
			t.Errorf("%s: read", name)
		}
		if n := Sweep(dir, a.At.Add(1000*24*time.Hour)); n != 0 {
			t.Errorf("%s: swept %d", name, n)
		}
	}
	_ = os.Remove(p)
	_ = os.WriteFile(p, []byte(`{"v":1,"keep_days":90}`), 0o644)
	if _, err := ReadPolicy(dir); err == nil {
		t.Error("a wider mode was read")
	}
	_ = os.Remove(p)
	_ = os.Symlink("/etc/hostname", p)
	if _, err := ReadPolicy(dir); err == nil {
		t.Error("a link was read")
	}
	if _, ok := FindArchive(dir, a.ID); !ok {
		t.Error("the archive went")
	}
}

func TestDueSplitsByTheChoiceAndTheWeekBefore(t *testing.T) {
	day := 24 * time.Hour
	now := t0.Add(1000 * day)
	mk := func(age time.Duration) Archive { return Archive{ID: "aaaaaaaaaaaa", At: now.Add(-age)} }
	all := []Archive{mk(89 * day), mk(83*day + time.Hour), mk(83 * day), mk(60 * day), mk(90 * day), mk(200 * day)}
	exp, soon := Due(all, 90, now)
	if len(exp) != 2 || len(soon) != 3 { // 90 and 200 days are due; 89 days, 83 days and an hour, and 83 days exactly (7 days left) are within the week
		t.Errorf("expired %d soon %d", len(exp), len(soon))
	}
	if e, s := Due(all, 0, now); e != nil || s != nil {
		t.Error("never must give nothing")
	}
	if e, _ := Due(all, 365, now); len(e) != 0 {
		t.Errorf("a year: %d expired", len(e))
	}
}

func TestSweepDeletesOnlyWhatIsDueAndKeepsTheRest(t *testing.T) {
	dir, a, _ := archived(t)
	res2 := exportFor(t, dir, wsA, t0.Add(100*24*time.Hour), "n.bundle", "NEW")
	e2 := entryOf(res2, wsA, "kindi")
	e2.At = t0.Add(100 * 24 * time.Hour)
	b, err := AppendArchive(dir, e2)
	if err != nil {
		t.Fatal(err)
	}
	now := t0.Add(120 * 24 * time.Hour)
	if n := Sweep(dir, now); n != 0 {
		t.Fatalf("with the default (never) %d went", n)
	}
	if err := WritePolicy(dir, 90); err != nil {
		t.Fatal(err)
	}
	if n := Sweep(dir, now); n != 1 {
		t.Fatalf("swept %d", n)
	}
	if _, ok := FindArchive(dir, a.ID); ok {
		t.Error("the old archive stays")
	}
	if _, ok := FindArchive(dir, b.ID); !ok {
		t.Error("the new archive went")
	}
	if _, err := os.Lstat(a.Dir(dir)); err == nil {
		t.Error("the old export is still on disk")
	}
	if n := Sweep(dir, now); n != 0 {
		t.Errorf("a second sweep %d", n)
	}
}
