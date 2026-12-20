package claudecode

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// ADR-041 T4: the start evidence is a CLOSED record of what the Bridge checked in the init event of one run: closed words and counts, never a name, path, id or version,
// and it is kept on success as well as on a refusal.

func evidenceOf(t *testing.T, p *ExtensionPolicy, mods map[string]any) *StartEvidence {
	t.Helper()
	cfg := testCfg()
	cfg.PermissionMode = "default"
	cfg.Extensions = p
	m := NewMachine(cfg)
	m.Feed(line(initJSON(mods)))
	return m.StartEvidence()
}

func TestStartEvidenceOfASuccessfulInit(t *testing.T) {
	e := evidenceOf(t, nil, nil)
	if e == nil {
		t.Fatal("no evidence for a passing init")
	}
	want := StartEvidence{Mode: "default", ModeOK: true, Login: "none", LoginOK: true, CwdOK: true, SessionOK: true, VersionOK: true, ListsKnown: true, Tools: 3, ToolsOK: true, OK: true}
	if *e != want {
		t.Fatalf("got  %+v\nwant %+v", *e, want)
	}
}

func TestStartEvidenceOfARefusedInitIsKeptToo(t *testing.T) {
	// the account extensions are on and two plugins are outside the approved set; one MCP server is a denied connector
	p := &ExtensionPolicy{Account: true, Plugins: []string{"ok-plugin"}, Deny: []string{"bad-conn"}}
	e := evidenceOf(t, p, map[string]any{"plugins": plug("ok-plugin", "new-one", "new-two"), "mcp_servers": srv("connected", "bad-conn", "fresh")})
	if e == nil {
		t.Fatal("no evidence for a refused init")
	}
	if e.OK || !e.ExtensionsChecked || !e.ListsKnown || e.Plugins != 3 || e.PluginsUnapproved != 2 || e.MCP != 2 || e.MCPUnapproved != 1 || e.MCPDenied != 1 || !e.ModeOK || !e.LoginOK {
		t.Fatalf("evidence %+v", *e)
	}
}

func TestStartEvidenceWithTheOptInOffCountsEveryPluginAsOutsideTheSet(t *testing.T) {
	e := evidenceOf(t, nil, map[string]any{"plugins": plug("a", "b"), "mcp_servers": srv("connected", "c")})
	if e == nil || e.ExtensionsChecked || e.Plugins != 2 || e.PluginsUnapproved != 2 || e.MCP != 1 || e.MCPUnapproved != 1 || e.OK {
		t.Fatalf("evidence %+v", e)
	}
}

func TestStartEvidenceMarksWrongFactsAndUnknownLists(t *testing.T) {
	e := evidenceOf(t, nil, map[string]any{"permissionMode": "bypassPermissions", "apiKeySource": "ANTHROPIC_API_KEY", "tools": []any{"Read", "Bash", "Glob", "Grep"}})
	if e == nil || e.Mode != "bypassPermissions" || e.ModeOK || e.Login != "other" || e.LoginOK || e.Tools != 4 || e.ToolsOK || e.OK {
		t.Fatalf("evidence %+v", e)
	}
	// a mode the closed set does not know is "other", never copied
	e = evidenceOf(t, nil, map[string]any{"permissionMode": "<script>x</script>"})
	if e == nil || e.Mode != "other" || e.ModeOK {
		t.Fatalf("hostile mode: %+v", e)
	}
	// lists the CLI did not report are unknown, never zero
	e = evidenceOf(t, nil, map[string]any{"mcp_servers": nil, "plugins": nil})
	if e == nil || e.ListsKnown || e.OK {
		t.Fatalf("absent lists: %+v", e)
	}
	// an init that cannot be read gives no evidence: "not recorded"
	m := NewMachine(testCfg())
	m.Feed(line(`{"type":"system","subtype":"init"}`))
	if got := m.StartEvidence(); got != nil && got.OK {
		t.Fatalf("an unreadable init is OK: %+v", got)
	}
	if NewMachine(testCfg()).StartEvidence() != nil {
		t.Fatal("evidence before any init")
	}
}

// The record holds no name: no slice field, only the two closed-word strings, and a hostile plugin or server name never reaches its JSON.
func TestStartEvidenceCarriesNoName(t *testing.T) {
	typ := reflect.TypeOf(StartEvidence{})
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		switch f.Type.Kind() {
		case reflect.Int, reflect.Bool:
		case reflect.String:
			if f.Name != "Mode" && f.Name != "Login" {
				t.Errorf("string field %s: only the closed words Mode and Login may be text", f.Name)
			}
		default:
			t.Errorf("field %s has kind %s: the record is closed words and counts", f.Name, f.Type.Kind())
		}
	}
	p := &ExtensionPolicy{Account: true}
	e := evidenceOf(t, p, map[string]any{"plugins": plug("SECRET-PLUGIN-NAME"), "mcp_servers": srv("connected", "SECRET-SERVER-NAME"), "cwd": testRoot, "claude_code_version": "2.1.322"})
	b, _ := json.Marshal(e)
	for _, bad := range []string{"SECRET", "2.1.322", testRoot, testUUID, "claude-sonnet"} {
		if strings.Contains(string(b), bad) {
			t.Errorf("the evidence carries %q: %s", bad, b)
		}
	}
}

