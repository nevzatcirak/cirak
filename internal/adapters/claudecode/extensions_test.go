package claudecode

import (
	"slices"
	"strings"
	"testing"
)

// D81: the init check compares plugin and MCP server names to the builtin baseline and the approved set.

func plug(names ...string) []any {
	out := []any{}
	for _, n := range names {
		out = append(out, map[string]any{"name": n, "path": "/x/" + n})
	}
	return out
}

func srv(status string, names ...string) []any {
	out := []any{}
	for _, n := range names {
		out = append(out, map[string]any{"name": n, "status": status})
	}
	return out
}

func extCfg(p *ExtensionPolicy) Config {
	c := testCfg()
	c.Extensions = p
	return c
}

func initVerdict(t *testing.T, p *ExtensionPolicy, mods map[string]any) Verdict {
	t.Helper()
	m := NewMachine(extCfg(p))
	m.Feed(line(initJSON(mods)))
	return m.Verdict()
}

func passes(t *testing.T, name string, p *ExtensionPolicy, mods map[string]any) {
	t.Helper()
	v := initVerdict(t, p, mods)
	if v.Decided && len(v.Violations) > 0 {
		t.Errorf("%s: refused: %v %s", name, v.Violations, v.InitDetail)
	}
}

func refuses(t *testing.T, name string, p *ExtensionPolicy, mods map[string]any, wantNames ...string) Verdict {
	t.Helper()
	v := initVerdict(t, p, mods)
	if !v.Decided || v.Reason != "EXTENSIONS_UNAPPROVED" {
		t.Fatalf("%s: verdict reason %q violations %v (want EXTENSIONS_UNAPPROVED)", name, v.Reason, v.Violations)
	}
	for _, n := range wantNames {
		if !slices.Contains(v.ExtensionNames, n) {
			t.Errorf("%s: names %v lack %q", name, v.ExtensionNames, n)
		}
	}
	return v
}

func baseline() []any { return plug(BuiltinBaseline...) }

func TestExtensionsBaselinePassesOffAndOn(t *testing.T) {
	for _, on := range []bool{false, true} {
		passes(t, "baseline", &ExtensionPolicy{Account: on}, map[string]any{"plugins": baseline()})
	}
	passes(t, "empty", &ExtensionPolicy{}, map[string]any{"plugins": plug()})
}

func TestExtensionsExtraBuiltinRefuses(t *testing.T) {
	for _, on := range []bool{false, true} {
		v := refuses(t, "extra builtin", &ExtensionPolicy{Account: on}, map[string]any{"plugins": plug(append(slices.Clone(BuiltinBaseline), "cc-plugin-new-thing")...)}, "cc-plugin-new-thing")
		if len(v.ExtensionNames) != 1 {
			t.Errorf("names %v: only the new one belongs in the error", v.ExtensionNames)
		}
	}
}

func TestExtensionsApprovedSyncedPluginPassesAndNewOneRefusesWithNamesOnly(t *testing.T) {
	p := &ExtensionPolicy{Account: true, Plugins: []string{"design", "engineering"}}
	passes(t, "approved", p, map[string]any{"plugins": append(baseline(), plug("design", "engineering")...)})
	m := NewMachine(extCfg(p))
	m.Feed(line(initJSON(map[string]any{"plugins": append(baseline(), plug("design", "surprise")...)})))
	v := m.Verdict()
	if v.Reason != "EXTENSIONS_UNAPPROVED" || !slices.Equal(v.ExtensionNames, []string{"surprise"}) {
		t.Fatalf("reason %q names %v", v.Reason, v.ExtensionNames)
	}
	if strings.Contains(v.InitDetail, "/x/") || strings.Contains(v.InitDetail, "surprise") {
		t.Errorf("the closed detail must carry counts, not names or paths: %q", v.InitDetail)
	}
	if !detailString.MatchString(v.InitDetail) {
		t.Errorf("detail %q is not a closed turn_end detail", v.InitDetail)
	}
	// with the account opt-in off, the approved set is ignored
	refuses(t, "off ignores store", &ExtensionPolicy{Plugins: []string{"design"}}, map[string]any{"plugins": append(baseline(), plug("design")...)}, "design")
}

