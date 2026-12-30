package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// WS-DELETE-2 (ADR-038 A14 slice 2): the export helper container and the reading of what it wrote.

type exportSeen struct {
	max    []string
	mounts []map[string]string
}

func (s *exportSeen) hook(code int) func(string, []map[string]any) int {
	return func(max string, ms []map[string]any) int {
		s.max = append(s.max, max)
		m := map[string]string{}
		for _, x := range ms {
			v, _ := x["Source"].(string)
			if ro, _ := x["ReadOnly"].(bool); ro {
				v += " ro"
			}
			m[x["Target"].(string)] = v
		}
		s.mounts = append(s.mounts, m)
		return code
	}
}

func stoppedExportRig(t *testing.T) *execRig {
	t.Helper()
	r := newWorkRig(t, "work")
	if err := r.p.Stop(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	return r
}

// fakeRead stands for the files the helper wrote: it emits what the test gives and says what it was asked.
func fakeRead(items map[string]string, stashes int, asked *[]string) func(string, string, int64, func(wslife.Item) error) (wslife.NotKept, error) {
	return func(scratch, claude string, max int64, emit func(wslife.Item) error) (wslife.NotKept, error) {
		*asked = append(*asked, scratch, claude)
		for _, n := range []string{"work.bundle", "working-tree.diff", "untracked.tar", "transcripts.tar"} {
			if v, ok := items[n]; ok {
				if err := emit(wslife.Item{Name: n, Data: strings.NewReader(v)}); err != nil {
					return wslife.NotKept{}, err
				}
			}
		}
		return wslife.NotKept{Stashes: stashes}, nil
	}
}

func exportAll(r *execRig, max int64) (map[string]string, wslife.NotKept, error) {
	got := map[string]string{}
	nk, err := r.p.ExportSource(max).Export(context.Background(), wsA, func(it wslife.Item) error {
		b, _ := io.ReadAll(it.Data)
		got[it.Name] = string(b)
		return nil
	})
	return got, nk, err
}

func TestTheExportHelperIsAClosedContainerThatSeesTheWorkTreeReadOnly(t *testing.T) {
	r := stoppedExportRig(t)
	seen := &exportSeen{}
	r.d.Export = seen.hook(0)
	var asked []string
	r.p.readExport = fakeRead(map[string]string{"work.bundle": "B", "working-tree.diff": "D", "untracked.tar": "U", "transcripts.tar": "T"}, 2, &asked)
	got, nk, err := exportAll(r, 7777)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, map[string]string{"work.bundle": "B", "working-tree.diff": "D", "untracked.tar": "U", "transcripts.tar": "T"}) || nk.Stashes != 2 {
		t.Errorf("items %v, not kept %v", got, nk)
	}
	root := filepath.Join(r.p.cfg.StateDir, string(wsA))
	want := map[string]string{AppsMount: r.p.cfg.AppsDir + " ro", wsrun.ExportWork: root + "/work ro", wsrun.ExportScratch: ExportScratch(r.p.cfg.StateDir, wsA)}
	if !reflect.DeepEqual(seen.mounts, []map[string]string{want}) || !reflect.DeepEqual(seen.max, []string{"7777"}) {
		t.Errorf("the helper was given mounts %v and bound %v, want %v and 7777", seen.mounts, seen.max, want)
	}
	if !reflect.DeepEqual(asked, []string{ExportScratch(r.p.cfg.StateDir, wsA), root + "/claude"}) {
		t.Errorf("the reader was pointed at %v", asked)
	}
	if _, ok := r.d.Containers[ExporterName(wsA)]; ok {
		t.Error("the export helper was left behind")
	}
	scratch := ExportScratch(r.p.cfg.StateDir, wsA)
	if !reflect.DeepEqual(r.fs.removed, []string{scratch}) {
		t.Errorf("the scratch directory was not removed after the export: %v", r.fs.removed)
	}
	var acl []string
	for _, a := range r.fs.setACLs {
		if strings.HasPrefix(a, scratch) {
			acl = append(acl, a)
		}
	}
	if len(acl) != 2 || !strings.HasSuffix(acl[1], "/default") {
		t.Errorf("the scratch directory's lists: %v", acl)
	}
}

