package main

import (
	"github.com/nevzatcirak/cirak/internal/archives"
	"time"

	"context"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/dashboard"
)

func TestTheFirstRequestIsTheFirstLineMaskedCleanAndCutAtAWord(t *testing.T) {
	red := dashboard.DefaultRedactor()
	long := strings.Repeat("word ", 60) // 300 characters
	for name, c := range map[string]struct{ in, want string }{
		"a plain line":                   {"Fix the sign-in page", "Fix the sign-in page"},
		"the first line only":            {"Fix the sign-in page\nand then the footer", "Fix the sign-in page"},
		"blank lines first":              {"\n\n  \nFix it\nmore", "Fix it"},
		"controls and tabs made spaces":  {"Fix\x01the\tsign-in\x1b[0m page", "Fix the sign-in [0m page"},
		"a secret is masked":             {"Use ghp_abcdefghijklmnopqrstuvwxyz0123 to push", "Use [redacted] to push"},
		"a bearer token is masked":       {"curl -H 'Authorization: Bearer abcdef0123456789' x", "curl -H '[redacted] x"},
		"nothing but blanks":             {" \n\t\n", ""},
		"nothing":                        {"", ""},
		"invalid UTF-8 is dropped":       {"Fix\xff it", "Fix it"},
		"a long line is cut at a word":   {long, strings.TrimSpace(strings.Repeat("word ", 40)) + "…"},
		"one very long word is cut hard": {strings.Repeat("x", 300), strings.Repeat("x", 199) + "…"},
	} {
		got := firstRequestText(c.in, red)
		if got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
		if n := len([]rune(got)); n > maxFirstRequest {
			t.Errorf("%s: %d characters", name, n)
		}
	}
}

func TestASessionDirectoryNamesItsAgentOnlyInTheShapeOfAProjectWorkspace(t *testing.T) {
	f := firstRequests{store: k8sSeedStore(t), state: "/var/cirak/state"}
	for dir, want := range map[string]string{
		"/var/cirak/state/" + k8sWS + "/work/popper":          "popper",
		"/var/cirak/state/" + k8sWS + "/work/popper/sub/dir":  "popper",
		"/var/cirak/state/" + k8sWS + "/work/popper/../kindi": "kindi",
	} {
		if _, a, ok := f.agentOf(dir); !ok || a != want {
			t.Errorf("%s: %q %v", dir, a, ok)
		}
	}
	for _, dir := range []string{
		"/var/cirak/state/" + k8sWS + "/work",          // layout 1: the one agent is work/ itself
		"/var/cirak/state/" + k8sWS + "/claude/popper", // not the work tree
		"/var/cirak/state/nope/work/popper",            // not a workspace ID
		"/var/cirak/state/" + k8sWS + "/work/Bad Name", // not an agent name
		"/var/cirak/state/" + k8sWS + "/work/..",       // a link out
		"/srv/proj", "/var/cirak/other/" + k8sWS + "/work/popper", "", "relative/work/popper",
	} {
		if id, a, ok := f.agentOf(dir); ok {
			t.Errorf("%q named %s/%s", dir, id, a)
		}
	}
	if _, _, ok := (firstRequests{state: "/s"}).agentOf("/s/" + k8sWS + "/work/popper"); ok {
		t.Error("no store: named an agent")
	}
}

// the sink keeps the first prompt of an agent once; the second prompt, another agent's and a directory of no agent change nothing else
func TestTheSinkKeepsTheFirstRequestOfAnAgentOnceInItsWorkspaceRecord(t *testing.T) {
	st := k8sSeedStore(t)
	state := t.TempDir()
	f := firstRequests{store: st, state: state, red: dashboard.DefaultRedactor()}
	ctx := context.Background()
	dir := filepath.Join(state, k8sWS, "work", "popper")
	f.RecordFirstRequest(ctx, dir, "Test the sign-in page\nwith care")
	f.RecordFirstRequest(ctx, dir, "A later prompt")
	f.RecordFirstRequest(ctx, filepath.Join(state, k8sWS, "work", "kindi"), "Fix the footer")
	f.RecordFirstRequest(ctx, filepath.Join(state, k8sWS, "work"), "layout one: nobody's")
	f.RecordFirstRequest(ctx, "/srv/proj", "no workspace")
	f.RecordFirstRequest(ctx, filepath.Join(state, k8sWS, "work", "curie"), "   \n  ") // nothing to keep
	recs, err := st.WorkspaceRecords()
	if err != nil || len(recs) != 1 {
		t.Fatal(err, recs)
	}
	got := recs[0].FirstRequests
	if len(got) != 2 || got["popper"] != "Test the sign-in page" || got["kindi"] != "Fix the footer" {
		t.Fatalf("first requests %v", got)
	}
}

