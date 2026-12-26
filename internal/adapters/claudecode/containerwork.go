package claudecode

// WS-WRITE (task #1858, D119): the argv of a Claude run in a workspace's container that may WRITE files and RUN commands. In a workspace the container is the boundary (ADR-038 A8),
// so there is no tool sandbox: this shape is the container resume shape (the container's paths, the single-user settings document, hooks and MCP off, settings sources pinned to
// the user layer) with the worker's tool set, and the permission mode `dontAsk` with `--permission-prompts none`: nothing asks, a call that is not allowed is denied (the CLI's
// documented non-interactive mode, https://code.claude.com/docs/en/permission-modes and /headless). What is allowed is a closed function of the run's directory: Read, Glob, Grep and
// Bash bare, Edit and Write only below the run's directory. It is a shape of its own: no other checker of this package accepts it, and it accepts no other shape.

import (
	"encoding/json"
	"errors"
	"io"
	"path"
	"strconv"
	"strings"
)

// ContainerWorkArgvConfig is everything the argv of a container work run depends on. There is no prompt field: the prompt travels over stdin.
type ContainerWorkArgvConfig struct {
	UUID, Model  string
	MaxTurns     int
	MaxBudgetUSD string
	Root         string // the run's directory in the container: /work or below, in the worker's closed path characters
	Transcript   string // the admitted transcript as the container sees it (ContainerTranscript)
}

// ContainerWorkDeny is what a container work run denies besides the core set (D127 item 1): the secrets of the container, for Read, Glob, Grep and Edit (and the inert Bash belt of the
// renderer), `//run/secrets` and below. The work run does not block reads outside its working directory: the container is the boundary (D119).
var ContainerWorkDeny = []string{"/run/secrets"}

// ContainerWorkTools is the tool set of a container work run, in its one --tools order (the worker's).
func ContainerWorkTools() []string { return WorkerTools() }

func containerWorkAllowed(root string) string {
	return strings.Join(workerApprovedBare, ",") + ",Edit(/" + root + "/**),Write(/" + root + "/**)"
}

func validWorkRoot(root string) bool {
	return ContainerWorkDir(root) && workerPathPattern.MatchString(root) && path.Clean(root) == root
}

// BuildContainerWorkArgv returns the argv of a container work run, after the binary path, in the one fixed order.
func BuildContainerWorkArgv(c ContainerWorkArgvConfig) ([]string, error) {
	switch {
	case !ValidUUID(c.UUID):
		return nil, errors.New("claudecode: invalid session uuid")
	case c.Model != "" && !modelPattern.MatchString(c.Model):
		return nil, errors.New("claudecode: invalid model name")
	case c.MaxTurns < 1 || c.MaxTurns > maxTurnsLimit:
		return nil, errors.New("claudecode: max turns out of range")
	case c.MaxBudgetUSD != "" && !budgetPattern.MatchString(c.MaxBudgetUSD):
		return nil, errors.New("claudecode: invalid max budget")
	case !validWorkRoot(c.Root):
		return nil, errors.New("claudecode: the root of a container work run is not a clean path under /work")
	case !ValidTranscriptPathIn(c.Transcript, ContainerClaude) || path.Base(c.Transcript) != c.UUID+".jsonl":
		return nil, errors.New("claudecode: the resume path is not the admitted transcript of this session")
	}
	entries, err := denyEntries(ContainerHome, ContainerWorkDeny)
	if err != nil {
		return nil, err
	}
	settings, err := renderSettingsDoc(c.Root, entries, false)
	if err != nil {
		return nil, err
	}
	argv := []string{"-p", "--resume", c.Transcript, "--output-format", "stream-json", "--verbose"}
	if c.Model != "" {
		argv = append(argv, "--model", c.Model)
	}
	argv = append(argv, "--permission-mode", "dontAsk", "--permission-prompts", "none", "--setting-sources", "user", "--strict-mcp-config", "--settings", settings,
		"--tools", strings.Join(workerTools, ","), "--allowedTools", containerWorkAllowed(c.Root), "--disallowedTools", "mcp__*", "--max-turns", strconv.Itoa(c.MaxTurns))
	if c.MaxBudgetUSD != "" {
		argv = append(argv, "--max-budget-usd", c.MaxBudgetUSD)
	}
	return argv, nil
}

// CheckArgvContainerWork is the pre-exec allow-pattern of a container work run: exactly BuildContainerWorkArgv's shape. The allow list is not read as free text: it must equal the
// closed function of the root the (canonical) settings document names, so no argument can widen what is allowed.
func CheckArgvContainerWork(argv []string) error {
	bad := errors.New("claudecode: argv does not match the pinned container work shape")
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
	if !expect("-p", "--resume") || i >= len(argv) || !ValidTranscriptPathIn(argv[i], ContainerClaude) {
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
	settings := argv[i]
	i++
	if err := checkSettingsDoc(settings, ContainerHome, ContainerWorkDeny, false); err != nil {
		return err
	}
	root, err := settingsRootOf(settings)
	if err != nil || !validWorkRoot(root) {
		return errors.New("claudecode: the settings root of a container work run is not a clean path under /work")
	}
	if !expect("--tools", strings.Join(workerTools, ","), "--allowedTools", containerWorkAllowed(root), "--disallowedTools", "mcp__*", "--max-turns") || i >= len(argv) || !turnsPattern.MatchString(argv[i]) {
		return bad
	}
	if n, _ := strconv.Atoi(argv[i]); n < 1 || n > maxTurnsLimit {
		return errors.New("claudecode: argv max turns invalid")
	}
	i++
	if i < len(argv) {
		if argv[i] != "--max-budget-usd" || i+1 >= len(argv) || !budgetPattern.MatchString(argv[i+1]) {
			return bad
		}
		i += 2
	}
	if i != len(argv) {
		return bad
	}
	return nil
}

// IsWorkArgv reports whether argv is exactly the container work shape. The Spawner uses it only to know which check of the workspace applies; whether the workspace may run it is
// decided from its record and its inspected container, never from the argv.
func IsWorkArgv(argv []string) bool { return CheckArgvContainerWork(argv) == nil }

// settingsRootOf reads the run's directory from the (already checked) settings document.
func settingsRootOf(settings string) (string, error) {
	var d singleSettingsDoc
	if err := jsonUnmarshalStrict(settings, &d); err != nil || len(d.ClaudeMdExcludes) == 0 {
		return "", errors.New("claudecode: no root in the settings document")
	}
	root, ok := strings.CutSuffix(d.ClaudeMdExcludes[0], "/"+claudeMdNames[0])
	if !ok {
		return "", errors.New("claudecode: no root in the settings document")
	}
	return root, nil
}

func jsonUnmarshalStrict(s string, v any) error {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("claudecode: trailing data")
	}
	return nil
}
