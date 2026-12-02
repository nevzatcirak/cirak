package claudecode

import (
	"regexp"
	"strings"
	"testing"
)

// R3-LIVE (#809 P1): a run that ends `unknown / IDENTITY_MISMATCH` must say WHICH checks of the init event failed, as closed
// words and counts only (never a value the CLI reported), so the cause of a live mismatch is readable without a debugger. The
// check itself stays exactly as strict: every mismatch below still fails closed.

var detailChars = regexp.MustCompile(`^[A-Za-z0-9_=+,.-]{1,96}$`)

func mismatch(t *testing.T, mods map[string]any) Verdict {
	t.Helper()
	v := Decide(testCfg(), []Step{line(initJSON(mods)), eof(), exit(0)})
	assertVerdict(t, v, "0", "unknown", "IDENTITY_MISMATCH", false)
	return v
}

func TestInitMismatchNamesTheFailedChecksAsClosedWords(t *testing.T) {
	other := "11111111-2222-4333-8444-555555555555"
	cases := []struct {
		name string
		mods map[string]any
		want string
	}{
		{"a resumed session that reports another id", map[string]any{"session_id": other}, "session_id"},
		{"another cwd", map[string]any{"cwd": "/somewhere/else"}, "cwd"},
		{"another version", map[string]any{"claude_code_version": "2.1.333"}, "version"},
		{"account connectors in mcp_servers", map[string]any{"mcp_servers": make([]any, 31)}, "mcp_servers=31"},
		{"a plugin", map[string]any{"plugins": make([]any, 2)}, "plugins=2"},
		{"extra tools", map[string]any{"tools": []any{"Read", "Glob", "Grep", "Task", "TodoWrite"}}, "tools_extra=2"},
		{"a missing tool", map[string]any{"tools": []any{"Read", "Glob"}}, "tools_missing=1"},
		{"another permission mode", map[string]any{"permissionMode": "acceptEdits"}, "permission_mode"},
		{"an api key source", map[string]any{"apiKeySource": "ANTHROPIC_API_KEY"}, "api_key_source"},
		{"an absent mcp_servers key", map[string]any{"mcp_servers": nil}, "mcp_servers=unknown"},
	}
	for _, tc := range cases {
		v := mismatch(t, tc.mods)
		if !strings.Contains(","+v.InitDetail+",", ","+tc.want+",") {
			t.Errorf("%s: detail %q lacks %q", tc.name, v.InitDetail, tc.want)
		}
		if !detailChars.MatchString(v.InitDetail) {
			t.Errorf("%s: detail %q is not a closed word list", tc.name, v.InitDetail)
		}
		for _, leak := range []string{other, "/somewhere/else", "ANTHROPIC_API_KEY", "Task"} {
			if strings.Contains(v.InitDetail, leak) {
				t.Errorf("%s: the detail carries a reported value %q", tc.name, leak)
			}
		}
	}
	// a compliant init has no detail and the run is not a mismatch
	v := Decide(testCfg(), []Step{line(initJSON(nil)), line(resultJSON(nil)), eof(), exit(0)})
	if v.InitDetail != "" || v.Reason == "IDENTITY_MISMATCH" {
		t.Fatalf("a compliant init: %+v", v)
	}
	// several failures are all listed
	v = mismatch(t, map[string]any{"session_id": other, "mcp_servers": make([]any, 3)})
	if !strings.Contains(v.InitDetail, "session_id") || !strings.Contains(v.InitDetail, "mcp_servers=3") {
		t.Fatalf("detail %q", v.InitDetail)
	}
}

func TestATurnEndRecordCarriesTheInitDetailClosed(t *testing.T) {
	e := TurnEnd{State: "unknown", Row: "0", Reason: "IDENTITY_MISMATCH", ExitClass: "zero", Detail: "session_id,mcp_servers=31"}
	got, invalid := e.closed()
	if invalid || got.Detail != "session_id,mcp_servers=31" {
		t.Fatalf("closed = %+v invalid=%v", got, invalid)
	}
	// anything outside the closed charset (a path, a value, a space) becomes "other": a child-reported value can never reach the history
	for _, bad := range []string{"cwd=/opt/x", "session id", "x\ny", strings.Repeat("a", 97)} {
		e.Detail = bad
		if got, _ := e.closed(); got.Detail != "other" {
			t.Errorf("%q kept as %q", bad, got.Detail)
		}
	}
	r := Record{Kind: KindTurnEnd, State: "unknown", Reason: "IDENTITY_MISMATCH", Detail: "session_id"}
	if a := r.API(); a.Detail != "session_id" {
		t.Fatalf("the API record lacks the detail: %+v", a)
	}
}
