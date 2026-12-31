package mcp

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/crafts"
)

// D166 and D169 (tasks #2337 and #2338, rc.27): a workspace is named after its task, an agent after a scientist by the kind of work. Chat is told to choose from the list or to give a good name of its
// own; when it gave none for a new agent, the Bridge picks from the list by the plain words of the title, else the next free one, and the answer says what it chose. The list is internal/crafts.

func TestTheTitleRidesTheContextAsItsPlainWords(t *testing.T) {
	if len(AgentWords(context.Background())) != 0 {
		t.Error("a context without a title has words")
	}
	if got := strings.Join(AgentWords(WithAgentTitle(context.Background(), "Fix: the ŞİFRE page!")), " "); got != "fix the sifre page" {
		t.Errorf("words %q", got)
	}
}

// the source of the test: a call with no agent gets the craft the real source would pick (the first of the list that is not taken: nothing is)
type craftWS struct {
	*agentWS
	words [][]string
	first string // the answer of a workspace whose agent is not picked (layout 1: main)
}

func (h *craftWS) ProjectAgentWorkDir(ctx context.Context, root, agent, subdir string) (string, string, WorkspaceView, error) {
	h.words = append(h.words, AgentWords(ctx))
	d, id, v, err := h.agentWS.ProjectAgentWorkDir(ctx, root, agent, subdir)
	if agent == "" {
		n := h.first
		if n == "" {
			n = crafts.Pick(AgentWords(ctx), func(string) bool { return false })
		}
		v.Agent, v.Dir = n, "/work/"+n
	}
	return d, id, v, err
}

func TestTheTitleChoosesTheCraftOfANewAgentOnly(t *testing.T) {
	e, _, pw, _ := projEnv(t, "")
	h := &craftWS{agentWS: &agentWS{projWS: pw}}
	e.cc.SetWorkspaces(h)
	out, err := e.create(args{Project: "api", Title: "Fix the login bug", IdempotencyKey: "key-craft-0001"})
	if err != nil || out.Workspace == nil || out.Workspace.Agent != "hopper" || strings.Join(h.words[0], " ") != "fix the login bug" {
		t.Fatalf("a title: %+v %v words %v", out.Workspace, err, h.words)
	}
	// a name that is given wins: no title reaches the source
	if _, err := e.create(args{Project: "api", Agent: "docs", Title: "Fix the login bug", IdempotencyKey: "key-craft-0002"}); err != nil || len(h.words[1]) != 0 {
		t.Errorf("a given name: %v words %v", err, h.words)
	}
	// no title: the next free craft
	out, err = e.create(args{Project: "api", IdempotencyKey: "key-craft-0003"})
	if err != nil || out.Workspace.Agent != "nightingale" || len(h.words[2]) != 0 {
		t.Errorf("no title: %+v %v words %v", out.Workspace, err, h.words)
	}
}

func TestTheAnswerSaysWhichCraftTheBridgeChoseAndThatChatMayChoose(t *testing.T) {
	e, _, pw, _ := projEnv(t, "")
	h := &craftWS{agentWS: &agentWS{projWS: pw}}
	e.cc.SetWorkspaces(h)
	out, err := e.create(args{Project: "api", Title: "tests for the parser", IdempotencyKey: "key-note-0001"})
	if err != nil || out.Workspace == nil || out.Workspace.Agent != "popper" {
		t.Fatalf("%+v %v", out.Workspace, err)
	}
	n := out.Workspace.NameNote
	for _, w := range []string{"popper (tests)", "no name was given", "scientist's name by the kind of work", "a good one of your own"} {
		if !strings.Contains(n, w) {
			t.Errorf("the note %q lacks %q", n, w)
		}
	}
	if strings.Count(n, ".") != 1 || strings.ContainsAny(n, "\n<>") {
		t.Errorf("the note is not one plain sentence: %q", n)
	}
	// a name that was given, a craft's too, is Chat's own: no note
	if out, err = e.create(args{Project: "api", Agent: "popper", IdempotencyKey: "key-note-0002"}); err != nil || out.Workspace.NameNote != "" {
		t.Errorf("a given craft: %+v %v", out.Workspace, err)
	}
	// the one agent main of a workspace made before agents is not the Bridge's pick: no note
	h.first = "main"
	if out, err = e.create(args{Project: "api", IdempotencyKey: "key-note-0003"}); err != nil || out.Workspace.Agent != "main" || out.Workspace.NameNote != "" {
		t.Errorf("main: %+v %v", out.Workspace, err)
	}
	// a numbered craft is the Bridge's too, with the gloss of its craft
	h.first = "cezeri-2"
	if out, err = e.create(args{Project: "api", IdempotencyKey: "key-note-0004"}); err != nil || !strings.Contains(out.Workspace.NameNote, "cezeri-2 (infrastructure)") {
		t.Errorf("numbered: %+v %v", out.Workspace, err)
	}
	raw, _ := json.Marshal(WorkspaceInfo{Agent: "popper", NameNote: "x."})
	if !strings.Contains(string(raw), `"name_note":"x."`) {
		t.Errorf("json %s", raw)
	}
}

