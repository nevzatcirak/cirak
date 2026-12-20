package claudecode

import (
	"slices"
	"testing"
)

// Task #1452 (IDM-PLUGINS): measurement of which profile turns "five synced plugins" into IDENTITY_MISMATCH and which into EXTENSIONS_UNAPPROVED. A fake init event only.

var fivePlugins = []string{"alpha", "bravo", "charlie", "delta", "echo"}

// A profile WITHOUT a D81 policy (Config.Extensions nil: the generic single-user profile, which has no approved-set file at all) keeps the older rule, no plugin and no MCP
// server: five plugins end as IDENTITY_MISMATCH "plugins=5", state unknown, the guard kept, and no name is recorded for anyone to approve.
func TestFivePluginsOnAProfileWithoutAPolicyAreAnIdentityMismatch(t *testing.T) {
	cfg := testCfg()
	cfg.FailOnExtensionRefusal = true // even a start that asks for the definite refusal: the rule is not about the extension set here
	m := NewMachine(cfg)
	m.Feed(line(initJSON(map[string]any{"plugins": plug(fivePlugins...)})))
	v := m.Verdict()
	if !v.Decided || v.Reason != "IDENTITY_MISMATCH" || v.State != "unknown" || v.GuardReleased || v.Code != "" {
		t.Fatalf("reason %q state %q code %q released %v violations %v", v.Reason, v.State, v.Code, v.GuardReleased, v.Violations)
	}
	if v.InitDetail != "plugins=5" || !slices.Equal(v.Violations, []string{"plugins"}) {
		t.Errorf("detail %q violations %v", v.InitDetail, v.Violations)
	}
	if len(v.ExtensionNames) != 0 || len(v.ObservedPlugins) != 0 {
		t.Errorf("a name was recorded for a profile that has no approved set: %v %v", v.ExtensionNames, v.ObservedPlugins)
	}
}

// A worker run always has a policy (workerExtensionPolicy never returns nil without an error): with no approved set (an empty one, or the account opt-in off) the same five
// plugins are EXTENSIONS_UNAPPROVED with their names, a definite failure that frees the session.
func TestFivePluginsOnAWorkerProfileWithNoApprovedSetAreExtensionsUnapproved(t *testing.T) {
	for name, p := range map[string]*ExtensionPolicy{"opt-in on, empty set": {Account: true}, "opt-in off": {}} {
		cfg := extCfg(p)
		cfg.FailOnExtensionRefusal = true
		m := NewMachine(cfg)
		m.Feed(line(initJSON(map[string]any{"plugins": plug(fivePlugins...)})))
		v := m.Verdict()
		if !v.Decided || v.Reason != "EXTENSIONS_UNAPPROVED" || v.State != "failed" || v.Code != "EXTENSIONS_UNAPPROVED" || !v.GuardReleased {
			t.Errorf("%s: reason %q state %q code %q released %v", name, v.Reason, v.State, v.Code, v.GuardReleased)
		}
		if !slices.Equal(v.ExtensionNames, fivePlugins) || v.InitDetail != "extensions_unapproved=plugins5_mcp0" {
			t.Errorf("%s: names %v detail %q", name, v.ExtensionNames, v.InitDetail)
		}
	}
}