func TestTheExportHelperBodyHasNoNetworkNoEnvironmentNoCapabilityAndAReadOnlyRoot(t *testing.T) {
	b := BuildExportBody(wsA, "bridge-1", "/srv/state", "img:1", "1000:1000", "/opt/apps", 99)
	hc := b.HostConfig
	if hc.NetworkMode != "none" || !hc.ReadonlyRootfs || len(hc.CapDrop) != 1 || hc.CapDrop[0] != "ALL" || len(hc.SecurityOpt) != 1 || hc.SecurityOpt[0] != "no-new-privileges" ||
		len(b.Env) != 0 || b.Labels["cirak.role"] != "export" || hc.RestartPolicy.Name != "no" || b.User != "1000:1000" {
		t.Errorf("%+v", b)
	}
	if !reflect.DeepEqual(b.Cmd, []string{WrapperPath, "export", "99"}) {
		t.Errorf("cmd %v", b.Cmd)
	}
	if hc.Tmpfs["/tmp"] == "" || !strings.Contains(hc.Tmpfs["/tmp"], "noexec") {
		t.Errorf("tmpfs %v", hc.Tmpfs)
	}
	for _, m := range hc.Mounts {
		if m.Target == wsrun.ExportScratch && m.ReadOnly || m.Target != wsrun.ExportScratch && !m.ReadOnly {
			t.Errorf("mount %+v", m)
		}
	}
}

func TestARunningWorkspaceIsNotExportedAndNoHelperIsMade(t *testing.T) {
	r := newWorkRig(t, "work") // running
	r.d.Export = (&exportSeen{}).hook(0)
	n := len(r.d.Requests())
	_, _, err := exportAll(r, 1000)
	var we *workspace.Error
	if !errors.As(err, &we) || we.Reason != workspace.ReasonBusy {
		t.Fatalf("%v, want workspace_busy", err)
	}
	for _, s := range r.since(n) {
		if strings.Contains(s, "create") {
			t.Errorf("a helper was made: %q", s)
		}
	}
}

func TestTheExitCodesOfTheHelperAreTheClosedAnswersOfTheExport(t *testing.T) {
	for _, c := range []struct {
		code int
		want func(error) bool
		name string
	}{
		{wsrun.ExitExportOverBound, func(e error) bool { return errors.Is(e, wslife.ErrOverBound) }, "over the bound"},
		{wsrun.ExitExportGitIgnoresOverrides, func(e error) bool {
			var w *workspace.Error
			return errors.As(e, &w) && w.Code == workspace.CodeForbidden && w.Reason == workspace.ReasonExportUnverified
		}, "a git that ignores the overrides"},
		{125, func(e error) bool {
			var w *workspace.Error
			return errors.As(e, &w) && w.Reason == workspace.ReasonWrapperOld
		}, "an old wrapper"},
		{1, func(e error) bool {
			var w *workspace.Error
			return errors.As(e, &w) && w.Reason == workspace.ReasonStorage
		}, "a failure"},
		{2, func(e error) bool {
			var w *workspace.Error
			return errors.As(e, &w) && w.Reason == workspace.ReasonStorage
		}, "another code"},
	} {
		r := stoppedExportRig(t)
		r.d.Export = (&exportSeen{}).hook(c.code)
		var asked []string
		r.p.readExport = fakeRead(map[string]string{"work.bundle": "B"}, 0, &asked)
		got, _, err := exportAll(r, 1000)
		if !c.want(err) || len(got) != 0 || len(asked) != 0 {
			t.Errorf("%s: err %v, items %v, the reader ran %v", c.name, err, got, asked)
		}
		if _, ok := r.d.Containers[ExporterName(wsA)]; ok {
			t.Errorf("%s: the helper was left behind", c.name)
		}
		if len(r.fs.removed) != 1 {
			t.Errorf("%s: the scratch directory was not removed: %v", c.name, r.fs.removed)
		}
	}
}

