package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/console"
	"github.com/nevzatcirak/cirak/internal/console/loginsettings"
	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/ocdata"
	"github.com/nevzatcirak/cirak/internal/security"
	"github.com/nevzatcirak/cirak/internal/version"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// `cirak config check` (ADR-027 section 1.5): the static validation an operator runs before restarting the
// service and in CI. It starts no listener, opens no socket, makes no network call, takes no lock and writes
// nothing. It resolves the configuration exactly as the daemon does (loadEffective), then calls the daemon's
// own validators on the result; it does not copy a rule.
//
// Output is value-free: it names keys, files and variables, never a value; a secret is reported only as set
// or unset. Exit 0 clean, 1 warnings or unverified items, 2 refused.

const configCheckUsage = `usage: cirak config check [--config path] [--listen addr] [--read-only] [--token-file path] [--print-effective]
                         [--from-unit name | --env-file path] [--daemon-socket path]

Validates the configuration that a start would use (flag, environment, config file, default), with no listener
and no network. Exit 0 clean, 1 warnings or unverified items, 2 refused. --print-effective lists every key with
its source; a secret reference is shown only as set or unset. --from-unit reads the environment of a systemd unit
(systemctl show, then its EnvironmentFile= files; run as root or as a user that can read them) instead of your
shell; --env-file reads one environment file the same way. --daemon-socket (the one exception to "no network") opens that Docker
daemon socket with the workspace provider's own checks, asks only its API range (GET /version) and says whether it includes
the version Cirak speaks (Docker 25 or newer).

`

type report struct {
	out      io.Writer
	refused  int
	warnings int
	// chain collects the private path chain issues of every warning and refusal (ADR-032 S1), for `doctor --fix`.
	chain []security.ChainIssue
	// data collects the OpenCode data findings `doctor --fix` can fix (task #1090).
	data []ocdata.Fix
	// fixes are the fix blocks printed so far (task #1310, D85 item 3); svcUser names the service user in them ("" when unknown); modeDirs are the
	// worker directories whose only problem is their mode, the one thing `doctor --fix` changes there.
	fixes    []fixBlock
	svcUser  string
	modeDirs []string
}

// collect keeps the chain issues carried by an error argument of a warning or a refusal.
func (r *report) collect(a []any) {
	for _, v := range a {
		if err, ok := v.(error); ok {
			var ce *security.ChainError
			if errors.As(err, &ce) {
				r.chain = append(r.chain, ce.Issues...)
			}
		}
	}
}

func (r *report) ok(format string, a ...any) {
	fmt.Fprintf(r.out, "ok       %s\n", fmt.Sprintf(format, a...))
}
func (r *report) warn(format string, a ...any) {
	r.warnings++
	r.collect(a)
	fmt.Fprintf(r.out, "warning  %s\n", fmt.Sprintf(format, a...))
}
func (r *report) unverified(format string, a ...any) {
	r.warnings++
	fmt.Fprintf(r.out, "UNVERIFIED %s\n", fmt.Sprintf(format, a...))
}
func (r *report) refuse(format string, a ...any) {
	r.refused++
	r.collect(a)
	fmt.Fprintf(r.out, "REFUSED  %s\n", fmt.Sprintf(format, a...))
}

func (r *report) code() int {
	switch {
	case r.refused > 0:
		return 2
	case r.warnings > 0:
		return 1
	}
	return 0
}

// runConfig is the "config" subcommand with the real process: the production unit reader and file reader.
func runConfig(args []string, getenv func(string) string, environ []string, uid int, stdout, stderr io.Writer) int {
	return runConfigDeps(args, doctorDeps{
		getenv: getenv, environ: environ, uid: uid, now: time.Now, stdout: stdout, stderr: stderr,
		showUnit: prodShowUnit, readFile: osReadEnvFile, stageDir: prodStageDir, random: rand.Reader,
	})
}

// runConfigDeps is runConfig with every side effect injected: tests use temp files and fakes only.
func runConfigDeps(args []string, d doctorDeps) int {
	if len(args) > 0 {
		switch args[0] {
		case "check":
			return runConfigCheck(args[1:], d)
		case "import":
			return runConfigImport(args[1:], d)
		case "overlay-guard":
			return runOverlayGuard(args[1:], d)
		}
	}
	fmt.Fprint(d.stderr, configCheckUsage+configImportUsage)
	return 2
}

