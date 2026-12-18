package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

// D78: console.agent_workspaces names the directories that are the HOME of an agent (a worker of the project), not a repository, so the console shows
// their sessions in an "Agents" section apart from the Repositories table. The key is a JSON array of objects, kept as one string like
// console.allowed_identities, and validated strictly here so the file parser, `cirak config check` and the Bridge start accept exactly the same text.

const (
	// MaxAgentWorkspaces bounds the list.
	MaxAgentWorkspaces = 16
	// MaxAgentLabelRunes bounds the label and the project name.
	MaxAgentLabelRunes = 40
)

// AgentWorkspace is one console.agent_workspaces entry.
type AgentWorkspace struct {
	Path    string `json:"path"`
	Label   string `json:"label"`
	Project string `json:"project,omitempty"`
	Harness string `json:"harness,omitempty"`
}

const agentWorkspacesShape = `console.agent_workspaces must be a JSON array of {"path": "<absolute directory>", "label": "<text>", "project": "<optional text>", "harness": "<optional opencode|claudecode>"} objects`

// ParseAgentWorkspaces parses and validates the list strictly: no unknown field, no trailing data, at most MaxAgentWorkspaces entries, every path
// absolute and clean (and not "/"), no duplicate path, a label of 1 to MaxAgentLabelRunes printable characters, an optional project of the same
// kind, and an optional harness hint of opencode or claudecode. It does not look at the file system and does not know the lifecycle roots: see
// ValidateAgentWorkspacesUnder. An empty or all-space input is the empty list.
func ParseAgentWorkspaces(raw string) ([]AgentWorkspace, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	if err := checkAgentKeys(raw); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.DisallowUnknownFields()
	var out []AgentWorkspace
	if err := dec.Decode(&out); err != nil {
		return nil, errors.New(agentWorkspacesShape)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("console.agent_workspaces has trailing data after the JSON array")
	}
	if len(out) > MaxAgentWorkspaces {
		return nil, fmt.Errorf("console.agent_workspaces lists more than %d workspaces", MaxAgentWorkspaces)
	}
	seen := map[string]bool{}
	for i, w := range out {
		if err := validateAgentWorkspace(w); err != nil {
			return nil, fmt.Errorf("console.agent_workspaces entry %d: %w", i+1, err)
		}
		if seen[w.Path] {
			return nil, fmt.Errorf("console.agent_workspaces entry %d repeats a path", i+1)
		}
		seen[w.Path] = true
	}
	return out, nil
}

func validateAgentWorkspace(w AgentWorkspace) error {
	if !filepath.IsAbs(w.Path) || filepath.Clean(w.Path) != w.Path || w.Path == "/" || strings.ContainsRune(w.Path, 0) {
		return errors.New("path must be an absolute, clean directory path (not /)")
	}
	if err := agentText(w.Label, true); err != nil {
		return fmt.Errorf("label: %w", err)
	}
	if err := agentText(w.Project, false); err != nil {
		return fmt.Errorf("project: %w", err)
	}
	switch w.Harness {
	case "", "opencode", "claudecode":
	default:
		return errors.New("harness must be opencode or claudecode")
	}
	return nil
}

func agentText(s string, required bool) error {
	if s == "" {
		if required {
			return errors.New("is required")
		}
		return nil
	}
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > MaxAgentLabelRunes {
		return fmt.Errorf("must be valid text of at most %d characters", MaxAgentLabelRunes)
	}
	if strings.TrimSpace(s) != s {
		return errors.New("must not start or end with a space")
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return errors.New("must be printable text")
		}
	}
	return nil
}

// ValidateAgentWorkspacesUnder checks that every path lies under one of the lifecycle roots (the path itself counts). roots are the lifecycle root
// paths as configured; with none configured every non-empty list is refused, because a workspace the Bridge could never list is a mistake.
func ValidateAgentWorkspacesUnder(ws []AgentWorkspace, roots []string) error {
	for i, w := range ws {
		ok := false
		for _, r := range roots {
			rel, err := filepath.Rel(r, w.Path)
			if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				ok = true
				break
			}
		}
		if !ok {
			return fmt.Errorf("console.agent_workspaces entry %d: the path is not under a configured lifecycle root", i+1)
		}
	}
	return nil
}

// agentKeys are the only keys of an entry, exactly as written (the decoder alone would also take "Path" for "path").
var agentKeys = map[string]bool{"path": true, "label": true, "project": true, "harness": true}

// checkAgentKeys walks the tokens of the list like checkStrictKeys in internal/lifecycle/config.go: the list is an array (not null), every element
// an object (not null), every key exactly one of agentKeys (a key that differs only by case, a duplicate and an unknown key are refused), and every
// value a string (null, a number, an object and an array are refused). The decode that follows validates the values.
func checkAgentKeys(raw string) error {
	dec := json.NewDecoder(strings.NewReader(raw))
	tok, err := dec.Token()
	if d, ok := tok.(json.Delim); err != nil || !ok || d != '[' {
		return errors.New(agentWorkspacesShape)
	}
	for dec.More() {
		tok, err := dec.Token()
		if d, ok := tok.(json.Delim); err != nil || !ok || d != '{' {
			return errors.New(agentWorkspacesShape)
		}
		seen := map[string]bool{}
		for dec.More() {
			kt, err := dec.Token()
			key, ok := kt.(string)
			if err != nil || !ok {
				return errors.New(agentWorkspacesShape)
			}
			if !agentKeys[key] {
				if agentKeys[strings.ToLower(key)] {
					return errors.New("console.agent_workspaces has a key that differs from its canonical lower-case name only by case")
				}
				return errors.New(agentWorkspacesShape)
			}
			if seen[key] {
				return errors.New("console.agent_workspaces repeats a key in an entry")
			}
			seen[key] = true
			vt, err := dec.Token()
			if _, isStr := vt.(string); err != nil || !isStr {
				return errors.New("console.agent_workspaces: every value must be a string (null is not accepted)")
			}
		}
		if _, err := dec.Token(); err != nil { // the closing }
			return errors.New(agentWorkspacesShape)
		}
	}
	return nil // the closing ] and any trailing data are the decode's to judge
}
