package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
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
		case !w.sameUser:
			return errors.New("--claude: single-user Claude Code runs as the invoking user; it cannot be combined with a different --service-user")
		case !f.Ready:
			return fmt.Errorf("--claude: %s; Claude Code is not set up and nothing was written", f.Reason)
		case herr != nil:
			return errors.New("--claude: the home directory cannot be determined")
		}
		w.claudeDeny, _ = probe.openCodeDenyPaths(ctx)
		w.claudeHome, w.claudeOn = home, true
		if probs := claudeSingleUserProblems(w.claudeEnv(), w.o.roots, probe.uid, w.d.home, w.cfgPath); len(probs) > 0 {
			w.claudeOn = false
			return errors.New("--claude: " + strings.Join(probs, "; "))
		}
	}
	w.claudeLine = f.summary(w.claudeOn)
	if (f.Ready || w.claudeOn) && herr == nil {
		w.claudeWarn = claudeAccountWarning(home)
	}
	if w.o.yes {
		w.say("claude code    %s", w.claudeLine)
		if w.claudeWarn != "" {
			w.say("%s", w.claudeWarn)
		}
	}
	return nil
}

func runUpdateClaudePin(o *initOptions, d initDeps) int { return 1 }
