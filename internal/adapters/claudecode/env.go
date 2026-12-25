package claudecode

import (
	"errors"
	"path"
	"regexp"
	"strings"
)

// EnvConfig carries the only values the child environment is built from. HOME
// and LANG are those of the Claude service user, supplied by configuration; the
// Bridge's own environment is never consulted (ADR-021 §8.2).
type EnvConfig struct {
	Home string // absolute, clean
	Lang string // e.g. "C.UTF-8"
	Path string // optional; default is a fixed minimal path
	// SingleUser adds the two fixed disable variables of ADR-021 A1 section 2.5 item 5 (auto memory and file
	// checkpointing off) to the child environment, and nothing else.
	SingleUser bool
	// ContainerWork is a run of a workspace's container that may write files and run commands (WS-WRITE, D119). It implies SingleUser and adds the one variable that strips credentials
	// from the environments of the subprocesses the CLI starts (its Bash tool): CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=1 (https://code.claude.com/docs/en/env-vars). That is a layer, not
	// the boundary: a file the run can read is still readable (ADR-038 A9).
	ContainerWork bool
	// Worker adds, for a worker run only (ADR-035 3.4 item 6), the closed list of Bridge-derived entries: the Go caches in d,
	// the short per-worker temp directory, the per-worker GitHub configuration (Q3) and the per-worker CLAUDE_CONFIG_DIR
	// (Q7 a). It implies SingleUser. Nil is every other run, unchanged.
	Worker *WorkerEnv
	// CreateConfigDir is the CLAUDE_CONFIG_DIR of a create bootstrap under a worker root (ADR-035 2.2 "Config root": the
	// session is created where its later worker runs look for it). Empty for every other child.
	CreateConfigDir string
	// CreateAccountExtensions is harness.claude.worker_account_extensions for the create bootstrap of a worker root (review #1317 P2-1): the init check of
	// the create (EXTENSIONS_UNAPPROVED) must see the account's extensions, so that child drops the umbrella exactly as a worker run does. Only with
	// CreateConfigDir; set alone it is refused.
	CreateAccountExtensions bool
}

// WorkerEnv is the worker part of the child environment. Every value is derived by the Bridge from the selected worker
// root, never from the caller.
type WorkerEnv struct {
	Dir       string // d: GOCACHE=<d>/.cache/go-build, GOMODCACHE=<d>/.cache/go-mod
	TmpDir    string // TMPDIR and GOTMPDIR: /tmp/cw-<w>, at most 16 bytes
	GHDir     string // GH_CONFIG_DIR; GIT_CONFIG_GLOBAL is <GHDir>/gitconfig
	ConfigDir string // CLAUDE_CONFIG_DIR
	// AccountExtensions is harness.claude.worker_account_extensions (D81), taken from the run. On, the child does not carry the umbrella
	// CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC: with it the account's synced plugins and claude.ai connectors never loaded (live S4 finding, task
	// #1307), so the opt-in had no effect. The individual documented switches (accountExtensionsEnv) stand in for what it covered, except DISABLE_TELEMETRY: it is left out on purpose,
	// because it also stopped the claude.ai plugin sync (D88, live probe u).
	AccountExtensions bool
}

// WorkerEnvOf is the worker environment of a run.
func WorkerEnvOf(r WorkerRun) *WorkerEnv {
	return &WorkerEnv{Dir: r.Dir, TmpDir: r.TmpDir, GHDir: r.GHDir, ConfigDir: r.ConfigDir, AccountExtensions: r.AccountExtensions}
}

// accountExtensionsEnv is what replaces the umbrella for a worker run with the account opt-in on: only switches that the official pages list by
// name (https://code.claude.com/docs/en/data-usage: DISABLE_ERROR_REPORTING, DISABLE_FEEDBACK_COMMAND, CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY). The
// auto-updater and update switches stay in the common list. DISABLE_TELEMETRY is NOT in it (D88, live probe u on 2.1.333): it alone stopped the
// claude.ai plugin sync, and the other three did not, so telemetry is allowed for these runs because it carries the plugin sync (ADR-035
// DESIGN-QUESTION B, answered). CLAUDE_CODE_DISABLE_FEATURE_FLAGS is not set either. Every other run kind keeps the umbrella and no individual switch.
var accountExtensionsEnv = []string{
	"DISABLE_ERROR_REPORTING=1",
	"DISABLE_FEEDBACK_COMMAND=1",
	"CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY=1",
}

