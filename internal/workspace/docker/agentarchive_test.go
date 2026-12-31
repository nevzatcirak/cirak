package docker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// AGENT-ARCHIVE (ADR-022 A2 6, task #2264): the provider's part of the archive of one agent.

func agentReason(err error) string {
	var we *workspace.Error
	if errors.As(err, &we) {
		return we.Reason
	}
	if err != nil {
		return "other: " + err.Error()
	}
	return ""
}

// The mark: refused while a run of the agent holds a slot, never by a neighbour's run; while it is held no run starts in the agent's directory, a neighbour's still does.
func TestTheAgentsMarkIsRefusedUnderItsRunAndKeepsItsRunsOutUntilTheEnd(t *testing.T) {
	r := stoppedExportRig(t)
	ctx := context.Background()
	if ok, _ := r.p.runAcquire(wsA, 4, "/work/a1/sub"); !ok {
		t.Fatal("no slot")
	}
	if _, err := r.p.BeginAgentArchive(ctx, wsA, "a1"); agentReason(err) != workspace.ReasonAgentRunning {
		t.Fatalf("under the agent's own run: %v", err)
	}
	r.p.runRelease(wsA, "/work/a1/sub")
	if ok, _ := r.p.runAcquire(wsA, 4, "/work/a2"); !ok {
		t.Fatal("no slot")
	}
	end, err := r.p.BeginAgentArchive(ctx, wsA, "a1")
	if err != nil {
		t.Fatalf("a neighbour's run refused the mark: %v", err)
	}
	if _, err := r.p.BeginAgentArchive(ctx, wsA, "a1"); agentReason(err) != workspace.ReasonBusy {
		t.Errorf("a second archive of the agent: %v", err)
	}
	if _, err := r.p.BeginAgentArchive(ctx, wsA, "a3"); agentReason(err) != workspace.ReasonBusy {
		t.Errorf("a second archive in the workspace: %v", err)
	}
	for _, wd := range []string{"/work/a1", "/work/a1/sub"} {
		if ok, archiving := r.p.runAcquire(wsA, 4, wd); ok || !archiving {
			t.Errorf("%s: a run started in the directory of an agent being archived (%v %v)", wd, ok, archiving)
		}
	}
	if ok, archiving := r.p.runAcquire(wsA, 4, "/work/a10"); !ok || archiving {
		t.Error("a neighbour whose name only shares a prefix was kept out")
	}
	r.p.runRelease(wsA, "/work/a10")
	end()
	if ok, _ := r.p.runAcquire(wsA, 4, "/work/a1"); !ok {
		t.Error("the mark outlived its end")
	}
	if _, err := r.p.BeginAgentArchive(ctx, wsA, "A1"); agentReason(err) != workspace.ReasonAgentName {
		t.Errorf("a name of another shape: %v", err)
	}
	endRm, err := r.p.BeginRemoval(ctx, wsA)
	if err != nil {
		t.Fatal(err)
	}
	defer endRm()
	if _, err := r.p.BeginAgentArchive(ctx, wsA, "a3"); agentReason(err) != workspace.ReasonBusy {
		t.Errorf("during the workspace's removal: %v", err)
	}
}

