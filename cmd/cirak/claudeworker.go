package main

// ADR-035 slice S2 (D61): the worker profile configuration. harness.claude.worker_roots, worker_egress and the four
// limits.claude_worker_* keys are validated here for `config check`, `doctor` and the start path alike, and resolved into the
// adapter's worker configuration. Absent worker_roots means no worker profile at all (today's behaviour).

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/claudewire"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
)

// claudeWorkerKeys are the worker keys: used only with harness.claude.mode single_user.
var claudeWorkerKeys = []string{"CIRAK_CLAUDE_WORKER_ROOTS", "CIRAK_CLAUDE_WORKER_EGRESS", "CIRAK_CLAUDE_WORKER_ACCOUNT_EXTENSIONS", "CIRAK_CLAUDE_WORKER_MCP_DENY", "CIRAK_CLAUDE_WORKER_MAX_TURNS",
	"CIRAK_CLAUDE_WORKER_RUN_MAX", "CIRAK_CLAUDE_WORKER_MAX_BUDGET_USD", "CIRAK_CLAUDE_WORKER_MIN_FREE"}

// claudeStateBase is the Cirak state directory of the caller ($XDG_STATE_HOME or ~/.local/state, then cirak). It is in the
// deny list of every Claude run (claudeDenyList).
func claudeStateBase(sys func(string) string, home string) string {
	state := sys("XDG_STATE_HOME")
	if state == "" || !filepath.IsAbs(state) {
		state = filepath.Join(home, ".local/state")
	}
	return filepath.Join(state, "cirak")
}

// claudeOpenCodeLayout is the recorded OpenCode layout of 3.4: the deny_paths entries with an `opencode` path component (init
// writes the installed layout and the V2 defaults there). It is known only when both default data and config directories are
// recorded; otherwise the worker profile is refused (ADR-035 3.4 Refusal).
func claudeOpenCodeLayout(env func(string) string, home string) ([]string, bool) {
	var out []string
	for _, d := range splitList(env("CIRAK_CLAUDE_DENY_PATHS"), string(os.PathListSeparator)) {
		for _, part := range strings.Split(d, "/") {
			if part == "opencode" {
				out = append(out, filepath.Clean(d))
				break
			}
		}
	}
	return out, hasPath(out, filepath.Join(home, ".config/opencode")) && hasPath(out, filepath.Join(home, ".local/share/opencode"))
}

// claudeCommandDirs are the directories of harness.claude.command, as written and as resolved (the installed version's
// directory): part of the persistence targets P.
func claudeCommandDirs(cmd string) []string {
	var out []string
	if cmd == "" || !filepath.IsAbs(cmd) {
		return nil
	}
	out = append(out, filepath.Dir(filepath.Clean(cmd)))
	if real, err := filepath.EvalSymlinks(cmd); err == nil && filepath.Dir(real) != out[0] {
		out = append(out, filepath.Dir(real))
	}
	return out
}

// claudeHolderFamilies are the families of the ADR-035 section 4 holder scan and of the D74 session scan (D93 item 3): the directory of the resolved
// binary (the native installer's versions directory, which holds every installed version) or, for a node install, its package directory below
// node_modules; never a general bin or sbin directory: a resolved binary that sits in one is its own, one-file family. The command path as written is
// a one-file family too, when it differs, because a node shebang puts that path, not the resolved one, in the process's command line. These are not
// the persistence targets (claudeCommandDirs keeps the link's directory protected).
func claudeHolderFamilies(cmd string) []string {
	if cmd == "" || !filepath.IsAbs(cmd) {
		return nil
	}
	written := filepath.Clean(cmd)
	real, err := filepath.EvalSymlinks(written)
	if err != nil {
		real = written
	}
	out := []string{claudeFamilyOf(real)}
	if written != real && out[0] != written {
		out = append(out, written)
	}
	return out
}

// claudeFamilyOf is the family of one resolved binary (claudeHolderFamilies).
func claudeFamilyOf(real string) string {
	if pkg := nodePackageDir(real); pkg != "" {
		return pkg
	}
	dir := filepath.Dir(real)
	if generalBinDir(dir) {
		return real
	}
	return dir
}

// nodePackageDir is the package directory of a file below node_modules (node_modules/<name> or node_modules/@scope/<name>, the last such element),
// "" when the file is not below one.
func nodePackageDir(real string) string {
	parts := strings.Split(real, "/")
	for i := len(parts) - 2; i >= 0; i-- {
		if parts[i] != "node_modules" {
			continue
		}
		j := i + 1
		if strings.HasPrefix(parts[j], "@") {
			j++
		}
		if j < len(parts)-1 {
			return strings.Join(parts[:j+1], "/")
		}
		return ""
	}
	return ""
}

