package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/publish"
)

// ADR-021 A1 slice S1 (D41, D44): the single-user Claude Code mode. This file holds the config rules, the
// detection of `cirak init`, the OpenCode deny-path discovery and the stat-only account warning. The runner
// (S2), the root admission (S3) and the canary (S4) are not here: with mode single_user the adapter is
// validated and pinned but not started by this build.

const (
	claudeModeTwoUser    = "two_user"
	claudeModeSingleUser = "single_user"
)

// claudeGetenv is the default source of the XDG-relative parts of the protected set (the runtime directory, the
// default state and config directories) when a caller passes no environment of its own: the process environment.
// `config check --from-unit` passes the unit's environment instead. A variable so a test can fix it.
var claudeGetenv = os.Getenv

// claudeFileOwner is the owner lookup of the binary checks; a variable so a test can present a foreign owner
// even when the suite runs as root.
var claudeFileOwner = func(info fs.FileInfo) (uint32, bool) { return fileOwner(info) }

type claudeRunner func(ctx context.Context, path string, args, env []string) (out []byte, exit int, err error)

type claudeProbe struct {
	uid       int
	home      func() (string, error)
	lookPath  func(string) (string, error)
	run       claudeRunner
	extraPath []string
}

type claudeFinding struct {
	Path, Version, Auth string
	Ready               bool
	Reason              string
}

// claudeModeOf is the effective mode: an absent key is two_user, today's behaviour.
func claudeModeOf(env func(string) string) (string, error) {
	switch m := env("CIRAK_CLAUDE_MODE"); m {
	case "", claudeModeTwoUser:
		return claudeModeTwoUser, nil
	case claudeModeSingleUser:
		return claudeModeSingleUser, nil
	}
	return "", errors.New("harness.claude.mode must be two_user or single_user")
}

// claudeChainFS is the filesystem of the chain validators (the command's directories and the history directory's ancestors); nil is
// the real one. A test replaces it because a temp tree lives under /tmp, which the every-ancestor rule refuses.
//
// Why a package variable and not an argument (#817 P3-3, recorded in R813-FIX-1): the validators are reached from four independent
// entry points (the start, config check, init and the binary probe) through claudeSingleUserProblems, claudeHistoryProblem,
// claudeBinaryProblem and the probe's detection, i.e. about a dozen signatures and every one of their test call sites; production
// never sets it (nil is the real filesystem, and no production code writes it), and no test in this package runs in parallel
// (t.Parallel is unused), so the seam cannot race. #786 P3-2 injected claudeCommandFS because that one had a single caller. If a
// parallel test is ever added to cmd/cirak, thread the FS through those signatures first.
var claudeChainFS claudecode.FS

func chainFS() claudecode.FS {
	if claudeChainFS != nil {
		return claudeChainFS
	}
	return claudecode.OSFS{}
}

