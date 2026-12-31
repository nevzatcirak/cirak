package main

import (
	"context"
	"fmt"
	"github.com/nevzatcirak/cirak/internal/cleanup"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/security"
)

// ADR-033 S1 and S2 (D55) production wiring: the project registry, the read-only list_projects tool and, when the process can write and the clone root is a
// lifecycle root with the mode onboard, the clone runner and onboard_repository. It is inert until a projects key is set (no tool, exactly the previous tool
// set); an invalid or partial configuration, an unsafe registry directory or file, an unsafe clone root, credential file or helper, is a refusal to start,
// never "start without it". The registry is opened read-only unless onboarding is enabled. Nothing here opens the credential file: only the helper git runs
// does, and Cirak only Lstat-s it.

// projectsWiring is the validated projects state of one process. A nil *projectsWiring means the feature is not configured.
type projectsWiring struct {
	cfg *projects.Config
	reg *projects.Registry
	// onboard is non-nil only when this process registers onboard_repository (a writer whose clone root is a lifecycle root with mode onboard).
	onboard *projects.Service
	// cloneKey is the store of the key for reading private projects (CLONE-KEY): non-nil only in a process that may write the registry directory.
	cloneKey *projects.CloneKey
	// cloneKeyView reads the state of the key in every process (it writes nothing); the page of Settings, GitHub shows it.
	cloneKeyView *projects.CloneKey
	// cleanup is CLEAN-UP-REQUEST (#2780): non-nil only in a process that writes the registry directory and is not read-only. It has no way to decide a request outside the console's route.
	cleanup *cleanup.Service
	// room is the room of the workspaces (ROOM, D222), set by wireProjectBindings before apply; nil: the projects tools carry no room.
	room mcp.RoomSource
}

// onboardRoot reports whether the lifecycle configuration grants the mode onboard on exactly projects.clone_root (ADR-033 section 6: the clone root IS a
// lifecycle root with the mode onboard). An absent lifecycle configuration is "no"; an invalid one was already refused by openLifecycle.
func onboardRoot(env func(string) string, uid int, cloneRoot string) bool {
	cfg, _, err := lifecycleConfig(env, uid)
	if err != nil || cfg == nil {
		return false
	}
	for _, r := range cfg.Roots {
		if r.Path == cloneRoot && r.Allows(lifecycle.ModeOnboard) {
			return true
		}
	}
	return false
}

// onboardingEnabled is the one decision shared by the start, `config check` and doctor's expected tool list: this process registers onboard_repository.
func onboardingEnabled(env func(string) string, uid int, cfg *projects.Config, readOnly bool) bool {
	return cfg != nil && !readOnly && onboardRoot(env, uid, cfg.CloneRoot)
}

// sessionRoot reports whether the lifecycle configuration lets the projects service create the OpenCode session of an onboarded project (ADR-033 S3): the
// clone root must also have the mode create and a max_depth of at least 1, because the session is created through the ordinary create_session path for
// <clone_root>/<name>. why is a closed phrase for `config check`.
func sessionRoot(env func(string) string, uid int, cloneRoot string) (ok bool, why string) {
	cfg, _, err := lifecycleConfig(env, uid)
	if err != nil || cfg == nil {
		return false, "there is no lifecycle configuration"
	}
	for _, r := range cfg.Roots {
		if r.Path != cloneRoot {
			continue
		}
		switch {
		case !r.Allows(lifecycle.ModeCreate):
			return false, "the clone root has no create mode"
		case r.MaxDepth < 1:
			return false, "the clone root has max_depth 0 (a project directory is one level down)"
		}
		return true, ""
	}
	return false, "the clone root is not a lifecycle root"
}

// enabledHarnesses is the set of harnesses this process runs: OpenCode always, Claude Code only when its adapter is wired.
func enabledHarnesses(claudeEnabled bool) map[string]bool {
	return map[string]bool{projects.HarnessOpenCode: true, projects.HarnessClaude: claudeEnabled}
}

// openProjects validates the configuration and opens the registry. `cirak config check` uses projects.FromEnv and the same Open, so the check and
// the start share one validator (ADR-027 section 1.5).
func openProjects(env func(string) string, claudeEnabled, readOnly bool) (*projectsWiring, error) {
	cfg, err := projects.FromEnv(env)
	if err != nil || cfg == nil {
		return nil, err
	}
	uid := os.Geteuid()
	if cfg.CredentialHelper != "" && !onboardRoot(env, uid, cfg.CloneRoot) {
		return nil, fmt.Errorf("projects: %s is set but %s is not a lifecycle root with mode onboard in %s: the clones it configures could never run", projects.EnvCredentialHelper, projects.EnvCloneRoot, lifecycle.EnvConfig)
	}
	enabled := enabledHarnesses(claudeEnabled)
	onboard := onboardingEnabled(env, uid, cfg, readOnly)
	if onboard {
		// the clone root itself and the credential files are Lstat-ed at START (ADR-033 sections 4 and 5), before any request
		if err := projects.CheckCloneRoot(cfg.CloneRoot); err != nil {
			return nil, fmt.Errorf("projects: %w", err)
		}
		if err := projects.CheckCredential(cfg); err != nil {
			return nil, fmt.Errorf("projects: %w", err)
		}
	}
	reg, err := projects.Open(cfg, enabled, onboard)
	if err != nil {
		return nil, fmt.Errorf("projects: %w", err)
	}
	w := &projectsWiring{cfg: cfg, reg: reg}
	w.wireCloneKey(env)
	if onboard {
		git, _ := exec.LookPath("git") // an absent git is not a start refusal: the tool answers UPSTREAM_FAILURE (git_unavailable) and `config check` warns
		cloner := projects.NewCloner(cfg, reg, &projects.ExecRunner{Path: git})
		if err := cloner.RemoveStaleHomes(); err != nil {
			reg.Close()
			return nil, fmt.Errorf("projects: removing a stale private git home: %w", err)
		}
		w.onboard = projects.NewService(cfg, reg, cloner, enabled)
		if f := forgetOwnKeyOf(cfg); f != nil {
			w.onboard.ForgetKey = f // PROJECT-KEY (D211): a project onboarded under a new name does not inherit a key an earlier one left
		}
	}
	return w, nil
}

