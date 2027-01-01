package main

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/claudewire"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// ADR-021 wiring, default off. The adapter exists only when CIRAK_CLAUDE_COMMAND is set;
// then every required CIRAK_CLAUDE_* value must be present and valid or the Bridge refuses to
// start (no partial enablement). With none of them set, no Executor is constructed and a
// claudecode: session ID keeps the "not enabled" refusal.
//
//	CIRAK_CLAUDE_COMMAND       absolute path of the root-owned wrapper (required to enable)
//	CIRAK_CLAUDE_SESSIONS      path of the allowlist JSON (mode 0600, ADR-021 section 6)
//	CIRAK_CLAUDE_VERSIONS      exact claude_code_version list, comma separated (no default)
//	CIRAK_CLAUDE_HISTORY_DIR   private directory of the history records
//	CIRAK_CLAUDE_HOME          HOME of the Claude service user (the child's environment)
//	CIRAK_CLAUDE_MODEL         model name
//	CIRAK_CLAUDE_LANG          optional child LANG (default C.UTF-8)
//	CIRAK_CLAUDE_MAX_TURNS     optional, 1..1000 (default 20)
//	CIRAK_CLAUDE_MAX_BUDGET_USD optional decimal
//	CIRAK_CLAUDE_RUN_MAX       optional wall-clock cap per child, a Go duration (default 15m)
//	CIRAK_WRITER_LOCK_DIR      the existing writer lock directory (shared with OpenCode)
//	CIRAK_ALLOWED_ROOTS / CIRAK_ALLOWED_SESSIONS  the existing lists; every claudecode:
//	                            session must be in both the allowlist file and the ACL.
var claudeEnvNames = []string{"CIRAK_CLAUDE_COMMAND", "CIRAK_CLAUDE_SESSIONS", "CIRAK_CLAUDE_VERSIONS", "CIRAK_CLAUDE_HISTORY_DIR",
	"CIRAK_CLAUDE_HOME", "CIRAK_CLAUDE_MODEL", "CIRAK_CLAUDE_MODELS", "CIRAK_CLAUDE_LANG", "CIRAK_CLAUDE_MAX_TURNS", "CIRAK_CLAUDE_MAX_BUDGET_USD", "CIRAK_CLAUDE_RUN_MAX"}