// safeFixPath reports whether p is made only of [A-Za-z0-9/._-], the one alphabet a printed shell command may carry unquoted.
func safeFixPath(p string) bool {
	if p == "" {
		return false
	}
	for i := 0; i < len(p); i++ {
		c := p[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '/' || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// faultText is a validator's refusal for the operator: the reason, the offending path and, when chmod fixes it, the exact command.
func faultText(err error) string {
	var pf *claudecode.PathFault
	if errors.As(err, &pf) {
		// a path with a character outside [A-Za-z0-9/._-] is shown quoted (so a control byte never reaches the terminal) and no
		// copy-paste fix is printed for it (#818 P3-4): a shell would read a space or ; in it as syntax
		if !safeFixPath(pf.Path) {
			msg := pf.Reason + ": " + strconv.Quote(pf.Path)
			if pf.Fix() != "" {
				msg += "; no fix command is printed for a path with unusual characters: change its mode (" + pf.Mode + ") by hand"
			}
			return msg
		}
		msg := pf.Reason + ": " + pf.Path
		if fix := pf.Fix(); fix != "" {
			msg += "; fix: " + fix
		}
		return msg
	}
	return strings.TrimPrefix(err.Error(), "claudecode: ")
}

// claudeHistoryProblem runs the validator the START runs on the history directory (the resolved default or the configured one):
// ValidateHistoryDir on an existing directory, the same ancestor rules on one that is not created yet.
func claudeHistoryProblem(env func(string) string, home string, uid int) string {
	dir := claudeHistoryDirPath(env, home)
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return "" // the path-shape refusal is made elsewhere
	}
	var err error
	if _, lerr := chainFS().Lstat(dir); lerr == nil {
		err = claudecode.ValidateHistoryDir(chainFS(), dir, uint32(uid))
	} else {
		err = claudecode.ValidateHistoryChain(chainFS(), dir, uint32(uid))
	}
	if err != nil {
		return "harness.claude.history_dir " + faultText(err)
	}
	return ""
}

// claudeBinaryProblem is the binary-trust rule of ADR-021 A1 section 2.5 item 9 and section 6: an absolute clean
// path to a regular executable file owned by the caller or root, not group/other-writable, in a directory with the
// same property; with noSymlink also no symlink component at all (the configured form). It returns "" when the
// file passes, otherwise a short reason without the path. A process of the same uid can still replace the file:
// this is a consistency check, not a boundary (the version check at the first init event catches a swap).
func claudeBinaryProblem(p string, uid int, noSymlink bool) string {
	if !filepath.IsAbs(p) || filepath.Clean(p) != p || strings.ContainsRune(p, 0) {
		return "is not an absolute clean path"
	}
	if noSymlink {
		// the validator the START runs on the command (every ancestor, not only the directory), with the path and the fix
		if err := claudecode.ValidateSingleUserCommand(chainFS(), p, uint32(uid)); err != nil {
			return faultText(err)
		}
		cur := string(filepath.Separator)
		for _, part := range strings.Split(strings.TrimPrefix(p, cur), cur) {
			cur = filepath.Join(cur, part)
			if info, err := os.Lstat(cur); err != nil {
				return "cannot be inspected"
			} else if info.Mode()&os.ModeSymlink != 0 {
				return "has a symlink component"
			}
		}
	}
	info, err := os.Lstat(p)
	switch {
	case err != nil:
		return "cannot be inspected"
	case !info.Mode().IsRegular():
		return "is not a regular file"
	case info.Mode().Perm()&0o111 == 0:
		return "is not executable"
	}
	if why := trustedEntry(info, uid); why != "" {
		return why
	}
	dinfo, err := os.Lstat(filepath.Dir(p))
	if err != nil {
		return "has a directory that cannot be inspected"
	}
	if why := trustedEntry(dinfo, uid); why != "" {
		return "has a directory that " + strings.TrimPrefix(why, "is ")
	}
	return ""
}

func trustedEntry(info fs.FileInfo, uid int) string {
	owner, ok := claudeFileOwner(info)
	if !ok || (owner != uint32(uid) && owner != 0) {
		return "is owned by another user"
	}
	if info.Mode().Perm()&0o022 != 0 {
		return "is group or other writable"
	}
	return ""
}

var (
	versionToken = regexp.MustCompile(`\d+\.\d+\.\d+`)
	authMethods  = map[string]bool{"none": true, "claude.ai": true, "oauth_token": true, "api_key": true, "api_key_helper": true, "third_party": true}
)

// env is the scrubbed child environment of ADR-021 A1 section 2.5 item 5 with the caller's real HOME.
func (p claudeProbe) env() ([]string, error) {
	home, err := p.home()
	if err != nil {
		return nil, err
	}
	path := claudecode.DefaultChildPath
	if len(p.extraPath) > 0 {
		path += ":" + strings.Join(p.extraPath, ":")
	}
	return claudecode.ScrubEnv(nil, claudecode.EnvConfig{Home: home, Lang: "C.UTF-8", Path: path})
}

// detect is the detection of ADR-021 A1 section 4 items 1 to 3: locate, version, login presence. It never opens a
// file under ~/.claude and never echoes the CLI's output: only a version token, an enumerated method and the
// exit codes are used.
func (p claudeProbe) detect(ctx context.Context) claudeFinding {
	if p.uid == 0 {
		return claudeFinding{Reason: claudeRootReason}
	}
	found, err := p.lookPath("claude")
	if err != nil {
		return claudeFinding{Reason: "not found on PATH"}
	}
	if !filepath.IsAbs(found) {
		return claudeFinding{Reason: "the claude launcher is not trusted (it is not an absolute path)"}
	}
	resolved, err := filepath.EvalSymlinks(found)
	if err != nil {
		return claudeFinding{Reason: "not found on PATH"}
	}
	f := claudeFinding{Path: resolved}
	if why := claudeBinaryProblem(resolved, p.uid, false); why != "" {
		f.Reason = "the claude launcher is not trusted (it " + why + ")"
		return f
	}
	env, err := p.env()
	if err != nil {
		f.Reason = "the home directory cannot be determined"
		return f
	}
	out, exit, err := p.run(ctx, resolved, []string{"--version"}, env)
	switch {
	case err == nil && exit == 127:
		f.Reason = "the launcher needs a directory outside the fixed PATH"
		return f
	case err != nil || exit != 0:
		f.Reason = "version unreadable"
		return f
	}
	line, _, _ := strings.Cut(string(out), "\n")
	ver := versionToken.FindString(line)
	if _, perr := claudecode.ParseVersions(ver); ver == "" || perr != nil {
		f.Reason = "version unreadable"
		return f
	}
	f.Version = ver
	aout, aexit, aerr := p.run(ctx, resolved, []string{"auth", "status"}, env)
	method := parseAuthMethod(aout)
	switch {
	case aerr != nil || (aexit != 0 && aexit != 1) || (aexit == 1 && method == ""):
		f.Reason = "login status UNVERIFIED"
	case aexit == 1 || method == "none":
		f.Reason = "not logged in (run claude to log in)"
	case method == "":
		f.Reason = "logged in (method unknown)"
	case method != "claude.ai":
		f.Auth = method
		f.Reason = "logged in with " + method + ", not a subscription login; not enabled"
	default:
		f.Auth, f.Ready = method, true
	}
	return f
}

// parseAuthMethod returns the authMethod of `claude auth status` when it is one of the documented values, else "".
func parseAuthMethod(out []byte) string {
	var v struct {
		AuthMethod string `json:"authMethod"`
	}
	if json.Unmarshal(out, &v) != nil || !authMethods[v.AuthMethod] {
		return ""
	}
	return v.AuthMethod
}

// summary is the one line of the init screen (section 4 item 5), without the row name. pinned is true when the
// Claude section is being written (an explicit --claude); without it the line only reports (section 4 item 6).
func (f claudeFinding) summary(pinned bool) string {
	switch {
	case f.Reason == claudeRootReason:
		return f.Reason
	case !f.Ready:
		return f.Reason + "; Claude Code is not set up"
	case pinned:
		return f.Version + " (pinned), logged in as " + f.Auth + ", sessions admitted by root"
	}
	return f.Version + " found, logged in as " + f.Auth + "; not enabled until the D41 canary evidence exists (cirak init --claude enables it now)"
}

// openCodeLabels are the credential-bearing labels of `opencode debug paths` (the others, home, cache, tmp, bin,
// log and repos, are not credential stores and a reported repos or home path could hold projects).
var openCodeLabels = map[string]bool{"data": true, "config": true, "state": true, "db": true}

// parseOpenCodePaths reads the labelled lines of `opencode debug paths` (home, data, config, cache, state, tmp,
// bin, log, repos, db: DOCUMENTED on the cli page; the exact line format is not, so a line is "label", an
// optional colon, whitespace and the path). Each reported path is validated: absolute, clean, no glob or control
// character, not the root and not the caller's home or an ancestor of it (denying those would deny every
// project). Anything else is dropped, duplicates once.
func parseOpenCodePaths(out []byte, home string) []string {
	var paths []string
	seen := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		i := strings.IndexAny(line, " \t")
		if i < 0 {
			continue
		}
		label, rest, ok := line[:i], line[i+1:], true
		label = strings.ToLower(strings.TrimSuffix(label, ":"))
		if !ok || !openCodeLabels[label] {
			continue
		}
		p := strings.TrimSpace(rest)
		if !validDenyPath(p) || p == "/" || seen[p] || isAncestorOrSame(p, home) {
			continue
		}
		seen[p] = true
		paths = append(paths, p)
	}
	return paths
}

// validDenyPath is the rule of the S2 inline-settings renderer (claudecode.ValidSettingsPath: absolute, clean, no
// glob, quote, backslash or control character, at most 1024 bytes, not "/") plus the rule-syntax characters
// ( ) and , (a path is written inside Read(...)): one validator for deny_paths, path and the OpenCode output.
func validDenyPath(p string) bool {
	if !filepath.IsAbs(p) || filepath.Clean(p) != p || !claudecode.ValidSettingsPath(p) || strings.ContainsAny(p, "*?[]{}()\\,") {
		return false
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func hasPath(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// claudeValueProblems runs the existing Claude value validators for single_user (the ones the two-user start path
// applies through claudewire.Open): the limits, the child LANG, the model, the turn limit and the budget, so an
// invalid value fails `config check` and the start now, not at the first run.
func claudeValueProblems(env func(string) string, home string) []string {
	var probs []string
	turns, _, err := claudeLimits(env)
	if err != nil {
		probs = append(probs, err.Error())
	}
	if lang := env("CIRAK_CLAUDE_LANG"); lang != "" && home != "" {
		if _, err := claudecode.ScrubEnv(nil, claudecode.EnvConfig{Home: home, Lang: lang}); err != nil {
			probs = append(probs, "CIRAK_CLAUDE_LANG: "+err.Error())
		}
	}
	if turns == 0 {
		turns = 20
	}
	model := env("CIRAK_CLAUDE_MODEL")
	checked := model
	if checked == "" {
		checked = "sonnet" // an absent model means no --model; the other values are still checked
	}
	if _, err := claudecode.BuildArgv(claudecode.ArgvConfig{UUID: "00000000-0000-4000-8000-000000000000", Model: checked, MaxTurns: turns,
		MaxBudgetUSD: env("CIRAK_CLAUDE_MAX_BUDGET_USD"), Root: "/srv/claude-root", Tools: []string{"Read", "Glob", "Grep"}}); err != nil {
		key := "CIRAK_CLAUDE_MAX_BUDGET_USD"
		if model != "" && strings.Contains(err.Error(), "model") {
			key = "CIRAK_CLAUDE_MODEL"
		}
		probs = append(probs, key+": "+err.Error())
	}
	return probs
}

// isAncestorOrSame reports whether p equals q or contains it.
func isAncestorOrSame(p, q string) bool {
	return p == q || strings.HasPrefix(q, strings.TrimSuffix(p, "/")+"/")
}

// openCodeDenyPaths is the OpenCode part of the deny list (section 2.5 item 2): the layout of the installed
// version from `opencode debug paths`, run only when the binary passes the same checks as claude (#707 P3-7),
// with the scrubbed environment and the 5 s / 4 KiB limits. The V2 defaults are used when the command is
// absent, untrusted, failing or reports no valid path (UNVERIFIED for 1.19.4). The bool is true when the paths
// came from the command.
func (p claudeProbe) openCodeDenyPaths(ctx context.Context) ([]string, bool) {
	home, err := p.home()
	if err != nil {
		return nil, false
	}
	defaults := []string{filepath.Join(home, ".config/opencode"), filepath.Join(home, ".local/share/opencode"), filepath.Join(home, ".local/state/opencode")}
	found, err := p.lookPath("opencode")
	if err != nil || !filepath.IsAbs(found) {
		return defaults, false
	}
	resolved, err := filepath.EvalSymlinks(found)
	if err != nil || claudeBinaryProblem(resolved, p.uid, false) != "" {
		return defaults, false
	}
	env, err := p.env()
	if err != nil {
		return defaults, false
	}
	out, exit, err := p.run(ctx, resolved, []string{"debug", "paths"}, env)
	if err != nil || exit != 0 {
		return defaults, false
	}
	// the reported paths ADD to the V2 defaults: a legacy auth.json or a leftover database at a default location
	// stays denied when the installed layout is relocated
	if paths := parseOpenCodePaths(out, home); len(paths) > 0 {
		for _, d := range defaults {
			if !hasPath(paths, d) {
				paths = append(paths, d)
			}
		}
		return paths, true
	}
	return defaults, false
}

// claudeAccountWarning is the stat-only warning of section 4 item 5: the directories whose presence in the same
// account the read tools could reach. Only Lstat is used; nothing is opened or read.
func claudeAccountWarning(home string, extra ...string) string {
	held := claudeHeldPaths(home, extra...)
	if len(held) == 0 {
		return ""
	}
	return "warning: this account holds " + strings.Join(held, ", ") + "; the Claude read tools could reach them (a dedicated account is recommended)"
}

// claudeAcknowledgedLine is the doctor.acknowledge: [shared_account] form of the same fact (ADR-032 item 8): it still names what is
// held, so the operator's decision stays visible; "" when nothing is held.
func claudeAcknowledgedLine(home string, extra ...string) string {
	held := claudeHeldPaths(home, extra...)
	if len(held) == 0 {
		return ""
	}
	return "acknowledged: shared_account (this account holds " + strings.Join(held, ", ") + "; the Claude read tools could reach them)"
}

// claudeHeldPaths lists the held directories (Lstat only), home-relative where possible.
func claudeHeldPaths(home string, extra ...string) []string {
	var held []string
	seen := map[string]bool{}
	note := func(abs string) {
		if _, err := os.Lstat(abs); err != nil {
			return
		}
		name := abs
		if rel, err := filepath.Rel(home, abs); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			name = "~/" + rel
		}
		if !seen[name] {
			seen[name] = true
			held = append(held, name)
		}
	}
	for _, rel := range []string{".ssh", ".aws", ".local/share/opencode", ".config/opencode"} {
		note(filepath.Join(home, rel))
	}
	for _, p := range extra { // the detected (possibly relocated) OpenCode layout
		note(p)
	}
	return held
}

var _ = os.Lstat

const (
	claudeProbeTimeout = 5 * time.Second // ADR-021 A1 section 4: every detection subprocess
	claudeProbeCap     = 4 << 10         // and its output cap (4 KiB)
)

// capBuffer keeps at most max bytes and always reports the whole write as consumed, so a chatty child is never
// blocked and never grows the buffer.
type capBuffer struct {
	b   []byte
	max int
}

func (c *capBuffer) Write(p []byte) (int, error) {
	if room := c.max - len(c.b); room > 0 {
		if len(p) < room {
			room = len(p)
		}
		c.b = append(c.b, p[:room]...)
	}
	return len(p), nil
}

// execFixed runs one fixed-argv, read-only detection command: no shell, no stdin, the given environment only, a
// 5 s timeout and a 4 KiB output cap. It returns the exit code of a command that ran and failed; err is non-nil
// when the command could not be started or did not finish.
func execFixed(ctx context.Context, path string, args, env []string) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(ctx, claudeProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = env
	cmd.Stdin = nil
	out := &capBuffer{max: claudeProbeCap}
	cmd.Stdout, cmd.Stderr = out, io.Discard
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return out.b, 0, nil
	case errors.As(err, &ee) && ctx.Err() == nil:
		return out.b, ee.ExitCode(), nil
	}
	return out.b, -1, err
}

// claudeSingleUserProblems are the refusals of `config check` and of the start path in single_user (ADR-021 A1
// section 6); empty means valid.
func claudeSingleUserProblems(env, sys func(string) string, roots []string, uid int, home func() (string, error), cfgPath string) []string {
	if uid == 0 {
		return []string{"harness.claude.mode single_user is not offered to root (D44 Q4: Cirak itself may run as root, only the Claude mode refuses it); use a dedicated account"}
	}
	var probs []string
	add := func(format string, a ...any) { probs = append(probs, fmt.Sprintf(format, a...)) }
	callerHome, herr := home()
	switch h := env("CIRAK_CLAUDE_HOME"); {
	case herr != nil:
		add("harness.claude.home: the caller's home directory cannot be determined")
	case h == "":
		add("harness.claude.home is required in single_user (it must equal the caller's home directory)")
	case h != callerHome:
		add("harness.claude.home must equal the caller's home directory")
	}
	switch cmd := env("CIRAK_CLAUDE_COMMAND"); {
	case cmd == "":
		add("harness.claude.command is required in single_user (the claude binary)")
	default:
		// the validator the START runs, with the offending path and the exact fix; the lighter checks follow for what it does not say
		if err := claudecode.ValidateSingleUserCommand(chainFS(), cmd, uint32(uid)); err != nil {
			add("harness.claude.command: %s", faultText(err))
		} else if why := claudeBinaryProblem(cmd, uid, true); why != "" {
			add("harness.claude.command %s", why)
		}
	}
	if v := env("CIRAK_CLAUDE_VERSIONS"); true {
		list, err := claudecode.ParseVersions(v)
		switch {
		case err != nil:
			add("harness.claude.versions: %v", err)
		case len(list) != 1:
			add("harness.claude.versions must hold exactly one version in single_user (the pin)")
		}
	}
	for _, n := range []struct{ key, name string }{{"CIRAK_CLAUDE_SESSIONS", "harness.claude.sessions_file"}, {"CIRAK_CLAUDE_HISTORY_DIR", "harness.claude.history_dir"}} {
		if v := env(n.key); v != "" && (!filepath.IsAbs(v) || filepath.Clean(v) != v) {
			add("%s must be an absolute clean path", n.name)
		}
	}
	if v := env("CIRAK_CLAUDE_SESSIONS"); v != "" && filepath.IsAbs(v) && filepath.Clean(v) == v {
		if info, err := os.Lstat(v); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
			add("harness.claude.sessions_file, when set, must be a private regular file (mode 0600)")
		}
	}
	if herr == nil {
		if why := claudeHistoryProblem(env, callerHome, uid); why != "" {
			add("%s", why)
		}
	}
	for _, d := range splitList(env("CIRAK_CLAUDE_PATH"), string(os.PathListSeparator)) {
		info, err := os.Lstat(d)
		if !filepath.IsAbs(d) || filepath.Clean(d) != d || err != nil || !info.IsDir() || trustedEntry(info, uid) != "" {
			add("harness.claude.path: every entry must be an existing absolute directory owned by the caller or root and not group or other writable")
			break
		}
	}
	for _, d := range splitList(env("CIRAK_CLAUDE_DENY_PATHS"), string(os.PathListSeparator)) {
		if !validDenyPath(d) {
			add("harness.claude.deny_paths: every entry must be an absolute clean path without glob, quote, backslash, parenthesis, comma or control characters, at most 1024 bytes")
			break
		}
	}
	probs = append(probs, claudeValueProblems(env, callerHome)...)
	if herr == nil {
		// every protected path becomes an inline deny rule (slice S2); one that cannot be rendered is refused here, not
		// dropped at the first run
		if _, err := claudecode.SingleUserDenyEntries(callerHome, claudeDenyList(env, sys, callerHome, cfgPath)); errors.Is(err, claudecode.ErrSingleSettingsTooLarge) {
			add("the protected paths render a --settings document over the argument-size limit (the kernel refuses a single argument of 128 KiB): reduce or shorten the deny paths")
		} else if err != nil {
			add("a protected path cannot be rendered into the inline deny rules (no glob, quote, backslash, parenthesis, comma or control character, at most 1024 bytes)")
		}
	}
	// ADR-021 A1 section 2.5 item 7: a root that equals, contains or is contained by a protected path is refused
	// in both directions (inside the working directory a deny rule is all that is left).
	if herr == nil {
		denied := claudeDenyList(env, sys, callerHome, cfgPath)
		for _, r := range roots {
			for _, rv := range pathVariants(r) {
				for _, d := range denied {
					if isAncestorOrSame(rv, d) || isAncestorOrSame(d, rv) {
						add("acl.roots entry %s overlaps a protected path (%s): inside a working directory a deny rule is all that is left", r, d)
						goto nextRoot
					}
				}
			}
		nextRoot:
		}
	}
	// ADR-035 S2: the worker profile keys, with the rules the start applies
	if herr == nil {
		if _, err := claudeWorkerConfig(env, sys, callerHome, uid, roots, claudeDenyList(env, sys, callerHome, cfgPath)); err != nil {
			add("%v", err)
		}
	}
	return probs
}

// claudeDenyList is the part of the deny list of section 2.5 item 2 that the configuration itself names (both
// spellings of every path: as written and as EvalSymlinks returns it): the CLI's own directories, the declared
// deny_paths and the directories of every Cirak file and state directory. The OpenCode layout is in deny_paths
// (init keeps it there, section 4); the generated inline rules are slice S2.
func claudeDenyList(env, sys func(string) string, home, cfgPath string) []string {
	if sys == nil {
		sys = claudeGetenv // the process environment, when the caller has no other source
	}
	var out []string
	add := func(p string) {
		if p != "" && filepath.IsAbs(p) {
			out = append(out, pathVariants(filepath.Clean(p))...)
		}
	}
	add(filepath.Join(home, ".claude"))
	add(filepath.Join(home, ".config/anthropic"))
	// the process and runtime surfaces of section 2.5 item 2 (the "required" last bullet): /proc, /sys and the
	// caller's runtime directory, and the default Cirak directories whether or not their keys are set
	add("/proc")
	add("/sys")
	if rt := sys("XDG_RUNTIME_DIR"); rt != "" {
		add(rt) // covers the default admin socket directory ($XDG_RUNTIME_DIR/cirak)
	}
	state, conf := sys("XDG_STATE_HOME"), sys("XDG_CONFIG_HOME")
	if state == "" {
		state = filepath.Join(home, ".local/state")
	}
	if conf == "" {
		conf = filepath.Join(home, ".config")
	}
	add(filepath.Join(state, "cirak"))
	add(filepath.Join(conf, "cirak"))
	for _, d := range splitList(env("CIRAK_CLAUDE_DENY_PATHS"), string(os.PathListSeparator)) {
		add(d)
	}
	for _, f := range []string{cfgPath, env("CIRAK_TOKEN_FILE"), env("CIRAK_TLS_CERT"), env("CIRAK_TLS_KEY"), env("OPENCODE_SERVER_PASSWORD_FILE"), env("CIRAK_CLAUDE_SESSIONS"), env("CIRAK_ADMIN_SOCKET"),
		// R1349-REREVIEW-C P2-1 (task #1368, D81): the console extensions socket writes the same approved set the worker is denied (ExtensionsDir); in single_user the
		// CLI has the Bridge's uid, so the socket's directory is denied like the admin socket's
		env("CIRAK_CONSOLE_EXTENSIONS_SOCKET"),
		// R1482-SEC-D P2-1 (task #1487, ADR-038 A2 HP1): the console profiles socket changes the profile secrets, the same reach as the extensions socket
		env("CIRAK_CONSOLE_PROFILES_SOCKET"),
		// #1448 (D91): the workers socket adds a worker and edits the config, so its directory is denied like the other write sockets'
		env("CIRAK_CONSOLE_WORKERS_SOCKET"),
		// ADR-038 A6 TF1c: the workspaces socket starts and stops containers as the Bridge's user, so its directory is denied like the other write sockets'
		env("CIRAK_CONSOLE_WORKSPACES_SOCKET")} {
		if f != "" {
			add(filepath.Dir(f))
		}
	}
	// the profile store itself: the secret files are 0600 under the Bridge's uid, which a single_user Claude CLI shares (the "write-only" secrets
	// would be readable by it), so <workspace.state_dir>/profiles is denied whether or not the socket is configured
	add(profilesStoreDir(env))
	// CONSOLE-S5a: the History store holds job titles, which can carry a person's words; it is the Bridge's, not the Claude CLI's to read
	add(historyStoreDir(env))
	add(env("CIRAK_WRITER_LOCK_DIR"))
	add(env("CIRAK_OVERLAY_DIR"))
	// ADR-033 S2 (section 4): the token file of the projects service, named EXPLICITLY (the unit-secret scan below reads unit files and does not know this key).
	// The file itself, not its directory: the directory may hold things the maintainer wants Claude to read. This protects the Claude side only.
	add(env("CIRAK_PROJECTS_CREDENTIAL_FILE"))
	// PUB-1 (ADR-022 A3): the publish token, a separate write token, named explicitly for the same reason; the file, not its directory.
	add(env("CIRAK_PUBLISH_CREDENTIAL_FILE"))
	// CLONE-KEY (D210): the key for reading private projects and its record, in the registry directory; the two files, not the directory
	if rd := env(projects.EnvRegistryDir); rd != "" {
		add(filepath.Join(rd, projects.CloneKeyFile))
		add(filepath.Join(rd, projects.CloneKeyMeta))
		// PROJECT-KEY (#2717): the projects' own publishing keys and their records that exist at the start (the names are made from the project's name; a deny rule has no glob)
		for _, f := range publish.OwnKeyFiles(rd) {
			add(f)
		}
	}
	// the OpenCode user service's own EnvironmentFile and credential sources (a provider key), read from the caller's unit files
	// (R3-LIVE #809 R3-2): protected at every start, whatever deny_paths says
	secrets := scanOpenCodeUnits(unitEnvFrom(home, os.Getuid(), sys)).Paths
	for _, p := range secrets {
		add(p)
	}
	if h := env("CIRAK_CLAUDE_HISTORY_DIR"); h != "" {
		add(h)
	} else {
		add(filepath.Join(home, ".local/state/cirak/claude-history"))
	}
	return out
}

// pathVariants returns the path as written and, when it exists and differs, as EvalSymlinks returns it.
func pathVariants(p string) []string {
	if r, err := filepath.EvalSymlinks(p); err == nil && r != p {
		return []string{p, r}
	}
	return []string{p}
}

func checkClaudeSingleUser(rep *report, env, sys func(string) string, roots []string, uid int, home func() (string, error), cfgPath string) {
	probs := claudeSingleUserProblems(env, sys, roots, uid, home, cfgPath)
	for _, p := range probs {
		rep.refuse("%s", p)
	}
	if len(probs) == 0 {
		rep.ok("harness.claude single_user (command, pin, deny paths, roots); sessions are admitted by root (the names-only resolution of ADR-021 A1 section 3), acl.sessions is not required")
		checkClaudeHolderFamilies(rep, env("CIRAK_CLAUDE_COMMAND"))
		if wr := splitList(env("CIRAK_CLAUDE_WORKER_ROOTS"), string(os.PathListSeparator)); len(wr) > 0 {
			rep.ok("harness.claude.worker_roots (ADR-035 worker profile, only for sessions Cirak creates there): %s", strings.Join(wr, ", "))
			rep.warn("%s", claudeWorkerS4Warning)
			if h, err := home(); err == nil {
				if wc, err := claudeWorkerConfig(env, sys, h, uid, roots, claudeDenyList(env, sys, h, cfgPath)); err == nil {
					if wc.AccountExtensions {
						rep.ok("harness.claude.worker_account_extensions (D81): the account's synced plugins load under a per-worker approved set (`cirak claude extensions show|approve <worker>`); claude.ai connectors: see below; the Cirak connector and %d named connector(s) never load", len(wc.MCPDeny))
						rep.ok("account extensions on: claude.ai plugin sync is allowed for worker runs (the child environment carries no CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC for them; error reporting, the feedback command and the survey are switched off one by one; DISABLE_TELEMETRY is not set, so telemetry is allowed for these runs because it carries the plugin sync: verified by live probe u, D88); claude.ai connectors stay blocked by --strict-mcp-config until the maintainer decides (ADR-035 DESIGN-QUESTION A)")
						rep.warn("worker extensions: claude.ai connector traffic goes through Anthropic and is NOT covered by harness.claude.worker_egress, and a plugin's MCP server runs outside the Bash sandbox")
					}
					for _, p := range claudeWorkerEntryProblems(h, claudeDenyList(env, sys, h, cfgPath), wc) {
						rep.warn("worker profile: every worker start refuses: %s", p)
					}
				}
			}
		}
		// a unit source that could not be taken is a warning, never an OK: the protection of the OpenCode secrets is incomplete
		if sys == nil {
			sys = claudeGetenv
		}
		if h, err := home(); err == nil {
			if skipped := scanOpenCodeUnits(unitEnvFrom(h, uid, sys)).Skipped; len(skipped) > 0 {
				// only a source that could NOT be taken is a warning; a handled one (credstore candidates) is informational
				rep.warn("the protection of the OpenCode unit secrets is INCOMPLETE (%s); add each missing file to harness.claude.deny_paths", strings.Join(skipped, "; "))
			}
		}
	}
}

// claudeSingleUserRuntime builds the S2 runner configuration from the effective configuration: the caller's home and
// uid and the resolved deny list (claudeDenyList: the CLI's directories, the declared deny_paths with the installed
// OpenCode layout, every Cirak file and state directory, /proc, /sys and the runtime directory, each in both path
// spellings). An entry that cannot be rendered into the inline deny rules fails closed: nothing is dropped silently.
// The transcript resolver is slice S3's; without it the runner refuses the configuration.
func claudeSingleUserRuntime(env, sys func(string) string, home, cfgPath string, uid int) (*claudecode.SingleUserRuntime, error) {
	deny := claudeDenyList(env, sys, home, cfgPath)
	if _, err := claudecode.SingleUserDenyEntries(home, deny); errors.Is(err, claudecode.ErrSingleSettingsTooLarge) {
		return nil, errors.New("the protected paths render a --settings document over the argument-size limit: reduce or shorten the deny paths")
	} else if err != nil {
		return nil, errors.New("a protected path cannot be rendered into the inline deny rules")
	}
	return &claudecode.SingleUserRuntime{Home: home, UID: uint32(uid), Deny: deny}, nil
}
