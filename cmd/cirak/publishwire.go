package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"time"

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
		SameUserHarness: sameUserHarness(env), AcceptSameUser: env("CIRAK_PUBLISH_ACCEPT_SAME_USER") == "1",
		MaxOpenPRs: envInt(env, "CIRAK_PUBLISH_MAX_OPEN_PULL_REQUESTS", publish.DefaultMaxOpenPRs)}
	if self, err := os.Executable(); err == nil {
		c.Binary = self // PROJECT-KEY: the helper of a project's own key is this binary
	}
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
	sw := publish.NewSwitches(pcfg.RegistryDir, env("CIRAK_PUBLISH_CREDENTIAL_FILE"), sameUserHarness(env))
	sw.AcceptSameUser = env("CIRAK_PUBLISH_ACCEPT_SAME_USER") == "1" // PROJECT-KEY: without it a project's own key is not taken where the agent may read it
	return sw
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
	cfg := publishConfig(env, pw.cfg)
	// MRG-2: the merger of level "ask" (the person's click). It reads the project's token through the same credential helper as the publisher, only for the call of the click.
	mg := publish.NewMerger(pw.cfg.RegistryDir, publish.MergeTokenReader(func() publish.Config { return cfg }), publish.NewGitHub(), slog.Default())
	mg.Setting = sw.MergeSetting // Chat's request reads the setting itself (FIX-2498)
	return publishAdminAdapter{sw: sw, registryDir: pw.cfg.RegistryDir, merger: mg, allow: pw.cfg.RemoteAllow}
}

type publishAdminAdapter struct {
	sw          *publish.Switches
	registryDir string
	merger      *publish.Merger
	allow       []string
}

// SetMerge is the project's merging from Chat (MRG-2): "off" or "ask" with the method, for the remote the project has now.
func (a publishAdminAdapter) SetMerge(name, level, method, remote, operator string) error {
	return a.sw.SetMerge(name, level, method, remote, operator)
}

// Decide is the person's click on one request (MRG-2). The setting is read again here: a request waits only while merging is still set to ask for this repository and this token.
func (a publishAdminAdapter) Decide(ctx context.Context, name, request, action, operator, remote string) projects.MergeDecision {
	rem, err := projects.ParseRemote(remote, a.allow)
	if err != nil || a.merger == nil {
		return projects.MergeDecision{Word: publish.WordMergeProjectOff}
	}
	level, method, err := a.sw.MergeSetting(name, remote)
	if err != nil || level != "ask" {
		return projects.MergeDecision{Word: publish.WordMergeProjectOff}
	}
	d := a.merger.Decide(ctx, name, request, action, operator, rem, method)
	return projects.MergeDecision{Word: d.Word, Merged: d.Merged, Declined: d.Declined}
}

func (a publishAdminAdapter) SetToken(token, expires, operator string) error {
	return a.sw.SetToken(token, expires, operator)
}
func (a publishAdminAdapter) ClearToken(operator string) error { return a.sw.ClearToken(operator) }

// PROJECT-KEY (#2717): the choice of a project's key, and its own key's value and removal (projects.ProjectKeyAdmin).
func (a publishAdminAdapter) SetKeyChoice(name string, own bool, operator string) error {
	return a.sw.SetKeyChoice(name, own, operator)
}
func (a publishAdminAdapter) SetProjectKey(name, remote, token, expires, operator string) error {
	return a.sw.SetProjectKey(name, remote, token, expires, operator)
}
func (a publishAdminAdapter) ClearProjectKey(name, operator string) error {
	return a.sw.ClearProjectKey(name, operator)
}
func (a publishAdminAdapter) SetOperator(on, one, main bool, operator string) error {
	return a.sw.SetOperator(on, publish.Statement{OneRepository: one, MainRuleset: main}, operator)
}
func (a publishAdminAdapter) SetProject(name string, on, publicOK bool, operator string) error {
	return a.sw.SetProject(name, on, publicOK, operator)
}