// HOME-WORDS: the row of an agent carries the first request kept for it in its workspace's record, by workspace ID and agent; an agent with none (every older one) has an empty one.
func TestTheRowOfAnAgentCarriesItsFirstRequestFromTheRecord(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	if _, _, _, err := r.e.workDirAgent(ctx, seedProject, "", ""); err != nil {
		t.Fatal(err)
	}
	r.e.branchOf = func(string, string) string { return "b" }
	r.e.lastRuns = func(string, []string, int) map[string]time.Time { return nil }
	rows := r.e.projectWorkspaces(ctx, "api", func(workspace.ID, string) bool { return false })
	if len(rows) != 1 || len(rows[0].Agents) != 1 || rows[0].Agents[0].FirstRequest != "" {
		t.Fatalf("with no source: %+v", rows)
	}
	id, name := rows[0].ID, rows[0].Agents[0].Name
	r.e.firstRequests = func() map[string]map[string]string {
		return map[string]map[string]string{id: {name: "Test the sign-in page"}, "ws_other": {name: "not mine"}}
	}
	rows = r.e.projectWorkspaces(ctx, "api", func(workspace.ID, string) bool { return false })
	if got := rows[0].Agents[0].FirstRequest; got != "Test the sign-in page" {
		t.Fatalf("FirstRequest = %q", got)
	}
}

// HOME-WORDS: the archive deleted tells the store to forget its agent; another agent's first request stays
func TestDeletingAnAgentsArchiveForgetsItsFirstRequestOnly(t *testing.T) {
	st := k8sSeedStore(t)
	ctx := context.Background()
	for _, a := range []string{"popper", "kindi"} {
		if _, err := st.RecordFirstRequest(ctx, k8sWS, a, "job of "+a); err != nil {
			t.Fatal(err)
		}
	}
	forgetAfterArchiveDelete(st, nil)(archives.Archive{ID: "abcdef012345", Workspace: k8sWS, Agent: "popper"})
	recs, _ := st.WorkspaceRecords()
	if got := recs[0].FirstRequests; len(got) != 1 || got["kindi"] == "" {
		t.Fatalf("after: %v", got)
	}
}

// P3-1 of #3023: format characters are dropped from the text, not turned into a space
func TestTheFirstRequestLosesFormatCharacters(t *testing.T) {
	if got := firstRequestText("fix \u202eoof the a\u200bb \ufeffpage", nil); got != "fix oof the ab page" {
		t.Errorf("got %q", got)
	}
}

// P3-2 of #3023: an older archive of a name used again does not take the text of the newer one; with none left, it goes
func TestAnOlderArchiveOfAReusedNameDoesNotForgetTheText(t *testing.T) {
	st := k8sSeedStore(t)
	ctx := context.Background()
	if _, err := st.RecordFirstRequest(ctx, k8sWS, "popper", "job of popper"); err != nil {
		t.Fatal(err)
	}
	old := archives.Archive{ID: "abcdef012345", Workspace: k8sWS, Agent: "popper"}
	forgetAfterArchiveDelete(st, func(ws, agent string) bool { return ws == k8sWS && agent == "popper" })(old) // a newer archive remains
	if recs, _ := st.WorkspaceRecords(); recs[0].FirstRequests["popper"] == "" {
		t.Fatal("forgotten while another archive of that name remains")
	}
	forgetAfterArchiveDelete(st, func(string, string) bool { return false })(old) // the last one went
	if recs, _ := st.WorkspaceRecords(); recs[0].FirstRequests["popper"] != "" {
		t.Fatal("kept after the last archive went")
	}
}

// an archive list that cannot be read, or that lists the pair, says an archive remains: nothing is forgotten on a doubt
func TestArchiveRemainsSaysYesOnADoubtAndOnlyForTheSamePair(t *testing.T) {
	if archiveRemains("")(k8sWS, "popper") {
		t.Error("no artifact directory: nothing remains")
	}
	if !archiveRemains(filepath.Join(t.TempDir(), "x\x00bad"))(k8sWS, "popper") {
		t.Error("an unreadable list must say yes")
	}
}

