package claudecode

// D81 (maintainer, 2026-12-18; ADR-035 "D81: account extensions under an approved set"): the worker profile may load the account's synced
// plugins and claude.ai connectors, but only a set the maintainer approved. This file is the pure part: the approved-set policy the init check
// compares the observed names against, the closed refusal words, and the deny list. It does no I/O; the store is extstore.go.

import (
	"sort"
	"strings"
)

// BuiltinBaseline are the @builtin plugins the pinned Claude Code version loads in every -p run (D81 live evidence, 2.1.333); they are part of the
// approved set in every mode, with the account opt-in off as well. UNVERIFIED shape: the names are those of the D81 evidence; a pinned version that
// reports another builtin refuses with that name until ADR-035 is amended (the runbook probe reads the live init).
var BuiltinBaseline = []string{"cc-plugin-agents-md", "cc-plugin-plugin-authoring", "cc-plugin-privacy", "cc-plugin-sec-default", "cc-plugin-telemetry", "cc-plugin-verbs"}

// DefaultMCPDeny are the noise connectors D81 item 3 excludes by default (claude.ai display names are matched case-insensitively as a
// substring of the server name, because the name the CLI reports is "claude.ai <Display Name>").
var DefaultMCPDeny = []string{"Indeed", "ZipRecruiter", "Expedia", "Kiwi.com", "lastminute.com", "Windsor.ai", "Remesh", "Metaview", "Crossbeam"}

// cirakConnectorMarker identifies the Cirak connector by name as a backstop only (the display name is user-editable; the primary denial is by the
// public URL, worker settings): any server whose name contains it is never allowed (D81 item 4, not configurable).
const cirakConnectorMarker = "cirak"

// ExtensionPolicy is what the init check compares the observed plugins and MCP servers against.
type ExtensionPolicy struct {
	// Account is harness.claude.worker_account_extensions. Off: only the builtin baseline and no MCP server are allowed.
	Account bool
	// Plugins and MCP are the approved names (the store), beyond the baseline. Ignored while Account is off.
	Plugins []string
	MCP     []string
	// Deny are the connector display names worker_mcp_deny lists; a name can never be approved or loaded.
	Deny []string
}

// ExtensionFinding is the result of comparing an init event to the policy: names only, already reduced to the closed character set.
type ExtensionFinding struct {
	NewPlugins []string // observed, not in baseline or approved set
	NewMCP     []string // observed, not approved (or any, with the account opt-in off)
	Denied     []string // observed and denied (the Cirak connector, or a worker_mcp_deny name): refused even if approved
}

// Empty reports no finding.
func (f ExtensionFinding) Empty() bool {
	return len(f.NewPlugins)+len(f.NewMCP)+len(f.Denied) == 0
}

// Names lists every named extension of the finding, sorted and unique.
func (f ExtensionFinding) Names() []string {
	seen := map[string]bool{}
	var out []string
	for _, l := range [][]string{f.NewPlugins, f.NewMCP, f.Denied} {
		for _, n := range l {
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	sort.Strings(out)
	return out
}

// IsDenied reports whether an MCP server name is denied: the Cirak connector always, a worker_mcp_deny name when listed.
func (p ExtensionPolicy) IsDenied(name string) bool {
	l := strings.ToLower(name)
	if strings.Contains(l, cirakConnectorMarker) {
		return true
	}
	for _, d := range p.Deny {
		if d != "" && strings.Contains(l, strings.ToLower(d)) {
			return true
		}
	}
	return false
}

// Compare checks the observed names. A denied server is reported as denied and never as merely new, so an approved-set file cannot let it in.
func (p ExtensionPolicy) Compare(plugins, mcp []string) ExtensionFinding {
	var f ExtensionFinding
	okPlugin := map[string]bool{}
	for _, n := range BuiltinBaseline {
		okPlugin[n] = true
	}
	okMCP := map[string]bool{}
	if p.Account {
		for _, n := range p.Plugins {
			okPlugin[n] = true
		}
		for _, n := range p.MCP {
			okMCP[n] = true
		}
	}
	for _, n := range plugins {
		if !ValidExtensionName(n) || !okPlugin[n] { // a name outside the closed character set can never be approved
			f.NewPlugins = append(f.NewPlugins, CleanExtensionName(n))
		}
	}
	for _, n := range mcp {
		switch {
		case p.IsDenied(n):
			f.Denied = append(f.Denied, CleanExtensionName(n))
		case !ValidExtensionName(n) || !okMCP[n]:
			f.NewMCP = append(f.NewMCP, CleanExtensionName(n))
		}
	}
	f.NewPlugins, f.NewMCP, f.Denied = uniqSorted(f.NewPlugins), uniqSorted(f.NewMCP), uniqSorted(f.Denied)
	return f
}

func uniqSorted(l []string) []string {
	if len(l) == 0 {
		return nil
	}
	sort.Strings(l)
	out := l[:1]
	for _, n := range l[1:] {
		if n != out[len(out)-1] {
			out = append(out, n)
		}
	}
	return out
}

// ValidExtensionName reports a non-empty name made only of the closed character set (so a name that CleanExtensionName would change is not valid).
func ValidExtensionName(n string) bool {
	return n != "" && len(n) <= 64 && CleanExtensionName(n) == n && !strings.Contains(n, "?")
}

// CleanExtensionName reduces a name the CLI reported to a bounded printable one for an error or a listing: at most 64 bytes of
// letters, digits, space and . _ @ : + / -, everything else becomes "?". A name is never a value, a path or a URL here.
func CleanExtensionName(s string) string {
	if len(s) > 64 {
		s = s[:64]
	}
	b := []byte(s)
	for i, c := range b {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == ' ', c == '.', c == '_', c == '@', c == ':', c == '+', c == '/', c == '-':
		default:
			b[i] = '?'
		}
	}
	return string(b)
}