// claudeConfig resolves the environment. It returns (nil, nil) when the adapter is not
// configured, and an error for any partial or invalid configuration.
func claudeConfig(env func(string) string, allowedRoots, allowedSessions []string) (*claudewire.Config, error) {
	if env("CIRAK_CLAUDE_COMMAND") == "" {
		for _, n := range claudeEnvNames[1:] {
			if env(n) != "" {
				return nil, fmt.Errorf("%s is set but CIRAK_CLAUDE_COMMAND is not: the Claude Code adapter is configured completely or not at all", n)
			}
		}
		return nil, nil
	}
	models := splitList(env("CIRAK_CLAUDE_MODELS"), ",")
	cfg := &claudewire.Config{
		Command: env("CIRAK_CLAUDE_COMMAND"), SessionsFile: env("CIRAK_CLAUDE_SESSIONS"), Versions: env("CIRAK_CLAUDE_VERSIONS"),
		HistoryDir: env("CIRAK_CLAUDE_HISTORY_DIR"), LockDir: env("CIRAK_WRITER_LOCK_DIR"), Home: env("CIRAK_CLAUDE_HOME"),
		Lang: env("CIRAK_CLAUDE_LANG"), Model: env("CIRAK_CLAUDE_MODEL"), AllowedModels: models, MaxBudgetUSD: env("CIRAK_CLAUDE_MAX_BUDGET_USD"),
		AllowedRoots: allowedRoots, AllowedSessions: allowedSessions, ServiceUID: uint32(os.Geteuid()), MaxTurns: 20,
	}
	// ADR-030 section 3.1: the first configured entry is the default when the single
	// harness.claude.model is absent. In single_user with no list the model stays empty (the
	// CLI default); S3 never invents a value there.
	if cfg.Model == "" && len(models) > 0 {
		cfg.Model = models[0]
	}
	for name, v := range map[string]string{"CIRAK_CLAUDE_SESSIONS": cfg.SessionsFile, "CIRAK_CLAUDE_VERSIONS": cfg.Versions, "CIRAK_CLAUDE_HISTORY_DIR": cfg.HistoryDir,
		"CIRAK_CLAUDE_HOME": cfg.Home, "CIRAK_WRITER_LOCK_DIR": cfg.LockDir} {
		if v == "" {
			return nil, fmt.Errorf("%s is required when CIRAK_CLAUDE_COMMAND is set", name)
		}
	}
	if cfg.Model == "" {
		return nil, fmt.Errorf("CIRAK_CLAUDE_MODEL or a non-empty CIRAK_CLAUDE_MODELS is required when CIRAK_CLAUDE_COMMAND is set")
	}
	for name, p := range map[string]string{"CIRAK_CLAUDE_COMMAND": cfg.Command, "CIRAK_CLAUDE_SESSIONS": cfg.SessionsFile, "CIRAK_CLAUDE_HISTORY_DIR": cfg.HistoryDir, "CIRAK_CLAUDE_HOME": cfg.Home} {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p {
			return nil, fmt.Errorf("%s must be an absolute clean path", name)
		}
	}
	turns, runMax, err := claudeLimits(env)
	if err != nil {
		return nil, err
	}
	if turns > 0 {
		cfg.MaxTurns = turns
	}
	if runMax > 0 {
		cfg.Runner = runner.Config{RunMax: runMax}
	}
	// ADR-017 A2 S4: the Claude side reads the same operator liveness thresholds. The
	// CIRAK_LIVENESS_* names and the ADR-027 liveness.* file keys resolve to the same
	// value through the effective configuration; the runner caps tool_long_s at RUN_MAX
	// (D32 Q12).
	lc, err := execution.ParseLivenessEnv(env)
	if err != nil {
		return nil, err
	}
	cfg.Runner.NoProgressS, cfg.Runner.ToolLongS = lc.NoProgressS, lc.ToolLongS
	cfg.Runner.LoginEnds = bridgeLogins // LOGIN-ENDED (#2951)
	cfg.Runner.Steps = bridgeSteps      // LIVE-1 (#3001)
	return cfg, nil
}

// claudeLimits validates CIRAK_CLAUDE_MAX_TURNS (1..1000) and CIRAK_CLAUDE_RUN_MAX (1s..24h); zero means "unset".
// It is the one rule of the two-user start path and of the single_user config check.
func claudeLimits(env func(string) string) (turns int, runMax time.Duration, err error) {
	if v := env("CIRAK_CLAUDE_MAX_TURNS"); v != "" {
		n, e := strconv.Atoi(v)
		if e != nil || n < 1 || n > 1000 {
			return 0, 0, fmt.Errorf("CIRAK_CLAUDE_MAX_TURNS must be 1..1000")
		}
		turns = n
	}
	if v := env("CIRAK_CLAUDE_RUN_MAX"); v != "" {
		d, e := time.ParseDuration(v)
		if e != nil || d < time.Second || d > 24*time.Hour {
			return 0, 0, fmt.Errorf("CIRAK_CLAUDE_RUN_MAX must be a duration between 1s and 24h")
		}
		runMax = d
	}
	return turns, runMax, nil
}

// claudeStrayKeys refuses harness.claude.path and deny_paths outside single_user (ADR-021 A1 section 6: "not
// used" there); a silently ignored deny list would be a false assurance. config check and the start path share it.
func claudeStrayKeys(env func(string) string) error {
	for _, n := range append([]string{"CIRAK_CLAUDE_PATH", "CIRAK_CLAUDE_DENY_PATHS"}, claudeWorkerKeys...) {
		if env(n) != "" {
			return fmt.Errorf("%s is used only with harness.claude.mode single_user", n)
		}
	}
	return nil
}

// errClaudeNeedsList is ADR-029 A1: root admission covers OpenCode sessions only. A Claude Code session is
// admitted by the operator list alone (ADR-021 section 6), so an enabled adapter cannot run without acl.sessions.
var errClaudeNeedsList = fmt.Errorf("the Claude Code adapter needs an explicit acl.sessions list with its claudecode: sessions (root admission covers OpenCode sessions only)")

// claudeCallerUID is the uid the single-user rules are applied to; a variable so a test is not tied to the suite's own uid.
var claudeCallerUID = os.Geteuid