func TestExtensionsConnectorInAnyStatusPassesAndNewOneRefuses(t *testing.T) {
	p := &ExtensionPolicy{Account: true, MCP: []string{"claude.ai Gmail", "plugin:design:figma"}}
	for _, st := range []string{"connected", "pending", "needs-auth", "failed", "disabled", "whatever-new"} {
		passes(t, st, p, map[string]any{"plugins": baseline(), "mcp_servers": srv(st, "claude.ai Gmail", "plugin:design:figma")})
	}
	for _, st := range []string{"pending", "failed", "needs-auth"} {
		refuses(t, "new connector "+st, p, map[string]any{"plugins": baseline(), "mcp_servers": srv(st, "claude.ai Slack")}, "claude.ai Slack")
	}
	// removals are fine: fewer than the approved set is not a refusal
	passes(t, "removal", p, map[string]any{"plugins": baseline(), "mcp_servers": srv("connected", "claude.ai Gmail")})
	passes(t, "none", p, map[string]any{"plugins": baseline(), "mcp_servers": srv("connected")})
	refuses(t, "new connector", p, map[string]any{"plugins": baseline(), "mcp_servers": srv("connected", "claude.ai Gmail", "claude.ai Slack")}, "claude.ai Slack")
	// the opt-in off: no MCP server at all
	refuses(t, "off", &ExtensionPolicy{MCP: []string{"claude.ai Gmail"}}, map[string]any{"plugins": baseline(), "mcp_servers": srv("connected", "claude.ai Gmail")}, "claude.ai Gmail")
}

func TestExtensionsCirakConnectorIsRefusedEvenIfApproved(t *testing.T) {
	p := &ExtensionPolicy{Account: true, MCP: []string{"claude.ai CIRAK MCP"}}
	v := refuses(t, "cirak", p, map[string]any{"plugins": baseline(), "mcp_servers": srv("connected", "claude.ai CIRAK MCP")}, "claude.ai CIRAK MCP")
	if !slices.Contains(v.Violations, "extensions_denied") || slices.Contains(v.Violations, "extensions_unapproved") {
		t.Errorf("violations %v: a denied server is denied, not merely new", v.Violations)
	}
	// case does not matter; a worker_mcp_deny name is denied the same way
	refuses(t, "case", p, map[string]any{"plugins": baseline(), "mcp_servers": srv("failed", "claude.ai cirak mcp")})
	d := &ExtensionPolicy{Account: true, MCP: []string{"claude.ai Indeed"}, Deny: []string{"Indeed"}}
	refuses(t, "noise", d, map[string]any{"plugins": baseline(), "mcp_servers": srv("connected", "claude.ai Indeed")}, "claude.ai Indeed")
}

func TestExtensionsUnknownListsAndOddNamesRefuse(t *testing.T) {
	p := &ExtensionPolicy{Account: true}
	for name, mods := range map[string]map[string]any{
		"plugins absent":     {"plugins": nil},
		"mcp absent":         {"mcp_servers": nil},
		"plugin no name":     {"plugins": []any{map[string]any{"path": "/x"}}},
		"mcp name not text":  {"mcp_servers": []any{map[string]any{"name": 7}}},
		"plugins not a list": {"plugins": "none"},
	} {
		v := initVerdict(t, p, mods)
		if v.Reason != "EXTENSIONS_UNAPPROVED" || !slices.Contains(v.Violations, "extensions_unknown") {
			t.Errorf("%s: reason %q violations %v", name, v.Reason, v.Violations)
		}
	}
	// a name with characters outside the closed set can never be approved, and is shown cleaned
	odd := "evil\nname"
	v := refuses(t, "odd", &ExtensionPolicy{Account: true, Plugins: []string{odd}}, map[string]any{"plugins": append(baseline(), plug(odd)...)})
	for _, n := range v.ExtensionNames {
		if strings.ContainsAny(n, "\n\x00") {
			t.Errorf("name %q was not cleaned", n)
		}
	}
	if len(v.ObservedPlugins) != len(BuiltinBaseline) {
		t.Errorf("observed %v: an unsupported name must not be offered for approval", v.ObservedPlugins)
	}
}