const defaultChildPath = "/usr/local/bin:/usr/bin:/bin"

// DefaultChildPath is the fixed PATH of the child (and of the single-user detection probes of cmd/cirak).
const DefaultChildPath = defaultChildPath

var langPattern = regexp.MustCompile(`^[A-Za-z0-9_.@-]{1,64}$`)

// ScrubEnv builds the child's environment from an explicit allowlist. The parent
// environment is accepted only so that the contract is visible in the signature
// and testable with a poisoned value: no byte of it is copied.
func ScrubEnv(parent []string, c EnvConfig) ([]string, error) {
	_ = parent
	if err := cleanAbs(c.Home); err != nil || strings.ContainsAny(c.Home, "=\n\r") {
		return nil, errors.New("claudecode: invalid child HOME")
	}
	if !langPattern.MatchString(c.Lang) {
		return nil, errors.New("claudecode: invalid child LANG")
	}
	p := c.Path
	if p == "" {
		p = defaultChildPath
	}
	for _, el := range strings.Split(p, ":") {
		if err := cleanAbs(el); err != nil || strings.ContainsAny(el, "=\n\r") {
			return nil, errors.New("claudecode: invalid child PATH")
		}
	}
	out := []string{
		"PATH=" + p,
		"HOME=" + c.Home,
		"LANG=" + c.Lang,
		"TERM=dumb",
	}
	// The Worker half is defence in depth: the CreateConfigDir block above already refuses a create with a worker run (review #1330 P3-3).
	if c.CreateAccountExtensions && (c.CreateConfigDir == "" || c.Worker != nil) {
		return nil, errors.New("claudecode: the account-extensions create environment needs a create config directory and no worker run")
	}
	if (c.Worker != nil && c.Worker.AccountExtensions) || c.CreateAccountExtensions {
		out = append(out, accountExtensionsEnv...)
	} else {
		out = append(out, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
	}
	out = append(out, "DISABLE_AUTOUPDATER=1", "DISABLE_UPDATES=1")
	if c.SingleUser || c.Worker != nil || c.ContainerWork {
		out = append(out, "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1", "CLAUDE_CODE_DISABLE_FILE_CHECKPOINTING=1")
	}
	if c.ContainerWork {
		out = append(out, "CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=1")
	}
	if c.CreateConfigDir != "" {
		if c.Worker != nil || !validSettingsPath(c.CreateConfigDir) || strings.ContainsAny(c.CreateConfigDir, "=:") {
			return nil, errors.New("claudecode: invalid create config directory")
		}
		out = append(out, "CLAUDE_CONFIG_DIR="+c.CreateConfigDir)
	}
	if w := c.Worker; w != nil {
		for _, p := range []string{w.Dir, w.TmpDir, w.GHDir, w.ConfigDir} {
			if !validSettingsPath(p) || strings.ContainsAny(p, "=:") {
				return nil, errors.New("claudecode: invalid worker environment path")
			}
		}
		if len(w.TmpDir) > maxWorkerTmpLen || !strings.HasPrefix(w.TmpDir, workerTmpPrefix) {
			return nil, errors.New("claudecode: the worker TMPDIR must be /tmp/cw-<w>, at most 16 bytes")
		}
		out = append(out,
			"GOCACHE="+w.Dir+"/.cache/go-build",
			"GOMODCACHE="+w.Dir+"/.cache/go-mod",
			"TMPDIR="+w.TmpDir,
			"GOTMPDIR="+w.TmpDir,
			"GH_CONFIG_DIR="+w.GHDir,
			"GIT_CONFIG_GLOBAL="+w.GHDir+"/gitconfig",
			"CLAUDE_CONFIG_DIR="+w.ConfigDir)
	}
	return out, nil
}

func cleanAbs(p string) error {
	if p == "" || !path.IsAbs(p) || path.Clean(p) != p || strings.ContainsRune(p, 0) {
		return errors.New("not an absolute clean path")
	}
	return nil
}
