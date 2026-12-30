package docker

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// AGENT-DIFF (task #2752): the list of an agent's changes against where its work began, read by lines.go's rules: the real git on the hostile fake repository of lines_test.go.

func diffByPath(l DiffList) map[string]DiffFile {
	m := map[string]DiffFile{}
	for _, f := range l.Files {
		m[f.Path] = f
	}
	return m
}

func TestTheDiffListNamesEveryChangedFileWithItsCountsAndWhetherItIsCommittedAndNoProgramRuns(t *testing.T) {
	r := newLinesRig(t)
	base := strings.TrimSpace(r.git(t, "rev-parse", "refs/remotes/origin/HEAD"))
	l := r.p.AgentDiffList(context.Background(), wsA, "/work")
	if l.Word != "" || l.Base != base || l.Cut || l.Left != 0 {
		t.Fatalf("%+v", l)
	}
	m := diffByPath(l)
	// a.txt: one line changed in the agent's commit, one more added after it (not committed): against the base two added, one removed; not committed because of the later change
	if a := m["a.txt"]; !a.LinesKnown || a.Added != 2 || a.Removed != 1 || a.Committed || a.New || a.Binary {
		t.Errorf("a.txt: %+v", a)
	}
	if b := m["bin.dat"]; !b.Binary || b.LinesKnown || b.Committed {
		t.Errorf("bin.dat: %+v", b)
	}
	if n := m["new.txt"]; !n.New || n.LinesKnown || n.Committed || n.Binary {
		t.Errorf("new.txt: %+v", n)
	}
	if n := m["new-link"]; !n.New || n.Committed {
		t.Errorf("new-link: %+v", n)
	}
	if _, ok := m["doc/page.html"]; ok {
		t.Error("a file nobody changed is listed")
	}
	if l.Unknown < 2 {
		t.Errorf("unknown counts %d", l.Unknown)
	}
	if !sortedPaths(l.Files) {
		t.Error("the list is not in order")
	}
	if ran := r.ran(t); len(ran) != 0 {
		t.Errorf("programs of the repository ran: %v", ran)
	}
}

func sortedPaths(f []DiffFile) bool {
	for i := 1; i < len(f); i++ {
		if f[i-1].Path > f[i].Path {
			return false
		}
	}
	return true
}

func TestTheDiffListOfAFileOnlyCommittedIsCommitted(t *testing.T) {
	r := newLinesRig(t)
	// the rig's own git would run the hostile clean filters of the fake repository at add and store what they print: neutralised here, so that the commit holds the files as they are
	r.git(t, "-c", "core.attributesFile=/dev/null", "-c", "filter.evil.clean=cat", "-c", "filter.evil.smudge=cat", "-c", "filter.attrfilter.clean=cat", "-c", "filter.attrfilter.smudge=cat", "add", "-A")
	r.git(t, "commit", "-q", "-m", "all")
	l := r.p.AgentDiffList(context.Background(), wsA, "/work")
	m := diffByPath(l)
	if a := m["a.txt"]; !a.Committed || !a.LinesKnown || a.Added != 2 || a.Removed != 1 {
		t.Errorf("a.txt after the commit: %+v", a)
	}
	if n := m["new.txt"]; !n.Committed || !n.LinesKnown || n.Added != 1 || n.Removed != 0 {
		t.Errorf("new.txt after the commit: %+v", n)
	}
	for _, f := range l.Files {
		if !f.Committed {
			t.Errorf("%s is not committed after a commit of everything", f.Path)
		}
	}
}

func TestTheDiffListNeverStartsAWorkspaceAndSaysWhy(t *testing.T) {
	r := newLinesRig(t)
	ctx := context.Background()
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	before := len(r.execBodies())
	starts := r.d.Count("POST", "/containers/"+ContainerName(wsA)+"/start")
	if got := r.p.AgentDiffList(ctx, wsA, "/work"); got.Word != LinesStopped || len(got.Files) != 0 {
		t.Errorf("stopped: %+v", got)
	}
	if r.d.Count("POST", "/containers/"+ContainerName(wsA)+"/start") != starts || len(r.execBodies()) != before {
		t.Error("a read started the workspace or ran a call in it")
	}
	if got := r.p.AgentDiffList(ctx, workspace.ID("ws_bbbbbbbbbbbbbbbbbbbbbbbbbb"), "/work"); got.Word != LinesStopped {
		t.Errorf("no container: %+v", got)
	}
	if got := r.p.AgentDiffList(ctx, wsA, "/etc"); got.Word != LinesFailed {
		t.Errorf("a folder that is no agent's: %+v", got)
	}
}