func runConfigCheck(args []string, d doctorDeps) int {
	fs, flags := newFlagSet("cirak config check", io.Discard)
	printEffective := fs.Bool("print-effective", false, "list every key with its source")
	fromUnit := fs.String("from-unit", "", "read the environment of this systemd unit instead of the shell")
	envFile := fs.String("env-file", "", "read this environment file instead of the shell")
	daemonSocket := fs.String("daemon-socket", "", "also read the Docker daemon's API range over this socket")
	fs.Usage = func() { fmt.Fprint(d.stderr, configCheckUsage) }
	// The check takes the daemon's flags, so it resolves what a start with the same arguments would.
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprint(d.stderr, configCheckUsage)
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *fromUnit != "" && *envFile != "" {
		fmt.Fprintln(d.stderr, "config check: --from-unit and --env-file are exclusive")
		return 2
	}
	if *daemonSocket != "" && (!filepath.IsAbs(*daemonSocket) || filepath.Clean(*daemonSocket) != *daemonSocket) {
		fmt.Fprintln(d.stderr, "config check: --daemon-socket needs a clean absolute path")
		return 2
	}
	rep := &report{out: d.stdout}
	src, ok := d.selectSource(rep, *fromUnit, *envFile)
	if ok && src.unit != nil && src.unit.err != nil {
		rep.refuse("unit %s: %v", *fromUnit, src.unit.err) // never a clean result for an account that was not resolved
		ok = false
	}
	if ok {
		checkConfigurationHome(rep, *flags, src.getenv, src.environ, serviceUIDOf(src, d.uid), *printEffective, src.home, src.fromSrc, src.unit)
		if *daemonSocket != "" {
			checkDaemonRange(rep, d.daemonRange, *daemonSocket, serviceUIDOf(src, d.uid))
		}
	}
	switch rep.code() {
	case 0:
		fmt.Fprintln(d.stdout, "result: clean")
	case 1:
		fmt.Fprintln(d.stdout, "result: warnings (exit 1)")
	default:
		fmt.Fprintln(d.stdout, "result: refused (exit 2)")
	}
	return rep.code()
}

func checkConfiguration(rep *report, f serveFlags, getenv func(string) string, environ []string, uid int, printEffective bool) {
	checkConfigurationFull(rep, f, getenv, environ, uid, printEffective)
}

// checkConfigurationFull is checkConfiguration that also returns the effective environment and the loaded
// configuration (nil when the configuration was refused), so `cirak doctor` can add its own checks to the same view.
func checkConfigurationFull(rep *report, f serveFlags, getenv func(string) string, environ []string, uid int, printEffective bool) (func(string) string, *loaded) {
	return checkConfigurationHome(rep, f, getenv, environ, uid, printEffective, processHome, false, nil)
}

// checkConfigurationHome is checkConfigurationFull with the home directory of the per-user discovery and whether
// the environment is a unit or a file (fromSrc), which changes only the wording of an unresolvable credential.
func checkConfigurationHome(rep *report, f serveFlags, getenv func(string) string, environ []string, uid int, printEffective bool, home func() (string, error), fromSrc bool, unit *unitContext) (func(string) string, *loaded) {
	env0, legacy, err := cirakEnv(getenv, legacyPhaseFor(version.Version()))
	if err != nil {
		rep.refuse("environment: %v", err)
		return nil, nil
	}
	for _, w := range legacy {
		rep.warn("%s", w)
	}
	ld, err := loadEffective(f, env0, uint32(uid), home)
	if err != nil {
		rep.refuse("%v", err)
		return nil, nil
	}
	fmt.Fprintln(rep.out, ld.describePath())
	for _, l := range ld.skipLines() {
		fmt.Fprintln(rep.out, l)
	}
	for _, w := range ld.warnings {
		rep.warn("%s", w)
	}
	for _, v := range ld.floorViolations(home) { // SETTINGS-S1, D200 (8): the same function the start asks
		rep.refuse("config floor (D200 (8)): %s", v)
	}
	env := ld.res.Get
	if checkNode(rep, env, home) { // ADR-042 A2 N0: the node role has its own check and none of the main form's
		if printEffective {
			fmt.Fprintln(rep.out, "effective settings (key, source, value; a secret reference is set or unset):")
			for _, e := range ld.res.Describe() {
				fmt.Fprintf(rep.out, "  %-40s %-12s %s\n", e.Key, e.Source, e.Value)
			}
		}
		return env, ld
	}
	now := nowFunc()

	// The token. A source this process cannot see (a credential outside systemd, or a value in the unit's
	// EnvironmentFile=) is UNVERIFIED, never PASS.
	token, tokenKnown := "", false
	switch {
	case authModeOf(env) == security.ModeOAuth: // ADR-039 S5: no static token to find, read or time (a leftover one is named by checkOAuthAuth, unread)
		rep.ok("token: not used (auth.mode=oauth has no static token)")
	case unresolved(ld, "token.credential"):
		if fromSrc {
			rep.unverified("token: the unit delivers it as a systemd credential; `systemctl show` does not expose $CREDENTIALS_DIRECTORY, so this command cannot resolve it and never reads /run/credentials (check the token file the credential is loaded from)")
		} else {
			rep.unverified("token: it is a systemd credential and CREDENTIALS_DIRECTORY is not set here; run the check under the unit, or use --from-unit (which still cannot resolve a credential)")
		}
	case env("CIRAK_TOKEN") == "" && env("CIRAK_TOKEN_FILE") == "":
		rep.unverified("token: no token source is visible to this process (a token in the unit's EnvironmentFile= or a credential cannot be seen here)")
	default:
		var t string
		var err error
		if unit != nil {
			t, err = readSecretUnit(env, "CIRAK_TOKEN", unit)
		} else {
			t, err = readSecret(env, "CIRAK_TOKEN")
		}
		switch {
		case errors.Is(err, errManagedCredential):
			rep.unverified("token: %v", err)
		case err != nil:
			rep.refuse("%v", err)
		default:
			token, tokenKnown = t, true
		}
	}
	var cfg ingress
	if tokenKnown {
		cfg, err = ingressWithToken(env, token, now)
	} else {
		cfg, err = readIngressAt(env, now)
	}
	if err != nil {
		rep.refuse("ingress: %v", err)
	} else {
		rep.ok("ingress settings (listen, mode, token lifetime)")
		if tokenKnown {
			rep.ok("token source readable, private and long enough%s", secretVia(env, "CIRAK_TOKEN", unit))
		}
		for _, w := range cfg.warnings {
			rep.warn("%s", w)
		}
	}

	checkOAuthAuth(rep, env, uid) // ADR-039 S5: nothing in bearer mode
	checkOpenCode(rep, ld, env, unit)
	roots, sessions := checkACL(rep, env, uid, unit)
	checkWriter(rep, env, sessions, cfg.readOnly, uid)
	checkClaude(rep, env, getenv, roots, sessions, cfg.readOnly, uid, home, ld.path)
	checkLifecycle(rep, env, uid)
	checkWorkspace(rep, env, uid)
	checkProjects(rep, env, cfg.readOnly)
	checkPublishConfig(rep, env, uid, cfg.readOnly)
	checkProjectsRoot(rep, env, roots)
	checkDashboard(rep, env, uid)
	checkConsoleCodeLink(rep, env)
	checkConsoleLogin(rep, env, uid)
	checkMachines(rep, env, uid)
	checkSocketsDistinct(rep, env) // FIX-2308
	checkAgentWorkspaces(rep, env, uid)
	checkConsolePaths(rep, env, uid)
	checkExtensionsSocketOwner(rep, env, uid, extensionsProcNet)
	checkProfiles(rep, env, uid, extensionsProcNet, time.Now())
	checkWorkersSocketOwner(rep, env, uid, extensionsProcNet)
	checkWorkspacesSocket(rep, env, uid, extensionsProcNet)
	checkDoctorAcknowledge(rep, env)
	checkPermission(rep, env)
	checkLiveness(rep, env)
	checkUnknownNames(rep, environ)

	if printEffective {
		fmt.Fprintln(rep.out, "effective settings (key, source, value; a secret reference is set or unset):")
		for _, e := range ld.res.Describe() {
			fmt.Fprintf(rep.out, "  %-40s %-12s %s\n", e.Key, e.Source, e.Value)
		}
	}
	return env, ld
}