// wireCloneKey makes the console's key for reading private projects known to the clones and fetches of this process (CLONE-KEY, D210): while a usable key is stored, git is given Cirak's own
// credential helper for the allowed organisations; the operator's helper, when set, wins. Only a process that may write the registry directory also takes the key from the console.
func (w *projectsWiring) wireCloneKey(env func(string) string) {
	ck := projects.NewCloneKey(w.cfg.RegistryDir, env(projects.EnvPublishCredentialFile))
	w.cloneKeyView = ck
	if w.reg.Writable() {
		w.cloneKey = ck
	}
	self, err := os.Executable()
	if err != nil {
		return
	}
	w.cfg.KeyHelper = func() string {
		if !ck.Usable() {
			return ""
		}
		return projects.CloneKeyHelper(self, w.cfg.RegistryDir, w.cfg.RemoteAllow)
	}
}

// apply registers list_projects (and onboard_repository when onboarding is enabled) on the server. A nil wiring changes nothing. sessions is true when the
// clone root can create sessions (sessionRoot), claudeRootReady tells whether the Claude adapter admits sessions by root (nil: no Claude step); together they
// turn on the session step after a clone (ADR-033 S3).
func (w *projectsWiring) apply(s *mcp.Server, sessions bool, claudeRootReady func(dir string) bool) {
	if w == nil {
		return
	}
	// Instructions (ADR-033 S4): the words on get_session / get_repository, and the first-execution preamble of a trust_instructions project; only the
	// registry's writer process records the flag, so a process that is not the writer never sends the preamble.
	s.Projects = &mcp.ProjectsConfig{Registry: w.reg, Max: w.cfg.MaxProjects, Instructions: w.reg}
	if w.cleanup != nil {
		s.Projects.Cleanup = cleanupTools{w.cleanup} // the tools get Request and View; the service's Decide is not in their interface
	}
	if w.room != nil {
		s.Projects.Room = w.room
	}
	if w.onboard != nil {
		s.Projects.Onboarder = w.onboard // only a non-nil service: a nil *Service in the interface would register a tool that panics
		w.onboard.OnFinish(s.AuditOnboardResult)
		var sc projects.SessionCreator // a nil interface, never a typed nil
		if sessions {
			sc = s.ProjectSessions(w.cfg.CloneRoot)
		}
		w.onboard.SetSessions(sc, claudeRootReady)
	}
}

// Close stops a running clone, then releases the registry. It is safe on a nil wiring.
func (w *projectsWiring) Close() {
	if w != nil && w.onboard != nil {
		w.onboard.Close()
	}
	if w != nil && w.reg != nil {
		w.reg.Close()
	}
}

// summary is the startup log line: counts only, no path, no organisation list beyond its size.
func (w *projectsWiring) summary() string {
	if w == nil {
		return "projects are off"
	}
	tools := "list_projects"
	if w.onboard != nil {
		tools += " and onboard_repository"
	}
	return fmt.Sprintf("projects: %s registered, %d project(s), %d allowlisted organisation(s), cap %d", tools, w.reg.Len(), len(w.cfg.RemoteAllow), w.cfg.MaxProjects)
}

