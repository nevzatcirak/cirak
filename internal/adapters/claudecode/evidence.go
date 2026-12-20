package claudecode

// ADR-041 T4: the start evidence. A CLOSED record of what the Bridge checked in the init event of one run: closed words and counts, no name, path, id, version or any
// other text the CLI reported. It is computed from the init event the state machine already verifies (the same checks, the same result), so it says what was
// checked and whether it held; it is kept on the turn_end of the run, on success as well as on a refusal, and is NOT part of the read_session_history projection.

// maxEvidenceCount bounds every count of the record.
const maxEvidenceCount = 10000

// Modes is the closed set of permission-mode words the record may carry; any other value of the CLI is "other", never copied.
var evidenceModes = map[string]bool{"default": true, "acceptEdits": true, "bypassPermissions": true, "plan": true, "dontAsk": true}

// StartEvidence is the checked init facts of one run.
type StartEvidence struct {
	Mode      string `json:"mode"`       // the permission mode the CLI reported: a word of the closed set, else "other"
	ModeOK    bool   `json:"mode_ok"`    // it is the mode the Bridge requires
	Login     string `json:"login"`      // "none" (no API key source, the only accepted one) or "other"
	LoginOK   bool   `json:"login_ok"`   // the Bridge's login check held
	CwdOK     bool   `json:"cwd_ok"`     // the init's directory is the session's root
	SessionOK bool   `json:"session_ok"` // the init's session id is the one asked for
	VersionOK bool   `json:"version_ok"` // the CLI version is one of the allowed ones
	Tools     int    `json:"tools"`      // the number of tools the CLI reported
	ToolsOK   bool   `json:"tools_ok"`   // the tool set is the exact one the Bridge requires

	ListsKnown        bool `json:"lists_known"`        // the plugin and MCP server lists were reported (never read as empty when absent)
	ExtensionsChecked bool `json:"extensions_checked"` // the D81 approved-set policy was in force (account extensions on); off, every plugin and server is outside the set
	Plugins           int  `json:"plugins"`
	PluginsUnapproved int  `json:"plugins_unapproved"`
	MCP               int  `json:"mcp"`
	MCPUnapproved     int  `json:"mcp_unapproved"` // outside the approved set and not denied
	MCPDenied         int  `json:"mcp_denied"`     // connectors the deny rules name (the Cirak connector among them)

	OK bool `json:"ok"` // every init check held
}

// StartEvidence is the evidence of the init event this machine saw: nil until the first init, and nil for an init that could not be read.
func (m *Machine) StartEvidence() *StartEvidence {
	if m.evidence == nil {
		return nil
	}
	c := *m.evidence
	return &c
}

// recordEvidence derives the evidence from the init event and the violations checkInit found (called for every init, passing or not).
func (m *Machine) recordEvidence(i *InitInfo, viol []string) {
	if i == nil {
		m.evidence = nil
		return
	}
	has := func(name string) bool { return contains(viol, name) }
	e := StartEvidence{Mode: closedMode(i.PermissionMode), ModeOK: !has("permission_mode"), Login: "other", LoginOK: !has("api_key_source"), CwdOK: !has("cwd"), SessionOK: !has("session_id"), VersionOK: !has("claude_code_version"), OK: len(viol) == 0}
	if i.APIKeySource == "none" {
		e.Login = "none"
	}
	if i.ToolsKnown {
		e.Tools = len(i.Tools)
	}
	e.ToolsOK = !has("tools")
	if m.cfg.Extensions != nil {
		e.ExtensionsChecked = true
		e.ListsKnown = i.PluginNamesKnown && i.MCPNamesKnown
		if e.ListsKnown {
			e.Plugins, e.MCP = len(i.PluginNames), len(i.MCPNames)
			e.PluginsUnapproved, e.MCPUnapproved, e.MCPDenied = len(m.extFinding.NewPlugins), len(m.extFinding.NewMCP), len(m.extFinding.Denied)
		}
	} else {
		// no approved set: any plugin or server is outside it (the init check refuses a non-empty list)
		e.ListsKnown = i.PluginsKnown && i.MCPServersKnown
		if e.ListsKnown {
			e.Plugins, e.MCP = i.Plugins, i.MCPServers
			e.PluginsUnapproved, e.MCPUnapproved = e.Plugins, e.MCP
		}
	}
	m.evidence = cleanEvidence(&e)
}

func closedMode(s string) string {
	if evidenceModes[s] {
		return s
	}
	return "other"
}

// cleanEvidence is the one place the record is closed: words from their sets, counts within the bound, a part never above its total. The store runs it on every write,
// so nothing a caller built can put other text or an unbounded number on disk. nil stays nil (the run's evidence is "not recorded").
func cleanEvidence(in *StartEvidence) *StartEvidence {
	if in == nil {
		return nil
	}
	e := *in
	e.Mode = closedMode(e.Mode)
	if e.Login != "none" {
		e.Login = "other"
	}
	clamp := func(n int) int {
		switch {
		case n < 0:
			return 0
		case n > maxEvidenceCount:
			return maxEvidenceCount
		}
		return n
	}
	e.Tools, e.Plugins, e.MCP = clamp(e.Tools), clamp(e.Plugins), clamp(e.MCP)
	e.PluginsUnapproved = min(clamp(e.PluginsUnapproved), e.Plugins)
	e.MCPUnapproved = min(clamp(e.MCPUnapproved), e.MCP)
	e.MCPDenied = min(clamp(e.MCPDenied), e.MCP)
	return &e
}