func unresolved(ld *loaded, key string) bool {
	for _, u := range ld.res.Unresolved {
		if u == key {
			return true
		}
	}
	return false
}

func checkOpenCode(rep *report, ld *loaded, env func(string) string, unit *unitContext) {
	password := ""
	switch {
	case unresolved(ld, "harness.opencode.password_credential"):
		rep.unverified("harness.opencode.password_credential: a systemd credential and CREDENTIALS_DIRECTORY is not set here")
	case env("OPENCODE_SERVER_PASSWORD") != "" || env("OPENCODE_SERVER_PASSWORD_FILE") != "":
		var p string
		var err error
		if unit != nil {
			p, err = readSecretUnit(env, "OPENCODE_SERVER_PASSWORD", unit)
		} else {
			p, err = readSecret(env, "OPENCODE_SERVER_PASSWORD")
		}
		switch {
		case errors.Is(err, errManagedCredential):
			rep.unverified("harness.opencode.password: %v", err)
		case err != nil:
			rep.refuse("%v", err)
			return
		default:
			password = p
		}
	}
	base := env("OPENCODE_URL")
	if base == "" {
		base = "http://127.0.0.1:4096"
	}
	// The URL is not printed: it may carry userinfo.
	if _, err := opencode.New(base, env("OPENCODE_SERVER_USERNAME"), password); err != nil {
		rep.refuse("harness.opencode.url is not a valid OpenCode base URL")
		return
	}
	rep.ok("harness.opencode (url and credentials shape)")
	checkOpenCodeRouting(rep, env)
}

// checkOpenCodeRouting validates the S1 selection lists when they are present. An absent list keeps the
// existing H6/today configuration working; S2 is where an absent list becomes unusable for selection.
func checkOpenCodeRouting(rep *report, env func(string) string) {
	models := splitList(env("CIRAK_OPENCODE_MODELS"), ",")
	if len(models) > 0 {
		if err := config.ValidateOpenCodeModels(models); err != nil {
			rep.refuse("harness.opencode.models: %v", err)
		} else {
			rep.ok("harness.opencode.models (%d exact model(s))", len(models))
		}
	}
	agents := splitList(env("CIRAK_OPENCODE_AGENTS"), ",")
	if len(agents) > 0 {
		if err := config.ValidateOpenCodeAgents(agents); err != nil {
			rep.refuse("harness.opencode.agents: %v", err)
		} else {
			rep.ok("harness.opencode.agents (%d exact primary agent(s))", len(agents))
		}
	}
	perms, err := config.ParseAgentPermissions(env("CIRAK_OPENCODE_AGENT_PERMISSIONS"))
	if err != nil {
		rep.refuse("harness.opencode.agent_permissions: %v", err)
		return
	}
	for _, a := range config.WarnAgentPermissions(perms) {
		rep.warn("harness.opencode.agent_permissions: agent %s records edit/bash other than ask/deny (ADR-030 §3.1)", a)
	}
}