func TestAContainerOfTheHelpersNameThatIsNotOursIsRefusedAndKept(t *testing.T) {
	r := stoppedExportRig(t)
	r.d.Plant(ExporterName(wsA), string(wsA), "somebody-else", "exited")
	r.d.Containers[ExporterName(wsA)].Labels["cirak.role"] = "export"
	r.p.readExport = fakeRead(nil, 0, new([]string))
	_, _, err := exportAll(r, 1000)
	var we *workspace.Error
	if !errors.As(err, &we) || we.Reason != workspace.ReasonOwnership {
		t.Fatalf("%v, want workspace_ownership", err)
	}
	if r.d.Containers[ExporterName(wsA)] == nil {
		t.Error("a container that is not ours was removed")
	}
}

func TestAnExportOfADirectoryTheBridgeDidNotPinIsRefusedBeforeAnythingIsMade(t *testing.T) {
	for _, d := range []string{"work", "claude", CacheDirName} {
		r := stoppedExportRig(t)
		p := filepath.Join(r.p.cfg.StateDir, string(wsA), d)
		i := r.fs.files[p]
		i.UID = 4242
		r.fs.files[p] = i
		n := len(r.d.Requests())
		_, _, err := exportAll(r, 1000)
		var we *workspace.Error
		if !errors.As(err, &we) || we.Reason != workspace.ReasonOwnership {
			t.Errorf("%s: %v", d, err)
		}
		for _, s := range r.since(n) {
			if strings.Contains(s, "create") {
				t.Errorf("%s: a helper was made", d)
			}
		}
		if len(r.fs.mkdirs) > 0 && strings.HasSuffix(r.fs.mkdirs[len(r.fs.mkdirs)-1], exportScratchDir) {
			t.Errorf("%s: the scratch directory was made", d)
		}
	}
}

func TestALeftoverScratchDirectoryIsRemovedBeforeTheNewOneIsMade(t *testing.T) {
	r := stoppedExportRig(t)
	scratch := ExportScratch(r.p.cfg.StateDir, wsA)
	r.fs.files[scratch] = FileInfo{Mode: os.ModeDir | 0o700, UID: r.p.cfg.BridgeUID}
	r.d.Export = (&exportSeen{}).hook(0)
	r.p.readExport = fakeRead(nil, 0, new([]string))
	if _, _, err := exportAll(r, 1000); err != nil {
		t.Fatal(err)
	}
	if len(r.fs.removed) != 2 || r.fs.removed[0] != scratch {
		t.Errorf("removed %v: the leftover first, the new one after", r.fs.removed)
	}
}

func TestAScratchDirectoryThatCannotBeMadeRefusesTheExportAndMakesNoHelper(t *testing.T) {
	r := stoppedExportRig(t)
	scratch := ExportScratch(r.p.cfg.StateDir, wsA)
	r.fs.setACLErr = map[string]error{scratch: os.ErrPermission}
	n := len(r.d.Requests())
	_, _, err := exportAll(r, 1000)
	var we *workspace.Error
	if !errors.As(err, &we) || we.Reason != workspace.ReasonStorage {
		t.Fatalf("%v", err)
	}
	for _, s := range r.since(n) {
		if strings.Contains(s, "create") {
			t.Errorf("a helper was made")
		}
	}
}

// the reader, against real files

