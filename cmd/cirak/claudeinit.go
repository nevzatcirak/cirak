package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
)

// claudeEffectiveUID is the uid the single-user rules are applied to in init and config check; a variable only so
// a test can present a non-root caller even when the suite runs as root. Production returns its argument.
var claudeEffectiveUID = func(uid int) int { return uid }

const claudeRootReason = "single-user Claude mode is not offered to root"

// claudeProbeFor builds the detection probe of init from its injected dependencies.
func claudeProbeFor(d initDeps, extraPath []string) claudeProbe {
	run := d.claudeRun
	if run == nil {
		run = execFixed
	}
	return claudeProbe{uid: claudeEffectiveUID(d.uid), home: d.home, lookPath: d.claudeLookPath, run: run, extraPath: extraPath}
}

// claudeEnv is the environment form of the Claude section init would write, for the overlap rules of `config
// check` applied BEFORE anything is written (the config written must pass them, section 7 S1).
func (w *wizard) claudeEnv() func(string) string {
	m := map[string]string{
		"CIRAK_CLAUDE_MODE": claudeModeSingleUser, "CIRAK_CLAUDE_COMMAND": w.claude.Path, "CIRAK_CLAUDE_VERSIONS": w.claude.Version,
		"CIRAK_CLAUDE_HOME": w.claudeHome, "CIRAK_CLAUDE_DENY_PATHS": strings.Join(w.claudeDeny, string(os.PathListSeparator)),
		"CIRAK_TOKEN_FILE": w.tokenPath, "CIRAK_WRITER_LOCK_DIR": w.lockDir, "CIRAK_TLS_CERT": w.o.tlsCert, "CIRAK_TLS_KEY": w.o.tlsKey,
		"OPENCODE_SERVER_PASSWORD_FILE": firstNonEmpty(w.pwPath, w.ocPwFile),
	}
	return func(k string) string { return m[k] }
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// resolveClaude is the detection of ADR-021 A1 section 4 inside init: zero new questions, one summary line, and
// the Claude section only with the explicit --claude (D44 Q1). A missing or unusable claude is never an error
// for init; an explicit --claude that cannot be honoured is, and nothing is written then.
func (w *wizard) resolveClaude(ctx context.Context) error {
	if w.d.claudeLookPath == nil {
		if w.o.claude {
			return errors.New("--claude: the Claude Code detection is not available in this build of init")
		}
		return nil
	}
	probe := claudeProbeFor(w.d, nil)
	f := probe.detect(ctx)
	w.claude = f
	home, herr := w.d.home()
	if w.o.claude {
		switch {
		case probe.uid == 0:
			return errors.New("--claude: " + claudeRootReason + " (D44 Q4); run init as a dedicated account")
		case !f.Ready:
			return fmt.Errorf("--claude: %s; Claude Code is not set up and nothing was written", f.Reason)
		case herr != nil:
			return errors.New("--claude: the home directory cannot be determined")
		}
		w.claudeHome, w.claudeOn = home, true
		w.claudeDeny, _ = probe.openCodeDenyPaths(ctx) // before the overlap rules below: they apply to this list
		// the OpenCode user service's own EnvironmentFile and credential sources, from the caller's unit files (R3-LIVE #809 R3-2),
		// are recorded in deny_paths so the written config says what is protected
		scan := scanOpenCodeUnits(unitEnvFrom(home, probe.uid, w.d.getenv))
		w.claudeUnitSecrets, w.claudeUnitNotes, w.claudeUnitInfo = scan.Paths, scan.Skipped, scan.Info
		for _, p := range w.claudeUnitSecrets {
			if !hasPath(w.claudeDeny, p) {
				w.claudeDeny = append(w.claudeDeny, p)
			}
		}
		if probs := claudeSingleUserProblems(w.claudeEnv(), w.d.getenv, w.o.roots, probe.uid, w.d.home, w.cfgPath); len(probs) > 0 {
			w.claudeOn = false
			return errors.New("--claude: " + strings.Join(probs, "; "))
		}
	}
	w.claudeLine = f.summary(w.claudeOn)
	if (f.Ready || w.claudeOn) && herr == nil {
		deny := w.claudeDeny
		if !w.claudeOn {
			deny, _ = probe.openCodeDenyPaths(ctx) // only after the same binary checks as claude
		}
		w.claudeWarn = claudeAccountWarning(home, deny...)
		if w.claudeWarn != "" && acknowledged(w.d.getenv, "shared_account") {
			// ADR-032 item 8: the acknowledgement is printed with what is held, never a silent drop
			w.claudeWarn = claudeAcknowledgedLine(home, deny...)
		}
		if w.claudeOn {
			// ADR-021 A1 section 4 item 5: init cannot discover an OpenCode service's EnvironmentFile
			note := "note: no OpenCode user-unit EnvironmentFile or credential source was found under ~/.config/systemd/user; if the OpenCode service gets a secret from elsewhere, add that file to harness.claude.deny_paths"
			if len(w.claudeUnitSecrets) == 0 && len(w.claudeUnitNotes) > 0 {
				note = "note: no OpenCode user-unit EnvironmentFile or credential source could be taken from ~/.config/systemd/user"
			}
			if len(w.claudeUnitSecrets) > 0 {
				note = fmt.Sprintf("deny_paths: %d OpenCode unit secret source(s) found in the user-unit files and protected (%s)", len(w.claudeUnitSecrets), strings.Join(w.claudeUnitSecrets, ", "))
			}
			for _, n := range w.claudeUnitInfo { // handled, nothing lost: informational only
				note += "\nnote: " + n
			}
			for _, n := range w.claudeUnitNotes { // a source that could NOT be taken
				note += "\nnote: " + n
			}
			if len(w.claudeUnitNotes) > 0 {
				// a skipped or unreadable source never reads as a complete list (#818 P3-2, #817 P3-1)
				note += "\nWARNING: the protection of the OpenCode unit secrets is INCOMPLETE: " + fmt.Sprintf("%d source note(s)", len(w.claudeUnitNotes)) + ": at least one source was not taken (see the notes above); add each missing file to harness.claude.deny_paths"
			}
			note += "\nnote: only files named by EnvironmentFile= and LoadCredential[Encrypted]= are covered: inline Environment= / SetCredential= values and the unit files themselves are not (add the unit files to harness.claude.deny_paths if they hold a secret)"
			if w.claudeWarn != "" {
				w.claudeWarn += "\n"
			}
			w.claudeWarn += note
		}
	}
	if w.o.yes {
		w.say("claude code    %s", w.claudeLine)
		if w.claudeWarn != "" {
			w.say("%s", w.claudeWarn)
		}
	}
	return nil
}

// runUpdateClaudePin is `cirak init --update-claude-pin` (ADR-021 A1 section 5): it re-runs only the detection of
// section 4, shows the change, refuses while the restart guard says an execution may be in flight (unless --force),
// asks `[y/N]` (--yes answers it), rewrites ONLY harness.claude.versions and harness.claude.command through the
// backup-and-atomic-replace, checks the result and restores the old file if it no longer checks, and tells the
// operator to restart. It never re-pins on its own, never edits another key and refuses an unreadable new version.
func runUpdateClaudePin(o *initOptions, d initDeps) int {
	fail := func(code int, format string, a ...any) int {
		fmt.Fprintf(d.stderr, "init: "+format+"\n", a...)
		return code
	}
	if d.claudeLookPath == nil || d.loadService == nil || d.inFlight == nil {
		return fail(1, "--update-claude-pin is not available in this build of init")
	}
	if !o.yes && !d.isTTY {
		return fail(2, "--update-claude-pin asks a question: it needs a terminal, or --yes (the flag already names the intent)")
	}
	if claudeEffectiveUID(d.uid) == 0 {
		return fail(1, "%s (D44 Q4); nothing to re-pin", claudeRootReason)
	}
	cfg, err := d.loadService(serveFlags{config: o.configPath})
	switch {
	case err != nil:
		return fail(1, "%v", err)
	case cfg.Path == "":
		return fail(1, "there is no config file: the pin lives in harness.claude.versions and harness.claude.command of the config; with an environment-only setup change CIRAK_CLAUDE_VERSIONS and CIRAK_CLAUDE_COMMAND yourself")
	case cfg.ClaudeMode != claudeModeSingleUser:
		return fail(1, "harness.claude.mode is not single_user: there is nothing to re-pin")
	case len(cfg.ClaudeElsewhere) > 0:
		return fail(1, "%s comes from a flag or the environment, which wins over the config file: editing the file would change nothing; change it where it is set", strings.Join(cfg.ClaudeElsewhere, " and "))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	probe := claudeProbeFor(d, cfg.ClaudePath)
	pinned := cfg.ClaudeCommand
	if pinned != "" && claudeBinaryProblem(pinned, probe.uid, true) == "" {
		// the pinned path is probed FIRST: a different claude earlier on PATH never replaces a pin that is still valid
		probe.lookPath = func(string) (string, error) { return pinned, nil }
	}
	f := probe.detect(ctx)
	if f.Path == "" || f.Version == "" {
		return fail(1, "the new version is unreadable (%s): nothing was changed", f.Reason)
	}
	oldVer, oldPath := strings.TrimSpace(cfg.ClaudeVersions), cfg.ClaudeCommand
	if f.Version == oldVer && f.Path == oldPath {
		fmt.Fprintf(d.stdout, "claude code  %s (%s) is already pinned; nothing to do\n", oldVer, oldPath)
		return 0
	}
	note := ""
	if versionLess(f.Version, oldVer) {
		note = " (a downgrade: the allowlist is an exact version, so it is a re-pin like any other)"
	}
	fmt.Fprintf(d.stdout, "claude code  %s -> %s (%s -> %s)%s\n", oldVer, f.Version, oldPath, f.Path, note)
	if f.Reason != "" {
		fmt.Fprintf(d.stdout, "login: %s\n", f.Reason)
	}
	if f.Path != oldPath {
		// D44 Q5 / ADR-021 A1 section 5: old and new version AND path are printed first; a path change is marked.
		hint := ": read it before you answer"
		if o.yes {
			hint = "" // nobody answers under --yes
		}
		fmt.Fprintf(d.stdout, "WARNING: the claude path changes (%s -> %s)%s\n", oldPath, f.Path, hint)
	}
	// the guard runs BEFORE the question and before anything is written
	if err := (&service{d: serviceDeps{probe: d.inFlight}, cfg: cfg}).guard(ctx, o.force); err != nil {
		return fail(1, "%v", err)
	}
	if !o.yes {
		fmt.Fprint(d.stdout, "Pin the new version? [y/N] ")
		line, err := bufio.NewReader(d.stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return fail(1, "%v", err)
		}
		fmt.Fprintln(d.stdout)
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			return fail(1, "not pinned; nothing was changed")
		}
	}
	old, err := readNoFollow(cfg.Path)
	if err != nil {
		return fail(1, "cannot read the config %s: %v", cfg.Path, unwrapErr(err))
	}
	out, err := repinConfig(old, f.Version, f.Path)
	if err != nil {
		return fail(1, "%v: nothing was changed", err)
	}
	backup, err := backupAndReplace(cfg.Path, out, 0o600, stamp(d.now()), d.random)
	if err != nil {
		return fail(1, "cannot rewrite the config: %v", err)
	}
	fmt.Fprintf(d.stdout, "backup: %s\n", backup)
	rep := &report{out: d.stdout}
	fmt.Fprintln(d.stdout, "config check of what was written:")
	generatedConfigCheck(rep, serveFlags{config: cfg.Path}, d.getenv, nil, d.uid, false)
	if rep.code() >= 2 {
		if err := atomicReplace(cfg.Path, old, 0o600, d.random); err != nil {
			return fail(1, "the new config does not check clean and the old one could not be restored (%v): restore %s by hand", err, backup)
		}
		return fail(1, "the re-pinned config does not check clean; the old config was restored (the backup stays at %s)", backup)
	}
	fmt.Fprintf(d.stdout, "wrote the pin keys (harness.claude.versions, harness.claude.command) of %s; no other key was touched\n", cfg.Path)
	fmt.Fprintln(d.stdout, "To use it: cirak stop && cirak start (both go through the restart guard).")
	return 0
}

// repinConfig sets the two pin keys of a config document and keeps every other key; the result must pass the
// strict parser.
func repinConfig(data []byte, version, command string) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil || m == nil {
		return nil, errors.New("the config is not a JSON object")
	}
	h, _ := m["harness"].(map[string]any)
	c, _ := h["claude"].(map[string]any)
	if c == nil {
		return nil, errors.New("the config has no harness.claude section")
	}
	c["versions"], c["command"] = version, command
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	out = append(out, '\n')
	if _, err := config.Parse(out); err != nil {
		return nil, fmt.Errorf("the rewritten config would not pass the strict parser (%v)", err)
	}
	return out, nil
}