// claudeCallerHome is the caller's home directory, injectable for the same reason.
var claudeCallerHome = os.UserHomeDir

// openClaude builds the adapter when it is configured and this process is a writer. A
// read-only ingress takes no writer locks and starts no child, so it never enables the
// adapter (the configuration is still checked for consistency first).
func openClaude(env func(string) string, allowedRoots, allowedSessions []string, readOnly bool) (*claudewire.Harness, error) {
	return openClaudeAt(env, claudeGetenv, allowedRoots, allowedSessions, readOnly, env("CIRAK_CONFIG"))
}

// sys is the source of the XDG variables of the protected set (nil: the process environment, which is what a start
// uses; `config check --from-unit` passes the unit's environment).
// openClaudeAt is openClaude with the config file the daemon loaded (its directory is protected in single_user
// whether the path came from --config, the default discovery or CIRAK_CONFIG).
func openClaudeAt(env, sys func(string) string, allowedRoots, allowedSessions []string, readOnly bool, cfgPath string) (*claudewire.Harness, error) {
	return openClaudeAtFS(env, sys, allowedRoots, allowedSessions, readOnly, cfgPath, nil)
}

// openClaudeAtFS is openClaudeAt with the lstat filesystem of the single-user command check as an argument (nil: the real
// filesystem). A test passes a fake because a temp directory sits under /tmp, which the every-ancestor rule refuses.
func openClaudeAtFS(env, sys func(string) string, allowedRoots, allowedSessions []string, readOnly bool, cfgPath string, cmdFS claudecode.FS) (*claudewire.Harness, error) {
	mode, err := claudeModeOf(env)
	if err != nil {
		return nil, err
	}
	if mode == claudeModeSingleUser {
		// ADR-021 A1: the single-user config is validated with the rules of `config check`; slice S3 then starts the adapter
		// with root admission (the names-only resolution), the caller's own claude binary and real HOME.
		if probs := claudeSingleUserProblems(env, sys, allowedRoots, claudeCallerUID(), claudeCallerHome, cfgPath); len(probs) > 0 {
			return nil, fmt.Errorf("harness.claude (single_user): %s", strings.Join(probs, "; "))
		}
		if readOnly {
			log.Printf("harness.claude mode single_user ignored: read-only ingress starts no child and takes no writer locks")
			return nil, nil
		}
		return openClaudeSingleUser(env, sys, allowedRoots, cfgPath, cmdFS)
	}
	if err := claudeStrayKeys(env); err != nil {
		return nil, fmt.Errorf("harness.claude: %w", err)
	}
	cfg, err := claudeConfig(env, allowedRoots, allowedSessions)
	if err != nil || cfg == nil {
		return nil, err
	}
	if readOnly {
		log.Printf("CIRAK_CLAUDE_COMMAND ignored: read-only ingress starts no child and takes no writer locks")
		return nil, nil
	}
	if len(allowedSessions) == 0 {
		return nil, errClaudeNeedsList
	}
	h, err := claudewire.Open(*cfg)
	if err != nil {
		return nil, err
	}
	log.Printf("Claude Code adapter enabled (%d allowlisted session(s))", len(h.Sessions()))
	return h, nil
}

