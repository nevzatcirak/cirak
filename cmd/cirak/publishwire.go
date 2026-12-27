package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strconv"

	"github.com/nevzatcirak/cirak/internal/lifecycle"
	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/publish"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// PUB-1 (ADR-022 A3, task #2137): publish_branch, off by default. It is registered only when ALL of these hold, and a configuration that names the key but not the rest is a refusal to start
// (never "start without it"): publish.enabled = 1, the projects service and the workspace runtime exist, the clone root is a lifecycle root with the mode `publish`, and the publish token file and
// its helper pass the same checks as the projects' own (a regular 0600 file of the service user, a helper nobody else can write). The token is a SEPARATE Bridge-held write token: it is not
// projects.credential_file (read-only) and not the console's GitHub connection (that is a container secret).

func publishOn(env func(string) string) bool { return env("CIRAK_PUBLISH_ENABLED") == "1" }

// publishRoot reports whether the lifecycle configuration grants the mode publish on exactly projects.clone_root.
func publishRoot(env func(string) string, uid int, cloneRoot string) bool {
	cfg, _, err := lifecycleConfig(env, uid)
	if err != nil || cfg == nil {
		return false
	}
	for _, r := range cfg.Roots {
		if r.Path == cloneRoot && r.Allows(lifecycle.ModePublish) {
			return true
		}
	}
	return false
}

func envInt(env func(string) string, key string, def int) int {
	if n, err := strconv.Atoi(env(key)); err == nil && n > 0 {
		return n
	}
	return def
}

// publishConfig is the publisher's configuration from the validated environment.
func publishConfig(env func(string) string, pcfg *projects.Config) publish.Config {
	c := publish.Config{Enabled: true, CredentialFile: env("CIRAK_PUBLISH_CREDENTIAL_FILE"), Helper: env("CIRAK_PUBLISH_CREDENTIAL_HELPER"),
		MaxBundleBytes: int64(envInt(env, "CIRAK_PUBLISH_MAX_BUNDLE_BYTES", publish.DefaultMaxBundleBytes)), MaxCommits: envInt(env, "CIRAK_PUBLISH_MAX_COMMITS", publish.DefaultMaxCommits),
		MaxPaths: publish.DefaultMaxPaths, MaxPerHour: envInt(env, "CIRAK_PUBLISH_MAX_PER_HOUR", publish.DefaultMaxPerHour), RegistryDir: pcfg.RegistryDir, CloneRoot: pcfg.CloneRoot,
		CloneMaxBytes:   pcfg.CloneMaxBytes,
		MaxObjectBytes:  int64(envInt(env, "CIRAK_PUBLISH_MAX_OBJECT_BYTES", publish.DefaultMaxObjectBytes)),
		SameUserHarness: sameUserHarness(env), AcceptSameUser: env("CIRAK_PUBLISH_ACCEPT_SAME_USER") == "1"}
	if sw := newPublishSwitches(env, pcfg); sw != nil {
		c.Switches = sw // PUB-3: both switches off until a person turns them on in the console; a nil store is never stored as a typed nil
	}
	return c
}

// newPublishSwitches is the store of the console's two switches and of the token form (PUB-3), or nil when publishing is not on or has no credential file to write. The same-user flag is the
// guard's own (D155, D156): switching ON where a harness with a shell may run as the Bridge's user needs the operator's statement of both conditions.
func newPublishSwitches(env func(string) string, pcfg *projects.Config) *publish.Switches {
	if !publishOn(env) || pcfg == nil || pcfg.RegistryDir == "" || env("CIRAK_PUBLISH_CREDENTIAL_FILE") == "" {
		return nil
	}
	return publish.NewSwitches(pcfg.RegistryDir, env("CIRAK_PUBLISH_CREDENTIAL_FILE"), sameUserHarness(env))
}

