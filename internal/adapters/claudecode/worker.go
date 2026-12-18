package claudecode

// ADR-035 slice S2 (D61): the worker profile. Inside an operator-declared worker root (harness.claude.worker_roots), and only
// for a session the Bridge recorded at create (Q9), a run gets a second, closed tool profile, a second pinned argv shape and
// an inline settings document with deny rules and the Bash sandbox (sections 3.1 to 3.6). Every other run keeps the
// read-only profile and its argv byte for byte. This file holds the pure parts: the policy, the lists, the rendering, the
// argv and its allow-pattern. The host side (directories, free space, the creation record) is in workerhost.go.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// workerTools is the closed worker tool set (3.2), in its one --tools order. It is a second set beside profileTools, which
// stays read-only: CheckToolProfile keeps refusing every write tool.
var workerTools = []string{"Read", "Glob", "Grep", "Edit", "Write", "Bash"}

// WorkerTools returns the worker tool set in its --tools order.
func WorkerTools() []string { return append([]string(nil), workerTools...) }

// workerApprovedBare are the tools --allowedTools names bare (3.2); Edit and Write are approved only scoped to d.
var workerApprovedBare = []string{"Read", "Glob", "Grep", "Bash"}

// workerPathPattern is the closed character set of a worker root and of every d below it (3.2): the deny-entry rule, and no
// space, comma or parenthesis, because d is embedded in a rule string and in a comma-joined argv value.
var workerPathPattern = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)

// workerNamePattern is <w>: at most 8 characters from a closed set (3.4 item 6), so /tmp/cw-<w> is at most 16 bytes.
var workerNamePattern = regexp.MustCompile(`^[a-z0-9]{1,8}$`)

// ValidWorkerName reports whether w is a worker name (<w>).
func ValidWorkerName(w string) bool { return workerNamePattern.MatchString(w) }

// egressHostPattern is one exact host name of worker_egress: lower-case labels, no wildcard, scheme, port or path.
var egressHostPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)

const (
	maxWorkerEgress = 32
	maxWorkerTmpLen = 16
	workerTmpPrefix = "/tmp/cw-"
	// WorkerGHDir is the directory under the lifecycle root that holds one credential directory per worker (Q3).
	WorkerGHDir = ".gh"
)

// ErrWorkerPathCharset refuses a worker root or a d under one whose spelling is outside workerPathPattern (reason
// worker_path_charset). It is never a fall back to the read-only profile.
var ErrWorkerPathCharset = errors.New("claudecode: worker_path_charset: the directory is outside the closed character set of a worker path")

// ErrOpenCodeLayoutUnknown refuses the worker profile when the OpenCode layout was not recorded (3.4 Refusal): without it the
// other-roots list would silently miss the provider keys.
var ErrOpenCodeLayoutUnknown = errors.New("claudecode: the worker profile needs the recorded OpenCode layout (deny_paths or opencode debug paths)")

// WorkerEntryError refuses a worker run because one entry directly under the lifecycle root (or under its credential directory)
// has a name outside [A-Za-z0-9._-], so it cannot be rendered into the deny rules (#1055 P3). It fails closed, and it names the
// entry so the operator can find it: the entry's own name (quoted, bounded, control characters escaped), never a path.
type WorkerEntryError struct {
	Where string // "lifecycle root" or "credential directory .gh"
	Name  string // the entry's name as listed
}

// maxQuotedEntry bounds the name a refusal carries.
const maxQuotedEntry = 64

// Reason is the refusal text without the package prefix: the caller-facing message of the start, config check and doctor.
func (e *WorkerEntryError) Reason() string {
	return fmt.Sprintf("the entry %s under the %s has a name outside [A-Za-z0-9._-] and cannot be rendered into the worker deny rules; "+
		"rename or remove it", QuoteEntryName(e.Name), e.Where)
}

func (e *WorkerEntryError) Error() string { return "claudecode: " + e.Reason() }