func scratchWith(t *testing.T, files map[string]string) string {
	t.Helper()
	d := t.TempDir()
	for n, v := range files {
		if err := os.WriteFile(filepath.Join(d, n), []byte(v), 0o660); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func claudeWith(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	p := filepath.Join(d, "projects", "-work")
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(p, "s1.jsonl"), []byte("{\"a\":1}\n"), 0o600)
	_ = os.WriteFile(filepath.Join(p, "notes.txt"), []byte("not a transcript"), 0o600)
	_ = os.WriteFile(filepath.Join(d, "settings.json"), []byte("{}"), 0o600)
	return d
}

func readAll(t *testing.T, scratch, claude string, max int64) (map[string]string, []string, wslife.NotKept, error) {
	t.Helper()
	got := map[string]string{}
	var order []string
	nk, err := readExport(scratch, claude, max, func(it wslife.Item) error {
		b, _ := io.ReadAll(it.Data)
		got[it.Name] = string(b)
		order = append(order, it.Name)
		return nil
	})
	return got, order, nk, err
}

func TestTheReaderEmitsTheHelpersFilesAndTheTranscriptsInAFixedOrder(t *testing.T) {
	s := scratchWith(t, map[string]string{"work.bundle": "B", "working-tree.diff": "D", "untracked.tar": "U", "stashes": "3\n"})
	got, order, nk, err := readAll(t, s, claudeWith(t), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(order, []string{"work.bundle", "working-tree.diff", "untracked.tar", "transcripts.tar"}) || nk.Stashes != 3 {
		t.Errorf("order %v, stashes %d", order, nk.Stashes)
	}
	tr := tar.NewReader(strings.NewReader(got["transcripts.tar"]))
	h, err := tr.Next()
	if err != nil || h.Name != "projects/-work/s1.jsonl" {
		t.Fatalf("the transcripts tar: %v %v", h, err)
	}
	if _, err := tr.Next(); err != io.EOF {
		t.Error("the tar holds more than the transcript")
	}
}

func TestTheReaderLeavesOutTheBundleOfARepositoryWithNoRef(t *testing.T) {
	s := scratchWith(t, map[string]string{"working-tree.diff": "D", "untracked.tar": "U", "stashes": "0\n"})
	_, order, _, err := readAll(t, s, claudeWith(t), 1<<20)
	if err != nil || !reflect.DeepEqual(order, []string{"working-tree.diff", "untracked.tar", "transcripts.tar"}) {
		t.Errorf("order %v, err %v", order, err)
	}
}

func TestTheReaderRefusesWhatTheHelperCouldNotHaveWritten(t *testing.T) {
	base := map[string]string{"work.bundle": "B", "working-tree.diff": "D", "untracked.tar": "U", "stashes": "0\n"}
	cases := map[string]func(d string){
		"a missing diff":                     func(d string) { _ = os.Remove(filepath.Join(d, "working-tree.diff")) },
		"a missing stash count":              func(d string) { _ = os.Remove(filepath.Join(d, "stashes")) },
		"a stash count that is not a number": func(d string) { _ = os.WriteFile(filepath.Join(d, "stashes"), []byte("x\n"), 0o660) },
		"a negative stash count":             func(d string) { _ = os.WriteFile(filepath.Join(d, "stashes"), []byte("-1\n"), 0o660) },
		"a padded stash count":               func(d string) { _ = os.WriteFile(filepath.Join(d, "stashes"), []byte("01\n"), 0o660) },
		"a link for the diff": func(d string) {
			_ = os.Remove(filepath.Join(d, "working-tree.diff"))
			_ = os.Symlink("/etc/passwd", filepath.Join(d, "working-tree.diff"))
		},
		"a directory for the bundle": func(d string) {
			_ = os.Remove(filepath.Join(d, "work.bundle"))
			_ = os.Mkdir(filepath.Join(d, "work.bundle"), 0o700)
		},
		"a file with two links": func(d string) { _ = os.Link(filepath.Join(d, "untracked.tar"), filepath.Join(d, "other")) },
		"a file over the bound": func(d string) {
			_ = os.WriteFile(filepath.Join(d, "untracked.tar"), bytes.Repeat([]byte("x"), 4000), 0o660)
		},
	}
	for name, spoil := range cases {
		s := scratchWith(t, base)
		spoil(s)
		if _, _, _, err := readAll(t, s, claudeWith(t), 3000); err == nil {
			t.Errorf("%s: read", name)
		}
	}
}

func TestTheTranscriptsAreNeverReadThroughALinkOrBeyondTheBound(t *testing.T) {
	s := scratchWith(t, map[string]string{"work.bundle": "B", "working-tree.diff": "D", "untracked.tar": "U", "stashes": "0\n"})
	c := claudeWith(t)
	secret := filepath.Join(t.TempDir(), "secret.jsonl")
	_ = os.WriteFile(secret, []byte("SECRET"), 0o600)
	_ = os.Symlink(secret, filepath.Join(c, "projects", "-work", "evil.jsonl"))
	_ = os.Symlink(filepath.Dir(secret), filepath.Join(c, "projects", "dirlink"))
	got, _, _, err := readAll(t, s, c, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got["transcripts.tar"], "SECRET") || strings.Contains(got["transcripts.tar"], "evil") || strings.Contains(got["transcripts.tar"], "dirlink") {
		t.Error("a link was followed or listed")
	}
	big := claudeWith(t)
	_ = os.WriteFile(filepath.Join(big, "projects", "-work", "big.jsonl"), bytes.Repeat([]byte("x"), 5000), 0o600)
	if _, _, _, err := readAll(t, s, big, 4000); err == nil {
		t.Error("a transcript over the bound was read")
	}
	_ = syscall.Getpid
}

func TestAControlReadWithTheSameBoundAndNoSpoilIsAccepted(t *testing.T) {
	s := scratchWith(t, map[string]string{"work.bundle": "B", "working-tree.diff": "D", "untracked.tar": "U", "stashes": "0\n"})
	if _, _, _, err := readAll(t, s, claudeWith(t), 3000); err != nil {
		t.Fatalf("the refusals above would be vacuous if a clean read were refused at this bound: %v", err)
	}
}

func TestAStaleHelperOfOursIsRemovedAndTheExportGoesOn(t *testing.T) {
	r := stoppedExportRig(t)
	r.d.Plant(ExporterName(wsA), string(wsA), r.p.cfg.BridgeID, "exited")
	r.d.Containers[ExporterName(wsA)].Labels["cirak.role"] = "export"
	r.d.Export = (&exportSeen{}).hook(0)
	r.p.readExport = fakeRead(map[string]string{"working-tree.diff": "D"}, 0, new([]string))
	if got, _, err := exportAll(r, 1000); err != nil || got["working-tree.diff"] != "D" {
		t.Fatalf("a stale helper of ours stopped the export: %v %v", got, err)
	}
}

// Layout 2 (ADR-022 A2 2.1): the helper lists the agents whose repositories it exported, and the reader emits each one's files under the agent's prefix, in the list's order.
func TestTheReaderEmitsOneSetOfFilesPerAgentOfALayout2WorkTree(t *testing.T) {
	s := scratchWith(t, map[string]string{"repos": "main\nsecond\n", "main.work.bundle": "B1", "main.working-tree.diff": "D1", "main.untracked.tar": "U1",
		"second.working-tree.diff": "D2", "second.untracked.tar": "U2", "stashes": "2\n"})
	_, order, nk, err := readAll(t, s, claudeWith(t), 1<<20)
	want := []string{"main.work.bundle", "main.working-tree.diff", "main.untracked.tar", "second.working-tree.diff", "second.untracked.tar", "transcripts.tar"}
	if err != nil || !reflect.DeepEqual(order, want) || nk.Stashes != 2 {
		t.Errorf("order %v, stashes %d, err %v", order, nk.Stashes, err)
	}
}

func TestTheReaderRefusesAListOfAgentsTheHelperCouldNotHaveWritten(t *testing.T) {
	base := map[string]string{"main.working-tree.diff": "D", "main.untracked.tar": "U", "stashes": "0\n"}
	for name, list := range map[string]string{
		"a path":           "../etc\n",
		"a slash":          "a/b\n",
		"a capital":        "Main\n",
		"twice":            "main\nmain\n",
		"no final newline": "main",
		"an empty line":    "main\n\n",
		"empty":            "",
		"too many": strings.Repeat("a\n", 1) + func() string {
			var b strings.Builder
			for i := 0; i < 40; i++ {
				b.WriteString("x" + strings.Repeat("y", i%5) + string(rune('a'+i%26)) + string(rune('a'+i/26)) + "\n")
			}
			return b.String()
		}(),
	} {
		files := map[string]string{"repos": list}
		for k, v := range base {
			files[k] = v
		}
		if _, _, _, err := readAll(t, scratchWith(t, files), claudeWith(t), 1<<20); err == nil {
			t.Errorf("%s: the list was accepted", name)
		}
	}
}

// FIX-OLD-REMOVE (#2760): a workspace made before the download cache has no `cache` directory, and none of the three helpers (export, bundle, agent archive) reads it. An ABSENT cache does not refuse; one that exists and is
// not as the Bridge pinned it (a link, another owner, a file) still does; work and claude stay required.
func TestAWorkspaceMadeBeforeTheCacheIsExportedAndBundledAndArchivedAndABadCacheStillRefuses(t *testing.T) {
	read := func(r *execRig) {
		var asked []string
		r.p.readExport = fakeRead(map[string]string{"working-tree.diff": "D"}, 0, &asked)
	}
	refused := func(err error) bool {
		var we *workspace.Error
		return errors.As(err, &we) && we.Reason == workspace.ReasonOwnership
	}
	cachePath := func(r *execRig) string { return filepath.Join(r.p.cfg.StateDir, string(wsA), CacheDirName) }
	bundle := func(r *execRig) error {
		_, err := r.p.Bundle(context.Background(), wsA, "a1", "-", 50, func(string) error { return nil })
		return err
	}
	// The third helper (agentarchive.go, A's P2 in #2763): the export of one agent, under the mark of its archive.
	agent := func(r *execRig) error {
		end, err := r.p.BeginAgentArchive(context.Background(), wsA, "a1")
		if err != nil {
			t.Fatalf("the agent's mark: %v", err)
		}
		defer end()
		_, err = r.p.AgentSource("a1", 4242).Export(context.Background(), wsA, func(wslife.Item) error { return nil })
		return err
	}
	for name, mod := range map[string]func(r *execRig){
		"absent": func(r *execRig) { delete(r.fs.files, cachePath(r)) },
		"a link": func(r *execRig) {
			r.fs.files[cachePath(r)] = FileInfo{Mode: os.ModeSymlink | 0o777, UID: r.p.cfg.BridgeUID}
		},
		"another owner": func(r *execRig) { r.fs.files[cachePath(r)] = FileInfo{Mode: os.ModeDir | 0o700, UID: 4242} },
		"a file":        func(r *execRig) { r.fs.files[cachePath(r)] = FileInfo{Mode: 0o600, UID: r.p.cfg.BridgeUID} },
	} {
		wantRefused := name != "absent"
		r := stoppedExportRig(t)
		read(r)
		mod(r)
		_, _, err := exportAll(r, 1000)
		if refused(err) != wantRefused || (!wantRefused && err != nil) {
			t.Errorf("export, cache %s: %v", name, err)
		}
		r = stoppedExportRig(t)
		mod(r)
		if err := bundle(r); refused(err) != wantRefused {
			t.Errorf("bundle, cache %s: %v", name, err)
		}
		r = stoppedExportRig(t)
		read(r)
		mod(r)
		if err := agent(r); refused(err) != wantRefused || (!wantRefused && err != nil) {
			t.Errorf("agent archive, cache %s: %v", name, err)
		}
	}
	for _, d := range []string{"work", "claude"} { // these two stay required
		r := stoppedExportRig(t)
		read(r)
		delete(r.fs.files, filepath.Join(r.p.cfg.StateDir, string(wsA), d))
		if _, _, err := exportAll(r, 1000); !refused(err) {
			t.Errorf("export without %s: %v", d, err)
		}
		r = stoppedExportRig(t)
		read(r)
		delete(r.fs.files, filepath.Join(r.p.cfg.StateDir, string(wsA), d))
		if err := agent(r); !refused(err) {
			t.Errorf("agent archive without %s: %v", d, err)
		}
	}
}
