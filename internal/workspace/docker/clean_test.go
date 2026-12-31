package docker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// cleanSeen is what the fake daemon's cleaner was asked: its word and its mounts (target -> source, ro).
type cleanSeen struct {
	words  []string
	mounts []map[string]string
}

func (c *cleanSeen) hook(code int) func(string, []map[string]any) int {
	return func(word string, ms []map[string]any) int {
		c.words = append(c.words, word)
		m := map[string]string{}
		for _, x := range ms {
			ro, _ := x["ReadOnly"].(bool)
			v, _ := x["Source"].(string)
			if ro {
				v += " ro"
			}
			m[x["Target"].(string)] = v
		}
		c.mounts = append(c.mounts, m)
		return code
	}
}

// stoppedCacheRig is a stopped workspace whose cache directory the Bridge pinned, with the Bridge's own clear failing once (a tool's 0755 directory inside it).
func stoppedCacheRig(t *testing.T) (*execRig, string) {
	t.Helper()
	r := newWorkRig(t, "work")
	if err := r.p.Stop(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	dir := CacheDir(r.p.cfg.StateDir, wsA)
	r.fs.files[dir] = FileInfo{Mode: os.ModeDir | 0o770, UID: r.p.cfg.BridgeUID}
	r.fs.clearErr, r.fs.clearOnce = os.ErrPermission, true
	return r, dir
}

func TestAClearTheBridgeCannotDoIsDoneByTheWorkspacesOwnUidThenFinished(t *testing.T) {
	r, dir := stoppedCacheRig(t)
	seen := &cleanSeen{}
	r.d.Clean = seen.hook(0)
	if err := r.p.ClearCache(context.Background(), wsA); err != nil {
		t.Fatalf("ClearCache with a cleaner that worked: %v", err)
	}
	if !reflect.DeepEqual(r.fs.cleared, []string{dir, dir}) {
		t.Fatalf("cleared %v: the Bridge's clear, the cleaner, the Bridge's clear again", r.fs.cleared)
	}
	if !reflect.DeepEqual(seen.words, []string{wsrun.CleanCache}) {
		t.Fatalf("the cleaner was asked %v", seen.words)
	}
	want := map[string]string{AppsMount: r.p.cfg.AppsDir + " ro", wsrun.CleanMount + "/cache": dir}
	if !reflect.DeepEqual(seen.mounts[0], want) {
		t.Fatalf("the cleaner mounted %v, want only the parts volume read-only and the cache", seen.mounts[0])
	}
	if _, ok := r.d.Containers[CleanerName(wsA)]; ok {
		t.Error("the cleaner was left behind")
	}
}

func TestABridgeClearThatWorksMakesNoCleaner(t *testing.T) {
	r, _ := stoppedCacheRig(t)
	r.fs.clearErr = nil
	seen := &cleanSeen{}
	r.d.Clean = seen.hook(0)
	if err := r.p.ClearCache(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if len(seen.words) != 0 {
		t.Fatalf("a cleaner ran although the Bridge's own clear worked: %v", seen.words)
	}
}

func TestACleanerThatFailsIsStorageAndTheBridgeDoesNotClearAgain(t *testing.T) {
	r, dir := stoppedCacheRig(t)
	r.d.Clean = (&cleanSeen{}).hook(1)
	wantErr(t, r.p.ClearCache(context.Background(), wsA), workspace.CodeUpstream, workspace.ReasonStorage)
	if !reflect.DeepEqual(r.fs.cleared, []string{dir}) {
		t.Fatalf("cleared %v", r.fs.cleared)
	}
	if _, ok := r.d.Containers[CleanerName(wsA)]; ok {
		t.Error("the failed cleaner was left behind")
	}
}

func TestAnOldWrapperWithoutCleanSaysSo(t *testing.T) {
	r, _ := stoppedCacheRig(t)
	r.d.OldWrapper = true
	wantErr(t, r.p.ClearCache(context.Background(), wsA), workspace.CodeUpstream, workspace.ReasonWrapperOld)
}

func TestACleanerThatDoesNotEndIsStoppedAtItsBoundAndRemoved(t *testing.T) {
	r, _ := stoppedCacheRig(t)
	r.p.cfg.CleanTimeout, r.p.cfg.CleanPoll = 150*time.Millisecond, 10*time.Millisecond
	r.d.Clean = (&cleanSeen{}).hook(-1)
	start := time.Now()
	wantErr(t, r.p.ClearCache(context.Background(), wsA), workspace.CodeUpstream, workspace.ReasonStorage)
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("the bound was not kept: %v", d)
	}
	if _, ok := r.d.Containers[CleanerName(wsA)]; ok {
		t.Error("the cleaner that did not end was left behind")
	}
}

func TestALeftoverCleanerIsReplacedButAContainerOfThatNameThatIsNotOneIsRefused(t *testing.T) {
	r, _ := stoppedCacheRig(t)
	// a leftover of this Bridge's cleaner of this workspace: removed, then the clean runs
	ctx := context.Background()
	body := BuildCleanBody(wsA, r.p.cfg.BridgeID, r.p.cfg.StateDir, "img", "1000", r.p.cfg.AppsDir, "cache", nil)
	if err := r.p.eng.CreateContainer(ctx, CleanerName(wsA), body); err != nil {
		t.Fatal(err)
	}
	seen := &cleanSeen{}
	r.d.Clean = seen.hook(0)
	if err := r.p.ClearCache(ctx, wsA); err != nil || len(seen.words) != 1 {
		t.Fatalf("a leftover cleaner: %v %v", err, seen.words)
	}
	// a container of that name that is not this Bridge's cleaner: refused and kept
	r.fs.clearErr, r.fs.clearOnce = os.ErrPermission, true
	body.Labels["cirak.bridge"] = "another"
	if err := r.p.eng.CreateContainer(ctx, CleanerName(wsA), body); err != nil {
		t.Fatal(err)
	}
	wantErr(t, r.p.ClearCache(ctx, wsA), workspace.CodeForbidden, workspace.ReasonOwnership)
	if _, ok := r.d.Containers[CleanerName(wsA)]; !ok {
		t.Error("a container that is not this Bridge's cleaner was removed")
	}
}

// the cleaner's body: the workspace's image and user, its one command, no network, no environment, no capability, read-only root, no new privileges, small limits, and the
// directories to empty as the only writable mounts
func TestTheCleanerBodyHasNothingButItsCommandAndTheDirectoriesToEmpty(t *testing.T) {
	b := BuildCleanBody(wsA, "b1", "/state", "img:1", "1000:1000", "/apps", "all", []string{"work", "cache"})
	if b.Image != "img:1" || b.User != "1000:1000" || !reflect.DeepEqual(b.Cmd, []string{WrapperPath, "clean", "all"}) || len(b.Env) != 0 {
		t.Fatalf("image %q user %q cmd %v env %v", b.Image, b.User, b.Cmd, b.Env)
	}
	if b.Entrypoint == nil || len(*b.Entrypoint) != 0 {
		t.Fatalf("the image's entrypoint is not cleared: %v", b.Entrypoint)
	}
	h := b.HostConfig
	if h.NetworkMode != "none" || !reflect.DeepEqual(h.CapDrop, []string{"ALL"}) || !h.ReadonlyRootfs || !reflect.DeepEqual(h.SecurityOpt, []string{"no-new-privileges"}) ||
		h.PidsLimit <= 0 || h.Memory <= 0 || h.NanoCpus <= 0 || h.RestartPolicy.Name != "no" {
		t.Fatalf("host config %+v", h)
	}
	if b.Labels["cirak.role"] != "clean" || b.Labels["cirak.workspace"] != string(wsA) || b.Labels["cirak.bridge"] != "b1" {
		t.Fatalf("labels %v", b.Labels)
	}
	var got []string
	for _, m := range h.Mounts {
		got = append(got, m.Type+" "+m.Source+" "+m.Target+" "+map[bool]string{true: "ro", false: "rw"}[m.ReadOnly])
	}
	want := []string{"bind /apps " + AppsMount + " ro", "bind /state/" + string(wsA) + "/work /clean/work rw", "bind /state/" + string(wsA) + "/cache /clean/cache rw"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mounts %v, want %v", got, want)
	}
	for _, m := range got {
		if strings.Contains(m, "secret") || strings.Contains(m, "profile") || strings.Contains(m, "claude.json") {
			t.Errorf("a mount that is not a directory to empty: %s", m)
		}
	}
}

func TestNoPartsVolumeOrNothingToEmptyMakesNoCleaner(t *testing.T) {
	r, _ := stoppedCacheRig(t)
	seen := &cleanSeen{}
	r.d.Clean = seen.hook(0)
	wantErr(t, r.p.runCleaner(context.Background(), wsA, "all", nil), workspace.CodeUpstream, workspace.ReasonStorage)
	r.p.cfg.AppsDir = ""
	wantErr(t, r.p.ClearCache(context.Background(), wsA), workspace.CodeUpstream, workspace.ReasonStorage)
	if len(seen.words) != 0 {
		t.Fatalf("a cleaner ran: %v", seen.words)
	}
}

// delete: only when the Bridge's own removal failed, the workspace's uid empties every directory its container wrote that the Bridge pinned, then the Bridge removes the rest
func TestADeleteTheBridgeCannotFinishIsFinishedByTheWorkspacesOwnUid(t *testing.T) {
	d := newDelRig(t, true, 0)
	d.p.cfg.AppsDir = "/srv/cirak-apps" // the parts volume is set after the create (its checks are Create's, not the cleaner's)
	seen := &cleanSeen{}
	d.d.Clean = seen.hook(0)
	d.fs.removeErr, d.fs.removeOnce = os.ErrPermission, true
	if err := d.p.Delete(context.Background(), wsA, d.rcpt); err != nil {
		t.Fatalf("delete with a cleaner that worked: %v", err)
	}
	dir := filepath.Join(d.p.cfg.StateDir, string(wsA))
	if !reflect.DeepEqual(d.fs.removed, []string{dir, dir}) {
		t.Fatalf("removed %v", d.fs.removed)
	}
	if !reflect.DeepEqual(seen.words, []string{wsrun.CleanAll}) || len(seen.mounts) != 1 {
		t.Fatalf("the cleaner was asked %v", seen.words)
	}
	var targets []string
	for tg, src := range seen.mounts[0] {
		if tg == AppsMount {
			continue
		}
		name := strings.TrimPrefix(tg, wsrun.CleanMount+"/")
		if src != filepath.Join(dir, name) || !slices.Contains(workDirs, name) {
			t.Errorf("the cleaner mounted %s at %s", src, tg)
		}
		targets = append(targets, name)
	}
	if len(targets) == 0 {
		t.Fatal("the cleaner had nothing to empty")
	}
	if d.st.recs[wsA].Status != workspace.StatusDeleted {
		t.Fatalf("record %s", d.st.recs[wsA].Status)
	}
	if _, ok := d.d.Containers[CleanerName(wsA)]; ok {
		t.Error("the cleaner was left behind")
	}
}

func TestADeleteWhoseCleanerFailsStaysDormantAndCanBeRepeated(t *testing.T) {
	d := newDelRig(t, true, 0)
	d.p.cfg.AppsDir = "/srv/cirak-apps" // the parts volume is set after the create (its checks are Create's, not the cleaner's)
	d.d.Clean = (&cleanSeen{}).hook(1)
	d.fs.removeErr, d.fs.removeOnce = os.ErrPermission, true
	wantErr(t, d.p.Delete(context.Background(), wsA, d.rcpt), workspace.CodeUpstream, workspace.ReasonStorage)
	if len(d.fs.removed) != 1 || d.st.recs[wsA].Status != workspace.StatusDormant {
		t.Fatalf("removed %v record %s", d.fs.removed, d.st.recs[wsA].Status)
	}
	d.d.Clean = nil
	if err := d.p.Delete(context.Background(), wsA, d.rcpt); err != nil {
		t.Fatalf("the repeat: %v", err)
	}
}

func TestADeleteTheBridgeFinishesItselfMakesNoCleaner(t *testing.T) {
	d := newDelRig(t, true, 0)
	d.p.cfg.AppsDir = "/srv/cirak-apps" // the parts volume is set after the create (its checks are Create's, not the cleaner's)
	seen := &cleanSeen{}
	d.d.Clean = seen.hook(0)
	if err := d.p.Delete(context.Background(), wsA, d.rcpt); err != nil {
		t.Fatal(err)
	}
	if len(seen.words) != 0 {
		t.Fatalf("a cleaner ran: %v", seen.words)
	}
}

// only a real directory of the Bridge's own is ever mounted into a cleaner: a link or another owner's directory at one of the names is left out
func TestTheCleanerMountsOnlyThePinnedDirectories(t *testing.T) {
	d := newDelRig(t, true, 0)
	d.p.cfg.AppsDir = "/srv/cirak-apps" // the parts volume is set after the create (its checks are Create's, not the cleaner's)
	base := filepath.Join(d.p.cfg.StateDir, string(wsA))
	d.fs.files[filepath.Join(base, "work")] = FileInfo{Mode: os.ModeSymlink | 0o777, UID: d.p.cfg.BridgeUID}
	d.fs.files[filepath.Join(base, "claude")] = FileInfo{Mode: os.ModeDir | 0o770, UID: d.p.cfg.BridgeUID + 7}
	d.fs.files[filepath.Join(base, "cache")] = FileInfo{Mode: os.ModeDir | 0o770, UID: d.p.cfg.BridgeUID}
	got := d.p.cleanDirs(wsA, workDirs)
	if slices.Contains(got, "work") || slices.Contains(got, "claude") || !slices.Contains(got, "cache") {
		t.Fatalf("cleanDirs = %v", got)
	}
}

// R1895-B P3-1: the walk of a cache is bounded by its entries and by the caller's context; a cache too big to count refuses the start as full
func TestTheCacheWalkIsBoundedByEntriesAndContext(t *testing.T) {
	ts, ok := OSFS().(TreeSizer)
	if !ok {
		t.Skip("no tree total on this platform")
	}
	dir := t.TempDir()
	for i := 0; i < 50; i++ {
		if err := os.WriteFile(filepath.Join(dir, "f"+strconv.Itoa(i)), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := maxTreeEntries
	t.Cleanup(func() { maxTreeEntries = old })
	maxTreeEntries = 10
	if n, err := ts.TreeBytes(context.Background(), dir, 1<<30); !errors.Is(err, ErrTreeTooLarge) || n > 10 {
		t.Fatalf("a walk past its bound = %d %v", n, err)
	}
	maxTreeEntries = 100
	if n, err := ts.TreeBytes(context.Background(), dir, 1<<30); err != nil || n != 50 {
		t.Fatalf("a walk inside its bound = %d %v", n, err)
	}
	for i := 50; i < 2100; i++ { // the context is looked at every 1024 entries
		if err := os.WriteFile(filepath.Join(dir, "f"+strconv.Itoa(i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	maxTreeEntries = 1 << 20
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ts.TreeBytes(ctx, dir, 1<<30); !errors.Is(err, context.Canceled) {
		t.Fatalf("a walk whose context is done = %v", err)
	}
}

func TestACacheTooBigToCountRefusesTheStartAsFull(t *testing.T) {
	r := newWorkRig(t, "work")
	ctx := context.Background()
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	r.fs.treeErr = ErrTreeTooLarge // the sum so far is small: only the count says
	wantErr(t, r.p.Start(ctx, wsA), workspace.CodeUpstream, workspace.ReasonCacheFull)
	r.fs.treeErr = errors.New("unreadable")
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatalf("an unreadable tree below the limit: %v", err)
	}
}

// WS-CLEAN-2 (review #1921 P3-1): the cleaner's removal is armed only once its create succeeded. A create that fails (a container of that name made by someone else between the look
// for a leftover and the create, or any daemon error) sends no stop and no delete of that name: what this call did not make, it never removes.
func TestACleanerWhoseCreateFailedIsNeverStoppedOrDeleted(t *testing.T) {
	r, _ := stoppedCacheRig(t)
	r.d.Clean = (&cleanSeen{}).hook(0)
	r.d.FailOn = "POST /containers/create"
	before := len(r.d.Reqs)
	if err := r.p.ClearCache(context.Background(), wsA); err == nil {
		t.Fatal("a clear whose cleaner could not be made succeeded")
	}
	for _, q := range r.d.Reqs[before:] {
		if strings.Contains(q.Path, "/containers/"+CleanerName(wsA)) && (strings.HasSuffix(q.Path, "/stop") || q.Method == "DELETE") {
			t.Errorf("a cleaner this call never made was asked away: %s %s", q.Method, q.Path)
		}
	}
}

// FIX-OLD-REMOVE (#2760): a workspace made before the download cache has no `cache` directory; its delete, also the part the workspace's own uid finishes, goes to the end and the record.
func TestTheDeleteOfAWorkspaceMadeBeforeTheCacheGoesToTheEndAndTheCleanerIsNotAskedForIt(t *testing.T) {
	for _, bridgeFails := range []bool{false, true} {
		d := newDelRig(t, true, 0)
		d.p.cfg.AppsDir = "/srv/cirak-apps"
		dir := filepath.Join(d.p.cfg.StateDir, string(wsA))
		delete(d.fs.files, filepath.Join(dir, CacheDirName))
		seen := &cleanSeen{}
		d.d.Clean = seen.hook(0)
		if bridgeFails {
			d.fs.removeErr, d.fs.removeOnce = os.ErrPermission, true
		}
		if err := d.p.Delete(context.Background(), wsA, d.rcpt); err != nil {
			t.Fatalf("bridge fails %v: %v", bridgeFails, err)
		}
		if d.st.recs[wsA].Status != workspace.StatusDeleted {
			t.Errorf("bridge fails %v: record %s", bridgeFails, d.st.recs[wsA].Status)
		}
		for _, m := range seen.mounts {
			for tg := range m {
				if strings.HasSuffix(tg, "/"+CacheDirName) {
					t.Errorf("the cleaner was given the cache that is not there: %s", tg)
				}
			}
		}
	}
}