func splitList(s, sep string) []string {
	var out []string
	for _, p := range strings.Split(s, sep) {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// openClaudeSingleUser starts the adapter in the single-user mode (slice S3). The configuration was validated by
// claudeSingleUserProblems; the runtime (resolved deny list) is built by claudeSingleUserRuntime.
func openClaudeSingleUser(env, sys func(string) string, allowedRoots []string, cfgPath string, cmdFS claudecode.FS) (*claudewire.Harness, error) {
	home, err := claudeCallerHome()
	if err != nil {
		return nil, fmt.Errorf("harness.claude (single_user): %w", err)
	}
	uid := claudeCallerUID()
	rt, err := claudeSingleUserRuntime(env, sys, home, cfgPath, uid)
	if err != nil {
		return nil, fmt.Errorf("harness.claude (single_user): %w", err)
	}
	var roots []string
	for _, r := range allowedRoots {
		real, err := filepath.EvalSymlinks(r)
		if err != nil {
			return nil, fmt.Errorf("harness.claude (single_user): allowed root %s: %w", r, err)
		}
		roots = append(roots, real)
	}
	turns, runMax, err := claudeLimits(env)
	if err != nil {
		return nil, err
	}
	lc, err := execution.ParseLivenessEnv(env)
	if err != nil {
		return nil, err
	}
	histDir, err := claudeHistoryDir(env, home)
	if err != nil {
		return nil, fmt.Errorf("harness.claude (single_user): %w", err)
	}
	if env("CIRAK_WRITER_LOCK_DIR") == "" {
		return nil, errors.New("harness.claude (single_user): writer.lock_dir is required (the adapter takes its session locks there)")
	}
	cfg := claudewire.SingleUserConfig{
		Command: env("CIRAK_CLAUDE_COMMAND"), Versions: env("CIRAK_CLAUDE_VERSIONS"), HistoryDir: histDir,
		LockDir: env("CIRAK_WRITER_LOCK_DIR"), Home: home, Lang: env("CIRAK_CLAUDE_LANG"), Model: env("CIRAK_CLAUDE_MODEL"),
		AllowedModels: splitList(env("CIRAK_CLAUDE_MODELS"), ","), MaxTurns: 20, MaxBudgetUSD: env("CIRAK_CLAUDE_MAX_BUDGET_USD"),
		Deny: rt.Deny, Roots: roots, ServiceUID: uint32(uid), FS: cmdFS, CommandDirs: claudeHolderFamilies(env("CIRAK_CLAUDE_COMMAND")), // D93 item 3: the D74 scan's families
	}
	if turns > 0 {
		cfg.MaxTurns = turns
	}
	if runMax > 0 {
		cfg.Runner = runner.Config{RunMax: runMax}
	}
	cfg.Runner.NoProgressS, cfg.Runner.ToolLongS = lc.NoProgressS, lc.ToolLongS
	cfg.Runner.LoginEnds = bridgeLogins // LOGIN-ENDED (#2951)
	cfg.Runner.Steps = bridgeSteps      // LIVE-1 (#3001)
	if err := setWorkLimits(&cfg.Runner, env, turns, runMax); err != nil {
		return nil, fmt.Errorf("harness.claude (single_user): %w", err)
	}
	cfg.Spawner = claudeSpawnerOverride // WIRE-1a: the workspace router with the docker provider, nil (the host spawner) otherwise
	wc, err := claudeWorkerConfig(env, sys, home, uid, roots, rt.Deny)
	if err != nil {
		return nil, fmt.Errorf("harness.claude (single_user): %w", err)
	}
	cfg.Worker = wc
	h, err := claudewire.OpenSingleUser(cfg)
	if err != nil {
		return nil, err
	}
	log.Printf("Claude Code adapter enabled in single_user mode (sessions admitted by root under %d allowed root(s))", len(roots))
	return h, nil
}

// claudeHistoryDirPath is harness.claude.history_dir or, in single_user when it is unset, the caller's own state directory
// ($XDG_STATE_HOME or ~/.local/state, then cirak/claude-history). It only computes the path: the start creates the directory
// (claudeHistoryDir), `config check`, `doctor` and `init` validate it without creating anything.
func claudeHistoryDirPath(env func(string) string, home string) string {
	if d := env("CIRAK_CLAUDE_HISTORY_DIR"); d != "" {
		return d
	}
	base := env("XDG_STATE_HOME")
	if base == "" || !filepath.IsAbs(base) {
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, "cirak", "claude-history")
}

// claudeHistoryDir is claudeHistoryDirPath created private (0700) when it is the default and absent.
func claudeHistoryDir(env func(string) string, home string) (string, error) {
	d := claudeHistoryDirPath(env, home)
	if env("CIRAK_CLAUDE_HISTORY_DIR") != "" {
		return d, nil
	}
	if err := os.MkdirAll(d, 0o700); err != nil {
		return "", fmt.Errorf("the default history directory %s cannot be created: %w", d, err)
	}
	return d, nil
}

// claudeSpawnerOverride is set by main before the Claude harness is opened when workspace.provider is docker (WIRE-1a, task #1508); nil in every other process and in tests,
// so the harness uses the host spawner as before. Only the single-user mode takes it: the two-user and worker modes never run in a workspace.
var claudeSpawnerOverride runner.Spawner