// rootOwner is fileOwner; a variable so a test can present a root owned by somebody else.
var rootOwner = fileOwner

// checkACL validates the allowlist with the daemon's own policy constructor and adds the root rules of
// section 1.5: owned by root or the service user, and readable and traversable by it.
func checkACL(rep *report, env func(string) string, uid int, unit *unitContext) (roots, sessions []string) {
	roots = splitList(env("CIRAK_ALLOWED_ROOTS"), string(os.PathListSeparator))
	sessions = splitList(env("CIRAK_ALLOWED_SESSIONS"), ",")
	bad := false
	for _, id := range sessions {
		if err := config.ValidACLSession(id); err != nil {
			rep.refuse("acl.sessions: %v", err)
			bad = true
		}
	}
	policy, err := newPolicy(env)
	if err != nil {
		rep.refuse("acl: %v", err)
		return roots, sessions
	}
	for _, r := range policy.Roots {
		info, err := os.Stat(r)
		if err != nil {
			rep.refuse("acl.roots: %s: %v", r, unwrapErr(err))
			bad = true
			continue
		}
		owner, ok := rootOwner(info)
		if !ok || (owner != 0 && owner != uint32(uid)) {
			rep.refuse("acl.roots: %s must be owned by root or the service user", r)
			bad = true
		}
		if access, _ := accessAs(unit, r, false, canReadExec); !access {
			rep.refuse("acl.roots: %s is not readable and traversable by the service user", r)
			bad = true
		}
	}
	if !bad {
		// ADR-029 A1: the check names the rule that admits sessions; it never prints a path or a session ID.
		admission := fmt.Sprintf("acl list (%d session(s))", len(policy.Sessions))
		if policy.RootAdmission() {
			admission = "root (no acl.sessions: a session is admitted by its live directory under an allowed root)"
		}
		rep.ok("acl (%d root(s); admission: %s; roots owned by root or the service user and readable)", len(policy.Roots), admission)
	}
	return roots, sessions
}

func checkWriter(rep *report, env func(string) string, sessions []string, readOnly bool, uid int) {
	dir := env("CIRAK_WRITER_LOCK_DIR")
	// A writer needs the lock directory when it holds locks: today's list takes them at start, root admission
	// (no list) takes each session's lock when it first mutates it (ADR-029 A1).
	if !readOnly && (len(sessions) > 0 || env("CIRAK_ALLOWED_SESSIONS") == "") && dir == "" {
		rep.refuse("writer.lock_dir is required for a writer (set server.read_only for a reader)")
		return
	}
	if dir != "" {
		switch exists, err := privateDir(dir, uid); {
		case err != nil:
			rep.refuse("writer.lock_dir: %v", err)
		case !exists:
			rep.warn("writer.lock_dir %s does not exist yet (a service needs StateDirectory= or an existing 0700 directory)", dir)
		default:
			rep.ok("writer.lock_dir is a private directory")
		}
	}
	if sock := env("CIRAK_ADMIN_SOCKET"); sock != "" {
		if _, err := os.Stat(filepath.Dir(sock)); err != nil {
			rep.warn("writer.admin_socket: the directory %s does not exist yet", filepath.Dir(sock))
		} else {
			rep.ok("writer.admin_socket directory exists")
		}
	}
}

func checkClaude(rep *report, env, sys func(string) string, roots, sessions []string, readOnly bool, uid int, home func() (string, error), cfgPath string) {
	// The model list is operator-supplied and independent of the adapter: an invalid list or a model
	// outside it is refused even when the adapter is off (ADR-030 section 3.1/7, C #726 P3-4); it runs for
	// every mode, single_user included.
	checkClaudeModels(rep, env)
	mode, err := claudeModeOf(env)
	if err != nil {
		rep.refuse("%v", err)
		return
	}
	uid = claudeEffectiveUID(uid)
	if mode == claudeModeSingleUser {
		checkClaudeSingleUser(rep, env, sys, roots, uid, home, cfgPath)
		return
	}
	// ADR-021 A1 section 6: path and deny_paths are "not used" in two_user; a silently ignored deny list would be a
	// false assurance, so it is refused.
	if err := claudeStrayKeys(env); err != nil {
		rep.refuse("harness.claude: %v", err)
		return
	}
	cfg, err := claudeConfig(env, roots, sessions)
	if err != nil {
		rep.refuse("harness.claude: %v", err)
		return
	}
	if cfg == nil {
		rep.ok("harness.claude is off")
		return
	}
	if !readOnly && len(sessions) == 0 {
		rep.refuse("harness.claude: %v", errClaudeNeedsList)
		return
	}
	if _, err := claudecode.ParseVersions(cfg.Versions); err != nil {
		rep.refuse("harness.claude.versions: %v", err)
		return
	}
	info, err := os.Lstat(cfg.SessionsFile)
	switch {
	case err != nil:
		rep.refuse("harness.claude.sessions_file: %v", unwrapErr(err))
		return
	case !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0:
		rep.refuse("harness.claude.sessions_file must be a private regular file (mode 0600)")
		return
	}
	rep.ok("harness.claude (command, versions, sessions file)")
}

