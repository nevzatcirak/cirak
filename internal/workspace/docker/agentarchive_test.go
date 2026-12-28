package docker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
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
	r := newWorkRig(t, "work")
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
func TestTheExportOfOneAgentRunsWhileTheWorkspaceRunsAndNeedsTheMark(t *testing.T) {
	r := newWorkRig(t, "work")
	ctx := context.Background()
	if st, _ := r.p.Status(ctx, wsA); st != workspace.StatusRunning {
		t.Fatalf("the rig's workspace is %s", st)
	}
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
	for code, want := range map[int]string{wsrun.ExitBundleNoRepo: workspace.ReasonAgentUnknown, wsrun.ExitBundleLayoutOne: workspace.ReasonAgentLayout, wsrun.ExitExportGitIgnoresOverrides: workspace.ReasonExportUnverified, 125: workspace.ReasonWrapperOld, 1: workspace.ReasonStorage} {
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
	art  string
	root string
	exp  wslife.ExportResult
	end  func()
}

// newAgentRemoveRig: a running layout-2 workspace with the agents a1 and a2 (the Bridge's own directories), the mark of a1 held, and a real export of a1 with stashes stashes.
func newAgentRemoveRig(t *testing.T, stashes int, items map[string]string) *agentRemoveRig {
	t.Helper()
	art := tmpArt(t)
	r := newExecRig(t, func(c *Config) {
		c.Templates = workTemplates(t, "work")
		c.Egress = &EgressConfig{ProxyImage: proxyImage}
		c.Delete = &DeleteConfig{ArtifactDir: art}
	})
	root := filepath.Join(r.p.cfg.StateDir, string(wsA))
	own := FileInfo{Mode: os.ModeDir | 0o700, UID: r.p.cfg.BridgeUID}
	for _, d := range []string{root, root + "/work", root + "/work/a1", root + "/work/a1/src", root + "/work/a2"} {
		r.fs.files[d] = own
	}
	if items == nil {
		items = map[string]string{"a1.working-tree.diff": "D", "a1.work.bundle": "B", "transcripts.tar": "T"}
	}
	var order []string
	for _, n := range []string{"a1.work.bundle", "a1.working-tree.diff", "a2.working-tree.diff", "transcripts.tar"} {
		if _, ok := items[n]; ok {
			order = append(order, n)
		}
	}
	exp, err := wslife.Export(context.Background(), art, wsA, &exportSource{items: items, order: order, stashes: stashes}, 1<<20, time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	end, err := r.p.BeginAgentArchive(context.Background(), wsA, "a1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(end)
	return &agentRemoveRig{execRig: r, art: art, root: root, exp: exp, end: end}
}

func (g *agentRemoveRig) remove() error {
	return g.p.RemoveAgent(context.Background(), wsA, "a1", g.exp.Stamp, g.exp.Manifest)
}

// The removal takes work/<agent> alone, against its verified export; the workspace, work/ and the neighbour stay, and so does the container.
func TestTheRemovalOfAnAgentTakesItsDirectoryAloneAfterItsExport(t *testing.T) {
	g := newAgentRemoveRig(t, 0, nil)
	if err := g.remove(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(g.fs.removed, []string{g.root + "/work/a1"}) {
		t.Errorf("removed %v", g.fs.removed)
	}
	if _, ok := g.fs.files[g.root+"/work/a2"]; !ok {
		t.Error("the neighbour went too")
	}
	if st, _ := g.p.Status(context.Background(), wsA); st != workspace.StatusRunning {
		t.Errorf("the workspace is %s", st)
	}
	if _, err := wslife.Verify(g.exp.Dir, g.exp.Manifest); err != nil {
		t.Errorf("the export was touched: %v", err)
	}
	if err := g.remove(); err != nil || len(g.fs.removed) != 1 {
		t.Errorf("an agent already gone: %v, removed %v", err, g.fs.removed)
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
		"a stash": {stashes: 1, want: workspace.ReasonStashes},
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
		if len(g.fs.removed) != 0 {
			t.Errorf("%s: removed %v", name, g.fs.removed)
		}
	}
	g := newAgentRemoveRig(t, 0, nil)
	if err := g.p.RemoveAgent(context.Background(), wsA, "a1", "x", g.exp.Manifest); agentReason(err) != workspace.ReasonReceipt || len(g.fs.removed) != 0 {
		t.Errorf("a receipt of another shape: %v", err)
	}
}

// What the Bridge's uid cannot remove is emptied by a cleaner that mounts the agent's directory alone (never work/, which holds the neighbours), then removed.
func TestAnAgentsDirectoryTheBridgeCannotRemoveIsEmptiedByACleanerOfItsOwn(t *testing.T) {
	g := newAgentRemoveRig(t, 0, nil)
	g.fs.removeErr, g.fs.removeOnce = errors.New("permission denied"), true
	var mounts []string
	g.d.Clean = func(word string, ms []map[string]any) int {
		for _, m := range ms {
			mounts = append(mounts, m["Target"].(string)+"="+m["Source"].(string))
		}
		if word != wsrun.CleanAll {
			t.Errorf("word %q", word)
		}
		return 0
	}
	if err := g.remove(); err != nil {
		t.Fatal(err)
	}
	want := []string{AppsMount + "=" + g.p.cfg.AppsDir, wsrun.CleanMount + "/a1=" + g.root + "/work/a1"}
	if !reflect.DeepEqual(mounts, want) {
		t.Errorf("the cleaner mounted %v, want %v", mounts, want)
	}
	if !reflect.DeepEqual(g.fs.removed, []string{g.root + "/work/a1", g.root + "/work/a1"}) {
		t.Errorf("removed %v", g.fs.removed)
	}
	g2 := newAgentRemoveRig(t, 0, nil)
	g2.fs.removeErr, g2.fs.removeOnce = errors.New("permission denied"), true // a second removal would succeed: only the cleaner's answer stops it
	g2.d.Clean = func(string, []map[string]any) int { return 1 }
	if err := g2.remove(); agentReason(err) != workspace.ReasonStorage || strings.Contains(err.Error(), g2.root) || len(g2.fs.removed) != 1 {
		t.Errorf("a cleaner that left something: %v, removed %v", err, g2.fs.removed)
	}
}

// A run in the directory of an agent being archived is refused with its closed word before any exec, and holds no slot; a neighbour's run starts.
func TestARunOfAnAgentBeingArchivedIsRefusedBeforeAnyExec(t *testing.T) {
	r := newRunsRig(t, 4)
	sp := r.spawner(t)
	end, err := r.p.BeginAgentArchive(context.Background(), wsA, "sub")
	if err != nil {
		t.Fatal(err)
	}
	before := len(r.execBodies())
	s := r.spec()
	s.Dir = filepath.Join(r.dir, string(wsA), "work", "sub")
	_, err = sp.Start(s)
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
