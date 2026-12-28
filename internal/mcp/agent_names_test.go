package mcp

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// D166 (task #2337, rc.27): a workspace and an agent are named after their task, never a letter or a number. Chat is told to name them; when it did not name a new agent, the Bridge makes the
// name from the session's title (else as before: a2, a3), and the answer says that a name would be better.

func TestANameIsMadeFromATitle(t *testing.T) {
	for in, want := range map[string]string{
		"Login Keycloak":                     "login-keycloak",
		"  docs: Traefik!  ":                 "docs-traefik",
		"Şifre ığdır çözümü":                 "sifre-igdir",
		"İstanbul ÖĞRENCİ Üniversitesi":      "istanbul-ogrenci",
		"fix the login-keycloak guide today": "fix-the-login",
		"abcdefghijklmnopqrstuvwxyz":         "abcdefghijklmnop",
		"123 fix --- the Thing":              "fix-the-thing",
		"ödev şablonu ığdır çay üzüm":        "odev-sablonu",
		"ÖDEV ŞABLONU":                       "odev-sablonu",
		"ığ çö üş":                           "ig-co-us",
		"ĞIÇ":                                "gic",
		"a--b":                               "a-b",
		"":                                   "",
		"1234":                               "",
		"---":                                "",
		"日本語":                                "",
	} {
		if got := NameFromTitle(in); got != want {
			t.Errorf("NameFromTitle(%q) = %q, want %q", in, got, want)
		}
		if got := NameFromTitle(in); got != "" && !agentName.MatchString(got) {
			t.Errorf("NameFromTitle(%q) = %q is not an agent's name", in, got)
		}
	}
}

func TestTheHintRidesTheContext(t *testing.T) {
	if AgentHint(context.Background()) != "" {
		t.Error("a context without a hint has one")
	}
	if got := AgentHint(WithAgentHint(context.Background(), "docs-traefik")); got != "docs-traefik" {
		t.Errorf("hint %q", got)
	}
	for _, bad := range []string{"../x", "A", "a b", strings.Repeat("a", 17), "1a"} {
		if got := AgentHint(WithAgentHint(context.Background(), bad)); got != "" {
			t.Errorf("the hint %q was carried as %q", bad, got)
		}
	}
}

type hintWS struct {
	*agentWS
	hints []string
	next  string // the agent a call without a name gets
}

func (h *hintWS) ProjectAgentWorkDir(ctx context.Context, root, agent, subdir string) (string, string, WorkspaceView, error) {
	h.hints = append(h.hints, AgentHint(ctx))
	d, id, v, err := h.agentWS.ProjectAgentWorkDir(ctx, root, agent, subdir)
	if agent == "" {
		v.Agent, v.Dir = h.next, "/work/"+h.next
		if AgentHint(ctx) != "" {
			v.Agent, v.Dir = AgentHint(ctx), "/work/"+AgentHint(ctx)
		}
	}
	return d, id, v, err
}

func TestTheTitleMakesTheHintOfANewAgentOnly(t *testing.T) {
	e, _, pw, _ := projEnv(t, "")
	h := &hintWS{agentWS: &agentWS{projWS: pw}, next: "a2"}
	e.cc.SetWorkspaces(h)
	out, err := e.create(args{Project: "api", Title: "Login Keycloak", IdempotencyKey: "key-hint-0001"})
	if err != nil || out.Workspace == nil || out.Workspace.Agent != "login-keycloak" || h.hints[0] != "login-keycloak" {
		t.Fatalf("a title: %+v %v hints %v", out.Workspace, err, h.hints)
	}
	if out.Workspace.NameNote != "" {
		t.Errorf("a name made from the title says %q", out.Workspace.NameNote)
	}
	// a name given wins: no hint is sent
	if _, err := e.create(args{Project: "api", Agent: "docs", Title: "Login Keycloak", IdempotencyKey: "key-hint-0002"}); err != nil || h.hints[1] != "" {
		t.Errorf("a given name: %v hints %v", err, h.hints)
	}
	// no title: no hint
	if _, err := e.create(args{Project: "api", IdempotencyKey: "key-hint-0003"}); err != nil || h.hints[2] != "" {
		t.Errorf("no title: %v hints %v", err, h.hints)
	}
	// a title with no usable word: no hint
	if _, err := e.create(args{Project: "api", Title: "1234", IdempotencyKey: "key-hint-0004"}); err != nil || h.hints[3] != "" {
		t.Errorf("a number title: %v hints %v", err, h.hints)
	}
}

