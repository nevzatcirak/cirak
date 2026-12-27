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
	return publish.Config{Enabled: true, CredentialFile: env("CIRAK_PUBLISH_CREDENTIAL_FILE"), Helper: env("CIRAK_PUBLISH_CREDENTIAL_HELPER"),
		MaxBundleBytes: int64(envInt(env, "CIRAK_PUBLISH_MAX_BUNDLE_BYTES", publish.DefaultMaxBundleBytes)), MaxCommits: envInt(env, "CIRAK_PUBLISH_MAX_COMMITS", publish.DefaultMaxCommits),
		MaxPaths: publish.DefaultMaxPaths, MaxPerHour: envInt(env, "CIRAK_PUBLISH_MAX_PER_HOUR", publish.DefaultMaxPerHour), RegistryDir: pcfg.RegistryDir, CloneRoot: pcfg.CloneRoot,
		CloneMaxBytes:   pcfg.CloneMaxBytes,
		MaxObjectBytes:  int64(envInt(env, "CIRAK_PUBLISH_MAX_OBJECT_BYTES", publish.DefaultMaxObjectBytes)),
		SameUserHarness: sameUserHarness(env), AcceptSameUser: env("CIRAK_PUBLISH_ACCEPT_SAME_USER") == "1",
		MaxOpenPRs: envInt(env, "CIRAK_PUBLISH_MAX_OPEN_PULL_REQUESTS", publish.DefaultMaxOpenPRs)}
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
const publishExposedSentence = "publishing is refused while a harness (Claude in single_user mode, or an OpenCode, which cannot be told apart from the Bridge's own user) may run with a shell as the Bridge's own user: the agent can read the publishing token file; set publish.accept_same_user = 1 only when you know that and `main` of the repository is protected (never in a container is not out of every agent's reach)"

// checkPublishHost is the doctor's line on publishing.
func checkPublishHost(rep *report, env func(string) string) {
	if !publishOn(env) {
		return
	}
	switch {
	case !sameUserHarness(env):
		rep.ok("publishing: on; no harness that can share the Bridge's user is configured")
	case env("CIRAK_PUBLISH_ACCEPT_SAME_USER") == "1":
		rep.warn("publishing: on with a harness as the Bridge's own user; the operator has accepted that the token file is in the agent's reach and that `main` must be protected")
	default:
		rep.refuse("%s", publishExposedSentence)
	}
}

// openPRBound is publish.max_open_pull_requests unset (the default, 10) or 1 to 100 (PUB-2).
func openPRBound(v string) bool {
	if v == "" {
		return true
	}
	n, err := strconv.Atoi(v)
	return err == nil && n >= 1 && n <= 100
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
	case !openPRBound(env("CIRAK_PUBLISH_MAX_OPEN_PULL_REQUESTS")):
		return errors.New("publish.max_open_pull_requests must be 1 to 100 (the open pull requests are counted from one page of GitHub's list)")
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

func (a *publishAdapter) Publish(ctx context.Context, q mcp.PublishRequest) (mcp.PublishResult, error) {
	principal, project, ws, agent := q.Principal, q.Project, q.Workspace, q.Agent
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
	req := publish.Request{Principal: principal, Project: project, Remote: rem, Workspace: ws, WorkspaceID: id, Agent: agent, Key: q.Key}
	if q.PR != nil {
		req.PR = &publish.PullRequest{Title: q.PR.Title, Body: q.PR.Body, Draft: q.PR.Draft}
	}
	res, perr := a.pub.Publish(ctx, req)
	if perr != nil {
		return mcp.PublishResult{}, fail(perr.Word)
	}
	out := mcp.PublishResult{Branch: res.Branch, Base: res.Base, Tip: res.Tip, Commits: res.Commits, Bytes: res.Bytes, Replayed: res.Replayed}
	if pr := res.PR; pr != nil {
		out.PR = &mcp.PublishPRResult{Number: pr.Number, URL: pr.URL, Draft: pr.Draft, Existing: pr.Existing, Word: pr.Word}
		if pr.Word != "" {
			out.PR.Sentence = publish.PRFailedSentence(pr.Word)
		}
	}
	return out, nil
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
	pub.UseGitHub(publish.NewGitHub()) // PUB-2: the two pull request calls to api.github.com
	s.Projects.Publisher = &publishAdapter{pub: pub, reg: pw.reg, allow: pw.cfg.RemoteAllow, recs: rt.Registry().List}
	return nil
}