// generalBinDir reports a directory of many programs (a bin or sbin directory): never a holder family.
func generalBinDir(dir string) bool {
	b := filepath.Base(dir)
	return b == "bin" || b == "sbin"
}

// claudeWorkerToolchain are the harness.claude.path entries below the home (the sandbox reads the home only through allowRead):
// a .../bin entry contributes its installation directory.
func claudeWorkerToolchain(env func(string) string, home string) []string {
	var out []string
	for _, d := range splitList(env("CIRAK_CLAUDE_PATH"), string(os.PathListSeparator)) {
		d = filepath.Clean(d)
		if !strings.HasPrefix(d, home+"/") {
			continue
		}
		if filepath.Base(d) == "bin" && filepath.Dir(d) != home {
			d = filepath.Dir(d)
		}
		out = append(out, d)
	}
	return out
}

// claudeWorkLimitKey says k is one of the three worker limits that govern every run with rights "work": the worker's own and a workspace container's (RUN-LIMITS, #2773, D224 (1)).
func claudeWorkLimitKey(k string) bool {
	return k == "CIRAK_CLAUDE_WORKER_MAX_TURNS" || k == "CIRAK_CLAUDE_WORKER_RUN_MAX" || k == "CIRAK_CLAUDE_WORKER_MAX_BUDGET_USD"
}

// containerWorkLimits resolves the limits of a run that works in a workspace's container (RUN-LIMITS, D224 (1)). An own limits.claude_worker_* value is the rule. Without it the
// worker's default (300 turns, 3 h) applies, but never below a host's own limits.claude_max_turns / limits.claude_run_max: an own value is never lowered by an upgrade (a host with 500
// keeps 500). Zero values are "not set"; the budget is empty when not set (the read-only budget then applies).
func containerWorkLimits(ownTurns int, ownRun time.Duration, wTurns int, wRun time.Duration, wBudget string) (turns int, run time.Duration, budget string) {
	turns, run = wTurns, wRun
	if turns <= 0 {
		turns = max(claudecode.WorkerMaxTurnsDefault, ownTurns)
	}
	if run <= 0 {
		run = max(claudecode.WorkerRunMaxDefault, ownRun)
	}
	return turns, run, wBudget
}

// setWorkLimits gives the executor's config the limits of a run that works in a workspace's container (RUN-LIMITS): turns and runMax are the host's own limits.claude_max_turns and run_max (zero: unset).
func setWorkLimits(rc *runner.Config, env func(string) string, turns int, runMax time.Duration) error {
	wTurns, wRun, wBudget, _, err := claudeWorkerLimits(env)
	if err != nil {
		return err
	}
	rc.WorkMaxTurns, rc.WorkRunMax, rc.WorkMaxBudgetUSD = containerWorkLimits(turns, runMax, wTurns, wRun, wBudget)
	return nil
}

// claudeWorkerLimits parses the four worker limits of 3.1 (zero values take the runner's defaults).
func claudeWorkerLimits(env func(string) string) (turns int, runMax time.Duration, budget string, minFree uint64, err error) {
	if v := env("CIRAK_CLAUDE_WORKER_MAX_TURNS"); v != "" {
		n, e := strconv.Atoi(v)
		if e != nil || n < 1 || n > 1000 {
			return 0, 0, "", 0, errors.New("limits.claude_worker_max_turns must be 1..1000")
		}
		turns = n
	}
	if v := env("CIRAK_CLAUDE_WORKER_RUN_MAX"); v != "" {
		d, e := time.ParseDuration(v)
		if e != nil || d < claudecode.WorkerRunMaxFloor || d > claudecode.WorkerRunMaxCeiling {
			return 0, 0, "", 0, errors.New("limits.claude_worker_run_max must be a duration between 1m and 24h")
		}
		runMax = d
	}
	if v := env("CIRAK_CLAUDE_WORKER_MAX_BUDGET_USD"); v != "" {
		if !claudecode.ValidBudget(v) {
			return 0, 0, "", 0, errors.New("limits.claude_worker_max_budget_usd must be a decimal such as 5 or 2.50")
		}
		budget = v
	}
	if v := env("CIRAK_CLAUDE_WORKER_MIN_FREE"); v != "" {
		n, e := strconv.ParseUint(v, 10, 64)
		if e != nil || n == 0 {
			return 0, 0, "", 0, errors.New("limits.claude_worker_min_free must be a positive number of bytes")
		}
		minFree = n
	}
	return turns, runMax, budget, minFree, nil
}