// versionLess compares two MAJOR.MINOR.PATCH strings numerically (both already match the pin pattern).
func versionLess(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < 3 && i < len(pa) && i < len(pb); i++ {
		x, _ := strconv.Atoi(pa[i])
		y, _ := strconv.Atoi(pb[i])
		if x != y {
			return x < y
		}
	}
	return false
}

// checkClaudeSingleUserHost is the read-only doctor part of ADR-021 A1 section 5: the pinned and the currently
// found version, whether the pinned path is still a regular owned file, the verdict when the CLI changed, the
// `auth status` result and the stat-only account warning. It never changes anything and never opens a file under
// ~/.claude; under --from-unit the CLI is not run (it would run as the doctor's user, not the service's).
func checkClaudeSingleUserHost(rep *report, env func(string) string, d doctorDeps) {
	if m, err := claudeModeOf(env); err != nil || m != claudeModeSingleUser {
		return
	}
	checkClaudeManagedSettings(rep, d.claudeManaged, env("CIRAK_CLAUDE_WORKER_ROOTS") != "")
	cmd, pin, home := env("CIRAK_CLAUDE_COMMAND"), strings.TrimSpace(env("CIRAK_CLAUDE_VERSIONS")), env("CIRAK_CLAUDE_HOME")
	rep.ok("claude code (single_user): pinned %s at %s", pin, cmd)
	if d.unit != nil || d.claudeRun == nil {
		rep.unverified("claude code: the live version and login are not probed here (a --from-unit check cannot run the CLI as the service user)")
		return
	}
	uid := claudeEffectiveUID(d.uid)
	if why := claudeBinaryProblem(cmd, uid, true); why != "" {
		rep.refuse("claude code: the pinned path %s; re-pin with `cirak init --update-claude-pin`", why)
		return
	}
	rep.ok("claude code: the pinned path is still a regular executable file owned by the caller or root and not group or other writable")
	probe := claudeProbe{uid: uid, home: func() (string, error) { return home, nil }, lookPath: func(string) (string, error) { return cmd, nil }, run: d.claudeRun, extraPath: splitList(env("CIRAK_CLAUDE_PATH"), string(os.PathListSeparator))}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	f := probe.detect(ctx)
	switch {
	case f.Version == "":
		rep.unverified("claude code: the current version is unreadable (%s)", f.Reason)
		return
	case f.Version != pin:
		rep.warn("claude code: the CLI changed since it was pinned (pinned %s, found %s): Claude Code runs will end `unknown` (IDENTITY_MISMATCH) until you re-pin with `cirak init --update-claude-pin`", pin, f.Version)
	default:
		rep.ok("claude code: the current version %s equals the pin", f.Version)
	}
	switch {
	case f.Ready:
		rep.ok("claude code: auth status reports a subscription login (%s)", f.Auth)
	case strings.Contains(f.Reason, "UNVERIFIED"):
		rep.unverified("claude code: %s", f.Reason)
	default:
		rep.warn("claude code: %s", f.Reason)
	}
	deny := splitList(env("CIRAK_CLAUDE_DENY_PATHS"), string(os.PathListSeparator))
	if w := claudeAccountWarning(home, deny...); w != "" {
		// ADR-032 item 8 (D54 Q5): an acknowledged shared account is printed, with what it holds, and not counted; --no-ack shows the raw
		// warning and the acknowledgement state. Nothing else is suppressed: every other warning and every refusal still counts.
		switch ack := acknowledged(env, "shared_account"); {
		case ack && !d.noAck:
			fmt.Fprintln(rep.out, claudeAcknowledgedLine(home, deny...))
		case ack:
			rep.warn("%s", strings.TrimPrefix(w, "warning: "))
			fmt.Fprintln(rep.out, "acknowledgement: shared_account is configured (not applied: --no-ack)")
		default:
			rep.warn("%s", strings.TrimPrefix(w, "warning: "))
		}
	}
}
