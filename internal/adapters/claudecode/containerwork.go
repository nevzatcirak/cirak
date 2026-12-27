package claudecode

// WS-WRITE (task #1858, D119): the argv of a Claude run in a workspace's container that may WRITE files and RUN commands. In a workspace the container is the boundary (ADR-038 A8),
// so there is no tool sandbox: this shape is the container resume shape (the container's paths, the single-user settings document, hooks and MCP off, settings sources pinned to
// the user layer) with the worker's tool set, and (D153, task #2141, ADR-038 A8 section 9 item 6) the permission mode `bypassPermissions` with `--permission-prompts none`: the CLI's own
// questions are lifted for a session that has no person to answer them and whose boundary is the container (D119); the few calls that would still ask (a recognized critical removal) are
// denied, never waited for. **Deny rules still block in every mode, bypass included** (https://code.claude.com/docs/en/permission-modes): the deny list below is what keeps the files that
// hold a secret away from the CLI's file tools, and `--tools` and `--disallowedTools mcp__*` stay. The allow list is kept (a closed function of the run's directory: Read, Glob, Grep and
// Bash bare, Edit and Write below the run's directory) but **has no effect in this mode**: it is what a CLI that honoured it would narrow to. It is a shape of its own: no other checker of
// this package accepts it, and it accepts no other shape. A run reaches it only as a container run of a workspace with rights `work` whose container is the pinned non-root body.

import (
	"encoding/json"
	"errors"
	"io"
	"path"
	"sort"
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

// ContainerWorkMode is the permission mode of a container work run (D153). Every other shape of this package keeps the mode it had.
const ContainerWorkMode = "bypassPermissions"

// ContainerWorkDeny is what a container work run denies besides the Claude credential directories (D127 item 1, D153): **the files that hold a secret**, for Read, Glob, Grep and Edit (and the
// inert Bash belt of the renderer). `/run/secrets` and below (the Claude token's file and the profile's secrets), the CLI's own and the GitHub CLI's directories, and, below `/proc`, the
// files of a process that hold what it holds (its environment, where the Claude token also is, its memory and maps, its descriptors). **Not** the whole of `/proc` and `/sys` as before D153:
// `/proc/meminfo`, `/proc/cpuinfo`, `/sys/fs/cgroup/memory.max` hold no secret and are what a developer's command asks for (LIVE-3). The work run does not block reads outside its working
// directory either: the container is the boundary (D119). A `*` in an entry is a whole path segment (`/proc/*/environ`).
var ContainerWorkDeny = workDenyList()

// workProcFiles are the files of a process (`/proc/<pid>/` and `/proc/<pid>/task/<tid>/`) that hold or lead to a secret: its environment (the Claude token is there), its memory and maps, its open
// descriptors and `map_files` (the files it has open or mapped), and `root` and `cwd`, which are **path aliases** (`/proc/self/root/run/secrets/x` names a denied file by a path that matches no
// textual entry; FIX-2144, P2-2 of review #2156).
var workProcFiles = []string{"environ", "mem", "maps", "smaps", "fd", "map_files", "root", "cwd"}

func workDenyList() []string {
	out := []string{"/run/secrets", ContainerHome + "/.config/gh",
		// the profile's OpenCode configuration holds every secret reference replaced by its VALUE and is bound read-only into the container (docker/profile.go: profOpenCodeTarget); its data directory too
		// (FIX-2144, P2-1 of review #2156)
		ContainerHome + "/.config/opencode", ContainerHome + "/.local/share/opencode",
		"/proc/kcore", "/proc/keys", "/sys/firmware", "/sys/kernel/security"}
	for _, f := range workProcFiles {
		out = append(out, "/proc/*/"+f, "/proc/*/task/*/"+f)
	}
	return out
}

// containerWorkCore is the set a container work run denies whatever the caller's list holds: the CLI's own credential and settings directories (the pinned settings document is inside the first).
func containerWorkCore() []string {
	return []string{ContainerHome + "/.claude", ContainerHome + "/.config/anthropic"}
}

// validWorkDenyEntry is validSettingsPath that also accepts `*` as a WHOLE path segment (the one pattern the narrowed `/proc` entries need); every other pattern character is refused.
func validWorkDenyEntry(p string) bool {
	if p == "" || p == "/" || !path.IsAbs(p) || path.Clean(p) != p || len(p) > 1024 || strings.ContainsAny(p, "?[]{}\\\x00\n\r\t\"'(),") {
		return false
	}
	for _, seg := range strings.Split(p[1:], "/") {
		if strings.Contains(seg, "*") && seg != "*" {
			return false
		}
	}
	return true
}

// containerWorkEntries is the deny set of a container work run: the core, `ContainerWorkDeny`, sorted and unique.
func containerWorkEntries() ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, p := range append(containerWorkCore(), ContainerWorkDeny...) {
		if !validWorkDenyEntry(p) {
			return nil, errors.New("claudecode: invalid deny path for a container work run")
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out, nil
}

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
	entries, err := containerWorkEntries()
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
	argv = append(argv, "--permission-mode", ContainerWorkMode, "--permission-prompts", "none", "--setting-sources", "user", "--strict-mcp-config", "--settings", settings,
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
	if !expect("--permission-mode", ContainerWorkMode, "--permission-prompts", "none", "--setting-sources", "user", "--strict-mcp-config", "--settings") || i >= len(argv) {
		return bad
	}
	settings := argv[i]
	i++
	if err := checkWorkSettingsDoc(settings); err != nil {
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