// QuoteEntryName renders a listed name for a message: Go-quoted (every control or non-printable character escaped) and cut at
// maxQuotedEntry runes.
func QuoteEntryName(n string) string {
	if r := []rune(n); len(r) > maxQuotedEntry {
		n = string(r[:maxQuotedEntry]) + "..."
	}
	return strconv.Quote(n)
}

// ValidWorkerPath reports whether p may be a worker root or a d below one: the closed character set and the settings-path rules.
func ValidWorkerPath(p string) bool {
	return workerPathPattern.MatchString(p) && validSettingsPath(p) && !strings.Contains(p, "//")
}

// ValidEgressHost reports whether h is one exact host name worker_egress may hold.
func ValidEgressHost(h string) bool { return len(h) <= 253 && egressHostPattern.MatchString(h) }

// WorkerName is <w> of a worker root: its last component, from the closed set.
func WorkerName(root string) (string, error) {
	w := path.Base(root)
	if !workerNamePattern.MatchString(w) {
		return "", errors.New("claudecode: a worker root must end in a name of 1 to 8 characters [a-z0-9]")
	}
	return w, nil
}

// WithinRoot is the canonical containment rule of selection (3.1): d equals root or lies below it at a component boundary.
// Both paths are canonical (no symlink component); a symlinked spelling of a root never equals the real path of d.
func WithinRoot(d, root string) bool {
	return d == root || strings.HasPrefix(d, root+"/")
}

// WorkerTmpDir is the short per-worker temp directory /tmp/cw-<w> (3.4 item 6).
func WorkerTmpDir(w string) string { return workerTmpPrefix + w }

// WorkerPolicy is the run-independent configuration of the worker profile, resolved by the Bridge from its own configuration.
type WorkerPolicy struct {
	Home  string   // the caller's real HOME
	Deny  []string // the resolved A1 deny list (both spellings)
	Roots []string // harness.claude.worker_roots, canonical
	// Lifecycle is the lifecycle root that holds every worker root as a direct child (D60 max_depth 1) and the .gh directory.
	Lifecycle string
	Egress    []string // harness.claude.worker_egress
	// ConfigBase is the Cirak-owned parent of the per-worker CLAUDE_CONFIG_DIR (Q7 a): <ConfigBase>/<w>.
	ConfigBase string
	// OpenCode is the recorded OpenCode layout (data and config directories). Empty refuses the profile.
	OpenCode []string
	// CommandDirs are the directories of harness.claude.command and of every installed claude version (P).
	CommandDirs []string
	// Toolchain are the directories the work needs to read under a read-denied tree (3.4 item 2), such as a Go installation
	// below the home.
	Toolchain []string
	// AccountExtensions is harness.claude.worker_account_extensions (D81): the account's synced plugins and claude.ai connectors may load, under the
	// approved set. MCPDeny is harness.claude.worker_mcp_deny, the connector display names that never load; the Cirak connector is always denied.
	AccountExtensions bool
	MCPDeny           []string
	// ExtensionsDir is the host-side approved-extension store (D81): never inside a worker root, always a protected path of every worker run.
	ExtensionsDir string
}

// persistRel are the persistence targets P below the home (3.4).
var persistRel = []string{".bashrc", ".profile", ".bash_profile", ".zshrc", ".gitconfig", ".config/git", ".config/systemd",
	".local/bin", ".ssh", ".config/gh", ".netrc", ".git-credentials", ".aws"}

