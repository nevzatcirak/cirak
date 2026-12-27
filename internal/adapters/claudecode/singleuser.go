package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// ADR-021 A1 slice S2 (D41, D44): the single-user argv, its inline settings document, the pinned resume path, the
// command checks and the overlap rule. The two-user shape (BuildArgv without SingleUser, CheckArgv, ValidateWrapper)
// is untouched; the two check functions never accept each other's argv.

// SingleUser is the per-run data of the single-user argv.
type SingleUser struct {
	Home       string   // the caller's real HOME
	Transcript string   // the admitted transcript: <Home>/.claude/projects/<N>/<uuid>.jsonl
	Deny       []string // the resolved deny list: absolute paths, both spellings, rendered into the inline rules
}

// SingleUserRuntime is the executor-level configuration of the single-user mode.
type SingleUserRuntime struct {
	Home       string
	UID        uint32 // the caller: owner of the command
	Deny       []string
	Transcript func(Session) (string, error) // the S2 static resolver; superseded by Resolve when that is set
	// Resolve is the per-call root admission of slice S3: the names-only resolution of one session by uuid (nil keeps the S2
	// behaviour). Tree is the filesystem the pre-exec recheck re-reads the admitted chain with.
	Resolve func(ctx context.Context, uuid string) (Admitted, error)
	Tree    TreeFS
	// RootCheck is the Policy's workspace identity check (symlink-resolving, per call) on the resolved directory; the runner
	// applies it before every start so the path does not rely on the caller having run it (defence in depth, R784-FIX-1
	// #786 P3-1). nil (unit tests) skips it; the production wiring always sets it and refuses until the Policy is installed.
	RootCheck func(ctx context.Context, session, dir string) (bool, error)
	// Exists is the collision check of create_session (ADR-035 S1): whether a transcript of the uuid exists under any project
	// name. nil refuses every create.
	Exists func(ctx context.Context, uuid string) (bool, error)
	// Worker is the ADR-035 worker profile (slice S2); nil keeps every run read-only.
	Worker *WorkerRuntime
	// Holders is the D74 session-id single-writer scan the console asks before a human writer attach (nil: the answer is "unknown"). It gates no
	// Cirak run: a worker start keeps the ADR-035 S3 checks of Worker.
	Holders *SessionScan
}

const maxSingleDeny = 256

// maxSingleSettingsBytes bounds the rendered inline --settings document. It is one argv element, and Linux refuses an
// execve whose single argument exceeds MAX_ARG_STRLEN (131072 bytes): each deny entry renders ten rules, so a long list
// of long paths would otherwise fail at spawn with E2BIG. The limit leaves headroom below the kernel's.
const maxSingleSettingsBytes = 120000

// The total size of argv plus environment is also capped by the kernel (execve(2): one quarter of the stack limit, with a
// FLOOR of 32 pages = 131072 bytes, which a normal 8 MiB stack lifts to 2 MiB). The rest of the argv and the child environment
// are a few KiB at most (the transcript path is bounded by validSettingsPath's 1024-byte home plus a 200-byte project name,
// the model by 64 bytes, the fixed flags and the nine environment entries by well under 2 KiB), so with the 120000-byte
// document the total stays under the floor even for a process with an unusually small stack limit.
// TestSingleUserArgvAndEnvStayUnderTheKernelFloor builds the largest accepted argv and environment and asserts it (R755-REREVIEW-A2 P3-1).

// ErrSingleSettingsTooLarge is returned (wrapped) when the rendered inline settings document would exceed
// maxSingleSettingsBytes.
var ErrSingleSettingsTooLarge = errors.New("claudecode: the inline settings document is too large")

var transcriptDirPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,200}$`)

// ValidTranscriptPath accepts exactly <home>/.claude/projects/<N>/<uuid>.jsonl: an absolute clean path, a project
// directory name of the encoded charset (never "." or ".."), a lower-case UUID and the .jsonl suffix. It is the only
// resume value the single-user argv may carry (ADR-021 A1 section 3.3 item 8; #708 P3-3).
func ValidTranscriptPath(p, home string) bool {
	return validSettingsPath(home) && ValidTranscriptPathIn(p, home+"/.claude")
}

// ValidTranscriptPathIn accepts exactly <configRoot>/projects/<N>/<uuid>.jsonl, the same rules as ValidTranscriptPath under a
// Claude configuration directory: ~/.claude for every read-only run, the worker's CLAUDE_CONFIG_DIR for a worker run
// (ADR-035 2.2 "Config root", Q7 a).
func ValidTranscriptPathIn(p, configRoot string) bool {
	if !validSettingsPath(configRoot) || strings.ContainsRune(p, 0) || path.Clean(p) != p {
		return false
	}
	prefix := configRoot + "/projects/"
	if !strings.HasPrefix(p, prefix) {
		return false
	}
	dir, file, ok := strings.Cut(p[len(prefix):], "/")
	if !ok || strings.Contains(file, "/") || dir == "." || dir == ".." || !transcriptDirPattern.MatchString(dir) {
		return false
	}
	name, ok := strings.CutSuffix(file, ".jsonl")
	return ok && ValidUUID(name)
}

// singleSettingsDoc is the fixed inline --settings JSON of the single-user mode (ADR-021 A1 section 2.5 items 2 to 4):
// hooks off, the root's CLAUDE.md files excluded, auto memory, checkpointing, account connectors and account-synced plugins off, the two
// disable variables again in env (#708 P3-1: a user-scope env block must not beat the process environment), reads
// outside the working directory blocked, and the deny rules.
type singleSettingsDoc struct {
	DisableAllHooks           bool     `json:"disableAllHooks"`
	ClaudeMdExcludes          []string `json:"claudeMdExcludes"`
	AutoMemoryEnabled         bool     `json:"autoMemoryEnabled"`
	FileCheckpointingEnabled  bool     `json:"fileCheckpointingEnabled"`
	DisableClaudeAiConnectors bool     `json:"disableClaudeAiConnectors"`
	// SyncClaudeAiPlugins is false: the plugins an account has switched on in claude.ai are not synced into this run (R4-PLUGINS,
	// #830: the live run named `plugins=5` and nothing else). Per-invocation, in the inline settings, nothing written to the
	// account's own files. It does not cover plugins installed locally or required by an organization; the init check stays strict
	// (plugins must be 0), so a plugin this key does not remove still fails the run closed.
	SyncClaudeAiPlugins bool              `json:"syncClaudeAiPlugins"`
	Env                 map[string]string `json:"env"`
	Permissions         struct {
		BlockReadsOutsideWorkingDirectories bool     `json:"blockReadsOutsideWorkingDirectories"`
		Deny                                []string `json:"deny"`
	} `json:"permissions"`
}

// singleDenyTools are the tools the path rules are written for: the three read tools, plus Edit and Bash as inert
// belts for the same paths (the profile has neither tool; ADR-021 A1 section 2.5 item 2 requires them so that
// Read/Glob/Grep/Edit/Bash are covered if the profile is ever widened). A Bash rule matches the command text, not a path,
// so these two rules are belts only: they cannot be relied on to stop a shell command, which is why the profile has no
// Bash and the canary of slice S4 observes the Bash exposure.
var singleDenyTools = []string{"Read", "Glob", "Grep", "Edit", "Bash"}

// coreDeny is the set rendered whatever the caller's list holds: the CLI's own credential directories and the
// process and kernel surfaces.
func coreDeny(home string) []string {
	return []string{home + "/.claude", home + "/.config/anthropic", "/proc", "/sys"}
}

// denyEntries validates and unions the caller's list with the core set: sorted, unique, every entry a valid settings path.
func denyEntries(home string, extra []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, p := range append(coreDeny(home), extra...) {
		if !validSettingsPath(p) || strings.ContainsAny(p, "(),") {
			return nil, errors.New("claudecode: invalid deny path for the inline settings")
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	if len(out) > maxSingleDeny {
		return nil, errors.New("claudecode: too many deny paths for the inline settings")
	}
	sort.Strings(out)
	return out, nil
}

// SingleUserDenyEntries validates the caller's deny list for the home and returns the set the inline rules are
// rendered from (the core set added, sorted, unique). The runner uses it to refuse a bad list at start and to test a
// session root against every entry (ADR-021 A1 section 2.5 item 7).
func SingleUserDenyEntries(home string, extra []string) ([]string, error) {
	if !validSettingsPath(home) {
		return nil, errors.New("claudecode: invalid home for the single-user mode")
	}
	entries, err := denyEntries(home, extra)
	if err != nil {
		return nil, err
	}
	// The rendered document must fit one argv element whatever the session root is: size it with the longest root.
	if _, err := renderSingleSettings("/"+strings.Repeat("r", 1023), entries); err != nil {
		return nil, err
	}
	return entries, nil
}

func renderSingleSettings(root string, entries []string) (string, error) {
	return renderSettingsDoc(root, entries, true)
}

// renderSettingsDoc is the one renderer of the inline settings. blockReads is the permissions.blockReadsOutsideWorkingDirectories key: true in every shape but the container WORK run
// (D127 item 1: with it a subshell or `python3 -c` of Bash is denied under dontAsk although Bash is allowed bare; the container is the boundary there).
func renderSettingsDoc(root string, entries []string, blockReads bool) (string, error) {
	if !validSettingsPath(root) {
		return "", errors.New("claudecode: invalid root for the inline settings")
	}
	var d singleSettingsDoc
	d.DisableAllHooks = true
	for _, n := range claudeMdNames {
		d.ClaudeMdExcludes = append(d.ClaudeMdExcludes, root+"/"+n)
	}
	d.Env = map[string]string{"CLAUDE_CODE_DISABLE_AUTO_MEMORY": "1", "CLAUDE_CODE_DISABLE_FILE_CHECKPOINTING": "1"}
	d.DisableClaudeAiConnectors = true
	d.SyncClaudeAiPlugins = false
	d.Permissions.BlockReadsOutsideWorkingDirectories = blockReads
	for _, tool := range singleDenyTools {
		for _, p := range entries {
			d.Permissions.Deny = append(d.Permissions.Deny, tool+"(/"+p+")", tool+"(/"+p+"/**)")
		}
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(d); err != nil {
		return "", err
	}
	doc := strings.TrimSuffix(b.String(), "\n")
	if len(doc) > maxSingleSettingsBytes {
		return "", fmt.Errorf("%w (%d bytes, limit %d): too many or too long deny paths", ErrSingleSettingsTooLarge, len(doc), maxSingleSettingsBytes)
	}
	return doc, nil
}

func buildSingleUserArgv(c ArgvConfig) ([]string, error) {
	su := c.SingleUser
	switch {
	case !ValidUUID(c.UUID):
		return nil, errors.New("claudecode: invalid session uuid")
	case c.Model != "" && !modelPattern.MatchString(c.Model):
		return nil, errors.New("claudecode: invalid model name")
	case c.MaxTurns < 1 || c.MaxTurns > maxTurnsLimit:
		return nil, errors.New("claudecode: max turns out of range")
	case c.MaxBudgetUSD != "" && !budgetPattern.MatchString(c.MaxBudgetUSD):
		return nil, errors.New("claudecode: invalid max budget")
	case !ValidTranscriptPath(su.Transcript, su.Home) || path.Base(su.Transcript) != c.UUID+".jsonl":
		return nil, errors.New("claudecode: the resume path is not the admitted transcript of this session")
	}
	if err := CheckToolProfile(c.Tools); err != nil {
		return nil, err
	}
	entries, err := denyEntries(su.Home, su.Deny)
	if err != nil {
		return nil, err
	}
	settings, err := renderSingleSettings(c.Root, entries)
	if err != nil {
		return nil, err
	}
	argv := []string{"-p", "--resume", su.Transcript, "--output-format", "stream-json", "--verbose"}
	if c.Model != "" {
		argv = append(argv, "--model", c.Model)
	}
	argv = append(argv, "--permission-mode", "default", "--permission-prompts", "none",
		"--setting-sources", "user", "--strict-mcp-config", "--settings", settings,
		"--tools", strings.Join(c.Tools, ","), "--disallowedTools", "mcp__*",
		"--max-turns", strconv.Itoa(c.MaxTurns))
	if c.MaxBudgetUSD != "" {
		argv = append(argv, "--max-budget-usd", c.MaxBudgetUSD)
	}
	return argv, nil
}

// CheckArgvSingleUser is the allow-pattern for the single-user argv about to be exec'd: exactly the
// buildSingleUserArgv shape, nothing else, with the resume value pinned to the caller's transcript layout and the
// settings document the canonical rendering of the EXPECTED deny list (the configured one plus the core set), so a
// dropped or extra rule, a changed flag, an extra argument or a positional is refused, and so is an argv that lost
// the configured list on its way here (R755 P2-1: a document that is merely canonical for some list proves nothing).
func CheckArgvSingleUser(argv []string, home string, deny []string) error {
	bad := errors.New("claudecode: argv does not match the pinned single-user shape")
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
	if !expect("-p", "--resume") || i >= len(argv) || !ValidTranscriptPath(argv[i], home) {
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
	if !expect("--permission-mode", "default", "--permission-prompts", "none", "--setting-sources", "user", "--strict-mcp-config", "--settings") || i >= len(argv) {
		return bad
	}
	settings := argv[i]
	i++
	if err := checkSingleSettings(settings, home, deny); err != nil {
		return err
	}
	if !expect("--tools") || i >= len(argv) {
		return bad
	}
	if err := CheckToolProfile(strings.Split(argv[i], ",")); err != nil {
		return errors.New("claudecode: argv tool profile invalid")
	}
	i++
	if !expect("--disallowedTools", "mcp__*", "--max-turns") || i >= len(argv) || !turnsPattern.MatchString(argv[i]) {
		return bad
	}
	if n, _ := strconv.Atoi(argv[i]); n > maxTurnsLimit {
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

func checkSingleSettings(s, home string, deny []string) error {
	return checkSettingsDoc(s, home, deny, true)
}

func checkSettingsDoc(s, home string, deny []string, blockReads bool) error {
	bad := errors.New("claudecode: --settings is not the pinned single-user document")
	dec := json.NewDecoder(strings.NewReader(s))
	dec.DisallowUnknownFields()
	var d singleSettingsDoc
	if err := dec.Decode(&d); err != nil || dec.More() || len(d.ClaudeMdExcludes) != len(claudeMdNames) {
		return bad
	}
	root := strings.TrimSuffix(d.ClaudeMdExcludes[0], "/"+claudeMdNames[0])
	entries, err := denyEntries(home, deny)
	if err != nil {
		return bad
	}
	want, err := renderSettingsDoc(root, entries, blockReads)
	if err != nil || want != s {
		return bad
	}
	return nil
}

// checkWorkSettingsDoc is checkSettingsDoc for the container WORK run: the document must be the canonical rendering of the work deny set (containerWorkEntries), no read block.
func checkWorkSettingsDoc(s string) error {
	bad := errors.New("claudecode: --settings is not the pinned container work document")
	dec := json.NewDecoder(strings.NewReader(s))
	dec.DisallowUnknownFields()
	var d singleSettingsDoc
	if err := dec.Decode(&d); err != nil || dec.More() || len(d.ClaudeMdExcludes) != len(claudeMdNames) {
		return bad
	}
	root := strings.TrimSuffix(d.ClaudeMdExcludes[0], "/"+claudeMdNames[0])
	entries, err := containerWorkEntries()
	if err != nil {
		return bad
	}
	want, err := renderSettingsDoc(root, entries, false)
	if err != nil || want != s {
		return bad
	}
	return nil
}

// ValidateSingleUserCommand applies ADR-021 A1 section 2.5 item 9 and section 6 to the claude binary of the single-user
// mode: an absolute clean path without whitespace to a regular executable file, not a symlink and not set-id, owned by
// the caller or root and not group/other-writable, in directories that are real directories owned by the caller or
// root and not group/other-writable at every level of the path (as ValidateWrapper holds every ancestor; R755 P3-2). A process of the same uid can still replace the file: this is a
// consistency check, not a boundary (the version check at the first init event catches a swap).
func ValidateSingleUserCommand(fsys FS, p string, uid uint32) error {
	if err := cleanAbs(p); err != nil || p == "/" || strings.ContainsAny(p, " \t\n\r") {
		return errors.New("claudecode: command path must be absolute, clean and a single word")
	}
	info, err := fsys.Lstat(p)
	if err != nil {
		return fmt.Errorf("claudecode: command: %w", err)
	}
	switch {
	case info.isSymlink():
		return faultAt(p, "command is a symlink", "")
	case !info.isRegular():
		return faultAt(p, "command is not a regular file", "")
	case info.Mode.Perm()&0o111 == 0:
		return faultAt(p, "command is not executable", "")
	case info.UID != uid && info.UID != 0:
		return faultAt(p, "command is owned by another user", "")
	case info.Mode.Perm()&0o022 != 0:
		return faultAt(p, "command is group or other writable", "go-w")
	case info.Mode&(fs.ModeSetuid|fs.ModeSetgid) != 0:
		return faultAt(p, "command is set-id", "")
	}
	for _, d := range ancestors(p) {
		di, err := fsys.Lstat(d)
		if err != nil {
			return fmt.Errorf("claudecode: command directory %s: %w", d, err)
		}
		switch {
		case di.isSymlink() || !di.isDir():
			return faultAt(d, "command path has a non-directory or symlink component", "")
		case di.UID != uid && di.UID != 0:
			return faultAt(d, "command directory is owned by another user", "")
		case di.Mode.Perm()&0o022 != 0:
			return faultAt(d, "command directory is group or other writable", "go-w")
		}
	}
	return nil
}

// PathsOverlap reports whether two absolute paths are equal or one contains the other (a path component boundary,
// so /a/b and /a/bc do not overlap). It is the root-versus-deny-list rule of ADR-021 A1 section 2.5 item 7.
func PathsOverlap(a, b string) bool {
	a, b = path.Clean(a), path.Clean(b)
	if a == b || a == "/" || b == "/" {
		return true
	}
	return strings.HasPrefix(b, a+"/") || strings.HasPrefix(a, b+"/")
}