// publishAdmin is the console's PublishAdmin over the store; nil (a nil interface, never a typed nil) when there is no store.
func publishAdmin(env func(string) string, pw *projectsWiring) projects.PublishAdmin {
	if pw == nil {
		return nil
	}
	sw := newPublishSwitches(env, pw.cfg)
	if sw == nil {
		return nil
	}
	return publishAdminAdapter{sw}
}

type publishAdminAdapter struct{ sw *publish.Switches }

func (a publishAdminAdapter) SetToken(token, expires, operator string) error {
	return a.sw.SetToken(token, expires, operator)
}
func (a publishAdminAdapter) ClearToken(operator string) error { return a.sw.ClearToken(operator) }
func (a publishAdminAdapter) SetOperator(on, one, main bool, operator string) error {
	return a.sw.SetOperator(on, publish.Statement{OneRepository: one, MainRuleset: main}, operator)
}
func (a publishAdminAdapter) SetProject(name string, on, publicOK bool, operator string) error {
	return a.sw.SetProject(name, on, publicOK, operator)
}

// sameUserHarness is true where a harness with a shell may run as the Bridge's own user, or where that cannot be known (D155, review #2161 P2-1): Claude in single_user mode, an OpenCode that is
// configured (ADR-033 section 4: in the live deployment its file tools run as the same user as Cirak and no code can tell the OS user it runs as), or a Claude mode that cannot be read. The
// publishing credential file belongs to the Bridge's user, so what the agent's shell can read, the agent can read: "never in a container" is not "out of every agent's reach". Only a Claude in
// two_user mode and no OpenCode is known to be safe.
func sameUserHarness(env func(string) string) bool {
	m, err := claudeModeOf(env)
	if err != nil || (m == claudeModeSingleUser && env("CIRAK_CLAUDE_COMMAND") != "") {
		return true
	}
	for _, k := range []string{"OPENCODE_URL", "OPENCODE_SERVER_USERNAME", "OPENCODE_SERVER_PASSWORD", "OPENCODE_SERVER_PASSWORD_FILE", "CIRAK_OPENCODE_PASSWORD_CREDENTIAL", "CIRAK_OPENCODE_AGENTS", "CIRAK_OPENCODE_MODELS"} {
		if env(k) != "" {
			return true
		}
	}
	return false
}

// publishExposedSentence is what `cirak doctor`, `config check` and the console say, in one sentence (D155).
const publishExposedSentence = "publishing is refused while a harness (Claude in single_user mode, or an OpenCode, which cannot be told apart from the Bridge's own user) may run with a shell as the Bridge's own user: the agent can read the publishing token file; set publish.accept_same_user = 1 only when BOTH hold: the token is a fine-grained token scoped to ONE repository, and `main` of that repository is protected by a ruleset (the Bridge cannot verify either, and an agent that reads the token can still write the other branches of that repository; never in a container is not out of every agent's reach)"

// checkPublishHost is the doctor's line on publishing.
func checkPublishHost(rep *report, env func(string) string) {
	if !publishOn(env) {
		return
	}
	switch {
	case !sameUserHarness(env):
		rep.ok("publishing: on; no harness that can share the Bridge's user is configured")
	case env("CIRAK_PUBLISH_ACCEPT_SAME_USER") == "1":
		rep.warn("publishing: on with a harness as the Bridge's own user; the operator has stated that the token file is in the agent's reach, that the token is a fine-grained token of ONE repository and that `main` of it is protected by a ruleset (the Bridge cannot verify either)")
	default:
		rep.refuse("%s", publishExposedSentence)
	}
}