func TestExtensionsOtherInitFailuresKeepIdentityMismatch(t *testing.T) {
	v := initVerdict(t, &ExtensionPolicy{Account: true}, map[string]any{"plugins": append(baseline(), plug("zzz")...), "cwd": "/elsewhere"})
	if v.Reason != "IDENTITY_MISMATCH" {
		t.Errorf("reason %q: a wrong directory is a mismatch even with an extension finding", v.Reason)
	}
}

func TestExtensionsNilPolicyKeepsTheOlderRule(t *testing.T) {
	v := initVerdict(t, nil, map[string]any{"plugins": plug("anything")})
	if v.Reason != "IDENTITY_MISMATCH" || !slices.Contains(v.Violations, "plugins") {
		t.Errorf("reason %q violations %v", v.Reason, v.Violations)
	}
}

func TestExtensionsHookEventBeforeInitStillRefuses(t *testing.T) {
	m := NewMachine(extCfg(&ExtensionPolicy{Account: true}))
	m.Feed(line(mustJSON(map[string]any{"type": "system", "subtype": "hook_started", "session_id": testUUID})))
	v := m.Verdict()
	if !v.Decided || v.Reason != "IDENTITY_MISMATCH" {
		t.Errorf("verdict %+v", v)
	}
}

func TestWorkerSettingsRenderTheExtensionKeysPerMode(t *testing.T) {
	for _, on := range []bool{false, true} {
		r := wkRun(t)
		r.AccountExtensions, r.MCPDeny = on, []string{"Indeed", "Kiwi.com"}
		inline, err := RenderWorkerSettings(r)
		if err != nil {
			t.Fatal(err)
		}
		user, err := RenderWorkerUserSettings(r)
		if err != nil {
			t.Fatal(err)
		}
		for name, doc := range map[string]string{"inline": inline, "user": user} {
			wantSync, wantDis := `"syncClaudeAiPlugins":false`, `"disableClaudeAiConnectors":true`
			if on {
				wantSync, wantDis = `"syncClaudeAiPlugins":true`, `"disableClaudeAiConnectors":false`
			}
			for _, w := range []string{wantSync, wantDis, `"disableAllHooks":true`,
				`{"serverName":"claude.ai CIRAK MCP"}`, `{"serverName":"claude.ai Indeed"}`, `{"serverName":"claude.ai Kiwi.com"}`,
				`"mcp__claude_ai_CIRAK_MCP__*"`, `"mcp__claude_ai_Indeed__*"`, `"mcp__claude_ai_Kiwi_com__*"`} {
				if !strings.Contains(doc, w) {
					t.Errorf("on=%v %s lacks %s", on, name, w)
				}
			}
			if strings.Contains(doc, `"allow"`) {
				t.Errorf("%s carries an allow list: connector tools must stay on the permission path", name)
			}
		}
	}
	// the Cirak connector is denied with no configured list at all
	r := wkRun(t)
	doc, _ := RenderWorkerSettings(r)
	if !strings.Contains(doc, `"claude.ai CIRAK MCP"`) || !strings.Contains(doc, `mcp__claude_ai_CIRAK_MCP__*`) {
		t.Error("the Cirak connector is not denied by default")
	}
}