func checkClaudeModels(rep *report, env func(string) string) {
	models := splitList(env("CIRAK_CLAUDE_MODELS"), ",")
	if len(models) == 0 {
		return
	}
	if err := config.ValidateClaudeModels(models); err != nil {
		rep.refuse("harness.claude.models: %v", err)
		return
	}
	if model := env("CIRAK_CLAUDE_MODEL"); model != "" && !contains(models, model) {
		rep.refuse("harness.claude.model must be one of harness.claude.models")
		return
	}
	rep.ok("harness.claude.models (%d exact model(s))", len(models))
}

func checkLifecycle(rep *report, env func(string) string, uid int) {
	cfg, _, err := lifecycleConfig(env, uid)
	if err != nil {
		rep.refuse("lifecycle: %v", err)
		return
	}
	if cfg == nil {
		rep.ok("lifecycle is off")
		return
	}
	paths := make([]string, 0, len(cfg.Roots))
	for _, r := range cfg.Roots {
		paths = append(paths, r.Path)
	}
	if _, err := security.NewLifecycleRoots(paths); err != nil {
		rep.refuse("lifecycle roots: %v", err)
		return
	}
	rep.ok("lifecycle (%d root(s))", len(cfg.Roots))
}

// checkConsoleLogin is LOGIN-L1's check of console.login and console.login_providers the way the gate's start does it: the mode, the one provider, and the client secret file read under the gate
// secret's rules. Unset or `proxy` is silent: the forward-auth path alone is today's behaviour.
func checkConsoleLogin(rep *report, env func(string) string, uid int) {
	c := console.Config{Login: env(console.EnvLogin), LoginStateFile: env(console.EnvLoginStateFile), LoginSettingsFile: env(console.EnvLoginSettingsFile)}
	if err := config.ValidateConsoleLoginMode(c.Login); err != nil {
		rep.refuse("console.login: %v", err)
		return
	}
	if env(console.EnvPasswordDir) != "" && (c.Login == "both" || c.Login == "oidc" || env(console.EnvLoginProviders) != "" || c.LoginSettingsFile != "") { // FIRST-LOGIN (D188): never on a console that already has a provider
		rep.refuse("console.password_dir is the sign-in for a console that has no identity provider: it cannot be set beside console.login_providers or console.login=both or oidc")
		return
	}
	if raw := env(console.EnvLoginProviders); raw != "" {
		ps, err := config.ParseConsoleLoginProviders(raw)
		if err != nil {
			rep.refuse("console.login_providers: %v", err)
			return
		}
		c.Providers, c.ProvidersFromKey = ps, true
	}
	if c.LoginSettingsFile != "" { // LOGIN-L2b-3: the other source; one at a time, whatever console.login is
		if !filepath.IsAbs(c.LoginSettingsFile) || filepath.Clean(c.LoginSettingsFile) != c.LoginSettingsFile {
			rep.refuse("console.login_settings_file must be an absolute, clean path")
			return
		}
		p, present, err := loginsettings.Read(c.LoginSettingsFile)
		if present && c.ProvidersFromKey {
			rep.refuse("%s", loginsettings.TwoSourcesMessage)
			return
		}
		if err != nil {
			rep.refuse("console.login_settings_file: %v (it is not a settings file this version wrote, or it is a link or not private: remove it and enter the settings again on the Sign-in page)", err)
			return
		}
		if present {
			c.Providers = []config.ConsoleLoginProvider{p}
		}
	}
	if c.Login != "both" && c.Login != "oidc" {
		return
	}
	firstSetup := c.Login == "both" && c.LoginSettingsFile != "" && !c.ProvidersFromKey && len(c.Providers) == 0
	if len(c.Providers) != 1 && !firstSetup {
		rep.refuse("console.login=%s needs exactly one provider in console.login_providers (or the settings file console.login_settings_file, written from the Sign-in page)", c.Login)
		return
	}
	if c.LoginStateFile == "" || !filepath.IsAbs(c.LoginStateFile) || filepath.Clean(c.LoginStateFile) != c.LoginStateFile {
		rep.refuse("console.login=%s needs console.login_state_file, an absolute clean path: the provider is on only after a test, and the state is kept there", c.Login)
		return
	}
	if err := console.CheckWayIn(c, uint32(uid)); err != nil { // LOGIN-L2: the last way in
		rep.refuse("%v", err)
		return
	}
	allow := env(console.EnvLoginAllowPrivateIssuer) == "1" || env(console.EnvLoginAllowPrivateIssuer) == "true"
	if allow && !c.ProvidersFromKey {
		rep.warn("console.login_allow_private_issuer is ignored: the provider is the one entered in the console, which must be at a public address")
	}
	if firstSetup {
		rep.ok("console login through an OIDC provider: no settings yet (the forward-auth path is the way in; enter the issuer, the client ID and the client secret on the Sign-in page)")
		return
	}
	if refuse, msg := issuerAddressProblem(c.Providers[0].Issuer, allow && c.ProvidersFromKey, lookupProviderHost); msg != "" {
		if refuse {
			rep.refuse("%s", msg)
			return
		}
		rep.warn("%s", msg)
	}
	if _, err := console.ReadClientSecret(c.Providers[0].ClientSecretFile, uint32(uid)); err != nil {
		rep.refuse("console login provider: %v", err)
		return
	}
	rep.ok("console login through an OIDC provider (the client secret file is private, the issuer and the identities are valid; the way in is left)")
}