// Check validates the policy: every refusal of `config check` that does not need the filesystem.
func (p WorkerPolicy) Check() error {
	if !validSettingsPath(p.Home) {
		return errors.New("claudecode: invalid home for the worker profile")
	}
	if len(p.Roots) == 0 {
		return errors.New("claudecode: no worker root")
	}
	if !ValidWorkerPath(p.Lifecycle) {
		return fmt.Errorf("%w (the lifecycle root)", ErrWorkerPathCharset)
	}
	if !validSettingsPath(p.ConfigBase) || strings.ContainsAny(p.ConfigBase, "(),") {
		return errors.New("claudecode: invalid worker config base directory")
	}
	if p.ExtensionsDir != "" && (!validSettingsPath(p.ExtensionsDir) || strings.ContainsAny(p.ExtensionsDir, "(),")) {
		return errors.New("claudecode: invalid worker extensions directory")
	}
	if len(p.OpenCode) == 0 {
		return ErrOpenCodeLayoutUnknown
	}
	names := map[string]bool{}
	for i, r := range p.Roots {
		if !ValidWorkerPath(r) {
			return fmt.Errorf("%w: %s", ErrWorkerPathCharset, r)
		}
		w, err := WorkerName(r)
		if err != nil {
			return err
		}
		if names[w] || w == WorkerGHDir {
			return errors.New("claudecode: two worker roots have the same name")
		}
		names[w] = true
		if path.Dir(r) != p.Lifecycle {
			return errors.New("claudecode: every worker root must be a direct child of the lifecycle root")
		}
		for _, o := range p.Roots[i+1:] {
			if PathsOverlap(r, o) {
				return errors.New("claudecode: two worker roots overlap")
			}
		}
		if PathsOverlap(r, p.ConfigBase) || PathsOverlap(r, p.Home) {
			return errors.New("claudecode: a worker root overlaps the home or the worker config directory")
		}
		if p.ExtensionsDir != "" && (PathsOverlap(r, p.ExtensionsDir) || PathsOverlap(p.Lifecycle, p.ExtensionsDir)) {
			return errors.New("claudecode: a worker root overlaps the approved-extension directory")
		}
	}
	if len(p.Egress) > maxWorkerEgress {
		return fmt.Errorf("claudecode: worker_egress holds more than %d host names", maxWorkerEgress)
	}
	seen := map[string]bool{}
	for _, h := range p.Egress {
		if !ValidEgressHost(h) || seen[h] {
			return errors.New("claudecode: worker_egress entries must be distinct exact host names (no scheme, wildcard, port or path)")
		}
		seen[h] = true
	}
	for _, list := range [][]string{p.Deny, p.OpenCode, p.CommandDirs, p.Toolchain} {
		for _, d := range list {
			if !validSettingsPath(d) || strings.ContainsAny(d, "(),") {
				return errors.New("claudecode: a worker profile path cannot be rendered into the inline settings")
			}
		}
	}
	return nil
}

// Select is the profile selection of 3.1 by directory: the worker root that contains d (canonical containment), or "" for
// the read-only profile. A d under a worker root outside the closed character set is refused (worker_path_charset).
func (p WorkerPolicy) Select(d string) (string, error) {
	for _, r := range p.Roots {
		if WithinRoot(d, r) {
			if !ValidWorkerPath(d) {
				return "", ErrWorkerPathCharset
			}
			return r, nil
		}
	}
	return "", nil
}

// ConfigDir is the CLAUDE_CONFIG_DIR of worker w (Q7 a).
func (p WorkerPolicy) ConfigDir(w string) string { return p.ConfigBase + "/" + w }

// ConfigDirs are the CLAUDE_CONFIG_DIR of every worker. Each is in every worker's deny list, its own included (3.4).
func (p WorkerPolicy) ConfigDirs() []string {
	var out []string
	for _, r := range p.Roots {
		if w, err := WorkerName(r); err == nil {
			out = append(out, p.ConfigDir(w))
		}
	}
	return out
}

// WorkerRun is one worker run: the worker, the admitted d and the lists rendered for it. The runner computes it once in its
// preflight, and the builder and the checker both take the same value, so the checker compares the argv against the
// canonical rendering of the EXPECTED lists (R755 P2-1).
type WorkerRun struct {
	Name      string // <w>
	Root      string // the worker root that contains Dir
	Dir       string // d, the admitted directory
	Home      string
	Lifecycle string
	ConfigDir string // CLAUDE_CONFIG_DIR
	GHDir     string // <lifecycle>/.gh/<w>: GH_CONFIG_DIR, and GIT_CONFIG_GLOBAL is <GHDir>/gitconfig
	TmpDir    string // /tmp/cw-<w>: TMPDIR and GOTMPDIR

	Deny      []string // the A1 deny entries plus every worker's CLAUDE_CONFIG_DIR, sorted, unique
	Persist   []string // P
	Other     []string // O
	Toolchain []string
	Egress    []string

	AccountExtensions bool     // D81: syncClaudeAiPlugins true and disableClaudeAiConnectors false
	MCPDeny           []string // the connector display names to deny, besides the Cirak connector
}

