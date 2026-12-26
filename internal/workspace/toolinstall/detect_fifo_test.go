//go:build unix

package toolinstall

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// R1939-B P3-6: a link that points INSIDE the repository is not read either, and a FIFO is never opened (opening one blocks): Detect answers at once with a note for each.
func TestDetectReadsNeitherAnInTreeLinkNorAFIFO(t *testing.T) {
	dir := repoWith(t, map[string]string{"package.json": `{"engines":{"node":"22"}}`})
	if err := os.Symlink("package.json", filepath.Join(dir, ".nvmrc")); err != nil { // in the tree, and it names a file that WOULD give a version
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, ".java-version"), 0o644); err != nil {
		t.Skip("no fifo here: " + err.Error())
	}
	type res struct {
		ws    []Want
		notes []Note
	}
	done := make(chan res, 1)
	go func() { ws, n := Detect(dir); done <- res{ws, n} }()
	select {
	case r := <-done:
		if wantsOf(r.ws) != "node=22@package.json" { // only the real file speaks
			t.Errorf("wants: %v", wantsOf(r.ws))
		}
		if len(r.notes) != 2 {
			t.Errorf("notes: %v", r.notes)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Detect blocked: a FIFO was opened")
	}
}