func TestTheAnswerSaysANameWouldBeBetterWhenTheBridgeMadeALetterAndANumber(t *testing.T) {
	e, _, pw, _ := projEnv(t, "")
	h := &hintWS{agentWS: &agentWS{projWS: pw}, next: "a2"}
	e.cc.SetWorkspaces(h)
	out, err := e.create(args{Project: "api", IdempotencyKey: "key-note-0001"}) // no name, no title: a2, never a failure
	if err != nil || out.Workspace == nil || out.Workspace.Agent != "a2" {
		t.Fatalf("%+v %v", out.Workspace, err)
	}
	n := out.Workspace.NameNote
	for _, w := range []string{"a2", "no name was given", "a short name made from the task", "login-keycloak"} {
		if !strings.Contains(n, w) {
			t.Errorf("the note %q lacks %q", n, w)
		}
	}
	if strings.Count(n, ".") != 1 || strings.ContainsAny(n, "\n<>") {
		t.Errorf("the note is not one plain sentence: %q", n)
	}
	// the first agent main is as it is: no note
	h.next = "main"
	if out, err = e.create(args{Project: "api", IdempotencyKey: "key-note-0002"}); err != nil || out.Workspace.Agent != "main" || out.Workspace.NameNote != "" {
		t.Errorf("main: %+v %v", out.Workspace, err)
	}
	// a name that was given (even a2) is the person's own: no note
	h.next = "a2"
	if out, err = e.create(args{Project: "api", Agent: "a2", IdempotencyKey: "key-note-0003"}); err != nil || out.Workspace.NameNote != "" {
		t.Errorf("a given a2: %+v %v", out.Workspace, err)
	}
	// the note is in the JSON the client reads
	raw, _ := json.Marshal(WorkspaceInfo{Agent: "a3", NameNote: "x."})
	if !strings.Contains(string(raw), `"name_note":"x."`) {
		t.Errorf("json %s", raw)
	}
}

// Chat names workspace and agent: the tool's description, its fields and the server's instructions say so, with examples and never a letter or a number.
func TestChatIsToldToNameWorkspaceAndAgentAfterTheTask(t *testing.T) {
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
		for _, w := range []string{"short name made from the task", "login-keycloak", "never a letter or a number", "named from title"} {
			if !strings.Contains(tl.Description, w) {
				t.Errorf("the description of create_session lacks %q", w)
			}
		}
		for _, f := range []string{"agent", "workspace"} {
			d := tl.InputSchema.Properties[f].Description
			for _, w := range []string{"short name made from the task", "never a letter or a number"} {
				if !strings.Contains(d, w) {
					t.Errorf("the field %s lacks %q (%q)", f, w, d)
				}
			}
		}
		if d := tl.InputSchema.Properties["title"].Description; !strings.Contains(d, "names the new agent") {
			t.Errorf("the title field does not say it names the new agent: %q", d)
		}
		if len(tl.Description) > 3400 {
			t.Errorf("the description of create_session is %d bytes", len(tl.Description))
		}
	}
	if !found {
		t.Fatal("no create_session")
	}
	client, _, _, _ := integration(t, true)
	instr := client.InitializeResult().Instructions
	for _, w := range []string{"short name made from the task", "login-keycloak", "never a letter or a number"} {
		if !strings.Contains(instr, w) {
			t.Errorf("the server instructions lack %q", w)
		}
	}
	if len(instr) > 2700 {
		t.Errorf("the instructions are %d bytes", len(instr))
	}
}

// The length stays 16 and the reason is written down (D166, task #2337): the ADR says what 32 would touch and why it was not raised, and the contract names the field of the answer.
func TestTheLengthDecisionOfD166IsWrittenDown(t *testing.T) {
	adr, err := os.ReadFile("../../docs/adr/ADR-022-A2-several-agents-of-a-project.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"D166", "stays 16", "rc.26", "skips a directory", "cirak/<workspace>/<agent>", "name_note", "NameFromTitle", "no title stored", "a2"} {
		if !strings.Contains(string(adr), w) {
			t.Errorf("the ADR lacks %q", w)
		}
	}
	c, err := os.ReadFile("../../docs/CONTRACTS.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(c), "name_note") {
		t.Error("CONTRACTS.md does not name name_note")
	}
}

// A title that makes a letter, or a letter and a number, is as empty of the task as a2: the note says so; a name of words does not.
func TestATitleOfALetterAndANumberGetsTheNoteToo(t *testing.T) {
	for title, want := range map[string]bool{"b": true, "B2": true, "x 7": false, "ab2": false, "Login": false} {
		e, _, pw, _ := projEnv(t, "") // a fresh environment each: the create limit of an hour is 5
		e.cc.SetWorkspaces(&hintWS{agentWS: &agentWS{projWS: pw}, next: "a2"})
		o, err := e.create(args{Project: "api", Title: title, IdempotencyKey: "key-note-title-1"})
		if err != nil || (o.Workspace.NameNote != "") != want {
			t.Errorf("title %q: agent %q note %q (%v)", title, o.Workspace.Agent, o.Workspace.NameNote, err)
		}
	}
}
