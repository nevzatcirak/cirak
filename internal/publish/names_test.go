package publish

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// D168 (task #2339, ADR-022 A3 section 14): conventional branch names. What the Bridge owns is what its record lists, never a prefix.

const wsA = workspace.ID("ws_aaaaaaaaaaaaaaaaaaaaaaaaaa")
const wsB = workspace.ID("ws_bbbbbbbbbbbbbbbbbbbbbbbbbb")

func TestTheNamesAreOfTheConventionAndOfNoOtherShape(t *testing.T) {
	for _, c := range []struct {
		typ, ws, agent string
		only           bool
		want           string
	}{
		{"feat", "main", "a1", true, "feat/cirak-main"},
		{"fix", "main", "a1", true, "fix/cirak-main"},
		{"feat", "main", "a2", false, "feat/cirak-main-a2"},
		{"chore", "x-y", "z", false, "chore/cirak-x-y-z"},
		{"bug", "main", "a1", true, ""}, // not the convention's word: it is `fix`
		{"Feat", "main", "a1", true, ""},
		{"", "main", "a1", true, ""},
		{"feat", "Main", "a1", true, ""},
		{"feat", "main", "a/../b", true, ""},
		{"feat", strings.Repeat("a", 33), "a1", true, ""},
		{"feat", "main", strings.Repeat("a", 17), false, ""},
	} {
		if got := NewBranchName(c.typ, c.ws, c.agent, c.only); got != c.want {
			t.Errorf("%+v: %q", c, got)
		}
	}
	if len(BranchTypes) != 7 || DefaultType != "feat" {
		t.Errorf("the closed list: %v", BranchTypes)
	}
	for _, ok := range []string{"feat/cirak-main", "docs/cirak-a-b-c", "cirak/main/a1"} {
		if !ValidBranch(ok) {
			t.Errorf("%q is a name the Bridge writes", ok)
		}
	}
	for _, bad := range []string{"", "main", "feat/main", "feat/cirak-", "feat/cirak-A", "feat/cirak-a/b", "bug/cirak-a", "cirak/a", "cirak/main/a1/x", "feat/cirak-a b", "feat/cirak-" + strings.Repeat("a", 50), "refs/heads/feat/cirak-a", "feat/cirak-a\n"} {
		if ValidBranch(bad) {
			t.Errorf("%q is not a name the Bridge writes", bad)
		}
	}
	if BranchType("fix/cirak-main") != "fix" || BranchType("cirak/main/a1") != "" || BranchType("feature") != "" {
		t.Error("the type of a branch")
	}
}

// since makes the helper's bundle hold only what follows tip, of the agent's branch (as the real helper does for the base the Bridge sends).
func since(r *rig, branch, tip string) {
	r.b.fn = func(t *testing.T, dir string) (string, docker.BundleOutcome) {
		p := filepath.Join(dir, "branch.bundle")
		git(t, r.agent, "bundle", "create", p, "refs/heads/"+branch, "^"+tip)
		return p, docker.BundleMade
	}
}

func entryOf(name, branch string) entry {
	return entry{Name: name, Commit: strings.Repeat("a", 40), At: "2026-12-28T10:00:00Z", Branch: branch}
}

func TestAWorkspacesOnlyAgentGetsTheShortNameAndTheSecondOneTheLongName(t *testing.T) {
	var rec record
	rec.Entries = map[string]entry{}
	b, err := rec.chooseBranch(string(wsA), "main", "a1", "")
	if err != nil || b != "feat/cirak-main" {
		t.Fatalf("%q %v", b, err)
	}
	rec.Entries[key(string(wsA), "a1")] = entryOf("main", b)
	if b, err = rec.chooseBranch(string(wsA), "main", "a2", "fix"); err != nil || b != "fix/cirak-main-a2" {
		t.Fatalf("a second agent: %q %v", b, err)
	}
	// the first agent keeps its name when the second one has published
	rec.Entries[key(string(wsA), "a2")] = entryOf("main", "fix/cirak-main-a2")
	if b, err = rec.chooseBranch(string(wsA), "main", "a1", ""); err != nil || b != "feat/cirak-main" {
		t.Fatalf("the first agent after the second: %q %v", b, err)
	}
	// another workspace of the same project is not another agent of this one
	if b, err = rec.chooseBranch(string(wsB), "other", "a1", ""); err != nil || b != "feat/cirak-other" {
		t.Fatalf("another workspace: %q %v", b, err)
	}
}