// The export of one agent runs while the workspace runs: the closed helper, the work tree read-only, the command naming the one agent; only the mark's holder may ask it.
func TestTheExportOfOneAgentRunsInTheStoppedWorkspaceAndNeedsTheMark(t *testing.T) {
	r := stoppedExportRig(t)
	ctx := context.Background()
	var args []string
	var mounts map[string]string
	r.d.ExportAgent = func(a []string, ms []map[string]any) int {
		args = a
		mounts = map[string]string{}
		for _, x := range ms {
			v, _ := x["Source"].(string)
			if ro, _ := x["ReadOnly"].(bool); ro {
				v += " ro"
			}
			mounts[x["Target"].(string)] = v
		}
		return 0
	}
	var asked []string
	r.p.readExport = fakeRead(map[string]string{"working-tree.diff": "D"}, 1, &asked)
	src := r.p.AgentSource("a1", 4242)
	emit := func(wslife.Item) error { return nil }
	if _, err := src.Export(ctx, wsA, emit); agentReason(err) != workspace.ReasonBusy || args != nil {
		t.Fatalf("an export without the mark: %v, the helper was asked %v", err, args)
	}
	end, err := r.p.BeginAgentArchive(ctx, wsA, "a1")
	if err != nil {
		t.Fatal(err)
	}
	defer end()
	nk, err := src.Export(ctx, wsA, emit)
	if err != nil || nk.Stashes != 1 {
		t.Fatalf("%v %+v", err, nk)
	}
	root := filepath.Join(r.p.cfg.StateDir, string(wsA))
	if !reflect.DeepEqual(args, []string{"4242", "a1"}) || mounts[wsrun.ExportWork] != root+"/work ro" || len(mounts) != 3 {
		t.Errorf("args %v mounts %v", args, mounts)
	}
	b := BuildAgentExportBody(wsA, "br", "/s", "img", "1000:1000", "/apps", "a1", 9)
	if hc := b.HostConfig; hc.NetworkMode != "none" || !hc.ReadonlyRootfs || len(b.Env) != 0 || b.Labels["cirak.role"] != "export" {
		t.Errorf("the helper is not the closed export container: %+v", b)
	}
	for code, want := range map[int]string{wsrun.ExitAgentNested: workspace.ReasonAgentNested, wsrun.ExitBundleNoRepo: workspace.ReasonAgentUnknown, wsrun.ExitBundleLayoutOne: workspace.ReasonAgentLayout, wsrun.ExitExportGitIgnoresOverrides: workspace.ReasonExportUnverified, 125: workspace.ReasonWrapperOld, 1: workspace.ReasonStorage} {
		c := code
		r.d.ExportAgent = func([]string, []map[string]any) int { return c }
		if _, err := src.Export(ctx, wsA, emit); agentReason(err) != want {
			t.Errorf("exit %d: %v, want %s", code, err, want)
		}
	}
	r.d.ExportAgent = func([]string, []map[string]any) int { return wsrun.ExitExportOverBound }
	if _, err := src.Export(ctx, wsA, emit); !errors.Is(err, wslife.ErrOverBound) {
		t.Errorf("over the bound: %v", err)
	}
	if _, ok := r.d.Containers[ExporterName(wsA)]; ok {
		t.Error("the helper was left behind")
	}
}

type agentRemoveRig struct {
	*execRig
	art   string
	root  string
	exp   wslife.ExportResult
	end   func()
	again string
}