// Run computes the worker run of d under root. lifecycleEntries are the names directly under the lifecycle root and
// ghEntries the names under <lifecycle>/.gh, both from a names-only listing taken now; every entry that is not this worker's
// becomes part of O.
func (p WorkerPolicy) Run(root, d string, lifecycleEntries, ghEntries []string) (WorkerRun, error) {
	if err := p.Check(); err != nil {
		return WorkerRun{}, err
	}
	if got, err := p.Select(d); err != nil {
		return WorkerRun{}, err
	} else if got != root {
		return WorkerRun{}, errors.New("claudecode: the directory is not under this worker root")
	}
	w, _ := WorkerName(root)
	run := WorkerRun{Name: w, Root: root, Dir: d, Home: p.Home, Lifecycle: p.Lifecycle, ConfigDir: p.ConfigDir(w),
		GHDir: p.Lifecycle + "/" + WorkerGHDir + "/" + w, TmpDir: WorkerTmpDir(w), Egress: append([]string{}, p.Egress...),
		AccountExtensions: p.AccountExtensions, MCPDeny: append([]string{}, p.MCPDeny...)}
	denyIn := append(append([]string(nil), p.Deny...), p.ConfigDirs()...)
	if p.ExtensionsDir != "" {
		denyIn = append(denyIn, p.ExtensionsDir) // D81: the worker can neither read nor write its own approved set
	}
	deny, err := denyEntries(p.Home, denyIn)
	if err != nil {
		return WorkerRun{}, err
	}
	run.Deny = deny
	persist := append([]string(nil), p.CommandDirs...)
	for _, rel := range persistRel {
		persist = append(persist, p.Home+"/"+rel)
	}
	if run.Persist, err = sortedPaths(persist); err != nil {
		return WorkerRun{}, err
	}
	other := append([]string(nil), p.OpenCode...)
	for _, r := range p.Roots {
		if r == root {
			continue
		}
		other = append(other, r)
		if x, err := WorkerName(r); err == nil {
			other = append(other, WorkerTmpDir(x), p.Lifecycle+"/"+WorkerGHDir+"/"+x)
		}
	}
	for _, n := range lifecycleEntries {
		if n == w || n == WorkerGHDir {
			continue // this worker's own root; .gh is listed per worker below, so this worker's own .gh/<w> stays out
		}
		if !validEntryName(n) {
			return WorkerRun{}, &WorkerEntryError{Where: "lifecycle root", Name: n}
		}
		other = append(other, p.Lifecycle+"/"+n)
	}
	for _, n := range ghEntries {
		if n == w {
			continue
		}
		if !validEntryName(n) {
			return WorkerRun{}, &WorkerEntryError{Where: "credential directory " + WorkerGHDir, Name: n}
		}
		other = append(other, p.Lifecycle+"/"+WorkerGHDir+"/"+n)
	}
	if run.Other, err = sortedPaths(other); err != nil {
		return WorkerRun{}, err
	}
	if run.Toolchain, err = sortedPaths(p.Toolchain); err != nil {
		return WorkerRun{}, err
	}
	for _, t := range run.Toolchain {
		for _, list := range [][]string{run.Deny, run.Persist, run.Other} {
			for _, x := range list {
				if PathsOverlap(t, x) {
					return WorkerRun{}, errors.New("claudecode: a toolchain directory overlaps a protected path")
				}
			}
		}
	}
	for _, x := range append(append(append([]string(nil), run.Deny...), run.Persist...), run.Other...) {
		if PathsOverlap(d, x) {
			return WorkerRun{}, errors.New("claudecode: the directory overlaps a protected path")
		}
	}
	return run, nil
}