// #3072: ARCHIVES-ALL deletes more kinds. Only an agent's archive names an agent; a workspace's or a project's export forgets nothing and asks the store nothing.
func TestOnlyAnAgentsArchiveForgetsAFirstRequest(t *testing.T) {
	st := k8sSeedStore(t)
	ctx := context.Background()
	if _, err := st.RecordFirstRequest(ctx, k8sWS, "popper", "job of popper"); err != nil {
		t.Fatal(err)
	}
	forget := forgetAfterArchiveDelete(st, func(string, string) bool { return false })
	for _, a := range []archives.Archive{
		{ID: "abcdef012345", Kind: archives.KindWorkspace, Workspace: k8sWS},
		{ID: "abcdef012346", Kind: archives.KindProject, Project: "portal"},
		{ID: "abcdef012347", Kind: archives.KindWorkspace, Workspace: k8sWS, Agent: "popper"}, // even one that names an agent by mistake
	} {
		forget(a)
		if recs, _ := st.WorkspaceRecords(); recs[0].FirstRequests["popper"] == "" {
			t.Fatalf("a %s archive forgot the text", a.Kind)
		}
	}
	forget(archives.Archive{ID: "abcdef012348", Kind: archives.KindAgent, Workspace: k8sWS, Agent: "popper"})
	if recs, _ := st.WorkspaceRecords(); recs[0].FirstRequests["popper"] != "" {
		t.Fatal("an agent's archive did not forget")
	}
}

// MODEL-PER-AGENT-2: the Bridge keeps the model an agent was asked to use and the one its last run used in its workspace's record, found by the session's directory, and reads them back; a
// directory that is no agent's keeps and reads nothing; a model of another shape is refused by the record; modelsOf and the catalog read the same two maps.
func TestTheBridgeKeepsTheAskedAndTheRanModelOfAnAgentInItsRecord(t *testing.T) {
	st := k8sSeedStore(t)
	state := t.TempDir()
	f := firstRequests{store: st, state: state}
	ctx := context.Background()
	dir := filepath.Join(state, k8sWS, "work", "popper")
	f.KeepAgentModel(ctx, dir, "opus")
	f.KeepRanModel(dir, "claude-opus-5-6-20261101")
	f.KeepAgentModel(ctx, filepath.Join(state, k8sWS, "work"), "sonnet") // layout one: nobody's
	f.KeepAgentModel(ctx, "/srv/proj", "sonnet")
	f.KeepRanModel(dir, "not a model\nid")
	if f.AgentModel(dir) != "opus" || f.RanModel(dir) != "claude-opus-5-6-20261101" || f.AgentModel("/srv/proj") != "" || f.RanModel(filepath.Join(state, k8sWS, "work", "kindi")) != "" {
		t.Fatalf("asked %q ran %q", f.AgentModel(dir), f.RanModel(dir))
	}
	asked, ran := modelsOf(st)
	if asked[k8sWS]["popper"] != "opus" || ran[k8sWS]["popper"] != "claude-opus-5-6-20261101" || len(asked[k8sWS]) != 1 {
		t.Fatalf("modelsOf: %v %v", asked, ran)
	}
	// the record goes with the agent's archive
	forgetAfterArchiveDelete(st, nil)(archives.Archive{ID: "abcdef012345", Workspace: k8sWS, Agent: "popper"})
	if f.AgentModel(dir) != "" || f.RanModel(dir) != "" {
		t.Fatalf("after the archive went: %q %q", f.AgentModel(dir), f.RanModel(dir))
	}
}

// FIX-3083: the real record says whether it kept the model: only an agent of a layout 2 workspace has a record to keep it in.
func TestKeepAgentModelSaysWhetherTheRecordKeptIt(t *testing.T) {
	st := k8sSeedStore(t)
	state := t.TempDir()
	f := firstRequests{store: st, state: state}
	ctx := context.Background()
	if !f.KeepAgentModel(ctx, filepath.Join(state, k8sWS, "work", "popper"), "opus") {
		t.Error("a layout 2 agent's model was not kept")
	}
	for name, dir := range map[string]string{"root form": "/srv/projects/p/w1", "layout 1": filepath.Join(state, k8sWS, "work"), "unknown workspace": filepath.Join(state, "ffffffffffff", "work", "popper")} {
		if f.KeepAgentModel(ctx, dir, "opus") {
			t.Errorf("%s: said kept, and nothing was", name)
		}
	}
	if (firstRequests{state: state}).KeepAgentModel(ctx, filepath.Join(state, k8sWS, "work", "popper"), "opus") {
		t.Error("no store: said kept")
	}
	if f.KeepAgentModel(ctx, filepath.Join(state, k8sWS, "work", "popper"), "not a model\nid") {
		t.Error("a refused write: said kept")
	}
}
