package claudecode

// ADR-035 slice S1 (D61): the create-only argv of the bootstrap child that makes a new Claude Code session for
// create_session. It is a fourth pinned shape beside the two-user, the single-user and (later) the worker argv, and none of
// the checkers accepts another's argv.

import (
	"errors"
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
	Started          bool   // a bootstrap child may have run
	Outcome          string // the bootstrap verdict state: completed, failed, interrupted, unknown ("" when not started)
	IdentityMismatch bool   // the init event named another session or directory
	// ExtensionsUnapproved is set (instead of IdentityMismatch) when a worker create's init listed plugins or connectors outside the baseline and the approved set (D81);
	// ExtensionNames are those names (cleaned, names only) and Worker is the worker the maintainer approves them for.
	ExtensionsUnapproved bool
	ExtensionNames       []string
	Worker               string
	Admitted             bool   // the root admission admitted the new session in the requested directory
	Profile              string // "worker" when the directory is under a worker root (ADR-035 3.1), otherwise "read_only"
}