// validEntryName is one listed name: rendered inside a rule string, so the deny-entry character rule applies.
func validEntryName(n string) bool {
	return n != "" && n != "." && n != ".." && !strings.Contains(n, "/") && workerPathPattern.MatchString("/"+n)
}

func sortedPaths(in []string) ([]string, error) {
	seen := map[string]bool{}
	out := []string{}
	for _, p := range in {
		if !validSettingsPath(p) || strings.ContainsAny(p, "(),") {
			return nil, errors.New("claudecode: a worker profile path cannot be rendered into the inline settings")
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out, nil
}

// workerPermissions is the permissions block of the worker document (3.3, 3.4 layer 1).
type workerPermissions struct {
	BlockReadsOutsideWorkingDirectories bool     `json:"blockReadsOutsideWorkingDirectories"`
	DisableBypassPermissionsMode        string   `json:"disableBypassPermissionsMode"`
	DisableAutoMode                     string   `json:"disableAutoMode"`
	Deny                                []string `json:"deny"`
}

// workerSandbox is the Bash sandbox block (3.4 layer 2). No field has omitempty: every switch is pinned explicitly, false
// included, and no allowUnixSockets list exists.
type workerSandbox struct {
	Enabled                      bool     `json:"enabled"`
	FailIfUnavailable            bool     `json:"failIfUnavailable"`
	AllowUnsandboxedCommands     bool     `json:"allowUnsandboxedCommands"`
	ExcludedCommands             []string `json:"excludedCommands"`
	EnableWeakerNestedSandbox    bool     `json:"enableWeakerNestedSandbox"`
	EnableWeakerNetworkIsolation bool     `json:"enableWeakerNetworkIsolation"`
	AllowNestedUserNamespaces    bool     `json:"allowNestedUserNamespaces"`
	AllowAppleEvents             bool     `json:"allowAppleEvents"`
	Filesystem                   struct {
		AllowRead  []string `json:"allowRead"`
		DenyRead   []string `json:"denyRead"`
		AllowWrite []string `json:"allowWrite"`
		DenyWrite  []string `json:"denyWrite"`
	} `json:"filesystem"`
	Network struct {
		AllowedDomains      []string `json:"allowedDomains"`
		AllowAllUnixSockets bool     `json:"allowAllUnixSockets"`
		AllowLocalBinding   bool     `json:"allowLocalBinding"`
	} `json:"network"`
}

// workerSettingsDoc is the inline --settings document of a worker run: every A1 2.5 item 4 control of the single-user
// document, bypass and auto mode turned off, the deny rules and the sandbox.
type workerSettingsDoc struct {
	DisableAllHooks           bool              `json:"disableAllHooks"`
	ClaudeMdExcludes          []string          `json:"claudeMdExcludes"`
	AutoMemoryEnabled         bool              `json:"autoMemoryEnabled"`
	FileCheckpointingEnabled  bool              `json:"fileCheckpointingEnabled"`
	DisableClaudeAiConnectors bool              `json:"disableClaudeAiConnectors"`
	SyncClaudeAiPlugins       bool              `json:"syncClaudeAiPlugins"`
	DeniedMcpServers          []mcpServerRule   `json:"deniedMcpServers"`
	Env                       map[string]string `json:"env"`
	Permissions               workerPermissions `json:"permissions"`
	Sandbox                   workerSandbox     `json:"sandbox"`
}

// workerUserDoc is the Cirak-pinned settings.json of a worker's CLAUDE_CONFIG_DIR (Q7 a): the user scope of a worker run.
// It holds the scalar controls and the deny lists only. It has no allow list of any kind, because arrays merge across
// scopes and an allow entry here would widen the inline document.
type workerUserDoc struct {
	DisableAllHooks           bool              `json:"disableAllHooks"`
	AutoMemoryEnabled         bool              `json:"autoMemoryEnabled"`
	FileCheckpointingEnabled  bool              `json:"fileCheckpointingEnabled"`
	DisableClaudeAiConnectors bool              `json:"disableClaudeAiConnectors"`
	SyncClaudeAiPlugins       bool              `json:"syncClaudeAiPlugins"`
	DeniedMcpServers          []mcpServerRule   `json:"deniedMcpServers"`
	Env                       map[string]string `json:"env"`
	Permissions               workerPermissions `json:"permissions"`
	Sandbox                   struct {
		Enabled                      bool `json:"enabled"`
		FailIfUnavailable            bool `json:"failIfUnavailable"`
		AllowUnsandboxedCommands     bool `json:"allowUnsandboxedCommands"`
		EnableWeakerNestedSandbox    bool `json:"enableWeakerNestedSandbox"`
		EnableWeakerNetworkIsolation bool `json:"enableWeakerNetworkIsolation"`
		AllowNestedUserNamespaces    bool `json:"allowNestedUserNamespaces"`
		AllowAppleEvents             bool `json:"allowAppleEvents"`
		Filesystem                   struct {
			DenyRead  []string `json:"denyRead"`
			DenyWrite []string `json:"denyWrite"`
		} `json:"filesystem"`
		Network struct {
			AllowAllUnixSockets bool `json:"allowAllUnixSockets"`
			AllowLocalBinding   bool `json:"allowLocalBinding"`
		} `json:"network"`
	} `json:"sandbox"`
}

// protected is the deny list, P and O together (sorted, unique): the paths of every deny rule and of denyWrite.
func (r WorkerRun) protected() []string {
	out, _ := sortedPaths(append(append(append([]string(nil), r.Deny...), r.Persist...), r.Other...))
	return out
}

// denyRules renders the permission deny rules (3.4 layer 1): every tool for the deny list, P and O, and Edit and Write only for
// this worker's own credential directory (it has no Read, Glob, Grep or Bash rule: those feed the sandbox, E18).
func (r WorkerRun) denyRules() []string {
	var rules []string
	paths := r.protected()
	for _, tool := range workerTools {
		for _, p := range paths {
			rules = append(rules, tool+"(/"+p+")", tool+"(/"+p+"/**)")
		}
	}
	for _, tool := range []string{"Edit", "Write"} {
		rules = append(rules, tool+"(/"+r.GHDir+")", tool+"(/"+r.GHDir+"/**)")
	}
	return rules
}

func (r WorkerRun) permissions() workerPermissions {
	return workerPermissions{BlockReadsOutsideWorkingDirectories: true, DisableBypassPermissionsMode: "disable",
		DisableAutoMode: "disable", Deny: append(r.denyRules(), r.mcpDenyRules()...)}
}

// mcpServerRule is one deniedMcpServers entry (Claude Code documents serverName, serverUrl and serverCommand; one key each).
type mcpServerRule struct {
	ServerName string `json:"serverName"`
}

// CirakConnectorName is the display name the Cirak connector has in claude.ai (live: the server "claude.ai CIRAK MCP"). The display name is
// user-editable and the documented serverUrl of a claude.ai connector is not published, so this denial is by name; checkInit refuses a session
// in which any server whose name contains "cirak" appears, and a renamed connector is added to worker_mcp_deny by the maintainer.
const CirakConnectorName = "CIRAK MCP"

// denyNames are the connector display names this run denies: the Cirak connector always (D81 item 4, not configurable), then worker_mcp_deny.
func (r WorkerRun) denyNames() []string {
	return uniqSorted(append([]string{CirakConnectorName}, r.MCPDeny...))
}

// mcpServerRules renders the denied connectors as deniedMcpServers entries: claude.ai names its servers "claude.ai <display name>" and
// serverName is an exact match (docs: managed-mcp, deniedMcpServers). The rule is rendered in both modes, so a connector never loads.
func (r WorkerRun) mcpServerRules() []mcpServerRule {
	var out []mcpServerRule
	for _, n := range r.denyNames() {
		out = append(out, mcpServerRule{ServerName: "claude.ai " + n})
	}
	return out
}

// mcpDenyRules renders the same denial as permission deny rules: the tools of a connector are mcp__claude_ai_<name>__*, where every character
// outside letters, digits, _ and - becomes _ (docs: permissions, MCP).
func (r WorkerRun) mcpDenyRules() []string {
	var out []string
	for _, n := range r.denyNames() {
		out = append(out, "mcp__"+mcpToolSegment("claude.ai "+n)+"__*")
	}
	return out
}

func mcpToolSegment(name string) string {
	b := []byte(name)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			b[i] = '_'
		}
	}
	return string(b)
}

