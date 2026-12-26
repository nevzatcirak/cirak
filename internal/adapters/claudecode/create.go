package claudecode

// ADR-035 slice S1 (D61): the create-only argv of the bootstrap child that makes a new Claude Code session for
// create_session. It is a fourth pinned shape beside the two-user, the single-user and (later) the worker argv, and none of
// the checkers accepts another's argv.

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// CirakBootstrapPrompt is the fixed prompt of the create bootstrap (ADR-035 2.2 item 3): one sentence that names the session
// as created by Cirak and asks for no tool. No caller text ever reaches the bootstrap child.
const CirakBootstrapPrompt = "This Claude Code session was created by Cirak. Reply with the single word ready."

// CreateArgvConfig is everything the bootstrap argv depends on. There is no prompt field: the prompt travels over stdin.
type CreateArgvConfig struct {
	UUID  string // the new session's uuid, drawn by the Bridge
	Model string // empty omits --model (D44 Q3)
	Root  string // the resolved directory: the child's cwd and the CLAUDE.md exclusion root
	Home  string // the caller's real HOME
	Deny  []string
}

// BuildCreateArgv returns the bootstrap argv after the binary path (ADR-035 2.2 item 3), in the one fixed order:
// -p --session-id <uuid> --output-format stream-json --verbose [--model M] --permission-mode dontAsk --permission-prompts none
// --setting-sources user --strict-mcp-config --settings <the A1 single-user document> --tools "" --disallowedTools mcp__*
// --max-turns 1.
func BuildCreateArgv(c CreateArgvConfig) ([]string, error) {
	switch {
	case !ValidUUID(c.UUID):
		return nil, errors.New("claudecode: invalid session uuid")
	case c.Model != "" && !modelPattern.MatchString(c.Model):
		return nil, errors.New("claudecode: invalid model name")
	case !validSettingsPath(c.Home):
		return nil, errors.New("claudecode: invalid home directory")
	}
	entries, err := denyEntries(c.Home, c.Deny)
	if err != nil {
		return nil, err
	}
	settings, err := renderSingleSettings(c.Root, entries)
	if err != nil {
		return nil, err
	}
	argv := []string{"-p", "--session-id", c.UUID, "--output-format", "stream-json", "--verbose"}
	if c.Model != "" {
		argv = append(argv, "--model", c.Model)
	}
	return append(argv, "--permission-mode", "dontAsk", "--permission-prompts", "none",
		"--setting-sources", "user", "--strict-mcp-config", "--settings", settings,
		"--tools", "", "--disallowedTools", "mcp__*", "--max-turns", "1"), nil
}

// CheckArgvCreate is the allow-pattern for the bootstrap argv about to be exec'd: exactly the BuildCreateArgv shape, with
// the settings document the canonical rendering of the EXPECTED deny list (R755 P2-1), no tools and one turn. Any other
// flag, value, order, extra argument or positional is refused.
func CheckArgvCreate(argv []string, home string, deny []string) error {
	bad := errors.New("claudecode: argv does not match the pinned create shape")
	i := 0
	expect := func(want ...string) bool {
		for _, w := range want {
			if i >= len(argv) || argv[i] != w {
				return false
			}
			i++
		}
		return true
	}
	if !expect("-p", "--session-id") || i >= len(argv) || !ValidUUID(argv[i]) {
		return bad
	}
	i++
	if !expect("--output-format", "stream-json", "--verbose") {
		return bad
	}
	if i < len(argv) && argv[i] == "--model" {
		if i+1 >= len(argv) || !modelPattern.MatchString(argv[i+1]) {
			return errors.New("claudecode: argv model invalid")
		}
		i += 2
	}
	if !expect("--permission-mode", "dontAsk", "--permission-prompts", "none", "--setting-sources", "user", "--strict-mcp-config", "--settings") || i >= len(argv) {
		return bad
	}
	if err := checkSingleSettings(argv[i], home, deny); err != nil {
		return err
	}
	i++
	if !expect("--tools", "", "--disallowedTools", "mcp__*", "--max-turns", "1") || i != len(argv) {
		return bad
	}
	return nil
}