// Forget removes the record of one branch the Bridge made; the branch on GitHub is not touched. It shares the project's lock with every publication of this process.
func (a publishAdminAdapter) Forget(name, workspace, agent, operator string) (int, error) {
	n, err := publish.ForgetRecord(a.registryDir, name, workspace, agent)
	switch {
	case errors.Is(err, publish.ErrBusy):
		return 0, &publish.Refusal{Reason: "busy"}
	case err != nil:
		return 0, &publish.Refusal{Reason: publish.ReasonStore}
	}
	return n, nil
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

// publishTokenSoon is how near an expiry the doctor warns of (PUB-3: nothing is enforced at the expiry; GitHub refuses the token then).
const publishTokenSoon = 14 * 24 * time.Hour

// checkPublishState is the doctor's lines on the console's two switches and the token's expiry (PUB-3). It reads only the Bridge's own two files.
func checkPublishState(rep *report, env func(string) string, now time.Time) {
	dir := env(projects.EnvRegistryDir)
	if dir == "" || env("CIRAK_PUBLISH_CREDENTIAL_FILE") == "" {
		return
	}
	sw := publish.NewSwitches(dir, env("CIRAK_PUBLISH_CREDENTIAL_FILE"), sameUserHarness(env))
	sw.SetClock(func() time.Time { return now })
	st, err := sw.Status()
	if err != nil {
		rep.warn("publishing: the state of the console's switches (%s in the registry directory) cannot be read; the publisher answers publish_off until it can", "publish_switches.json")
		return
	}
	if st.OperatorOn {
		rep.ok("publishing: the operator's switch is on (each project has its own, off until it is turned on)")
	} else {
		rep.ok("publishing: the operator's switch is off (the console's Publishing card turns it on)")
	}
	file := env("CIRAK_PUBLISH_CREDENTIAL_FILE")
	unusable := false                     // a warning was given about the token file or its directory: "not set up yet" is then not said again as ok
	if !projects.CredentialAbsent(file) { // present in any state, an empty file included
		if err := projects.CheckCredentialFile(file, "publish.credential_file"); err != nil {
			unusable = true
			how := "enter the token again in the console's Publishing card, which writes the file afresh"
			if fi, lerr := os.Lstat(file); lerr == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o077 != 0 {
				// NITS-26 (WALK-UP25 P3-5): a token that others could read may have been read: the same words as the notes and the runbook
				how = "others could read this file, so treat its token as leaked: revoke it at GitHub, then enter a new one in the console's Publishing card, which writes the file afresh"
			}
			if fi, lerr := os.Lstat(file); lerr == nil && !fi.Mode().IsRegular() {
				how = "it is a link, a directory or another kind of file, which the Bridge never writes through: remove it on the host, then enter the token in the console's Publishing card"
			}
			rep.warn("publishing: the token file is there but the Bridge will not use it (%v); %s", err, how)
		}
	} else if err := projects.CheckCredentialDir(file, "publish.credential_file"); err != nil {
		unusable = true
		rep.warn("publishing: the directory of the token file is not usable (%v); the console's form cannot write the token there until it exists, is the service user's and is not writable by others", err)
	}
	switch {
	case !st.TokenSet && unusable:
		// the warning above says why; a second line would say the same twice
	case !st.TokenSet:
		// D158 (FIX-2215 P2-2): the token is entered in the console AFTER the start, so "no token yet" is the normal state of a correct first setup: an ok line, never a warning (a warning
		// would end `config check` with exit 1 on every new install)
		rep.ok("publishing: not set up yet: no token is set; enter it in the console's Publishing card (write-only), or nothing can be published")
	case st.TokenExpired:
		rep.warn("publishing: the token expired on %s; GitHub no longer accepts it; replace it in the console's Publishing card", st.TokenExpires)
	case st.TokenExpires == "":
		rep.ok("publishing: a token is set; no expiry was said")
	default:
		if exp, perr := time.Parse("2006-01-02", st.TokenExpires); perr == nil && exp.Sub(now) < publishTokenSoon {
			rep.warn("publishing: the token expires on %s (within 14 days); replace it in the console's Publishing card", st.TokenExpires)
		} else {
			rep.ok("publishing: a token is set; it expires on %s", st.TokenExpires)
		}
	}
}

// checkPublishHost is the doctor's line on publishing.
func checkPublishHost(rep *report, env func(string) string) {
	if !publishOn(env) {
		return
	}
	checkPublishState(rep, env, time.Now())
	switch {
	case !sameUserHarness(env):
		rep.ok("publishing: on; no harness that can share the Bridge's user is configured")
	case env("CIRAK_PUBLISH_ACCEPT_SAME_USER") == "1":
		rep.warn("publishing: on with a harness as the Bridge's own user; the operator has stated that the token file is in the agent's reach, that the token is a fine-grained token of ONE repository and that `main` of it is protected by a ruleset (the Bridge cannot verify either)")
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

// publishNoRuntimeSentence is the start's refusal when no workspace runtime was made (the provider is not docker, or the process is read-only), which `config check` says too.
const publishNoRuntimeSentence = "publish.enabled is set but there is no workspace runtime (the bundle is made in a helper container): set workspace.provider to docker, in a process that can write (not read-only)"

// publishRuntimeExpected is whether the start makes a workspace runtime from this environment: startWorkspaces returns none unless workspace.provider is docker and the process can write.
func publishRuntimeExpected(env func(string) string, readOnly bool) bool {
	return env("CIRAK_WORKSPACE_PROVIDER") == "docker" && !readOnly
}

// checkPublish is the start-time refusal: the presence of the services it needs, then the one set of rules (checkPublishRules) that `config check` runs too.
func checkPublish(env func(string) string, uid int, pw *projectsWiring, rt *workspaceRuntime) error {
	if !publishOn(env) {
		return nil
	}
	switch {
	case pw == nil || pw.cfg == nil || pw.reg == nil:
		return errors.New("publish.enabled is set but the projects service is not configured")
	case rt == nil || bundlerOf(rt.Provider()) == nil || rt.Registry() == nil:
		return errors.New(publishNoRuntimeSentence)
	}
	return checkPublishRules(env, uid, pw.cfg)
}

// checkPublishRules is every rule of the start about the configuration of publishing that needs no running service (CHECK-25, task #2213): the start and `cirak config check` call this one
// function, so that the host script, which swaps a configuration in only when `config check` passes, never swaps in one the Bridge refuses to start with. It reads no token.
func checkPublishRules(env func(string) string, uid int, pcfg *projects.Config) error {
	switch {
	case !publishRoot(env, uid, pcfg.CloneRoot):
		return fmt.Errorf("publish.enabled is set but %s is not a lifecycle root with mode publish", pcfg.CloneRoot)
	case env("CIRAK_PUBLISH_CREDENTIAL_FILE") == "" || env("CIRAK_PUBLISH_CREDENTIAL_HELPER") == "":
		return errors.New("publish.enabled needs publish.credential_file and publish.credential_helper")
	case sameUserHarness(env) && env("CIRAK_PUBLISH_ACCEPT_SAME_USER") != "1":
		return errors.New(publishExposedSentence)
	case env("CIRAK_PUBLISH_CREDENTIAL_FILE") == pcfg.CredentialFile:
		return errors.New("publish.credential_file must not be projects.credential_file: the publish token is a separate write token")
	case !openPRBound(env("CIRAK_PUBLISH_MAX_OPEN_PULL_REQUESTS")):
		return errors.New("publish.max_open_pull_requests must be 1 to 100 (the open pull requests are counted from one page of GitHub's list)")
	}
	// D158, FIX-2203: publishing is switched on from the console alone. The token FILE is the console's to write, and whatever state it is in (none, empty, removed, or present but unsafe: a mode others can
	// read, a link, a directory, a FIFO, two links) never stops the Bridge: publishing is then "not usable" (publish_no_credential; the card and the doctor say why). Only the HELPER, the operator's own
	// executable, still refuses the start, naming its key.
	if err := projects.CheckCredentialHelper(env("CIRAK_PUBLISH_CREDENTIAL_HELPER"), "publish.credential_helper"); err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	return nil
}

// checkPublishConfig is `config check`'s section on publishing (CHECK-25): silent while publishing is off; otherwise the start's rules as REFUSED lines with the start's own sentences, and the
// doctor's lines on the console's switches and on the token file, which are warnings (D158: the token is the console's to write, and its state never stops the Bridge). It reads no token.
func checkPublishConfig(rep *report, env func(string) string, uid int, readOnly bool) {
	if !publishOn(env) {
		return
	}
	pcfg, err := projects.FromEnv(env)
	switch {
	case err != nil:
		rep.refuse("publish.enabled is set but the projects configuration is refused: %v", err)
		return
	case pcfg == nil:
		rep.refuse("publish.enabled is set but the projects service is not configured")
		return
	}
	if !publishRuntimeExpected(env, readOnly) { // the start's second refusal, in its own order
		rep.refuse("%s", publishNoRuntimeSentence)
		return
	}
	if err := checkPublishRules(env, uid, pcfg); err != nil {
		rep.refuse("%v", err)
		return
	}
	rep.ok("publishing is on; the rules of the start that need no running service hold (workspace.provider docker in a process that can write, a lifecycle root with mode publish, the token file and the helper named, the same-user statement where needed, the helper's own check); whether the workspace runtime then opens is the start's to see")
	checkPublishState(rep, env, time.Now())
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

// Ready is what create_session tells as can_publish: a publication of this project would not be refused for a reason of the person's (the key, the two switches, the guard, the public yes) or the
// credential's. It reads the registry and the Bridge's own files and calls nothing outside.
func (a *publishAdapter) Ready(ctx context.Context, project string) bool {
	e, ok := a.reg.Get(project)
	if !ok {
		return false
	}
	rem, err := projects.ParseRemote(e.Remote, a.allow)
	if err != nil {
		return false
	}
	return a.pub.Ready(ctx, publish.Request{Project: project, Remote: rem}) == nil
}

// publishPageOf is the console's page where a person settles a word of the publisher's gate: the token and Cirak's switch are on Settings > GitHub publishing, the project's switch and its yes to a public
// repository on the project's page; the operator's own risk (the credential file within an agent's reach) is configuration, no page.
func publishPageOf(word, project string) string {
	switch word {
	case publish.WordNoCredential, publish.WordOff:
		return "/settings/publishing"
	case publish.WordProjectOff, publish.WordPublicRepo:
		return "/projects/" + project
	}
	return ""
}

// PublishWhys is mcp.PublishWhySource: every word that stops a publication of the project now, from the publisher's own gate (Publisher.Whys), with its fixed sentence and the console's page.
func (a *publishAdapter) PublishWhys(ctx context.Context, project string, cacheOnly bool) ([]mcp.PublishReason, bool, bool) {
	e, ok := a.reg.Get(project)
	if !ok {
		return nil, false, false
	}
	rem, err := projects.ParseRemote(e.Remote, a.allow)
	if err != nil {
		return nil, false, false
	}
	words, unsure := a.pub.Whys(ctx, publish.Request{Project: project, Remote: rem}, cacheOnly)
	var out []mcp.PublishReason
	for _, w := range words {
		out = append(out, mcp.PublishReason{Word: w, Sentence: (&publish.Error{Word: w}).Sentence(), Page: publishPageOf(w, project)})
	}
	return out, unsure, true
}

// publishRequestOf is the publisher's request for the tool's: the names and the type Chat gave, the remote and the workspace's id from the Bridge's own records.
func publishRequestOf(q mcp.PublishRequest, rem projects.Remote, id workspace.ID) publish.Request {
	req := publish.Request{Principal: q.Principal, Project: q.Project, Remote: rem, Workspace: q.Workspace, WorkspaceID: id, Agent: q.Agent, Type: q.Type, Key: q.Key}
	if q.PR != nil {
		req.PR = &publish.PullRequest{Title: q.PR.Title, Body: q.PR.Body, Draft: q.PR.Draft}
	}
	return req
}

// resolve is the project's remote from the registry and the workspace's id from the workspace records, as the Bridge knows them: Chat gave names only. The error is the closed word of the refusal.
func (a *publishAdapter) resolve(ctx context.Context, project, ws string) (projects.Remote, workspace.ID, string) {
	e, ok := a.reg.Get(project)
	if !ok {
		return projects.Remote{}, "", publish.WordNotFound
	}
	rem, err := projects.ParseRemote(e.Remote, a.allow)
	if err != nil {
		return projects.Remote{}, "", publish.WordBadBundle
	}
	recs, err := a.recs(ctx)
	if err != nil {
		return projects.Remote{}, "", publish.WordUnreachable
	}
	var id workspace.ID
	gone := false
	for _, r := range recs {
		if r.Binding.Project != project || r.Binding.Name() != ws {
			continue
		}
		if r.Status == workspace.StatusDeleted {
			gone = true // a workspace of that name was removed: the sentence says so (FIX-W25 place 6)
			continue
		}
		id, gone = r.ID, false
		break
	}
	if id == "" {
		if gone {
			return projects.Remote{}, "", publish.WordWorkspaceGone
		}
		return projects.Remote{}, "", publish.WordNotFound
	}
	return rem, id, ""
}

func (a *publishAdapter) Publish(ctx context.Context, q mcp.PublishRequest) (mcp.PublishResult, error) {
	fail := func(w string) error {
		return &mcp.PublishFailure{Word: w, Sentence: (&publish.Error{Word: w}).Sentence()}
	}
	rem, id, word := a.resolve(ctx, q.Project, q.Workspace)
	if word != "" {
		return mcp.PublishResult{}, fail(word)
	}
	res, perr := a.pub.Publish(ctx, publishRequestOf(q, rem, id))
	if perr != nil {
		return mcp.PublishResult{}, fail(perr.Word)
	}
	out := mcp.PublishResult{Branch: res.Branch, Base: res.Base, Tip: res.Tip, Commits: res.Commits, Bytes: res.Bytes, Replayed: res.Replayed, WorkspacePausedMS: res.WorkspacePausedMS}
	if pr := res.PR; pr != nil {
		out.PR = &mcp.PublishPRResult{Number: pr.Number, URL: pr.URL, Draft: pr.Draft, Existing: pr.Existing, Word: pr.Word}
		if pr.Word != "" {
			out.PR.Sentence = publish.PRFailedSentence(pr.Word)
		}
	}
	return out, nil
}

// CatchUp is the mcp.CatchUpRunner over the publisher (BRANCH-CATCH-UP): the same resolution of the project and the workspace as a publication.
func (a *publishAdapter) CatchUp(ctx context.Context, q mcp.CatchUpRequest) (mcp.CatchUpResult, error) {
	fail := func(w string) error {
		return &mcp.PublishFailure{Word: w, Sentence: (&publish.Error{Word: w}).Sentence()}
	}
	rem, id, word := a.resolve(ctx, q.Project, q.Workspace)
	if word != "" {
		return mcp.CatchUpResult{}, fail(word)
	}
	res, perr := a.pub.CatchUp(ctx, publish.Request{Principal: q.Principal, Project: q.Project, Remote: rem, Workspace: q.Workspace, WorkspaceID: id, Agent: q.Agent})
	if perr != nil {
		return mcp.CatchUpResult{}, fail(perr.Word)
	}
	return mcp.CatchUpResult{Branch: res.Branch, State: res.State, Tip: res.Tip, Commits: res.Commits, Authors: res.Authors}, nil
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
	return installPublish(env, s, pw, rt, &publish.ExecGit{Path: git}, publish.NewGitHub())
}

// installPublish is the rest of wirePublish with the git runner and the GitHub client given: the production passes the real ones, the walk of WALK-25 a git that reaches a local bare repository and a
// client that reaches a fake GitHub in process. Everything else (the configuration, the switches, the adapter, can_publish) is the same code.
func installPublish(env func(string) string, s *mcp.Server, pw *projectsWiring, rt *workspaceRuntime, git publish.Git, gh *publish.GitHub) error {
	if _, err := os.Stat(pw.cfg.RegistryDir); err != nil {
		return fmt.Errorf("publish: the registry directory: %w", err)
	}
	if n := publish.SweepOwnKeyTemps(pw.cfg.RegistryDir); n > 0 { // PROJECT-KEY: a crash between a key's temp file and its rename left a token behind
		slog.Warn("publish_own_key_temp_swept", "files", n)
	}
	cfg := publishConfig(env, pw.cfg)
	pub := publish.New(func() publish.Config { return cfg }, bundlerOf(rt.Provider()), git, slog.Default())
	pub.UseGitHub(gh) // PUB-2: the two pull request calls to api.github.com
	if c, ok := rt.Provider().(publish.CatchUpper); ok {
		pub.UseCatchUp(c) // BRANCH-CATCH-UP: a provider that cannot put commits into an agent's copy leaves the tool unregistered
	}
	ad := &publishAdapter{pub: pub, reg: pw.reg, allow: pw.cfg.RemoteAllow, recs: rt.Registry().List}
	s.Projects.Publisher = ad
	if pub.CanCatchUp() {
		s.Projects.CatchUp = ad
	}
	if en := rt.Ensurer(); en != nil {
		en.publishReady = ad.Ready                                                       // PUB-3: create_session{project} tells can_publish
		en.publishWhys = func(ctx context.Context, project string) []mcp.PublishReason { // PUBLISH-WHY-EARLY (#2775): and every word that stops it
			r, _, ok := ad.PublishWhys(ctx, project, false)
			if !ok {
				return nil
			}
			return r
		}
	}
	return nil
}