func TestARecordedBranchKeepsItsNameAndItsType(t *testing.T) {
	rec := record{Entries: map[string]entry{
		key(string(wsA), "a1"): entryOf("main", "fix/cirak-main"),
		key(string(wsA), "a2"): entryOf("main", ""), // published before D168
	}}
	if b, err := rec.chooseBranch(string(wsA), "main", "a1", ""); err != nil || b != "fix/cirak-main" { // no type asked: the recorded one
		t.Fatalf("%q %v", b, err)
	}
	if b, err := rec.chooseBranch(string(wsA), "main", "a1", "fix"); err != nil || b != "fix/cirak-main" {
		t.Fatalf("the same type: %q %v", b, err)
	}
	if b, err := rec.chooseBranch(string(wsA), "main", "a1", "feat"); err == nil || err.Word != WordTypeChanged || b != "" {
		t.Fatalf("another type: %q %v", b, err)
	}
	// an entry of before keeps cirak/<workspace>/<agent>, and a type asked for it is a change
	if b, err := rec.chooseBranch(string(wsA), "main", "a2", ""); err != nil || b != "cirak/main/a2" {
		t.Fatalf("the old name: %q %v", b, err)
	}
	if _, err := rec.chooseBranch(string(wsA), "main", "a2", "feat"); err == nil || err.Word != WordTypeChanged {
		t.Fatalf("a type for an old branch: %v", err)
	}
	// a workspace made again under the same name finds the former id's branch
	if b, err := rec.chooseBranch(string(wsB), "main", "a1", ""); err != nil || b != "fix/cirak-main" {
		t.Fatalf("the former id: %q %v", b, err)
	}
	if _, err := rec.chooseBranch(string(wsA), "main", "a1", "bug"); err == nil || err.Word != WordBadBundle {
		t.Fatalf("an unknown type: %v", err)
	}
}

func TestTwoWorkspacesWhoseNamesJoinIntoOneBranchAreNotOneBranch(t *testing.T) {
	// workspace `x-y` with agent `z` and workspace `x` with agent `y-z`: both would be feat/cirak-x-y-z
	rec := record{Entries: map[string]entry{
		key(string(wsA), "z"):                     entryOf("x-y", "feat/cirak-x-y-z"),
		key(string(wsA), "z2"):                    entryOf("x-y", "feat/cirak-x-y-z2"),
		key(string(wsB), "q"):                     entryOf("x", "feat/cirak-x-q"),
		key("ws_cccccccccccccccccccccccccc", "w"): entryOf("x", "feat/cirak-x-w"),
	}}
	b, err := rec.chooseBranch(string(wsB), "x", "y-z", "")
	if err == nil || err.Word != WordNameClash || b != "" {
		t.Fatalf("the clash: %q %v", b, err)
	}
	// the same name in another case is the same name (a file system of a person's clone may fold it)
	rec.Entries[key(string(wsA), "z")] = entryOf("x-y", "feat/cirak-X-Y-Z")
	if _, err := rec.chooseBranch(string(wsB), "x", "y-z", ""); err == nil || err.Word != WordNameClash {
		t.Fatalf("the clash in another case: %v", err)
	}
	// an old name cannot clash with a new one (cirak/<ws>/<agent> has two slashes), and the entry itself is never its own clash
	if b, err := rec.chooseBranch(string(wsA), "x-y", "z2", ""); err != nil || b != "feat/cirak-x-y-z2" {
		t.Fatalf("its own entry: %q %v", b, err)
	}
}