// checkConsoleCodeLink validates the S5 deep-link keys the way the start does (ADR-031 S5): both or neither, https only, the
// host in console.code_hosts. Unset is silent: the link is an optional convenience of the console.
func checkConsoleCodeLink(rep *report, env func(string) string) {
	c, err := console.CodeLinkFromEnv(env)
	if err != nil {
		rep.refuse("console.code_url / console.code_hosts: %v", err)
		return
	}
	if c.Enabled() {
		rep.ok("console deep link (code-server host in console.code_hosts)")
	}
}

func checkDashboard(rep *report, env func(string) string, uid int) {
	c, err := dashboard.ConfigFromEnv(env)
	if err != nil {
		rep.refuse("dashboard: %v", err)
		return
	}
	if _, err := dashboard.RedactorFromEnv(env); err != nil {
		rep.refuse("dashboard.redact_extra: %v", err)
		return
	}
	if c.Socket != "" {
		switch exists, err := privateDir(filepath.Dir(c.Socket), uid); {
		case err != nil:
			rep.refuse("dashboard.socket directory: %v", err)
			return
		case !exists:
			rep.warn("dashboard.socket: the directory %s does not exist yet", filepath.Dir(c.Socket))
			return
		}
	}
	rep.ok("dashboard settings")
}

func checkPermission(rep *report, env func(string) string) {
	if _, err := permissionRelayMode(env); err != nil {
		rep.refuse("permission.relay: %v", err)
		return
	}
	if _, err := permissionIncarnationMode(env); err != nil {
		rep.refuse("permission.incarnation: %v", err)
		return
	}
	rep.ok("permission relay and incarnation")
}

// checkUnknownNames warns, by name only, about variables of either prefix (the CIRAK_ one and its legacy twin) that the daemon does not know.
// checkLiveness reuses the start path's validator (ADR-017 A2 S3, A2.6): the CIRAK_* names and the
// ADR-027 liveness.* keys resolve to the same value, and an out-of-range value a start would refuse is
// refused here too.
func checkLiveness(rep *report, env func(string) string) {
	if _, err := execution.ParseLivenessEnv(env); err != nil {
		rep.refuse("liveness: %v", err)
		return
	}
	rep.ok("liveness thresholds (no_progress_s, tool_long_s)")
}

func checkUnknownNames(rep *report, environ []string) {
	for _, n := range unknownEnvNames(environ) {
		rep.warn("unknown environment name %s is not read by the daemon", n)
	}
}

// hasLegacyTwin reports whether a CIRAK_ name has a legacy twin (the old prefix): only the names of ADR-026 section 2.2 do.
func hasLegacyTwin(suffix string) bool {
	for _, s := range envSuffixes {
		if s == suffix {
			return true
		}
	}
	return false
}

// unknownEnvNames lists, sorted, the variables of either prefix that the daemon does not know. Names only.
func unknownEnvNames(environ []string) []string {
	known := config.KnownEnvNames()
	var unknown []string
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		var canonical string
		switch {
		case strings.HasPrefix(name, envPrefix):
			canonical = name
		case strings.HasPrefix(name, legacyPrefix):
			canonical = envPrefix + strings.TrimPrefix(name, legacyPrefix)
			if !hasLegacyTwin(strings.TrimPrefix(name, legacyPrefix)) { // new under ADR-026's prefix (the dashboard label, the liveness thresholds): no legacy twin, so the daemon ignores it (#550 P3-2)
				unknown = append(unknown, name)
				continue
			}
		default:
			continue
		}
		if !known[canonical] {
			unknown = append(unknown, name)
		}
	}
	sort.Strings(unknown)
	return unknown
}