// denyRead is the whole home, the lifecycle root, the deny list, P and O (3.4 item 2).
func (r WorkerRun) denyRead() []string {
	out, _ := sortedPaths(append([]string{r.Home, r.Lifecycle}, r.protected()...))
	return out
}

// allowRead is exactly d, the toolchain, this worker's credential directory and its temp directory (3.4 item 2).
func (r WorkerRun) allowRead() []string {
	out, _ := sortedPaths(append([]string{r.Dir, r.GHDir, r.TmpDir}, r.Toolchain...))
	return out
}

func encodeCanonical(v any) (string, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	doc := strings.TrimSuffix(b.String(), "\n")
	if len(doc) > maxSingleSettingsBytes {
		return "", fmt.Errorf("%w (%d bytes, limit %d): too many or too long protected paths", ErrSingleSettingsTooLarge, len(doc), maxSingleSettingsBytes)
	}
	return doc, nil
}

func (r WorkerRun) valid() error {
	switch {
	case !workerNamePattern.MatchString(r.Name), !ValidWorkerPath(r.Root), !ValidWorkerPath(r.Dir), !WithinRoot(r.Dir, r.Root),
		!validSettingsPath(r.Home), !ValidWorkerPath(r.Lifecycle), !validSettingsPath(r.ConfigDir),
		r.GHDir != r.Lifecycle+"/"+WorkerGHDir+"/"+r.Name, r.TmpDir != WorkerTmpDir(r.Name):
		return errors.New("claudecode: invalid worker run")
	}
	return nil
}

