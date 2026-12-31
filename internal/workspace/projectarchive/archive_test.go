package projectarchive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

// PROJECT-REMOVE (D230 (3)): the archive of a project's clone has the layout and the hygiene of a workspace's export, one folder further in, and is read back before it counts.

var tPrj = time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

func produceOf(stashes int, items ...string) func(emit func(wslife.Item) error) (int, error) {
	return func(emit func(wslife.Item) error) (int, error) {
		for i := 0; i+1 < len(items); i += 2 {
			if err := emit(wslife.Item{Name: items[i], Data: strings.NewReader(items[i+1])}); err != nil {
				return 0, err
			}
		}
		return stashes, nil
	}
}

func TestAProjectArchiveHasTheLayoutThePermissionsAndAManifestThatListsEveryFile(t *testing.T) {
	d := tmp(t)
	res, err := Export(context.Background(), d, "shyntr", produceOf(2, "repo.bundle", "BUNDLE", "worktree.diff", "", "untracked.tar", "TAR"), 1<<20, tPrj)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(d, "projects", "shyntr", "20261230T120000Z")
	if res.Dir != want || res.Stamp != "20261230T120000Z" || res.Files != 3 || res.Bytes != int64(len("BUNDLE")+len("TAR")) {
		t.Fatalf("%+v", res)
	}
	for _, p := range []string{filepath.Join(d, "projects"), filepath.Join(d, "projects", "shyntr"), res.Dir} {
		if fi, err := os.Lstat(p); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v %v", p, fi, err)
		}
	}
	for _, f := range []string{"repo.bundle", "worktree.diff", "untracked.tar", "manifest.json"} {
		if fi, err := os.Lstat(filepath.Join(res.Dir, f)); err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", f, fi, err)
		}
	}
	raw, _ := os.ReadFile(filepath.Join(res.Dir, "manifest.json"))
	var m struct {
		Project string
		Files   []struct {
			Name   string
			Size   int64
			Sha256 string
		}
		NotKept []struct {
			What  string
			Count *int
		} `json:"not_kept"`
	}
	if err := json.Unmarshal(raw, &m); err != nil || m.Project != "shyntr" || len(m.Files) != 3 || m.Files[0].Name != "repo.bundle" || m.Files[0].Sha256 != sum("BUNDLE") || m.Files[0].Size != 6 {
		t.Fatalf("manifest: %s %v", raw, err)
	}
	found := false
	for _, n := range m.NotKept {
		if n.What == "stashes_but_the_last" && n.Count != nil && *n.Count == 1 {
			found = true
		}
	}
	if !found {
		t.Errorf("the stash count is not in the manifest: %s", raw)
	}
	if h := sum(string(raw)); h != res.Manifest {
		t.Errorf("the receipt is not the manifest's hash")
	}
	if es, _ := os.ReadDir(filepath.Join(d, "projects", "shyntr")); len(es) != 1 {
		t.Errorf("a .partial stays: %v", es)
	}
}