// privateDir checks an existing directory is owned by the service user with mode 0700. A missing directory is
// not an error here (exists false): a service may create it at start.
// privateDir checks the private path chain of a directory (ADR-032 S1): every component from the root down must be owned by uid or
// root and not group- or other-writable (a sticky root-owned /tmp is exempt), and the leaf must be owned by uid with mode 0700. The
// error is a *security.ChainError naming every offending component and, when one is fixable, `cirak doctor --fix`. An unclean absolute
// path is checked in its clean form; only a relative path keeps the leaf-only check (the config validator refuses one before this).
func privateDir(path string, uid int) (bool, error) {
	// an unclean absolute path is refused (R950-FIX-3, A #966 finding 1): the start opens the string it checks and refuses an unclean one, so the
	// diagnostics never report on a cleaned form the start would not open
	if filepath.IsAbs(path) && filepath.Clean(path) != path {
		return true, fmt.Errorf("%s must be an absolute, clean path", path)
	}
	if filepath.IsAbs(path) {
		issues, exists, err := security.CheckPrivateChain(path, uid, chainOptions(true))
		if err == nil {
			if len(issues) > 0 {
				return true, &security.ChainError{Issues: issues}
			}
			return exists, nil
		}
	}
	return leafPrivateDir(path, uid)
}

// chainOptions presents ownership through fileOwnerFn, so a test can show a component owned by somebody else.
func chainOptions(privateLeaf bool) security.ChainOptions {
	return security.ChainOptions{PrivateLeaf: privateLeaf, Owner: func(_ string, info fs.FileInfo) (uint32, bool) { return fileOwnerFn(info) }}
}

func leafPrivateDir(path string, uid int) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, unwrapErr(err)
	}
	if !info.IsDir() {
		return true, fmt.Errorf("%s is not a directory", path)
	}
	owner, ok := fileOwnerFn(info)
	if !ok || owner != uint32(uid) {
		return true, fmt.Errorf("%s must be owned by the service user", path)
	}
	if info.Mode().Perm() != 0o700 {
		return true, fmt.Errorf("%s must have mode 0700", path)
	}
	return true, nil
}