func TestCleanEvidenceClosesEveryField(t *testing.T) {
	in := &StartEvidence{Mode: "../../etc", Login: "x y", Plugins: -5, PluginsUnapproved: 99999999, MCP: 7, MCPUnapproved: 9, MCPDenied: 1 << 40, Tools: -1}
	c := cleanEvidence(in)
	if c == nil || c.Mode != "other" || c.Login != "other" || c.Plugins != 0 || c.Tools != 0 {
		t.Fatalf("cleaned %+v", c)
	}
	// a part never exceeds the list it is a part of, and a count never exceeds the bound
	if c.PluginsUnapproved != 0 || c.MCPUnapproved != 7 || c.MCPDenied != 7 {
		t.Errorf("a part above its total: %+v", c)
	}
	big := cleanEvidence(&StartEvidence{Mode: "plan", Login: "none", Plugins: 1 << 40, MCP: 1 << 40, Tools: 1 << 40})
	if big.Plugins != maxEvidenceCount || big.MCP != maxEvidenceCount || big.Tools != maxEvidenceCount {
		t.Errorf("an unbounded count: %+v", big)
	}
	if cleanEvidence(nil) != nil {
		t.Fatal("nil evidence became a record")
	}
	for _, m := range []string{"default", "acceptEdits", "bypassPermissions", "plan", "dontAsk"} {
		if got := cleanEvidence(&StartEvidence{Mode: m, Login: "none"}); got.Mode != m || got.Login != "none" {
			t.Errorf("mode %s: %+v", m, got)
		}
	}
}

func TestTheStoreKeepsTheEvidenceOnTheTurnEndAndTheAPIProjectionDoesNot(t *testing.T) {
	s, _ := newStore(t, nil)
	if err := s.BeginTurn(testUUID, "exec-ev", TurnStart{Prompt: "p", Principal: "operator", KeyHashPrefix: "ab12cd34"}); err != nil {
		t.Fatal(err)
	}
	ev := &StartEvidence{Mode: "dontAsk", ModeOK: true, Login: "none", LoginOK: true, ListsKnown: true, Plugins: 2, PluginsUnapproved: 1, MCP: 1, Tools: 3, ToolsOK: true, ExtensionsChecked: true}
	if err := s.EndTurn(testUUID, "exec-ev", TurnEnd{State: "completed", Row: "1", Evidence: ev}); err != nil {
		t.Fatal(err)
	}
	res, err := s.Read(testUUID)
	if err != nil || res.Corrupt {
		t.Fatalf("read %v %v", err, res.Corrupt)
	}
	last := res.Records[len(res.Records)-1]
	if last.Kind != KindTurnEnd || last.Evidence == nil || *last.Evidence != *ev {
		t.Fatalf("turn_end %+v", last)
	}
	if b, _ := json.Marshal(last.API()); strings.Contains(string(b), "evidence") || strings.Contains(string(b), "plugins") {
		t.Fatalf("read_session_history carries the evidence: %s", b)
	}
	// a turn_end without evidence reads back without it (every earlier record)
	if err := s.BeginTurn(testUUID, "exec-ev2", TurnStart{Prompt: "p", Principal: "operator", KeyHashPrefix: "ab12cd34"}); err != nil {
		t.Fatal(err)
	}
	if err := s.EndTurn(testUUID, "exec-ev2", TurnEnd{State: "completed", Row: "1"}); err != nil {
		t.Fatal(err)
	}
	res, _ = s.Read(testUUID)
	if got := res.Records[len(res.Records)-1]; got.Evidence != nil {
		t.Fatalf("an invented evidence: %+v", got.Evidence)
	}
}

// A hostile record on disk (a mode that is not a word of the set) is cleaned on write, so it never reaches a reader.
func TestTheStoreWritesOnlyClosedEvidence(t *testing.T) {
	s, _ := newStore(t, nil)
	if err := s.BeginTurn(testUUID, "exec-ev", TurnStart{Prompt: "p", Principal: "operator", KeyHashPrefix: "ab12cd34"}); err != nil {
		t.Fatal(err)
	}
	if err := s.EndTurn(testUUID, "exec-ev", TurnEnd{State: "completed", Row: "1", Evidence: &StartEvidence{Mode: "<b>x</b>", Login: "SECRET-LOGIN", Plugins: 1 << 30}}); err != nil {
		t.Fatal(err)
	}
	res, _ := s.Read(testUUID)
	ev := res.Records[len(res.Records)-1].Evidence
	if ev == nil || ev.Mode != "other" || ev.Login != "other" || ev.Plugins != maxEvidenceCount {
		t.Fatalf("stored %+v", ev)
	}
}

// Review #1389 P2-1: an init refused ONLY by the directory, the session id or the CLI version used to leave every other field looking clean. The record now says which of those
// checks failed, and OK is false.
func TestStartEvidenceNamesTheCheckThatFailed(t *testing.T) {
	cases := map[string]struct {
		mods   map[string]any
		failed string // cwd, session, version
	}{
		"only the directory":  {map[string]any{"cwd": "/somewhere/else"}, "cwd"},
		"only the session id": {map[string]any{"session_id": "11111111-2222-4333-8444-555555555555"}, "session"},
		"only the version":    {map[string]any{"claude_code_version": "9.9.9"}, "version"},
	}
	for name, c := range cases {
		e := evidenceOf(t, nil, c.mods)
		if e == nil {
			t.Fatalf("%s: no evidence", name)
		}
		if e.OK {
			t.Errorf("%s: OK is true for a refused init: %+v", name, *e)
		}
		got := map[string]bool{"cwd": e.CwdOK, "session": e.SessionOK, "version": e.VersionOK}
		for k, ok := range got {
			if want := k != c.failed; ok != want {
				t.Errorf("%s: %s ok = %v, want %v (%+v)", name, k, ok, want, *e)
			}
		}
		// every other fact still reads true: the flags name the one that failed and nothing else
		if !e.ModeOK || !e.LoginOK || !e.ToolsOK || !e.ListsKnown {
			t.Errorf("%s: another check is flagged: %+v", name, *e)
		}
	}
}