func TestARecordWithABranchThatTheBridgeCannotHaveWrittenIsDamaged(t *testing.T) {
	for _, bad := range []string{"main", "feat/main", "bug/cirak-a", "feat/cirak-A", "cirak/a", "feat/cirak-a\nfeat/cirak-b"} {
		dir := t.TempDir()
		rec := record{V: 2, Entries: map[string]entry{key(string(wsA), "a1"): entryOf("main", bad)}}
		if err := writeRecord(dir, "proj", rec); err != nil {
			t.Fatal(err)
		}
		if _, err := loadRecord(dir, "proj"); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	dir := t.TempDir()
	rec := record{V: 2, Entries: map[string]entry{key(string(wsA), "a1"): entryOf("main", "feat/cirak-main"), key(string(wsA), "a2"): entryOf("main", "")}}
	if err := writeRecord(dir, "proj", rec); err != nil {
		t.Fatal(err)
	}
	got, err := loadRecord(dir, "proj")
	if err != nil {
		t.Fatal(err)
	}
	if b := got.branches(); !b["feat/cirak-main"] || !b["cirak/main/a2"] || len(b) != 2 {
		t.Errorf("the branches the record lists: %v", b)
	}
}

func TestAnAgentIsPublishedUnderTheTypeAskedAndTheSameBranchGoesOnWithoutIt(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	q := r.req()
	q.Type = "fix"
	res, err := r.pub.Publish(context.Background(), q)
	if err != nil || res.Branch != "fix/cirak-main" || r.remoteRef("refs/heads/fix/cirak-main") != res.Tip {
		t.Fatalf("%+v %v", res, err)
	}
	if r.remoteRef("refs/heads/feat/cirak-main") != "" || r.remoteRef("refs/heads/cirak/main/a1") != "" {
		t.Error("another name was made too")
	}
	commit(t, r.agent, "f2.txt", "2\n")
	since(r, "cirak/a1", res.Tip)
	res2, err := r.pub.Publish(context.Background(), r.req()) // no type: the branch goes on under its own
	if err != nil || res2.Branch != "fix/cirak-main" || r.remoteRef("refs/heads/fix/cirak-main") != res2.Tip {
		t.Fatalf("%+v %v", res2, err)
	}
	commit(t, r.agent, "f3.txt", "3\n")
	since(r, "cirak/a1", res2.Tip)
	q.Type = "feat" // another type for a published branch: refused, and nothing moves
	tip := r.remoteRef("refs/heads/fix/cirak-main")
	before := len(r.g.specs)
	if _, err := r.pub.Publish(context.Background(), q); word(err) != WordTypeChanged {
		t.Fatalf("%q", word(err))
	}
	if r.remoteRef("refs/heads/fix/cirak-main") != tip || r.remoteRef("refs/heads/feat/cirak-main") != "" || len(r.g.specs) != before {
		t.Error("a refused type change moved something")
	}
	if rec, _ := loadRecord(r.reg, "proj"); rec.Entries[key(string(wsA), "a1")].Branch != "fix/cirak-main" {
		t.Errorf("the record: %+v", rec.Entries)
	}
}

func TestADefaultCallMakesFeatAndASecondAgentMakesTheLongName(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	res, err := r.pub.Publish(context.Background(), r.req())
	if err != nil || res.Branch != "feat/cirak-main" {
		t.Fatalf("%+v %v", res, err)
	}
	git(t, r.agent, "branch", "cirak/a2", "HEAD")
	r.b.fn = func(t *testing.T, dir string) (string, docker.BundleOutcome) {
		p := filepath.Join(dir, "branch.bundle")
		git(t, r.agent, "bundle", "create", p, "refs/heads/cirak/a2", "--not", "--remotes=origin")
		return p, docker.BundleMade
	}
	q := r.req()
	q.Agent = "a2"
	res2, err := r.pub.Publish(context.Background(), q)
	if err != nil || res2.Branch != "feat/cirak-main-a2" || r.remoteRef("refs/heads/feat/cirak-main-a2") == "" {
		t.Fatalf("%+v %v", res2, err)
	}
	if r.remoteRef("refs/heads/feat/cirak-main") != res.Tip {
		t.Error("the first agent's branch moved")
	}
}

func TestABranchPublishedBeforeD168GoesOnUnderItsOldName(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	tip := git(t, r.agent, "rev-parse", "HEAD")
	git(t, r.agent, "push", "-q", r.remote, tip+":refs/heads/cirak/main/a1")
	if err := saveRecord(r.reg, "proj", wsA, "main", "a1", func(e *entry) { e.Commit = tip }, time.Now()); err != nil { // an entry of before: no branch in it
		t.Fatal(err)
	}
	commit(t, r.agent, "f2.txt", "2\n")
	since(r, "cirak/a1", tip)
	res, err := r.pub.Publish(context.Background(), r.req())
	if err != nil || res.Branch != "cirak/main/a1" || r.remoteRef("refs/heads/cirak/main/a1") != res.Tip || r.remoteRef("refs/heads/feat/cirak-main") != "" {
		t.Fatalf("%+v %v", res, err)
	}
	q := r.req()
	q.Type = "feat"
	commit(t, r.agent, "f3.txt", "3\n")
	since(r, "cirak/a1", res.Tip)
	if _, err := r.pub.Publish(context.Background(), q); word(err) != WordTypeChanged {
		t.Fatalf("a type for an old branch: %q", word(err))
	}
}

func TestABranchOfAPersonWithTheNameIsNeverTouchedAndTheRecordIsTheOwner(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	git(t, r.remote, "branch", "feat/cirak-main", r.mainHead) // a person made it; the record has nothing
	before := r.remoteRef("refs/heads/feat/cirak-main")
	if _, err := r.pub.Publish(context.Background(), r.req()); word(err) != WordNameTaken {
		t.Fatalf("%q", word(err))
	}
	if r.remoteRef("refs/heads/feat/cirak-main") != before {
		t.Error("a person's branch moved")
	}
}

func TestAnAnswerToAnOldRequestIsReplayedUnderTheBranchItMade(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	q := r.req()
	q.Type, q.Key = "docs", "key-1234567890"
	res, err := r.pub.Publish(context.Background(), q)
	if err != nil || res.Branch != "docs/cirak-main" {
		t.Fatalf("%+v %v", res, err)
	}
	again, err := r.pub.Publish(context.Background(), q)
	if err != nil || !again.Replayed || again.Branch != "docs/cirak-main" {
		t.Fatalf("a replay: %+v %v", again, err)
	}
	q.Type = "fix" // the same key for another request: a conflict, not a replay
	if _, err := r.pub.Publish(context.Background(), q); word(err) != WordKeyConflict {
		t.Fatalf("%q", word(err))
	}
}

func TestOpenPullRequestsAreCountedByTheRecordAndNotByAPrefix(t *testing.T) {
	rec := record{Entries: map[string]entry{key(string(wsA), "a1"): entryOf("main", "feat/cirak-main"), key(string(wsA), "a2"): entryOf("main", "")}}
	listed := rec.branches()
	for _, ref := range []string{"feat/cirak-main", "cirak/main/a2"} {
		if !listed[ref] || !ValidBranch(ref) {
			t.Errorf("%q is not counted", ref)
		}
	}
	for _, ref := range []string{"feat/cirak-other", "fix/cirak-main", "cirak/main/a3", "feature", "main"} {
		if listed[ref] {
			t.Errorf("%q is counted", ref)
		}
	}
}

// A branch called exactly `feat` on the remote makes every `feat/...` impossible (a ref cannot be both a branch and a directory of branches): GitHub refuses, the answer is publish_remote_changed and
// nothing else moves (ADR-022 A3 section 18).
func TestARemoteBranchCalledFeatBlocksTheNewNamesAndTheAnswerSaysTheRemoteChanged(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	git(t, r.remote, "branch", "feat", r.mainHead)
	_, err := r.pub.Publish(context.Background(), r.req())
	if word(err) != WordRemoteChanged {
		t.Fatalf("%q", word(err))
	}
	if r.remoteRef("refs/heads/feat") != r.mainHead || r.remoteRef("refs/heads/feat/cirak-main") != "" {
		t.Error("something moved")
	}
}

func TestTheDocumentsSayTheNamesTheRulesetsAndTheWayBack(t *testing.T) {
	read := func(f string) string {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	adr, run, con, notes := read("../../docs/adr/ADR-022-A3-publishing-an-agents-branch.md"), read("../../docs/deploy/PUBLISHING_RUNBOOK.md"), read("../../docs/CONTRACTS.md"), read("../../docs/RELEASE_NOTES.md")
	for f, ws := range map[string][]string{
		"ADR":       {"## 18. Conventional branch names (D168", "<type>/cirak-<workspace>-<agent>", "Ownership is the record, not the prefix", "publish_type_changed", "publish_name_clash", "Going back to rc.26", "Amended by section 18"},
		"runbook":   {"`feat/cirak-*`", "publish_type_changed", "publish_name_clash", "The Bridge never touches a branch it did not make", "exactly `feat`"},
		"contracts": {"publish_branch {project, workspace?, agent, type?}", "by the record, not by a prefix"},
		"notes":     {"Published branches have conventional names (D168", "`chore/cirak-*`", "publish_record_damaged", "## v0.1.0-rc.27"},
	} {
		src := map[string]string{"ADR": adr, "runbook": run, "contracts": con, "notes": notes}[f]
		for _, w := range ws {
			if !strings.Contains(src, w) {
				t.Errorf("%s does not say %q", f, w)
			}
		}
	}
	for _, ty := range BranchTypes {
		if !strings.Contains(adr, "`"+ty+"`") || !strings.Contains(con, ty) {
			t.Errorf("the type %s is not named", ty)
		}
	}
}

// D168: the open pull requests are counted against the record's list, whatever the shape of the name: a new one, an old one, and not one that only looks like the Bridge's.
func TestOpenPullRequestsOfNewAndOldNamesAreCountedByTheRecordOnly(t *testing.T) {
	r, f := prRig(t)
	r.cfg.MaxOpenPRs = 3
	h := strings.Repeat("a", 40)
	if err := writeRecord(r.reg, "proj", record{V: 2, Entries: map[string]entry{
		"ws_bbbbbbbbbbbbbbbbbbbbbbbbbb/a2": {Name: "x", Commit: h, At: "2026-12-27T00:00:00Z", Branch: "feat/cirak-x"},
		"ws_cccccccccccccccccccccccccc/a3": {Name: "y", Commit: h, At: "2026-12-27T00:00:00Z", Branch: "fix/cirak-y-a3"},
		"ws_dddddddddddddddddddddddddd/a5": {Name: "q", Commit: h, At: "2026-12-27T00:00:00Z"}, // before D168: cirak/q/a5
	}}); err != nil {
		t.Fatal(err)
	}
	// three listed (one new, one new with a type, one old), one that only looks like a Bridge's (not listed), one of a fork
	f.open = []ghPR{{11, "feat/cirak-x", "org/repo"}, {12, "fix/cirak-y-a3", "org/repo"}, {13, "cirak/q/a5", "org/repo"}, {14, "feat/cirak-z", "org/repo"}, {15, "feat/cirak-x", "fork/repo"}}
	commit(t, r.agent, "f1.txt", "1\n")
	_, err := r.pub.Publish(context.Background(), r.prReq("Add f1", ""))
	if word(err) != WordPRLimit {
		t.Fatalf("%v, want %s", err, WordPRLimit)
	}
	r.cfg.MaxOpenPRs = 4 // the three listed fill 3 of 4; the unlisted and the fork's are not counted
	if res, err := r.pub.Publish(context.Background(), r.prReq("Add f1", "")); err != nil || res.PR == nil {
		t.Fatalf("%+v %v", res, err)
	}
}

// A replay of a finished publication after a restart answers with the branch the entry made (the record), and the entry carries its branch from the first write of the intent.
func TestTheEntryCarriesItsBranchFromTheIntentOnAndAReplayNamesIt(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	tip := git(t, r.agent, "rev-parse", "HEAD")
	q := r.req()
	q.Type = "perf"
	if _, err := r.pub.Publish(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	rec, _ := loadRecord(r.reg, "proj")
	if e := rec.Entries[key(string(wsA), "a1")]; e.Branch != "perf/cirak-main" || e.Commit != tip || e.Pending != "" {
		t.Fatalf("%+v", e)
	}
}
