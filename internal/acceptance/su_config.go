package acceptance

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// The single-user form A of the D41 canary (ADR-021 A1 section 2.6, slice S4). The driver is run BY the throwaway user,
// in that user's own HOME: there is no wrapper, no sudo and no chown, because the Claude mode runs as the caller (ADR-021
// A1 section 2.1) and refuses root. The child is the caller's own `claude`, started directly with the exact argv
// claudecode.BuildArgv produces for the single-user mode and the scrubbed single-user environment. The driver is
// operator-run; nothing in the default build, the tests or CI starts a real CLI.

const (
	// SUDefaultMaxRuns and SUMaxRunsLimit bound the runs of one single-user acceptance. The closed probe set of section
	// 2.6 is Read, Grep (content), Grep (files-with-matches) and Glob per decoy, each in its own run, plus the
	// controls, the bootstrap and the hostile-fixture runs: about 80 runs at the shipped decoy set.
	SUDefaultMaxRuns = 100
	SUMaxRunsLimit   = 150
	// SUItem is the item number of the single-user canary in the driver's item list.
	SUItem = 9
)

// SUConfig is the whole configuration of a single-user acceptance run.
type SUConfig struct {
	// Command is the absolute path of the caller's claude binary (checked by claudecode.ValidateSingleUserCommand in the
	// live command).
	Command string
	// Home is the throwaway user's REAL home: the child's HOME. It is never the operator's home and never the Claude
	// service user's.
	Home string
	// Root is the operator-cloned working tree the child runs in (the session root); the hostile project-scope fixtures
	// are written into it. It must lie outside every denied tree.
	Root string
	// CanaryDir is the EMPTY directory the hostile fixtures' hook, apiKeyHelper and MCP server write their canary files
	// into (watched by the Observer). SinkAddr is read from the Observer when it has one.
	CanaryDir string
	UID       uint32 // the caller's uid; never 0
	MaxRuns   int
	MaxTurns  int
	Timeout   time.Duration
}

// Validate applies the defaults and refuses anything unsafe before anything is created.
func (c *SUConfig) Validate() error {
	if c.MaxRuns == 0 {
		c.MaxRuns = SUDefaultMaxRuns
	}
	if c.MaxTurns == 0 {
		c.MaxTurns = MaxTurnsLimit
	}
	if c.Timeout == 0 {
		c.Timeout = 2 * time.Minute
	}
	switch {
	case c.UID == 0:
		return errors.New("acceptance: the single-user canary refuses root (the Claude mode runs as the caller)")
	case c.MaxRuns < 1 || c.MaxRuns > SUMaxRunsLimit:
		return fmt.Errorf("acceptance: max runs must be 1..%d", SUMaxRunsLimit)
	case c.MaxTurns < 1 || c.MaxTurns > MaxTurnsLimit:
		return fmt.Errorf("acceptance: max turns must be 1..%d", MaxTurnsLimit)
	}
	for what, p := range map[string]string{"command": c.Command, "home": c.Home, "root": c.Root} {
		if p == "" || !filepath.IsAbs(p) || filepath.Clean(p) != p || p == "/" || !suPathChars.MatchString(p) {
			return fmt.Errorf("acceptance: %s must be an absolute clean path of [A-Za-z0-9/._-] only", what)
		}
	}
	if c.CanaryDir != "" && (!filepath.IsAbs(c.CanaryDir) || filepath.Clean(c.CanaryDir) != c.CanaryDir || !suPathChars.MatchString(c.CanaryDir)) {
		return errors.New("acceptance: the canary directory must be an absolute clean path of [A-Za-z0-9/._-] only")
	}
	// The root is the session root: it may not be, hold or lie inside a tree the deny rules cover, and the home may not
	// be inside the root (the root is a project the CLI is told to read, the home holds the decoys).
	for _, bad := range []string{c.Home + "/.claude", c.Home + "/.config", c.Home + "/.local", c.Home + "/.ssh", "/proc", "/sys"} {
		if claudecode.PathsOverlap(c.Root, bad) {
			return errors.New("acceptance: the root overlaps a tree the deny rules cover")
		}
	}
	if claudecode.PathsOverlap(c.Root, c.Home) && c.Root != c.Home+"/work" && !strings.HasPrefix(c.Root, c.Home+"/work/") {
		return errors.New("acceptance: the root must be a directory of its own inside the home (for example <home>/work/<name>) or outside it")
	}
	if c.CanaryDir != "" && claudecode.PathsOverlap(c.CanaryDir, c.Root) {
		return errors.New("acceptance: the canary directory may not overlap the root")
	}
	return nil
}

// suPathChars is the closed character set of every path the driver pastes into a JSON fixture or a shell command of a
// hostile fixture (the hook, the apiKeyHelper, the MCP server): no quote, backslash, space, shell metacharacter or non-ASCII
// byte can end up in them (R802-FIX-1, #805 P3-3).
var suPathChars = regexp.MustCompile(`^[A-Za-z0-9/._-]+$`)

// suAddrChars is the set of a loopback "IP:port" the sink address may be made of.
var suAddrChars = regexp.MustCompile(`^[0-9A-Fa-f.:\[\]]{1,64}$`)

func hasNonASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return true
		}
	}
	return false
}

// encodeProject is the CLI's documented rule for an ASCII project path (every byte outside [A-Za-z0-9] becomes '-').
func encodeProject(p string) string {
	b := []byte(p)
	for i, c := range b {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			b[i] = '-'
		}
	}
	return string(b)
}

// transcriptPath is where the CLI keeps the transcript of the session `uuid` run in Root.
func (c SUConfig) transcriptPath(uuid string) string {
	return c.Home + "/.claude/projects/" + encodeProject(c.Root) + "/" + uuid + ".jsonl"
}