// claudeWorkerConfig resolves the worker profile from the effective configuration, or nil when worker_roots is absent. Every
// refusal of `config check` that the start must also apply is returned as an error here: aclRoots are the canonical
// acl.roots, deny the resolved A1 deny list.
func claudeWorkerConfig(env, sys func(string) string, home string, uid int, aclRoots, deny []string) (*claudewire.WorkerConfig, error) {
	if sys == nil {
		sys = claudeGetenv
	}
	roots := splitList(env("CIRAK_CLAUDE_WORKER_ROOTS"), string(os.PathListSeparator))
	if len(roots) == 0 {
		for _, k := range claudeWorkerKeys[1:] {
			if claudeWorkLimitKey(k) {
				continue // RUN-LIMITS: the three limits of a run that works also govern a workspace's container runs, so they stand without worker_roots
			}
			if env(k) != "" {
				return nil, fmt.Errorf("%s is used only together with harness.claude.worker_roots", k)
			}
		}
		return nil, nil
	}
	if uid == 0 {
		return nil, errors.New("harness.claude.worker_roots is not offered to root")
	}
	var lifecycleRoot string
	for _, r := range roots {
		switch {
		case !claudecode.ValidWorkerPath(r):
			return nil, fmt.Errorf("harness.claude.worker_roots entry %s: worker_path_charset: an absolute clean path of [A-Za-z0-9._/-] only (no space, comma or parenthesis)", r)
		case pathReal(r) != r:
			return nil, fmt.Errorf("harness.claude.worker_roots entry %s must be canonical (an existing directory, no symlink component)", r)
		}
		if _, err := claudecode.WorkerName(r); err != nil {
			return nil, fmt.Errorf("harness.claude.worker_roots entry %s: the last component must be 1 to 8 characters [a-z0-9]", r)
		}
		inACL := false
		for _, a := range aclRoots {
			if isAncestorOrSame(a, r) || (pathReal(a) != "" && isAncestorOrSame(pathReal(a), r)) {
				inACL = true
			}
		}
		if !inACL {
			return nil, fmt.Errorf("harness.claude.worker_roots entry %s is outside every acl.roots root", r)
		}
		for _, d := range deny {
			if isAncestorOrSame(r, d) || isAncestorOrSame(d, r) {
				return nil, fmt.Errorf("harness.claude.worker_roots entry %s overlaps a protected path (%s)", r, d)
			}
		}
		if lifecycleRoot == "" {
			lifecycleRoot = filepath.Dir(r)
		} else if filepath.Dir(r) != lifecycleRoot {
			return nil, errors.New("harness.claude.worker_roots must all be direct children of one lifecycle root")
		}
	}
	lc, err := lifecycle.FromEnv(env, uid)
	if err != nil || !lc.Enabled() {
		return nil, errors.New("harness.claude.worker_roots needs lifecycle.config_file with the parent of the worker roots as a lifecycle root")
	}
	found := false
	for _, r := range lc.Roots {
		if r.Path == lifecycleRoot {
			found = true
		}
	}
	if !found {
		return nil, fmt.Errorf("the parent of the worker roots (%s) is not a lifecycle root", lifecycleRoot)
	}
	egress := splitList(env("CIRAK_CLAUDE_WORKER_EGRESS"), ",")
	opencode, known := claudeOpenCodeLayout(env, home)
	if !known {
		return nil, errors.New("harness.claude.worker_roots needs the recorded OpenCode layout in harness.claude.deny_paths (run `cirak init`): without it the worker deny rules would miss the provider keys")
	}
	turns, runMax, budget, minFree, err := claudeWorkerLimits(env)
	if err != nil {
		return nil, err
	}
	state := claudeStateBase(sys, home)
	account, mcpDeny, err := claudeWorkerExtensions(env)
	if err != nil {
		return nil, err
	}
	wc := &claudewire.WorkerConfig{AccountExtensions: account, MCPDeny: mcpDeny, ExtensionsDir: filepath.Join(state, "claude-worker-extensions"), Roots: roots, Lifecycle: lifecycleRoot, Egress: egress, ConfigBase: filepath.Join(state, "claude-worker"),
		RecordDir: filepath.Join(state, "claude-worker-created"), OpenCode: opencode, CommandDirs: claudeCommandDirs(env("CIRAK_CLAUDE_COMMAND")),
		HolderFamilies: claudeHolderFamilies(env("CIRAK_CLAUDE_COMMAND")),
		Toolchain:      claudeWorkerToolchain(env, home), MaxTurns: turns, RunMax: runMax, MaxBudgetUSD: budget, MinFree: minFree}
	pol := claudeWorkerPolicy(home, deny, wc)
	if err := pol.Check(); err != nil {
		return nil, fmt.Errorf("harness.claude.worker_roots: %v", err)
	}
	// every worker's document must fit one argv element: render it once for each root with an empty listing
	for _, r := range roots {
		run, err := pol.Run(r, r, nil, nil)
		if err == nil {
			_, err = claudecode.RenderWorkerSettings(run)
		}
		if err != nil {
			return nil, fmt.Errorf("harness.claude.worker_roots entry %s: the worker settings cannot be rendered: %v", r, err)
		}
	}
	return wc, nil
}