// IsToolless is the closed rule for "this run has no tool that can execute or write", decided from the argv alone (SANDBOX-CREATE, task #1841): it is true only for the exact shape of
// the create bootstrap (BuildCreateArgv, the shape CheckArgvCreate pins) with `--tools ""`, `--disallowedTools mcp__*`, `--strict-mcp-config`, `--max-turns 1`, no flag and no word
// beyond it, and a `--settings` document that is exactly the pinned single-user document's shape (no hook, no sandbox, no allow rule, no helper: a field outside the document, a
// second value or a changed switch refuses). It does not know the home or the deny list, so it is a shape rule, not the allow-pattern (CheckArgvCreate still runs before the exec).
// The container start asks a run that is not this one for its tool sandbox; everything this rule does not know is that run. It is never decided by the absence of a word.
func IsToolless(argv []string) bool {
	i := 0
	expect := func(want ...string) bool {
		for _, w := range want {
			if i >= len(argv) || argv[i] != w {
				return false
			}
			i++
		}
		return true
	}
	if !expect("-p", "--session-id") || i >= len(argv) || !ValidUUID(argv[i]) {
		return false
	}
	i++
	if !expect("--output-format", "stream-json", "--verbose") {
		return false
	}
	if i < len(argv) && argv[i] == "--model" {
		if i+1 >= len(argv) || !modelPattern.MatchString(argv[i+1]) {
			return false
		}
		i += 2
	}
	if !expect("--permission-mode", "dontAsk", "--permission-prompts", "none", "--setting-sources", "user", "--strict-mcp-config", "--settings") || i >= len(argv) {
		return false
	}
	doc := argv[i]
	i++
	if !expect("--tools", "", "--disallowedTools", "mcp__*", "--max-turns", "1") || i != len(argv) {
		return false
	}
	return toollessSettings(doc)
}

// toollessSettings is true for a settings document of exactly the single-user document's fields with its protective switches as they are rendered: hooks disabled, reads outside
// the working directory blocked, the account's connectors and plugins off, the two disable variables of the environment and nothing else in it. Deny rules only narrow, so their
// content is the allow-pattern's business.
func toollessSettings(s string) bool {
	if len(s) == 0 || len(s) > maxSingleSettingsBytes {
		return false
	}
	dec := json.NewDecoder(strings.NewReader(s))
	dec.DisallowUnknownFields()
	var d singleSettingsDoc
	if dec.Decode(&d) != nil {
		return false
	}
	if _, err := dec.Token(); err != io.EOF {
		return false
	}
	return d.DisableAllHooks && len(d.ClaudeMdExcludes) == len(claudeMdNames) && !d.AutoMemoryEnabled && !d.FileCheckpointingEnabled && d.DisableClaudeAiConnectors && !d.SyncClaudeAiPlugins &&
		len(d.Env) == 2 && d.Env["CLAUDE_CODE_DISABLE_AUTO_MEMORY"] == "1" && d.Env["CLAUDE_CODE_DISABLE_FILE_CHECKPOINTING"] == "1" && d.Permissions.BlockReadsOutsideWorkingDirectories
}

// CreateParams is one create_session for claudecode, as the MCP layer hands it to the adapter.
type CreateParams struct {
	Dir       string // the authorized, canonical directory (the lifecycle grant)
	Principal string
	KeyHash   string // the first 16 hex characters of the idempotency key's hash (history only)
}

// CreateResult is what one create learned. Started false means no bootstrap child was started (a definite refusal);
// Started true and Admitted false is an unknown outcome: a session may exist and is found through the catalog.
type CreateResult struct {
	SessionID        string // claudecode:<uuid> once a uuid was drawn
	Redraw           bool   // the first uuid collided and one new uuid was drawn
	Rights           string // the rights of the workspace container the bootstrap ran in ("read" or "work", WS-WRITE); "" for a host run
	Refusal          string // the closed word of a refusal before any exec existed (Started false), "" otherwise
	Started          bool   // a bootstrap child may have run
	Outcome          string // the bootstrap verdict state: completed, failed, interrupted, unknown ("" when not started)
	IdentityMismatch bool   // the init event named another session or directory
	// ExtensionsUnapproved is set (instead of IdentityMismatch) when a worker create's init listed plugins or connectors outside the baseline and the approved set (D81);
	// ExtensionNames are those names (cleaned, names only) and Worker is the worker the maintainer approves them for.
	ExtensionsUnapproved bool
	ExtensionNames       []string
	Worker               string
	InitDetail           string // the closed list of failed init checks (Verdict.InitDetail, for example "plugins=4"), "" when the init was not refused
	Admitted             bool   // the root admission admitted the new session in the requested directory
	Profile              string // "worker" when the directory is under a worker root (ADR-035 3.1), otherwise "read_only"
}