// checkPublish is the start-time refusal (and `config check`'s): the conditions of the paragraph above.
func checkPublish(env func(string) string, uid int, pw *projectsWiring, rt *workspaceRuntime) error {
	if !publishOn(env) {
		return nil
	}
	switch {
	case pw == nil || pw.cfg == nil || pw.reg == nil:
		return errors.New("publish.enabled is set but the projects service is not configured")
	case rt == nil || rt.Provider() == nil || rt.Registry() == nil:
		return errors.New("publish.enabled is set but there is no workspace runtime (the bundle is made in a helper container)")
	case !publishRoot(env, uid, pw.cfg.CloneRoot):
		return fmt.Errorf("publish.enabled is set but %s is not a lifecycle root with mode publish", pw.cfg.CloneRoot)
	case env("CIRAK_PUBLISH_CREDENTIAL_FILE") == "" || env("CIRAK_PUBLISH_CREDENTIAL_HELPER") == "":
		return errors.New("publish.enabled needs publish.credential_file and publish.credential_helper")
	case sameUserHarness(env) && env("CIRAK_PUBLISH_ACCEPT_SAME_USER") != "1":
		return errors.New(publishExposedSentence)
	case env("CIRAK_PUBLISH_CREDENTIAL_FILE") == pw.cfg.CredentialFile:
		return errors.New("publish.credential_file must not be projects.credential_file: the publish token is a separate write token")
	}
	if err := projects.CheckCredential(&projects.Config{CredentialFile: env("CIRAK_PUBLISH_CREDENTIAL_FILE"), CredentialHelper: env("CIRAK_PUBLISH_CREDENTIAL_HELPER")}); err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	return nil
}

// publishAdapter is the mcp.PublishRunner over the publisher: it resolves the project's remote from the registry and the workspace's id from the workspace records (never from Chat).
type publishAdapter struct {
	pub *publish.Publisher
	reg interface {
		Get(string) (projects.Entry, bool)
	}
	allow []string
	recs  func(context.Context) ([]workspace.Record, error)
}

func (a *publishAdapter) Publish(ctx context.Context, principal, project, ws, agent string) (mcp.PublishResult, error) {
	fail := func(w string) error {
		return &mcp.PublishFailure{Word: w, Sentence: (&publish.Error{Word: w}).Sentence()}
	}
	e, ok := a.reg.Get(project)
	if !ok {
		return mcp.PublishResult{}, fail(publish.WordNoCommits)
	}
	rem, err := projects.ParseRemote(e.Remote, a.allow)
	if err != nil {
		return mcp.PublishResult{}, fail(publish.WordBadBundle)
	}
	recs, err := a.recs(ctx)
	if err != nil {
		return mcp.PublishResult{}, fail(publish.WordUnreachable)
	}
	var id workspace.ID
	for _, r := range recs {
		if r.Binding.Project == project && r.Binding.Name() == ws && r.Status != workspace.StatusDeleted {
			id = r.ID
			break
		}
	}
	if id == "" {
		return mcp.PublishResult{}, fail(publish.WordNoCommits)
	}
	res, perr := a.pub.Publish(ctx, publish.Request{Principal: principal, Project: project, Remote: rem, Workspace: ws, WorkspaceID: id, Agent: agent})
	if perr != nil {
		return mcp.PublishResult{}, fail(perr.Word)
	}
	return mcp.PublishResult{Branch: res.Branch, Base: res.Base, Tip: res.Tip, Commits: res.Commits, Bytes: res.Bytes}, nil
}

// wirePublish registers publish_branch on the server when publishing is on and the process may write. It returns the start refusal, if any.
func wirePublish(env func(string) string, uid int, s *mcp.Server, pw *projectsWiring, rt *workspaceRuntime, readOnly bool) error {
	if !publishOn(env) {
		return nil
	}
	if err := checkPublish(env, uid, pw, rt); err != nil {
		return err
	}
	if readOnly || s == nil || s.Projects == nil {
		return nil // a read-only process registers no mutation
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return errors.New("publish.enabled is set but there is no git")
	}
	if _, err := os.Stat(pw.cfg.RegistryDir); err != nil {
		return fmt.Errorf("publish: the registry directory: %w", err)
	}
	cfg := publishConfig(env, pw.cfg)
	pub := publish.New(func() publish.Config { return cfg }, rt.Provider(), &publish.ExecGit{Path: git}, slog.Default())
	s.Projects.Publisher = &publishAdapter{pub: pub, reg: pw.reg, allow: pw.cfg.RemoteAllow, recs: rt.Registry().List}
	return nil
}