// RenderWorkerSettings is the one canonical rendering of the inline worker document for this run.
func RenderWorkerSettings(r WorkerRun) (string, error) {
	if err := r.valid(); err != nil {
		return "", err
	}
	var d workerSettingsDoc
	d.DisableAllHooks = true
	for _, n := range claudeMdNames {
		d.ClaudeMdExcludes = append(d.ClaudeMdExcludes, r.Dir+"/"+n)
	}
	d.Env = map[string]string{"CLAUDE_CODE_DISABLE_AUTO_MEMORY": "1", "CLAUDE_CODE_DISABLE_FILE_CHECKPOINTING": "1"}
	d.DisableClaudeAiConnectors, d.SyncClaudeAiPlugins = !r.AccountExtensions, r.AccountExtensions
	d.DeniedMcpServers = r.mcpServerRules()
	d.Permissions = r.permissions()
	s := &d.Sandbox
	s.Enabled, s.FailIfUnavailable, s.AllowUnsandboxedCommands = true, true, false
	s.ExcludedCommands = []string{}
	s.Filesystem.AllowRead = r.allowRead()
	s.Filesystem.DenyRead = r.denyRead()
	s.Filesystem.AllowWrite = []string{r.TmpDir}
	s.Filesystem.DenyWrite = r.protected()
	s.Network.AllowedDomains = append([]string{}, r.Egress...)
	return encodeCanonical(d)
}

// RenderWorkerUserSettings is the canonical settings.json of the worker's CLAUDE_CONFIG_DIR for this run (Q7 a).
func RenderWorkerUserSettings(r WorkerRun) (string, error) {
	if err := r.valid(); err != nil {
		return "", err
	}
	var d workerUserDoc
	d.DisableAllHooks = true
	d.Env = map[string]string{"CLAUDE_CODE_DISABLE_AUTO_MEMORY": "1", "CLAUDE_CODE_DISABLE_FILE_CHECKPOINTING": "1"}
	d.DisableClaudeAiConnectors, d.SyncClaudeAiPlugins = !r.AccountExtensions, r.AccountExtensions
	d.DeniedMcpServers = r.mcpServerRules()
	d.Permissions = r.permissions()
	d.Sandbox.Enabled, d.Sandbox.FailIfUnavailable = true, true
	d.Sandbox.Filesystem.DenyRead = r.denyRead()
	d.Sandbox.Filesystem.DenyWrite = r.protected()
	return encodeCanonical(d)
}

