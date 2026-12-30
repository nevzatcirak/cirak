//go:build linux

package docker

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// FIX-NO-REPO-REMOVE (task #2812), item 5: a workspace that was made and never cloned into is exported through the whole chain (the helper's own export code over its real work tree, the Bridge's
// real reader, the manifest) and verified again. The daemon is the fake; no Docker is touched. (The live Docker case is the desk's, on a host with Docker.)
func TestAWorkspaceNeverClonedIntoIsExportedAndVerifiedThroughTheWholeChain(t *testing.T) {
	if _, err := os.Stat("/usr/bin/git"); err != nil {
		if _, err := os.Stat("/bin/git"); err != nil {
			t.Skip("no git")
		}
	}
	r := stoppedExportRig(t)
	root := filepath.Join(r.p.cfg.StateDir, string(wsA))
	// the work tree of a workspace nobody cloned into: empty, as the maintainer's listing showed; the transcripts are kept as always
	if err := os.RemoveAll(filepath.Join(root, "work", "sub")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "claude", "x.txt"), []byte("not a transcript"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	r.d.Export = func(max string, ms []map[string]any) int {
		var scratch string
		for _, m := range ms {
			if m["Target"] == wsrun.ExportScratch {
				scratch, _ = m["Source"].(string)
			}
		}
		if err := os.MkdirAll(scratch, 0o700); err != nil {
			t.Error(err)
			return 1
		}
		old := syscall.Umask(0o22) // the helper sets the umask of its own process to 0; this process is the test's
		syscall.Umask(old)
		defer syscall.Umask(old)
		return wsrun.ExportTree(filepath.Join(root, "work"), scratch, 1<<20, wsrun.Options{Stderr: &stderr})
	}
	got, nk, err := exportAll(r, 1<<20)
	if err != nil {
		t.Fatalf("%v (%s)", err, stderr.String())
	}
	if nk.Layout != wslife.LayoutNoRepository || nk.Stashes != 0 {
		t.Errorf("%+v", nk)
	}
	if _, ok := got["work-files.tar"]; !ok {
		t.Errorf("items %v", got)
	}
	if _, ok := got["transcripts.tar"]; !ok {
		t.Errorf("items %v", got)
	}
	for _, n := range []string{"work.bundle", "working-tree.diff", "untracked.tar"} {
		if _, ok := got[n]; ok {
			t.Errorf("%s of a work tree with no repository", n)
		}
	}
	// and the same files, written by the Bridge's export and verified, give the word back
	s := &replaySource{items: got, nk: nk}
	res, err := wslife.Export(context.Background(), tmpArt(t), wsA, s, 1<<20, time.Date(2026, 12, 30, 20, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if v, err := wslife.Verify(res.Dir, res.Manifest); err != nil || v.Layout != wslife.LayoutNoRepository {
		t.Errorf("verify %+v %v", v, err)
	}
}

// replaySource gives the Bridge's export the items another export read, in a fixed order.
type replaySource struct {
	items map[string]string
	nk    wslife.NotKept
}

func (s *replaySource) Export(_ context.Context, _ workspace.ID, emit func(wslife.Item) error) (wslife.NotKept, error) {
	var names []string
	for n := range s.items {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if err := emit(wslife.Item{Name: n, Data: io.NopCloser(strings.NewReader(s.items[n]))}); err != nil {
			return wslife.NotKept{}, err
		}
	}
	return s.nk, nil
}