func unwrapErr(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

func contains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// checkConsolePaths applies the private path chain to the console gate's own files (ADR-032 S1, item 3): the directories of the gate
// secret, the TLS key and certificate, and the console socket. The live ~/.config 0775 refusal of the gate was not caught before.
func checkConsolePaths(rep *report, env func(string) string, uid int) {
	for _, k := range []struct{ name, env string }{{"console.gate_secret_file", "CIRAK_CONSOLE_GATE_SECRET_FILE"}, {"console.tls_key", "CIRAK_CONSOLE_TLS_KEY"},
		{"console.tls_cert", "CIRAK_CONSOLE_TLS_CERT"}, {"console.socket", "CIRAK_CONSOLE_SOCKET"}, {"console.projects_socket", "CIRAK_CONSOLE_PROJECTS_SOCKET"}, {"console.extensions_socket", "CIRAK_CONSOLE_EXTENSIONS_SOCKET"}, {"console.workers_socket", "CIRAK_CONSOLE_WORKERS_SOCKET"}, {"console.workspaces_socket", "CIRAK_CONSOLE_WORKSPACES_SOCKET"}} {
		p := env(k.env)
		if p == "" || !filepath.IsAbs(p) || filepath.Clean(p) != p {
			continue // unset, or refused by the console's own validation
		}
		issues, exists, err := security.CheckPrivateChain(filepath.Dir(p), uid, chainOptions(false))
		switch {
		case err != nil:
		case len(issues) > 0:
			rep.refuse("%s: %v", k.name, &security.ChainError{Issues: issues})
		case exists:
			rep.ok("%s: the directory chain is owned by you or root and not group- or other-writable", k.name)
		}
	}
}

// doctorAckTokens is the closed set of doctor.acknowledge (ADR-032 item 8).
var doctorAckTokens = map[string]bool{"shared_account": true}

// checkDoctorAcknowledge refuses an unknown doctor.acknowledge token: it is never silently ignored.
func checkDoctorAcknowledge(rep *report, env func(string) string) {
	var known []string
	for _, t := range splitList(env("CIRAK_DOCTOR_ACKNOWLEDGE"), ",") {
		if !doctorAckTokens[t] {
			rep.refuse("doctor.acknowledge: unknown token %q (known: shared_account)", t)
			return
		}
		known = append(known, t)
	}
	if len(known) > 0 {
		rep.ok("doctor.acknowledge: %s (printed as acknowledged; it never suppresses a refusal)", strings.Join(known, ", "))
	}
}

// acknowledged reports whether doctor.acknowledge holds token.
func acknowledged(env func(string) string, token string) bool {
	for _, t := range splitList(env("CIRAK_DOCTOR_ACKNOWLEDGE"), ",") {
		if t == token {
			return true
		}
	}
	return false
}

// checkExtensionsSocketOwner is the ADR-040 same-uid rule for console.extensions_socket (D87 item 1 (3)): with the key set, the OpenCode server (the harness
// listener) must be seen under another uid than the Bridge's; the same uid and an undeterminable owner are both refused (fail closed). The key unset: no line.
func checkExtensionsSocketOwner(rep *report, env func(string) string, uid int, read func(string) ([]byte, error)) {
	if env("CIRAK_CONSOLE_EXTENSIONS_SOCKET") == "" {
		return
	}
	word, detail := prodExtensionsGate(env, uid, read)()
	switch word {
	case extensionsGateOK:
		rep.ok("console.extensions_socket: the harness listener runs under another user than the Bridge")
	case gateSameUser:
		rep.refuse("console.extensions_socket: %s (same user, ADR-040 3.1)", detail)
	default:
		rep.refuse("console.extensions_socket: %s", detail)
	}
}

// checkWorkersSocketOwner is the same rule for console.workers_socket (D91, task #1448, #1481): with the key set, the harness listener AND every Claude worker must run under another user than
// the Bridge, else the console could not add a worker (the socket is not opened and the page says why) and the setting is refused as misleading. Unset: no line.
func checkWorkersSocketOwner(rep *report, env func(string) string, uid int, read func(string) ([]byte, error)) {
	if env("CIRAK_CONSOLE_WORKERS_SOCKET") == "" {
		return
	}
	word, detail := prodWorkerAddGate(env, uid, read)()
	switch word {
	case extensionsGateOK:
		rep.ok("console.workers_socket: the harness listener and the Claude workers run under another user than the Bridge")
	case gateSameUser:
		rep.refuse("console.workers_socket: %s (same user, ADR-040 3.1)", detail)
	case gateWorkersSameUser:
		rep.refuse("console.workers_socket: %s (same user, D91)", detail)
	default:
		rep.refuse("console.workers_socket: %s", detail)
	}
}

// extensionsProcNet reads the kernel's TCP tables for the same-uid rule (a test seam; the doctor's own deps are not reachable from checkConfigurationHome).
var extensionsProcNet = prodProcNet

// checkDaemonRange is `config check --daemon-socket` (task #1755): the Docker daemon behind the socket is opened with the provider's own socket and peer checks (uid is
// the Bridge's), only its API range is asked, and the line says whether it includes the version both Docker clients speak. The path is never printed (value-free).
func checkDaemonRange(rep *report, probe func(ctx context.Context, socket string, uid int) (docker.APIRange, error), socket string, uid int) {
	if probe == nil {
		probe = prodDaemonRange
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	r, err := probe(ctx, socket, uid)
	if err != nil {
		rep.refuse("daemon (--daemon-socket): %v", err)
		return
	}
	if r.Check() != nil {
		rep.refuse("daemon (--daemon-socket): the daemon speaks Engine API %s to %s, which does not include %s (Docker 25 or newer)", r.Min, r.Max, docker.APIVersion)
		return
	}
	rep.ok("daemon (--daemon-socket): the daemon speaks Engine API %s to %s, which includes %s", r.Min, r.Max, docker.APIVersion)
}

func prodDaemonRange(ctx context.Context, socket string, uid int) (docker.APIRange, error) {
	return docker.DaemonRange(ctx, docker.OSFS(), socket, uint32(uid), nil)
}

// lookupProviderHost resolves the provider's host for `config check` (a seam for the tests).
var lookupProviderHost = func(host string) ([]net.IP, error) { return net.LookupIP(host) }

// issuerAddressProblem says whether the console would refuse to call the provider (FIX-2269): the closed word is `provider_address`. An address literal (or a number written as a host) that is
// not allowed is a refusal; a NAME that resolves, now, to an address that is not allowed is a warning (the answer of a resolver may change; the console checks the address it really connects to).
// allowPrivate is console.login_allow_private_issuer for a provider of console.login_providers.
func issuerAddressProblem(issuer string, allowPrivate bool, lookup func(string) ([]net.IP, error)) (refuse bool, msg string) {
	u, err := url.Parse(issuer)
	if err != nil || u.Hostname() == "" {
		return false, ""
	}
	h := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	fix := "set console.login_allow_private_issuer=true to allow a provider at a private address (not link-local), or move the provider to a public address; "
	if ip := net.ParseIP(h); ip != nil {
		if !config.AllowedDial(ip, allowPrivate) {
			return true, config.ReasonProviderAddress + ": the console will not call the provider of console.login_providers at " + ip.String() + ", so nobody can sign in through it (" + fix + "a link-local address is never allowed)"
		}
		return false, ""
	}
	if config.CheckIssuerAddress(issuer) != nil && !allowPrivate { // localhost, *.localhost, a number written as a host
		return true, config.ReasonProviderAddress + ": the console will not call the provider's host " + h + ", so nobody can sign in through it (" + fix + "a number or localhost is never a public name)"
	}
	if lookup == nil {
		return false, ""
	}
	ips, err := lookup(h)
	if err != nil {
		return false, ""
	}
	for _, ip := range ips {
		if !config.AllowedDial(ip, allowPrivate) {
			return false, config.ReasonProviderAddress + ": the provider's host " + h + " resolves to " + ip.String() + ", which the console will not call, so sign-in through it will fail (" + fix + "the answer of a resolver may differ where the console runs)"
		}
	}
	return false, ""
}