// newAgentRemoveRig: a running layout-2 workspace with the agents a1 and a2 (the Bridge's own directories), the mark of a1 held, and a real export of a1 with stashes stashes.
func newAgentRemoveRig(t *testing.T, stashes int, items map[string]string) *agentRemoveRig {
	t.Helper()
	art := tmpArt(t)
	r := newExecRig(t, func(c *Config) {
		c.Templates = workTemplates(t, "work")
		c.Egress = &EgressConfig{ProxyImage: proxyImage}
		c.Delete = &DeleteConfig{ArtifactDir: art}
		c.Now = func() time.Time { return agentExportAt.Add(5 * time.Minute) }
	})
	if err := r.p.Stop(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(r.p.cfg.StateDir, string(wsA))
	own := FileInfo{Mode: os.ModeDir | 0o700, UID: r.p.cfg.BridgeUID}
	for _, d := range []string{root, root + "/work", root + "/work/a1", root + "/work/a1/src", root + "/work/a2"} {
		r.fs.files[d] = own
	}
	if items == nil {
		items = map[string]string{"a1.working-tree.diff": "D", "a1.work.bundle": "B", "a1.untracked.tar": "U", "a1.refs": "R", "transcripts.tar": "T"}
	}
	var order []string
	for _, n := range []string{"a1.work.bundle", "a1.working-tree.diff", "a1.untracked.tar", "a1.refs", "a2.working-tree.diff", "transcripts.tar"} {
		if _, ok := items[n]; ok {
			order = append(order, n)
		}
	}
	exp, err := wslife.Export(context.Background(), art, wsA, &exportSource{items: items, order: order, stashes: stashes}, 1<<20, agentExportAt)
	if err != nil {
		t.Fatal(err)
	}
	// what the helper writes again just before the removal: the same as the export unless a test changes it
	again := t.TempDir()
	for n, v := range map[string]string{"a1.working-tree.diff": "D", "a1.untracked.tar": "U", "a1.refs": "R", "a1.work.bundle": "B2", wsrun.ExportStashes: strconv.Itoa(stashes) + "\n", wsrun.ExportRepos: "a1\n"} {
		if err := os.WriteFile(filepath.Join(again, n), []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r.p.recheckDir = again
	end, err := r.p.BeginAgentArchive(context.Background(), wsA, "a1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(end)
	return &agentRemoveRig{execRig: r, art: art, root: root, exp: exp, end: end, again: again}
}

var agentExportAt = time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)

func (g *agentRemoveRig) remove() error {
	return g.p.RemoveAgent(context.Background(), wsA, "a1", g.exp.Stamp, g.exp.Manifest, 1<<20)
}

// changeAgain makes what the helper writes again differ from the export: the work changed after it.
func (g *agentRemoveRig) changeAgain(name, v string) {
	if err := os.WriteFile(filepath.Join(g.again, name), []byte(v), 0o600); err != nil {
		panic(err)
	}
}

// The removal takes work/<agent> alone, against its verified export; the workspace, work/ and the neighbour stay, and so does the container.
func TestTheRemovalOfAnAgentTakesItsDirectoryAloneAfterItsExport(t *testing.T) {
	g := newAgentRemoveRig(t, 0, nil)
	if err := g.remove(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(g.removedNow(), []string{g.root + "/work/a1"}) {
		t.Errorf("removed %v", g.removedNow())
	}
	if _, ok := g.fs.files[g.root+"/work/a2"]; !ok {
		t.Error("the neighbour went too")
	}
	if st, _ := g.p.Status(context.Background(), wsA); st != workspace.StatusStopped {
		t.Errorf("the workspace is %s", st)
	}
	if _, err := wslife.Verify(g.exp.Dir, g.exp.Manifest); err != nil {
		t.Errorf("the export was touched: %v", err)
	}
	if err := g.remove(); err != nil || len(g.removedNow()) != 1 {
		t.Errorf("an agent already gone: %v, removed %v", err, g.removedNow())
	}
}

// Work not yet exported is never lost: every refusal removes nothing.
func TestTheRemovalOfAnAgentRefusesAndRemovesNothing(t *testing.T) {
	cases := map[string]struct {
		stashes int
		items   map[string]string
		mod     func(g *agentRemoveRig)
		want    string
	}{
		"a stash":                     {stashes: 1, want: workspace.ReasonStashes},
		"a commit after the export":   {mod: func(g *agentRemoveRig) { g.changeAgain("a1.refs", "R2") }, want: workspace.ReasonAgentChanged},
		"a change after the export":   {mod: func(g *agentRemoveRig) { g.changeAgain("a1.working-tree.diff", "D2") }, want: workspace.ReasonAgentChanged},
		"a new file after the export": {mod: func(g *agentRemoveRig) { g.changeAgain("a1.untracked.tar", "U2") }, want: workspace.ReasonAgentChanged},
		"a stash after the export":    {mod: func(g *agentRemoveRig) { g.changeAgain(wsrun.ExportStashes, "1\n") }, want: workspace.ReasonAgentChanged},
		"the refs are gone":           {mod: func(g *agentRemoveRig) { _ = os.Remove(filepath.Join(g.again, "a1.refs")) }, want: workspace.ReasonAgentChanged},
		"the tree grew past the bound": {mod: func(g *agentRemoveRig) {
			g.d.ExportAgent = func([]string, []map[string]any) int { return wsrun.ExitExportOverBound }
		}, want: workspace.ReasonAgentChanged},
		"an export without refs":    {items: map[string]string{"a1.working-tree.diff": "D", "a1.untracked.tar": "U"}, want: workspace.ReasonAgentChanged},
		"an old export":             {mod: func(g *agentRemoveRig) { g.p.cfg.Now = func() time.Time { return agentExportAt.Add(31 * time.Minute) } }, want: workspace.ReasonReceipt},
		"an export from the future": {mod: func(g *agentRemoveRig) { g.p.cfg.Now = func() time.Time { return agentExportAt.Add(-2 * time.Minute) } }, want: workspace.ReasonReceipt},
		"the workspace runs": {mod: func(g *agentRemoveRig) {
			g.d.Mu.Lock()
			g.d.Containers[ContainerName(wsA)].State = "running"
			g.d.Mu.Unlock()
		}, want: workspace.ReasonNotStopped},
		"no door": {mod: func(g *agentRemoveRig) { g.p.rm.mu.Lock(); delete(g.p.rm.archives, wsA); g.p.rm.mu.Unlock() }, want: workspace.ReasonBusy},
		"the export changed": {mod: func(g *agentRemoveRig) {
			_ = os.WriteFile(filepath.Join(g.exp.Dir, "a1.working-tree.diff"), []byte("X"), 0o600)
		}, want: workspace.ReasonExportUnverified},
		"another agent's export": {items: map[string]string{"a2.working-tree.diff": "D"}, want: workspace.ReasonExportUnverified},
		"no mark":                {mod: func(g *agentRemoveRig) { g.end() }, want: workspace.ReasonBusy},
		"a run of the agent": {mod: func(g *agentRemoveRig) {
			g.p.runMu.Lock()
			g.p.runN[wsA] = append(g.p.runN[wsA], "/work/a1")
			g.p.runMu.Unlock()
		}, want: workspace.ReasonAgentRunning},
		"layout 1": {mod: func(g *agentRemoveRig) {
			g.fs.files[g.root+"/work/.git"] = FileInfo{Mode: os.ModeDir | 0o700, UID: g.p.cfg.BridgeUID}
		}, want: workspace.ReasonAgentLayout},
		"the agent's directory is a link": {mod: func(g *agentRemoveRig) {
			g.fs.files[g.root+"/work/a1"] = FileInfo{Mode: os.ModeSymlink | 0o777, UID: g.p.cfg.BridgeUID}
		}, want: workspace.ReasonOwnership},
		"the agent's directory is not the Bridge's": {mod: func(g *agentRemoveRig) { g.fs.files[g.root+"/work/a1"] = FileInfo{Mode: os.ModeDir | 0o700, UID: 4242} }, want: workspace.ReasonOwnership},
		"work is a link": {mod: func(g *agentRemoveRig) {
			g.fs.files[g.root+"/work"] = FileInfo{Mode: os.ModeSymlink | 0o777, UID: g.p.cfg.BridgeUID}
		}, want: workspace.ReasonOwnership},
		"delete is off": {mod: func(g *agentRemoveRig) { g.p.cfg.Delete = nil }, want: workspace.ReasonDeleteOff},
		"a dormant workspace": {mod: func(g *agentRemoveRig) {
			rec := g.st.recs[wsA]
			rec.Status = workspace.StatusDormant
			g.st.recs[wsA] = rec
		}, want: workspace.ReasonBusy},
	}
	for name, c := range cases {
		g := newAgentRemoveRig(t, c.stashes, c.items)
		if g.p.runN == nil {
			g.p.runN = map[workspace.ID][]string{}
		}
		if c.mod != nil {
			c.mod(g)
		}
		if err := g.remove(); agentReason(err) != c.want {
			t.Errorf("%s: %v, want %s", name, err, c.want)
		}
		if len(g.removedNow()) != 0 {
			t.Errorf("%s: removed %v", name, g.removedNow())
		}
	}
	g := newAgentRemoveRig(t, 0, nil)
	if err := g.p.RemoveAgent(context.Background(), wsA, "a1", "x", g.exp.Manifest, 1<<20); agentReason(err) != workspace.ReasonReceipt || len(g.removedNow()) != 0 {
		t.Errorf("a receipt of another shape: %v", err)
	}
}

// What the Bridge's uid cannot remove is emptied by a cleaner that mounts the whole work directory and is told the agent's name (FIX-2530: never work/<agent> as a mount source, which a link an
// agent planted could lead into another workspace's part of a volume; the cleaner empties only the named directory and keeps the neighbours), then removed.
func TestAnAgentsDirectoryTheBridgeCannotRemoveIsEmptiedByACleanerOfItsOwn(t *testing.T) {
	g := newAgentRemoveRig(t, 0, nil)
	g.fs.removeErr, g.fs.removeOnce, g.fs.removeErrAt = errors.New("permission denied"), true, g.root+"/work/a1"
	var mounts []string
	g.d.Clean = func(word string, ms []map[string]any) int {
		for _, m := range ms {
			mounts = append(mounts, m["Target"].(string)+"="+m["Source"].(string))
		}
		if word != wsrun.CleanAgent {
			t.Errorf("word %q", word)
		}
		return 0
	}
	if err := g.remove(); err != nil {
		t.Fatal(err)
	}
	want := []string{AppsMount + "=" + g.p.cfg.AppsDir, wsrun.CleanMount + "/work=" + g.root + "/work"}
	if !reflect.DeepEqual(mounts, want) {
		t.Errorf("the cleaner mounted %v, want %v", mounts, want)
	}
	if !reflect.DeepEqual(g.removedNow(), []string{g.root + "/work/a1", g.root + "/work/a1"}) {
		t.Errorf("removed %v", g.removedNow())
	}
	g2 := newAgentRemoveRig(t, 0, nil)
	g2.fs.removeErr, g2.fs.removeOnce, g2.fs.removeErrAt = errors.New("permission denied"), true, g2.root+"/work/a1" // a second removal would succeed: only the cleaner's answer stops it
	g2.d.Clean = func(string, []map[string]any) int { return 1 }
	if err := g2.remove(); agentReason(err) != workspace.ReasonStorage || strings.Contains(err.Error(), g2.root) || len(g2.removedNow()) != 1 {
		t.Errorf("a cleaner that left something: %v, removed %v", err, g2.removedNow())
	}
}

// A run in the directory of an agent being archived is refused with its closed word before any exec, and holds no slot; a neighbour's run starts.
func TestARunOfAnAgentBeingArchivedIsRefusedBeforeAnyExec(t *testing.T) {
	r := newRunsRig(t, 4)
	sp := r.spawner(t)
	if _, err := r.p.BeginAgentArchive(context.Background(), wsA, "sub"); agentReason(err) != workspace.ReasonNotStopped {
		t.Fatalf("an archive in a running workspace: %v", err)
	}
	if ok, _ := r.p.runAcquire(wsA, 4, "/work/sub"); !ok {
		t.Fatal("a refused archive left its mark")
	}
	r.p.runRelease(wsA, "/work/sub")
	r.p.runMu.Lock() // the agent's run mark alone (an archive holds it only in a stopped workspace; this pins the spawner's own refusal)
	r.p.archiving = map[workspace.ID]map[string]bool{wsA: {"/work/sub": true}}
	r.p.runMu.Unlock()
	end := func() { r.p.runMu.Lock(); r.p.archiving = nil; r.p.runMu.Unlock() }
	before := len(r.execBodies())
	s := r.spec()
	s.Dir = filepath.Join(r.dir, string(wsA), "work", "sub")
	_, err := sp.Start(s)
	var sr runner.StartRefusal
	if err == nil || !asRefusal(err, &sr) || sr.StartRefusedWord() != workspace.ReasonAgentArchiving {
		t.Fatalf("a run of the agent being archived: %v", err)
	}
	if n := len(r.execBodies()); n != before || r.p.RunsOf(wsA) != 0 {
		t.Errorf("the refused run made an exec or holds a slot (%d -> %d, %d slots)", before, n, r.p.RunsOf(wsA))
	}
	c := startHeld(t, r, sp, "sub2")
	finish(t, c)
	end()
	c = startHeld(t, r, sp, "sub")
	finish(t, c)
}

// FIX-2270 (P1-1 of #2273): from the mark to its end the workspace does not start (a start would let every agent of it write in the archived agent's tree), and a mark is not taken
// while a start is inside the door; the reviewer's probe (a run in /work itself while the mark is held) cannot happen: there is no running container to run in.
func TestTheWorkspaceDoesNotStartWhileOneOfItsAgentsIsArchived(t *testing.T) {
	r := stoppedExportRig(t)
	ctx := context.Background()
	end, err := r.p.BeginAgentArchive(ctx, wsA, "a1")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); agentReason(err) != workspace.ReasonAgentArchiving {
		t.Fatalf("a start during the archive: %v", err)
	}
	if st, _ := r.p.Status(ctx, wsA); st != workspace.StatusStopped {
		t.Fatalf("the workspace is %s", st)
	}
	end()
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatalf("a start after the archive: %v", err)
	}
	if _, err := r.p.BeginAgentArchive(ctx, wsA, "a1"); agentReason(err) != workspace.ReasonNotStopped {
		t.Fatalf("an archive in a running workspace: %v", err)
	}
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if _, err := r.p.BeginAgentArchive(ctx, wsA, "a1"); err != nil {
		t.Fatalf("the refused archive kept its door: %v", err)
	}
	r2 := stoppedExportRig(t)
	r2.p.rm.mu.Lock()
	r2.p.rm.starts = map[workspace.ID]int{wsA: 1}
	r2.p.rm.mu.Unlock()
	if _, err := r2.p.BeginAgentArchive(ctx, wsA, "a1"); agentReason(err) != workspace.ReasonBusy {
		t.Fatalf("a mark while a start is inside: %v", err)
	}
}

// removedNow is what was removed besides the helper's scratch directory (the recheck makes and removes one).
func (g *agentRemoveRig) removedNow() []string {
	var out []string
	for _, p := range g.fs.removed {
		if p != ExportScratch(g.p.cfg.StateDir, wsA) {
			out = append(out, p)
		}
	}
	return out
}

// FIX-2270: the reading of what the helper wrote takes an agent's refs when there are some (the export of one agent) and does without them otherwise (the workspace's export).
func TestTheReadingOfAnExportTakesAnAgentsRefsWhenThereAreSome(t *testing.T) {
	for _, withRefs := range []bool{true, false} {
		s := t.TempDir()
		files := map[string]string{wsrun.ExportRepos: "a1\n", wsrun.ExportStashes: "0\n", "a1." + wsrun.ExportDiff: "D", "a1." + wsrun.ExportUntracked: "U"}
		if withRefs {
			files["a1."+wsrun.ExportRefs] = "R"
		}
		for n, v := range files {
			if err := os.WriteFile(filepath.Join(s, n), []byte(v), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		var got []string
		if _, err := readExport(s, t.TempDir(), 1<<20, func(it wslife.Item) error { got = append(got, it.Name); return nil }); err != nil {
			t.Fatal(err)
		}
		want := []string{"a1." + wsrun.ExportDiff, "a1." + wsrun.ExportUntracked, "transcripts.tar"}
		if withRefs {
			want = []string{"a1." + wsrun.ExportDiff, "a1." + wsrun.ExportUntracked, "a1." + wsrun.ExportRefs, "transcripts.tar"}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("refs %v: items %v, want %v", withRefs, got, want)
		}
	}
}

// FIX-2530: the cleaner of one agent mounts the whole work directory, the parts, and nothing else, and its command names the agent; no mount source is a path inside work/.
func TestTheAgentCleanersBodyMountsTheWholeWorkDirectoryAndNamesTheAgent(t *testing.T) {
	b := BuildAgentCleanBody(wsA, bridg, state, "x/y@sha256:"+strings.Repeat("a", 64), "10001", "/opt/apps", "a1")
	if !reflect.DeepEqual(b.Cmd, []string{WrapperPath, wsrun.CleanCommand, wsrun.CleanAgent, "a1"}) {
		t.Errorf("command %v", b.Cmd)
	}
	var got []string
	for _, m := range b.HostConfig.Mounts {
		got = append(got, m.Target+"="+m.Source)
	}
	want := []string{AppsMount + "=/opt/apps", wsrun.CleanMount + "/work=" + state + "/" + string(wsA) + "/work"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("mounts %v, want %v", got, want)
	}
}

// FIX-OLD-REMOVE (#2760): the removal of one agent of a workspace made before the cache goes on without a `cache` directory; a cache that is there and is a link still refuses.
func TestTheRemovalOfAnAgentNeedsNoCacheDirectoryButARefusedOneStaysRefused(t *testing.T) {
	g := newAgentRemoveRig(t, 0, nil)
	delete(g.fs.files, g.root+"/"+CacheDirName)
	if err := g.remove(); err != nil {
		t.Errorf("no cache: %v", err)
	}
	g = newAgentRemoveRig(t, 0, nil)
	g.fs.files[g.root+"/"+CacheDirName] = FileInfo{Mode: os.ModeSymlink | 0o777, UID: g.p.cfg.BridgeUID}
	if err := g.remove(); agentReason(err) != workspace.ReasonOwnership {
		t.Errorf("a link as cache: %v", err)
	}
}