// workerAllowedTools is the --allowedTools value (3.2): four bare names and Edit and Write scoped to d, never bare.
func workerAllowedTools(d string) string {
	return strings.Join(workerApprovedBare, ",") + ",Edit(/" + d + "/**),Write(/" + d + "/**)"
}

// WorkerArgvConfig is everything the worker argv depends on. There is no prompt field: the prompt travels over stdin.
type WorkerArgvConfig struct {
	UUID         string
	Model        string // empty omits --model (D44 Q3)
	MaxTurns     int    // limits.claude_worker_max_turns, 1..1000
	MaxBudgetUSD string // limits.claude_worker_max_budget_usd, optional
	Transcript   string // the admitted transcript: <ConfigDir>/projects/<N>/<uuid>.jsonl
	Run          WorkerRun
}

// BuildWorkerArgv returns the worker argv after the binary path (3.5), in the one fixed order.
func BuildWorkerArgv(c WorkerArgvConfig) ([]string, error) {
	switch {
	case !ValidUUID(c.UUID):
		return nil, errors.New("claudecode: invalid session uuid")
	case c.Model != "" && !modelPattern.MatchString(c.Model):
		return nil, errors.New("claudecode: invalid model name")
	case c.MaxTurns < 1 || c.MaxTurns > maxTurnsLimit:
		return nil, errors.New("claudecode: max turns out of range")
	case c.MaxBudgetUSD != "" && !budgetPattern.MatchString(c.MaxBudgetUSD):
		return nil, errors.New("claudecode: invalid max budget")
	case !ValidTranscriptPathIn(c.Transcript, c.Run.ConfigDir) || path.Base(c.Transcript) != c.UUID+".jsonl":
		return nil, errors.New("claudecode: the resume path is not the admitted transcript of this session")
	}
	settings, err := RenderWorkerSettings(c.Run)
	if err != nil {
		return nil, err
	}
	argv := []string{"-p", "--resume", c.Transcript, "--output-format", "stream-json", "--verbose"}
	if c.Model != "" {
		argv = append(argv, "--model", c.Model)
	}
	argv = append(argv, "--permission-mode", "dontAsk", "--permission-prompts", "none",
		"--setting-sources", "user", "--strict-mcp-config", "--settings", settings,
		"--tools", strings.Join(workerTools, ","), "--allowedTools", workerAllowedTools(c.Run.Dir),
		"--disallowedTools", "mcp__*", "--max-turns", strconv.Itoa(c.MaxTurns))
	if c.MaxBudgetUSD != "" {
		argv = append(argv, "--max-budget-usd", c.MaxBudgetUSD)
	}
	return argv, nil
}

// CheckArgvWorker is the allow-pattern for the worker argv about to be exec'd (3.5): exactly the BuildWorkerArgv shape for
// the EXPECTED run, nothing else. The resume value is pinned to the worker's config directory, the settings document must be
// the canonical rendering of the expected lists (deny, P, O, egress), and the scoped allow rules must name the admitted d
// byte for byte. Any other flag, value, order, extra argument or positional is refused.
func CheckArgvWorker(argv []string, run WorkerRun) error {
	bad := errors.New("claudecode: argv does not match the pinned worker shape")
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
	if !expect("-p", "--resume") || i >= len(argv) || !ValidTranscriptPathIn(argv[i], run.ConfigDir) {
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
	want, err := RenderWorkerSettings(run)
	if err != nil || argv[i] != want {
		return errors.New("claudecode: --settings is not the pinned worker document")
	}
	i++
	if !expect("--tools", strings.Join(workerTools, ","), "--allowedTools", workerAllowedTools(run.Dir), "--disallowedTools", "mcp__*", "--max-turns") || i >= len(argv) || !turnsPattern.MatchString(argv[i]) {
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