func TestTheDiffListOfARepositoryWithNoBaseSaysSo(t *testing.T) {
	r := newLinesRig(t)
	if err := os.Remove(filepath.Join(r.work, ".git", "refs", "remotes", "origin", "HEAD")); err != nil {
		t.Fatal(err)
	}
	if got := r.p.AgentDiffList(context.Background(), wsA, "/work"); got.Word != LinesNoBase {
		t.Errorf("no origin/HEAD: %+v", got)
	}
}

func TestTheDiffListAsksOnlyFixedCallsOfTheClosedKind(t *testing.T) {
	r := newLinesRig(t)
	r.p.AgentDiffList(context.Background(), wsA, "/work")
	n := 0
	for _, b := range r.execBodies() {
		c := strs(b["Cmd"])
		if len(c) == 0 || c[0] != "git" {
			continue
		}
		n++
		if b["WorkingDir"] != "/work" || b["AttachStdin"] == true || strings.Join(strs(b["Env"]), " ") != strings.Join(linesGitEnv, " ") || c[1] != "--no-pager" {
			t.Errorf("exec body %+v", b)
		}
	}
	if n != 3 { // merge-base, diff-index, status
		t.Errorf("%d git calls, want 3", n)
	}
}

func TestTheParsersOfTheDiffListKeepOnlyWholeEntriesAndNamesThatCanBeGivenBack(t *testing.T) {
	num := []byte("3\t1\ta.txt\x00-\t-\tbin.dat\x00" + "1\t0\tbad\nname\x00" + "2\t2\t../up\x00" + "x\ty\tbroken\x00" + "5\t5\tcut-of")
	paths, nums := ParseNumstat(num, true) // cut: the last entry is dropped
	if !reflect.DeepEqual(paths, []string{"a.txt", "bin.dat", "bad\nname", "../up"}) {
		t.Fatalf("paths %q", paths)
	}
	if nums["a.txt"] != (diffStat{added: 3, removed: 1}) || !nums["bin.dat"].binary {
		t.Errorf("stats %+v", nums)
	}
	sp, st := ParseDiffStatus([]byte(" M a.txt\x00?? new.txt\x00A  added.txt\x00"+" M only-status.txt\x00"+"?? dir/deep.txt\x00"+"short"), false)
	if !reflect.DeepEqual(sp, []string{"a.txt", "new.txt", "added.txt", "only-status.txt", "dir/deep.txt"}) || !st["new.txt"].untracked || !st["added.txt"].added || st["a.txt"].untracked {
		t.Fatalf("status %q %+v", sp, st)
	}
	files, left := MergeDiff(paths, nums, sp, st)
	got := []string{}
	for _, f := range files {
		got = append(got, f.Path)
	}
	// "bad\nname" and "../up" cannot be given back: counted, never listed; a tracked file that status knows and the numstat does not is no change of the work
	if !reflect.DeepEqual(got, []string{"a.txt", "added.txt", "bin.dat", "dir/deep.txt", "new.txt"}) || left != 2 {
		t.Errorf("files %q left %d", got, left)
	}
	for _, bad := range []string{"", "/abs", "a/../b", "a//b", "tab\tname", "bell\x07", "esc\x1b[31m", "rlo\u202etxt", "nul\x00", "nel\u0085x", string([]byte{0xff, 'x'})} {
		if diffPathOK(bad) {
			t.Errorf("%q can be given back", bad)
		}
	}
	if !diffPathOK("dir/ünï.txt") || !diffPathOK("a b.txt") {
		t.Error("a plain name with spaces or letters is refused")
	}
}

func TestTheDiffListIsCappedAndSaysItWasCut(t *testing.T) {
	r := newLinesRig(t)
	for i := 0; i < DiffMaxFiles+7; i++ {
		r.write(t, filepath.Join("many", strings.Repeat("0", 3-len(itoa(i)))+itoa(i)+".txt"), "x\n")
	}
	l := r.p.AgentDiffList(context.Background(), wsA, "/work")
	if len(l.Files) != DiffMaxFiles || !l.Cut || l.Left < 7 {
		t.Errorf("%d files, cut %v, left %d", len(l.Files), l.Cut, l.Left)
	}
}

func itoa(i int) string {
	s := ""
	for {
		s = string(rune('0'+i%10)) + s
		i /= 10
		if i == 0 {
			return s
		}
	}
}