// Chat names them: the tool's description (with the list, read from internal/crafts), its fields and the server's instructions say so, and never a letter or a number.
func TestChatIsToldToNameTheWorkspaceAfterTheTaskAndTheAgentAfterACraft(t *testing.T) {
	var tools []struct {
		Name        string
		Description string
		InputSchema struct {
			Properties map[string]struct {
				Description string
			}
		}
	}
	if err := json.Unmarshal(fullToolSurface(t), &tools); err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, tl := range tools {
		if tl.Name != "create_session" {
			continue
		}
		found = true
		for _, w := range []string{crafts.Bare(), "after the task", "login-keycloak", "after a scientist by the kind of work", "your own good name", "never a letter or a number", "plain words of title"} {
			if !strings.Contains(tl.Description, w) {
				t.Errorf("the description of create_session lacks %q", w)
			}
		}
		agent, ws, title := tl.InputSchema.Properties["agent"].Description, tl.InputSchema.Properties["workspace"].Description, tl.InputSchema.Properties["title"].Description
		for _, w := range []string{"a scientist's name by the kind of work", crafts.Names(), "your own good name", "never a letter or a number"} { // the glossed list lives here (FIX-2343, P2-1 of review #2369)
			if !strings.Contains(agent, w) {
				t.Errorf("the field agent lacks %q (%q)", w, agent)
			}
		}
		for _, w := range []string{"the task's name", "login-keycloak", "never a letter or a number"} {
			if !strings.Contains(ws, w) {
				t.Errorf("the field workspace lacks %q (%q)", w, ws)
			}
		}
		if !strings.Contains(title, "choose the new agent's scientist name") {
			t.Errorf("the title field: %q", title)
		}
		if strings.Contains(tl.Description, crafts.Names()) {
			t.Errorf("the glossed list is in the description again: the description is for the short list")
		}
		if len(tl.Description) > 3620 { // ROOM (D222, task #2759): the two limits said apart, 3400 -> 3520; RESOURCES-BY-JOB (#2781): one short sentence more, 3601 with both at the merge (#2991)
			t.Errorf("the description of create_session is %d bytes, the pin is 3620 (main had 2973)", len(tl.Description))
		}
	}
	if !found {
		t.Fatal("no create_session")
	}
	client, _, _, _ := integration(t, true)
	instr := client.InitializeResult().Instructions
	for _, w := range []string{"after the task", "login-keycloak", "after a scientist by the kind of work", "nightingale for pages", "never a letter or a number"} {
		if !strings.Contains(instr, w) {
			t.Errorf("the server instructions lack %q", w)
		}
	}
	if len(instr) > 2800 {
		t.Errorf("the instructions are %d bytes", len(instr))
	}
}

// The length stays 16 and the reason is written down; the craft names are in the ADR (D166, D169).
func TestTheDecisionsOfD166AndD169AreWrittenDown(t *testing.T) {
	adr, err := os.ReadFile("../../docs/adr/ADR-022-A2-several-agents-of-a-project.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"D166", "D169", "D171", "stays 16", "rc.26", "skips a directory", "cirak/<workspace>/<agent>", "name_note", "internal/crafts", "no title stored", "stays `main`"} {
		if !strings.Contains(string(adr), w) {
			t.Errorf("the ADR lacks %q", w)
		}
	}
	for _, c := range crafts.List {
		if !strings.Contains(string(adr), "`"+c.Name+"`") {
			t.Errorf("the ADR does not name the craft %s", c.Name)
		}
	}
	c, err := os.ReadFile("../../docs/CONTRACTS.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(c), "name_note") || !strings.Contains(string(c), "D169") {
		t.Error("CONTRACTS.md does not name name_note and D169")
	}
}
