//go:build unix

package claudecode

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Task #1099 item 2: a transcript written by a process that is NOT this Bridge (a Claude Code started in a terminal) is listed with its modification time,
// from an lstat alone (the resolution has no way to open a file), and the time is the one the other process left, to the second.
func TestAdmittedCarriesTheModificationTimeOfATranscriptAnotherProcessWrote(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	root := filepath.Join(base, "srv")
	proj := filepath.Join(root, "workers", "a")
	for _, d := range []string{filepath.Join(home, ".claude", "projects"), proj} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	nameDir := filepath.Join(home, ".claude", "projects", encode(proj))
	if err := os.MkdirAll(nameDir, 0o700); err != nil {
		t.Fatal(err)
	}
	tr := filepath.Join(nameDir, dUUID1+".jsonl")
	if err := os.WriteFile(tr, []byte(`{"type":"user","message":"not read by the Bridge"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	when := time.Date(2026, 12, 10, 21, 17, 5, 0, time.UTC)
	if err := os.Chtimes(tr, when, when); err != nil {
		t.Fatal(err)
	}
	d := &Discovery{FS: OSTree{}, Home: home, Roots: []string{root}}
	list, err := d.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Dir != proj || !list[0].MTime.UTC().Truncate(time.Second).Equal(when) {
		t.Fatalf("listed %+v, want the project with the transcript's modification time %v", list, when)
	}
	if got, err := d.Resolve(t.Context(), dUUID1); err != nil || !got.MTime.UTC().Truncate(time.Second).Equal(when) {
		t.Fatalf("resolved %+v %v", got, err)
	}
}
