package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// TRUTH-1 item 2 (#3176): a turn in which the agent ran `git checkout -B <branch> origin/main` showed 12 files +1401 -20 for a change of 2 files +15 -15. The native summary is a difference of two
// snapshots of the whole tree and holds no HEAD, so the files that came with the branch change cannot be told apart; the Bridge says that they are in, and never shows the number as the agent's.

func turnMessages(t *testing.T, cmds ...string) []opencode.Message {
	t.Helper()
	sum, _ := json.Marshal(map[string]any{"diffs": []map[string]any{{"file": "a.go", "additions": 1400, "deletions": 5}, {"file": "b.go", "additions": 1, "deletions": 15}}})
	msgs := []opencode.Message{{Info: opencode.MessageInfo{ID: "msg_user1", Role: "user", Summary: sum}}}
	for i, c := range cmds {
		part, _ := json.Marshal(map[string]any{"type": "tool", "tool": "bash", "state": map[string]any{"status": "completed", "input": map[string]any{"command": c}}})
		msgs = append(msgs, opencode.Message{Info: opencode.MessageInfo{ID: "msg_a" + string(rune('a'+i)), Role: "assistant", ParentID: "msg_user1"}, Parts: []json.RawMessage{part}})
	}
	return msgs
}

func TestATurnThatChangedTheBranchSaysItsCountsAreNotTheAgentsOwn(t *testing.T) {
	for _, c := range []string{"git checkout -B feature origin/main", "cd /work && git switch -c x", "git -C /work reset --hard origin/main", "git pull --rebase", "git stash && git rebase main", "echo a; git cherry-pick abc", "git restore ."} {
		st := diffStat(turnMessages(t, c), "msg_user1")
		if st == nil || !st.IncludesBranchChange || !strings.Contains(st.Note, "not the agent's own work") || st.Files != 2 {
			t.Errorf("%q: %+v", c, st)
		}
	}
}

func TestATurnThatOnlyWroteFilesKeepsItsCountsAsTheAgents(t *testing.T) {
	for _, c := range []string{"git status", "git diff", "git add -A && git commit -m x", "git log --oneline", "go test ./...", "echo git checkout", "git commit -m 'checkout page'"} {
		st := diffStat(turnMessages(t, c), "msg_user1")
		if st == nil || st.IncludesBranchChange || st.Note != "" {
			t.Errorf("%q: %+v", c, st)
		}
	}
	if st := diffStat(turnMessages(t), "msg_user1"); st == nil || st.IncludesBranchChange {
		t.Errorf("no assistant message: %+v", st)
	}
}

func TestTheBranchChangeIsOnlyYesOrNoAndOfTheTurnItBelongsTo(t *testing.T) {
	msgs := turnMessages(t, "git checkout main")
	msgs[1].Info.ParentID = "msg_user2" // another turn's assistant message
	if BranchChangeIn(msgs, "msg_user1") {
		t.Error("another turn's command was taken")
	}
	b, _ := json.Marshal(diffStat(turnMessages(t, "git checkout -B x origin/main"), "msg_user1"))
	if strings.Contains(string(b), "origin/main") || strings.Contains(string(b), "checkout") {
		t.Errorf("the command is in the result: %s", b)
	}
}

func TestTheTimelineMarksAUserTurnWhoseSummaryIncludesABranchChange(t *testing.T) {
	red := dashboard.DefaultRedactor()
	conv := func(m opencode.Message) dashboard.NativeMessage { return convertMessage(red, m) }
	out, err := convertWindow(context.Background(), turnMessages(t, "git checkout -B feature origin/main"), conv)
	if err != nil {
		t.Fatal(err)
	}
	if !out[0].Item.DiffBranch || out[0].Item.DiffState != "changes" {
		t.Errorf("the user turn: %+v", out[0].Item)
	}
	if out[1].Item.DiffBranch {
		t.Error("an assistant message was marked")
	}
	b, _ := json.Marshal(out[0].Item)
	if !strings.Contains(string(b), `"diff_includes_branch_change":true`) {
		t.Errorf("the twin: %s", b)
	}
	out, _ = convertWindow(context.Background(), turnMessages(t, "go test ./..."), conv)
	if out[0].Item.DiffBranch {
		t.Error("a turn with no branch change was marked")
	}
}