func TestExtensionSetValidation(t *testing.T) {
	good := ExtensionSet{Version: 1, Plugins: []string{"design"}, MCP: []string{"claude.ai Gmail"}}
	if err := good.Valid(); err != nil {
		t.Error(err)
	}
	for name, s := range map[string]ExtensionSet{
		"version":   {Version: 2},
		"empty":     {Version: 1, Plugins: []string{""}},
		"bad chars": {Version: 1, MCP: []string{"a\nb"}},
		"question":  {Version: 1, MCP: []string{"a?b"}},
		"long":      {Version: 1, MCP: []string{strings.Repeat("a", 65)}},
	} {
		if s.Valid() == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// #1263 P3-1: the self-connector backstop is case-insensitive and does not depend on the separator: the live display name `CIRAK MCP` (space,
// upper case), `CIRAK_MCP` and a hyphenated or mixed-case spelling are all denied, even when the approved set lists them.
func TestExtensionsCirakConnectorSpellings(t *testing.T) {
	for _, name := range []string{"CIRAK MCP", "claude.ai CIRAK MCP", "CIRAK_MCP", "claude.ai CIRAK_MCP", "Cirak MCP", "cirak-mcp", "claude.ai cirak_mcp", "xCIRAKx"} {
		p := &ExtensionPolicy{Account: true, MCP: []string{name}}
		if !p.IsDenied(name) {
			t.Errorf("%q is not denied", name)
		}
		v := refuses(t, name, p, map[string]any{"plugins": baseline(), "mcp_servers": srv("connected", name)}, name)
		if !slices.Contains(v.Violations, "extensions_denied") {
			t.Errorf("%q: violations %v", name, v.Violations)
		}
	}
	// a name without the marker is not caught by the backstop (it is a new name: refused until approved, never auto-approved)
	if (&ExtensionPolicy{}).IsDenied("claude.ai Slack") {
		t.Error("an unrelated connector is denied by the backstop")
	}
}

// #1281: with an extension policy the init's connector tools (mcp__<server>__<tool>) are not part of the tools comparison; every other name still is.
func TestExtensionsInitConnectorToolsAreNotAToolsMismatch(t *testing.T) {
	mk := func(ext *ExtensionPolicy, tools string) Verdict {
		cfg := Config{RequestedUUID: testUUID, CanonicalRoot: "/srv/w", AllowedVersions: []string{"2.1.322"}, Tools: []string{}, PermissionMode: "dontAsk", Extensions: ext}
		init := `{"type":"system","subtype":"init","session_id":"` + testUUID + `","cwd":"/srv/w","claude_code_version":"2.1.322","tools":[` + tools + `],"mcp_servers":[],"plugins":[],"apiKeySource":"none","permissionMode":"dontAsk"}`
		return Decide(cfg, []Step{line(init), eof(), exit(0)})
	}
	on := &ExtensionPolicy{Account: true, MCP: []string{"Slack"}}
	if v := mk(on, `"mcp__Slack__post","mcp__Slack__read"`); strings.Contains(v.InitDetail, "tools") {
		t.Errorf("connector tools counted as a tools mismatch: %q", v.InitDetail)
	}
	if v := mk(on, `"mcp__Slack__post","Bash"`); !strings.Contains(v.InitDetail, "tools") {
		t.Errorf("a built-in tool next to connector tools was accepted: %q", v.InitDetail)
	}
	if v := mk(nil, `"mcp__Slack__post"`); !strings.Contains(v.InitDetail, "tools") {
		t.Errorf("without an extension policy a connector tool must still be a mismatch: %q", v.InitDetail)
	}
}

// Live S4 (rc.14): the refusal of the extension set is a definite failure for a run that asks for it (a worker start, and since D89 item 1.2 a create bootstrap);
// every other refusal, and a run that does not ask, keeps ADR-021 row 0: unknown, guard kept.
func refusedWith(t *testing.T, fail bool, p *ExtensionPolicy, mods map[string]any) (Verdict, Action) {
	t.Helper()
	cfg := extCfg(p)
	cfg.FailOnExtensionRefusal = fail
	m := NewMachine(cfg)
	act := m.Feed(line(initJSON(mods)))
	return m.Verdict(), act
}

func TestAnExtensionOnlyRefusalFailsAndFreesTheGuardWhenAsked(t *testing.T) {
	p := &ExtensionPolicy{Account: true}
	for name, mods := range map[string]map[string]any{
		"a new plugin":       {"plugins": plug(append(append([]string{}, BuiltinBaseline...), "new-one")...)},
		"a new connector":    {"mcp_servers": srv("connected", "fresh")},
		"a denied connector": {"mcp_servers": srv("connected", "CIRAK MCP")},
	} {
		v, act := refusedWith(t, true, p, mods)
		if !v.Decided || v.Row != "0" || v.State != "failed" || v.Code != "EXTENSIONS_UNAPPROVED" || v.Reason != "EXTENSIONS_UNAPPROVED" || !v.GuardReleased {
			t.Errorf("%s: verdict row %q state %q code %q reason %q released %v", name, v.Row, v.State, v.Code, v.Reason, v.GuardReleased)
		}
		if act.Interrupt != "latch" {
			t.Errorf("%s: the child is not interrupted: %+v", name, act)
		}
		if v.InitDetail == "" {
			t.Errorf("%s: the closed detail is lost", name)
		}
	}
}

func TestWithoutTheAskARefusalKeepsRowZeroUnknown(t *testing.T) {
	v, _ := refusedWith(t, false, &ExtensionPolicy{Account: true}, map[string]any{"plugins": plug(append(append([]string{}, BuiltinBaseline...), "new-one")...)})
	if v.State != "unknown" || v.Reason != "EXTENSIONS_UNAPPROVED" || v.GuardReleased || v.Code != "" {
		t.Errorf("a run that does not ask changed: %+v", v)
	}
}

// Only the extension violations are definite: with any other violation beside them the verdict is the identity one.
func TestAnyOtherViolationBesideTheExtensionsKeepsRowZero(t *testing.T) {
	p := &ExtensionPolicy{Account: true}
	plugins := plug(append(append([]string{}, BuiltinBaseline...), "new-one")...)
	for name, mods := range map[string]map[string]any{
		"the wrong directory": {"plugins": plugins, "cwd": "/elsewhere"},
		"the wrong session":   {"plugins": plugins, "session_id": "11111111-2222-4333-8444-555555555555"},
		"the wrong mode":      {"plugins": plugins, "permissionMode": "bypassPermissions"},
		"a login key":         {"plugins": plugins, "apiKeySource": "ANTHROPIC_API_KEY"},
		"an unpinned version": {"plugins": plugins, "claude_code_version": "9.9.9"},
		"extra tools":         {"plugins": plugins, "tools": []any{"Read", "Glob", "Grep", "Bash"}},
		"unknown lists":       {"plugins": nil, "mcp_servers": nil},
	} {
		v, _ := refusedWith(t, true, p, mods)
		if v.State != "unknown" || v.GuardReleased || v.Code != "" || v.Row != "0" {
			t.Errorf("%s: state %q released %v code %q row %q", name, v.State, v.GuardReleased, v.Code, v.Row)
		}
	}
}

// D89 item 1.2 (task #1433): a create bootstrap asks for the definite failure too, but its guard is freed by the create auto-release (live check, settle, audit), so
// the verdict does not release it; any other violation beside the extensions keeps row 0 unknown there as well.
func TestACreateRefusalIsFailedButLeavesTheReleaseToTheCheck(t *testing.T) {
	p := &ExtensionPolicy{Account: true}
	plugins := plug(append(append([]string{}, BuiltinBaseline...), "new-one")...)
	cfg := extCfg(p)
	cfg.FailOnExtensionRefusal, cfg.ReleaseRefusalByCheck = true, true
	m := NewMachine(cfg)
	act := m.Feed(line(initJSON(map[string]any{"plugins": plugins})))
	v := m.Verdict()
	if !v.Decided || v.Row != "0" || v.State != "failed" || v.Code != "EXTENSIONS_UNAPPROVED" || v.GuardReleased || act.Interrupt != "latch" {
		t.Errorf("verdict row %q state %q code %q released %v, action %+v", v.Row, v.State, v.Code, v.GuardReleased, act)
	}
	m = NewMachine(cfg)
	m.Feed(line(initJSON(map[string]any{"plugins": plugins, "cwd": "/elsewhere"})))
	if v := m.Verdict(); v.State != "unknown" || v.GuardReleased || v.Code != "" {
		t.Errorf("an identity violation beside the extensions: %+v", v)
	}
}