func TestAProjectArchiveOverTheBoundOrWithABadItemOrASourceFailureLeavesNothing(t *testing.T) {
	big := strings.Repeat("x", 100)
	dup := func(emit func(wslife.Item) error) (int, error) {
		_ = emit(wslife.Item{Name: "a", Data: strings.NewReader("1")})
		return 0, emit(wslife.Item{Name: "a", Data: strings.NewReader("2")})
	}
	for name, c := range map[string]struct {
		produce func(emit func(wslife.Item) error) (int, error)
		max     int64
		over    bool
	}{
		"over the bound":   {produceOf(0, "repo.bundle", big), 50, true},
		"the manifest too": {produceOf(0, "repo.bundle", strings.Repeat("x", 40)), 41, true},
		"a path as a name": {produceOf(0, "../x", "1"), 1 << 20, false},
		"manifest.json":    {produceOf(0, "manifest.json", "1"), 1 << 20, false},
		"a repeated name":  {dup, 1 << 20, false},
		"a source error":   {func(func(wslife.Item) error) (int, error) { return 0, errors.New("git said /etc/shadow") }, 1 << 20, false},
	} {
		d := tmp(t)
		_, err := Export(context.Background(), d, "shyntr", c.produce, c.max, tPrj)
		if err == nil || errors.Is(err, wslife.ErrOverBound) != c.over || strings.Contains(err.Error(), "shadow") {
			t.Errorf("%s: %v", name, err)
		}
		if es, _ := os.ReadDir(filepath.Join(d, "projects", "shyntr")); len(es) != 0 {
			t.Errorf("%s: something stays: %v", name, es)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Export(ctx, tmp(t), "shyntr", produceOf(0), 1<<20, tPrj); err == nil {
		t.Error("a cancelled context")
	}
}

func TestAProjectArchiveRefusesABadNameADestinationNotTheBridgesAndTheSameSecondTwice(t *testing.T) {
	d := tmp(t)
	for _, n := range []string{"", "../x", "A", "a/b", ".hidden", strings.Repeat("a", 65)} {
		if _, err := Export(context.Background(), d, n, produceOf(0), 1<<20, tPrj); err == nil {
			t.Errorf("name %q", n)
		}
	}
	if _, err := Export(context.Background(), "relative/dir", "shyntr", produceOf(0), 1<<20, tPrj); err == nil {
		t.Error("a relative directory")
	}
	if _, err := Export(context.Background(), d, "shyntr", produceOf(0), 0, tPrj); err == nil {
		t.Error("no bound")
	}
	if _, err := Export(context.Background(), d, "shyntr", nil, 1<<20, tPrj); err == nil {
		t.Error("no producer")
	}
	if err := os.Chmod(d, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := Export(context.Background(), d, "shyntr", produceOf(0), 1<<20, tPrj); err == nil {
		t.Error("a directory the group and others can write")
	}
	os.Chmod(d, 0o755)
	if _, err := Export(context.Background(), d, "shyntr", produceOf(0), 1<<20, tPrj); err != nil {
		t.Fatal(err)
	}
	if _, err := Export(context.Background(), d, "shyntr", produceOf(0), 1<<20, tPrj); err == nil {
		t.Error("the same second twice overwrote an archive")
	}
	// a link where the projects folder should be is never followed
	d2 := tmp(t)
	other := t.TempDir()
	if err := os.Symlink(other, filepath.Join(d2, "projects")); err != nil {
		t.Fatal(err)
	}
	if _, err := Export(context.Background(), d2, "shyntr", produceOf(0, "a", "1"), 1<<20, tPrj); err == nil {
		t.Error("a link was followed")
	}
	if es, _ := os.ReadDir(other); len(es) != 0 {
		t.Errorf("something was written through a link: %v", es)
	}
}

func TestTheReadBackCatchesAFileThatDiffersFromTheManifestOrIsExtra(t *testing.T) {
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "a"), []byte("abc"), 0o600)
	os.WriteFile(filepath.Join(d, "manifest.json"), []byte("{}"), 0o600)
	ok := []fileEntry{{Name: "a", Size: 3, Sha256: sum("abc")}}
	if err := readBack(d, ok); err != nil {
		t.Fatalf("a good one: %v", err)
	}
	for name, f := range map[string][]fileEntry{
		"a wrong size":     {{Name: "a", Size: 4, Sha256: sum("abc")}},
		"a wrong hash":     {{Name: "a", Size: 3, Sha256: sum("abd")}},
		"a missing one":    {{Name: "b", Size: 3, Sha256: sum("abc")}},
		"an unlisted file": {},
	} {
		if err := readBack(d, f); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	os.Remove(filepath.Join(d, "a"))
	os.Symlink("/etc/hostname", filepath.Join(d, "a"))
	if err := readBack(d, ok); err == nil {
		t.Error("a link in place of the file")
	}
	var _ io.Reader
}

func tmp(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "pa")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	if err := os.Chmod(d, 0o755); err != nil {
		t.Fatal(err)
	}
	return d
}

func sum(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

// Every file is read back from the disk before the archive counts: a file that changes after it was written (a disk that lies, another process) fails it.
func TestAFileThatChangesAfterItWasWrittenFailsTheArchive(t *testing.T) {
	d := tmp(t)
	produce := func(emit func(wslife.Item) error) (int, error) {
		if err := emit(wslife.Item{Name: "repo.bundle", Data: strings.NewReader("BUNDLE")}); err != nil {
			return 0, err
		}
		parts, _ := filepath.Glob(filepath.Join(d, "projects", "shyntr", "*.partial", "repo.bundle"))
		if len(parts) != 1 {
			t.Fatalf("the partial file: %v", parts)
		}
		return 0, os.WriteFile(parts[0], []byte("BUNDLX"), 0o600)
	}
	if _, err := Export(context.Background(), d, "shyntr", produce, 1<<20, tPrj); err == nil {
		t.Fatal("an archive whose file changed counted")
	}
	if es, _ := os.ReadDir(filepath.Join(d, "projects", "shyntr")); len(es) != 0 {
		t.Errorf("something stays: %v", es)
	}
}