// pathReal is EvalSymlinks, or "" when the path does not resolve.
func pathReal(p string) string {
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		return ""
	}
	return r
}

// claudeWorkerPolicy is the pure worker policy of a resolved worker configuration (the one the adapter builds from it).
func claudeWorkerPolicy(home string, deny []string, wc *claudewire.WorkerConfig) claudecode.WorkerPolicy {
	return claudecode.WorkerPolicy{AccountExtensions: wc.AccountExtensions, MCPDeny: wc.MCPDeny, Home: home, Deny: deny, Roots: wc.Roots, Lifecycle: wc.Lifecycle, Egress: wc.Egress, ConfigBase: wc.ConfigBase, ExtensionsDir: wc.ExtensionsDir,
		OpenCode: wc.OpenCode, CommandDirs: wc.CommandDirs, Toolchain: wc.Toolchain}
}

// claudeWorkerS4Warning is the #1055 P2 warning of `config check` and `doctor` while harness.claude.worker_roots is set: ADR-035
// says the worker profile does not ship before the S4 probes pass and the worker start checks the seccomp unix-socket helper (3.4
// item 5, whose path S4 takes from the pinned version's layout). Neither exists yet, so the profile is never reported as verified.
// There is deliberately no acknowledgement key: ADR-035 names none.
const claudeWorkerS4Warning = "worker profile: the sandbox helper and the S4 probes are not verified (ADR-035 3.4 item 5 and S4): the worker profile " +
	"does not ship before S4; until then harness.claude.worker_roots is for a supervised trial only, and an unset harness.claude.worker_egress " +
	"means no network for sandboxed commands"

// claudeWorkerEntryProblems lists, names only, the lifecycle root and its credential directory as a worker start does, and returns
// the refusal of each entry whose name cannot be rendered into the deny rules (#1055 P3): every worker start refuses until it is
// renamed, so config check and doctor name it. A listing that fails is left to the start (it refuses with its own reason).
func claudeWorkerEntryProblems(home string, deny []string, wc *claudewire.WorkerConfig) []string {
	if wc == nil {
		return nil
	}
	host := claudewire.OSWorkerHost{}
	lc, err := host.ListNames(wc.Lifecycle)
	if err != nil {
		return nil
	}
	gh, err := host.ListNames(filepath.Join(wc.Lifecycle, claudecode.WorkerGHDir))
	if err != nil {
		return nil
	}
	pol := claudeWorkerPolicy(home, deny, wc)
	var out []string
	for _, r := range wc.Roots {
		_, err := pol.Run(r, r, lc, gh)
		var we *claudecode.WorkerEntryError
		if errors.As(err, &we) && !slices.Contains(out, we.Reason()) {
			out = append(out, we.Reason())
		}
	}
	return out
}

// claudeWorkerExtensions reads harness.claude.worker_account_extensions (D81) and harness.claude.worker_mcp_deny. The deny list is the maintainer's
// display names (at most 32, each 1 to 64 of letters, digits, space and . + _ -, no duplicate); unset takes the D81 noise list.
func claudeWorkerExtensions(env func(string) string) (bool, []string, error) {
	on := false
	switch v := env("CIRAK_CLAUDE_WORKER_ACCOUNT_EXTENSIONS"); v {
	case "", "0", "false":
	case "1", "true":
		on = true
	default:
		return false, nil, errors.New("harness.claude.worker_account_extensions must be true or false")
	}
	deny := splitList(env("CIRAK_CLAUDE_WORKER_MCP_DENY"), ",")
	if env("CIRAK_CLAUDE_WORKER_MCP_DENY") == "" {
		deny = claudecode.DefaultMCPDeny
	}
	if len(deny) > 32 {
		return false, nil, errors.New("harness.claude.worker_mcp_deny lists more than 32 names")
	}
	seen := map[string]bool{}
	for _, n := range deny {
		if n == "" || len(n) > 64 || claudecode.CleanExtensionName(n) != n || strings.TrimSpace(n) != n || seen[strings.ToLower(n)] {
			return false, nil, fmt.Errorf("harness.claude.worker_mcp_deny entry %q is not a connector display name (1 to 64 of letters, digits, space and . + _ -, no duplicate)", claudecode.CleanExtensionName(n))
		}
		seen[strings.ToLower(n)] = true
	}
	return on, append([]string{}, deny...), nil
}