// checkProjects is the `config check` section: the same validators as the start.
func checkProjects(rep *report, env func(string) string, readOnly bool) {
	cfg, err := projects.FromEnv(env)
	if err != nil {
		rep.refuse("projects: %v", err)
		return
	}
	if cfg == nil {
		rep.ok("projects are off")
		return
	}
	uid := os.Geteuid()
	rootOK := onboardRoot(env, uid, cfg.CloneRoot)
	if cfg.CredentialHelper != "" && !rootOK {
		rep.refuse("projects: %s is set but %s is not a lifecycle root with mode onboard in %s: the clones it configures could never run", projects.EnvCredentialHelper, projects.EnvCloneRoot, lifecycle.EnvConfig)
		return
	}
	onboard := onboardingEnabled(env, uid, cfg, readOnly)
	if onboard {
		if err := projects.CheckCloneRoot(cfg.CloneRoot); err != nil {
			rep.refuse("projects: %v", err)
			return
		}
		if err := projects.CheckCredential(cfg); err != nil {
			rep.refuse("projects: %v", err)
			return
		}
	}
	reg, err := projects.Open(cfg, enabledHarnesses(env("CIRAK_CLAUDE_COMMAND") != ""), false)
	if err != nil {
		rep.refuse("projects: %v", err)
		return
	}
	defer reg.Close()
	for _, w := range reg.Warnings() {
		rep.warn("projects: %s", w)
	}
	rep.ok("projects (%d registered, %d allowlisted organisation(s), cap %d)", reg.Len(), len(cfg.RemoteAllow), cfg.MaxProjects)
	switch {
	case onboard:
		if ok, why := sessionRoot(env, uid, cfg.CloneRoot); !ok {
			rep.warn("projects: OpenCode sessions of onboarded projects are not created (%s): a project stays cloned until %s is a lifecycle root with the modes onboard and create and max_depth 1", why, projects.EnvCloneRoot)
		}
		rep.ok("projects onboarding: onboard_repository registered (the clone root is a lifecycle root with mode onboard; clone timeout %s, size bound %d bytes, %d clone(s) an hour)",
			cfg.CloneTimeout, cfg.CloneMaxBytes, cfg.OnboardPerHour)
		if cfg.CredentialFile != "" && cfg.CredentialHelper == "" {
			rep.warn("projects.credential_file is set without projects.credential_helper: nothing reads the token, so clones are anonymous (public repositories only)")
		}
		if cfg.CredentialFile == "" {
			rep.ok("projects onboarding is anonymous: no credential is configured (public repositories only)")
		}
		if _, err := exec.LookPath("git"); err != nil {
			rep.warn("git is not on PATH: onboard_repository will answer UPSTREAM_FAILURE (git_unavailable) until it is installed")
		}
	case readOnly:
		rep.ok("projects onboarding is not registered in a read-only process")
	default:
		rep.ok("projects onboarding is off: the clone root is not a lifecycle root with mode onboard (list_projects only)")
	}
}

// projectSessionsEnabled reports whether the session step after a clone can run in this process: onboarding is on and the clone root can create sessions.
func projectSessionsEnabled(env func(string) string, w *projectsWiring) bool {
	if w == nil || w.onboard == nil {
		return false
	}
	ok, _ := sessionRoot(env, os.Geteuid(), w.cfg.CloneRoot)
	return ok
}

// directoryAllowed is the policy's directory check; a variable only so a test can make it fail (a check that does not complete is never "allowed").
var directoryAllowed = (*security.Policy).DirectoryAllowed

// claudeRootCheck is the Claude step's proof of ADR-033 S3 (review #1058 P2): it answers, for ONE project directory, whether Claude Code would accept a
// session there. Claude root admission must be on (single-user mode, the adapter wired), the directory must be canonical and inside acl.roots (the policy's
// own check, the one the runner repeats before every start), and it must overlap no entry of the Claude deny list (the runner refuses such a root). A lifecycle
// root grants nothing to the existing tools, so being the clone root proves none of it. Every doubt is "no": the step then reports root_not_allowed.
func claudeRootCheck(env, sys func(string) string, claudeOn bool, policy *security.Policy, cfgPath string) func(dir string) bool {
	return func(dir string) bool {
		if !claudeOn || policy == nil || !policy.ClaudeRootAdmission() || !filepath.IsAbs(dir) {
			return false
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if ok, err := directoryAllowed(policy, ctx, dir); err != nil || !ok {
			return false
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		entries, err := claudecode.SingleUserDenyEntries(home, claudeDenyList(env, sys, home, cfgPath))
		if err != nil {
			return false
		}
		for _, e := range entries {
			if claudecode.PathsOverlap(dir, e) {
				return false
			}
		}
		return true
	}
}

// checkProjectsRoot warns, in `config check`, when the Claude adapter is configured and projects.clone_root lies outside every acl.roots root: Claude Code never
// admits a session there, so a claudecode project would report root_not_allowed (review #1058 P2).
func checkProjectsRoot(rep *report, env func(string) string, roots []string) {
	cfg, err := projects.FromEnv(env)
	if err != nil || cfg == nil || env("CIRAK_CLAUDE_COMMAND") == "" {
		return
	}
	cloneReal := cfg.CloneRoot
	if r, rerr := filepath.EvalSymlinks(cfg.CloneRoot); rerr == nil {
		cloneReal = r
	}
	for _, a := range roots {
		if isAncestorOrSame(a, cfg.CloneRoot) || isAncestorOrSame(a, cloneReal) {
			return
		}
		if r, rerr := filepath.EvalSymlinks(a); rerr == nil && (isAncestorOrSame(r, cfg.CloneRoot) || isAncestorOrSame(r, cloneReal)) {
			return
		}
	}
	rep.warn("projects: %s is outside every acl.roots root: Claude Code never admits a session there, so a project that uses claudecode reports root_not_allowed (a lifecycle root grants nothing to the existing tools)", projects.EnvCloneRoot)
}
