package runner

// ADR-035 slice S1 (D61): create_session for claudecode. The runner draws the uuid, checks it against every project name,
// reserves its guard, runs the fixed no-tool one-turn bootstrap child in the authorized directory and admits the new session
// by root. It never retries: a child that may have run is an unknown outcome for the caller.

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// CreateSession runs one create. The error is a definite refusal (nothing was started) unless the result says Started.
func (e *Executor) CreateSession(ctx context.Context, p claudecode.CreateParams) (claudecode.CreateResult, error) {
	var res claudecode.CreateResult
	su := e.cfg.SingleUser
	if su == nil {
		return res, execution.Fail("FORBIDDEN", "claude_two_user: create_session for claudecode needs the single_user mode")
	}
	if len(e.cfg.AllowedVersions) == 0 {
		return res, execution.Fail("FORBIDDEN", "no Claude Code version is pinned (harness.claude.versions)")
	}
	if su.Exists == nil || su.Resolve == nil {
		return res, execution.Fail("FORBIDDEN", "the session store is not configured for create")
	}
	model, merr := e.effectiveModel("")
	if merr != nil {
		return res, merr
	}
	// ADR-035 3.1: the profile follows from the directory. Under a worker root the session is created in that worker's
	// CLAUDE_CONFIG_DIR (Q7 a) and recorded (Q9); a directory outside the closed character set is refused.
	wroot := ""
	res.Profile = "read_only"
	if su.Worker != nil {
		root, err := su.Worker.Policy.Select(p.Dir)
		if err != nil {
			return res, execution.Fail("INVALID_INPUT", "worker_path_charset: the directory is outside the closed character set of a worker path")
		}
		wroot = root
		if wroot != "" {
			res.Profile = "worker"
		}
	}
	exists := func(ctx context.Context, u string) (bool, error) {
		hit, err := su.Exists(ctx, u)
		if err != nil || hit || wroot == "" {
			return hit, err
		}
		return su.Worker.Exists(ctx, wroot, u)
	}
	// ADR-035 2.2 items 1 and 2: a fresh crypto/rand uuid, refused when a transcript of it exists under any project name; one
	// redraw, then uuid_collision. A check that cannot complete fails closed.
	uuid := ""
	for draw := 0; draw < 2; draw++ {
		u, err := e.cfg.NewUUID()
		if err != nil || !claudecode.ValidUUID(u) {
			return res, execution.Fail("UPSTREAM_FAILURE", "a session id could not be drawn")
		}
		hit, err := exists(ctx, u)
		if err != nil {
			return res, execution.Fail("UPSTREAM_FAILURE", "the session store could not be checked")
		}
		if !hit {
			uuid = u
			break
		}
		res.Redraw = true
	}
	if uuid == "" {
		return res, execution.Fail("UPSTREAM_FAILURE", "uuid_collision: the drawn session ids already exist")
	}
	session := "claudecode:" + uuid
	res.SessionID = session

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return res, execution.Fail("UPSTREAM_FAILURE", "manager closed")
	}
	if e.busy[session] != "" {
		e.mu.Unlock()
		return res, execution.Fail("UPSTREAM_FAILURE", "uuid_collision: the drawn session id is in use")
	}
	r := e.newCreateRun(uuid, session, model, p)
	r.workerRoot = wroot
	e.busy[session] = r.id
	e.runs[r.id] = r
	e.wg.Add(1)
	e.mu.Unlock()

	slot := false
	reject := func(err error) (claudecode.CreateResult, error) {
		e.mu.Lock()
		if e.busy[session] == r.id {
			delete(e.busy, session)
		}
		delete(e.runs, r.id)
		if slot {
			e.children--
		}
		e.mu.Unlock()
		e.wg.Done()
		return res, err
	}
	if err := e.preflightCreate(ctx, r); err != nil {
		return reject(err)
	}
	e.mu.Lock()
	if e.children >= e.cfg.MaxChildren {
		e.mu.Unlock()
		return reject(busyErr("child capacity reached", true))
	}
	e.children++
	slot = true
	e.mu.Unlock()
	err := e.cfg.History.BeginTurn(uuid, r.id, claudecode.TurnStart{Prompt: claudecode.CirakBootstrapPrompt, Principal: p.Principal, KeyHashPrefix: p.KeyHash})
	if err != nil {
		return reject(execution.Fail("UPSTREAM_FAILURE", "history store unavailable"))
	}
	res.Started = true
	go e.work(r, claudecode.CirakBootstrapPrompt)
	select {
	case <-r.done:
	case <-ctx.Done():
		res.Outcome = "unknown" // the child goes on under its own cap; the caller learns nothing more
		res.Rights = r.rightsWord()
		return res, nil
	}
	res.Rights = r.rightsWord()
	if r.startRefusal != "" {
		// the Spawner refused before any exec existed: no bootstrap child ran, so this is a definite refusal with the closed word, not an unknown outcome
		res.Started, res.Refusal = false, r.startRefusal
		if r.startRefusal == "workspace_runs_full" && r.startLimit > 0 {
			return res, execution.Fail("FORBIDDEN", r.startRefusal+": "+RunsFullSentence(r.startLimit)+" No session was made.")
		}
		if t := StartRefusalTextDetail(r.startRefusal, 0, r.startDetail); t != r.startRefusal && t != "" { // LIVE-1 (task #2120): its plain sentence
			return res, execution.Fail("FORBIDDEN", t+". No session was made.")
		}
		return res, execution.Fail("FORBIDDEN", r.startRefusal+": the workspace refused to start the bootstrap child; no session was made")
	}
	v := r.verdictCopy()
	res.Outcome = v.State
	if !v.Decided {
		res.Outcome = "unknown"
	}
	res.IdentityMismatch = v.Reason == "IDENTITY_MISMATCH" || v.Code == "IDENTITY_MISMATCH"
	if v.Reason == "EXTENSIONS_UNAPPROVED" {
		// a worker create names the worker the maintainer approves for; a create in a container has no worker (Worker stays "": the message says no approve command)
		res.ExtensionsUnapproved, res.ExtensionNames = true, v.ExtensionNames
		if r.worker != nil {
			res.Worker = r.worker.Name
		}
	}
	if v.Reason == "IDENTITY_MISMATCH" || v.Reason == "EXTENSIONS_UNAPPROVED" {
		res.InitDetail = v.InitDetail // the closed list of the failed checks, so that the person is told which one
	}
	if res.Outcome != "completed" || res.IdentityMismatch || res.ExtensionsUnapproved {
		return res, nil
	}
	// ADR-035 2.2 item 6: the new session exists only as root admission finds it: its transcript under exactly one project
	// name that resolves to exactly the requested directory.
	resolve := su.Resolve
	if wroot != "" {
		resolve = func(ctx context.Context, u string) (claudecode.Admitted, error) {
			return su.Worker.Resolve(ctx, wroot, u)
		}
	}
	a, err := resolve(ctx, uuid)
	if err == nil && a.Dir == r.root && a.UUID == uuid {
		res.Admitted = true
	}
	return res, nil
}

func (e *Executor) newCreateRun(uuid, session, model string, p claudecode.CreateParams) *run {
	r := e.newRun(uuid, Request{Session: session, Principal: p.Principal, Model: model}, &claudecode.Admitted{ID: session, UUID: uuid, Dir: p.Dir})
	r.adm = nil // nothing to re-check before exec: the transcript does not exist yet
	r.create, r.runMax = true, e.cfg.CreateRunMax
	r.m = createMachine(uuid, p.Dir, e.cfg.AllowedVersions)
	return r
}

// createMachine is the verdict machine of a create bootstrap in root (the CanonicalRoot its init must name). D89 item 1.2: a refusal only for the extension set is failed; the
// auto-release frees the guard.
func createMachine(uuid, root string, versions []string) *claudecode.Machine {
	return claudecode.NewMachine(claudecode.Config{RequestedUUID: uuid, CanonicalRoot: root, AllowedVersions: versions, Tools: []string{}, PermissionMode: "dontAsk",
		FailOnExtensionRefusal: true, ReleaseRefusalByCheck: true})
}

// containerCreateMachine is the verdict machine of a create bootstrap in a workspace's container (HOTFIX-RC23-INIT, task #2006): createMachine with the baseline-only D81 policy. D81 puts the
// pinned version's builtin plugins in the approved set in BOTH modes; without a policy checkInit keeps the older rule (no plugin at all) and the real CLI, which loads four builtin
// plugins, was refused with IDENTITY_MISMATCH "plugins=4" on rc.22. The policy is empty on purpose: no account extensions, no approved name, MCP servers stay at zero, an unknown
// plugin name stays refused, and BuiltinBaseline is not widened.
func containerCreateMachine(uuid, root string, versions []string) *claudecode.Machine {
	return claudecode.NewMachine(claudecode.Config{RequestedUUID: uuid, CanonicalRoot: root, AllowedVersions: versions, Tools: []string{}, PermissionMode: "dontAsk",
		Extensions: &claudecode.ExtensionPolicy{}, FailOnExtensionRefusal: true, ReleaseRefusalByCheck: true})
}

// rightsWord is the rights word of a create in a workspace's container (WS-WRITE; the bootstrap itself has no tool in any case), "" for a host create. A stopped workspace's rights are
// known once its start has finished (START-23-2), so it is read after the run, not before it.
func (r *run) rightsWord() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.ctr == nil:
		return ""
	case r.ctr.Works():
		return RightsWork
	}
	return RightsRead
}

// preflightCreate is the create preflight: the writer lock of the new id, the path checks and the Policy's identity check of
// the directory, the wrapper, and the deny overlap. A failure starts no child.
func (e *Executor) preflightCreate(ctx context.Context, r *run) error {
	su := e.cfg.SingleUser
	if err := e.cfg.Locks.Ensure(r.session); err != nil {
		return execution.Fail("FORBIDDEN", "writer ownership of the session could not be taken")
	}
	if err := e.cfg.RootCheck(r.root); err != nil {
		return execution.Fail("FORBIDDEN", "the directory failed the path checks")
	}
	if su.RootCheck != nil {
		ok, err := su.RootCheck(ctx, r.session, r.root)
		if err != nil {
			return execution.Fail("UPSTREAM_FAILURE", "the workspace check could not complete")
		}
		if !ok {
			return execution.Fail("FORBIDDEN", "workspace not authorized")
		}
	}
	// D97 item 2 and D101 item 2: a create the Spawner sends into a container is checked by the container's own preflight, not the host's command file
	containerCheck, err := e.commandCheckFor(r.root)
	if err != nil {
		return execution.Fail("FORBIDDEN", preflightText(err))
	}
	view, ctr, verr := e.containerViewOf(r.root)
	if verr != nil {
		return e.unmappedRefusal(verr, containerCheck)
	}
	if ctr {
		if r.workerRoot != "" {
			return execution.Fail("FORBIDDEN", "a worker create in a workspace is not built")
		}
		r.mu.Lock()
		r.ctr = &view
		r.m = containerCreateMachine(r.uuid, view.Dir, e.cfg.AllowedVersions) // D101 item 3: the bootstrap's init names the container path
		r.mu.Unlock()
	}
	entries, err := claudecode.SingleUserDenyEntries(su.Home, su.Deny)
	if err != nil {
		return execution.Fail("FORBIDDEN", "the deny list is invalid")
	}
	for _, d := range entries {
		if claudecode.PathsOverlap(r.root, d) {
			return execution.Fail("FORBIDDEN", "the directory overlaps a protected path")
		}
	}
	// the container's own preflight is the last refusal that needs no record: a create refused above starts no workspace (START-23-2)
	if containerCheck != nil {
		if err := containerCheck(); err != nil {
			return execution.Fail("FORBIDDEN", preflightText(err))
		}
	}
	if r.workerRoot != "" {
		return e.preflightWorkerCreate(r)
	}
	return nil
}

// preflightWorkerCreate prepares a create under a worker root: the policy, the pinned settings.json of the worker's
// CLAUDE_CONFIG_DIR (the bootstrap reads the user scope too), and, last, the creation record of Q9, so a refused create leaves
// no record and a bootstrap child never runs unrecorded.
func (e *Executor) preflightWorkerCreate(r *run) error {
	su := e.cfg.SingleUser
	w := su.Worker
	if err := w.Policy.Check(); err != nil {
		return execution.Fail("FORBIDDEN", "the worker profile is not usable: "+err.Error())
	}
	lc, gh, err := workerListing(w)
	if err != nil {
		return execution.Fail("FORBIDDEN", "the lifecycle root could not be listed")
	}
	run, err := w.Policy.Run(r.workerRoot, r.root, lc, gh)
	if err != nil {
		return workerRenderRefusal(err)
	}
	user, err := claudecode.RenderWorkerUserSettings(run)
	if err == nil {
		err = w.Host.PinConfig(run.ConfigDir, su.UID, user)
	}
	if err != nil {
		return execution.Fail("FORBIDDEN", "the worker configuration directory failed its checks")
	}
	// D81: the bootstrap is a worker run for the init check: the same approved-set policy as a run (the bootstrap's tools stay the empty set), and
	// r.worker, so a refused init records the observed names and the error names the approve command. Read before the record is written, so a refused
	// create (an unusable approved file) leaves no record.
	ext, err := workerExtensionPolicy(w, run.Name)
	if err != nil {
		return err
	}
	if err := w.Host.Record(w.Record, r.uuid); err != nil {
		return execution.Fail("UPSTREAM_FAILURE", "the creation record could not be written")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.worker = &run
	r.m = claudecode.NewMachine(claudecode.Config{RequestedUUID: r.uuid, CanonicalRoot: r.root, AllowedVersions: e.cfg.AllowedVersions,
		Tools: []string{}, PermissionMode: "dontAsk", Extensions: ext, FailOnExtensionRefusal: true, ReleaseRefusalByCheck: true})
	return nil
}

// NewSessionUUID draws an RFC 9562 version-4 uuid in lower case from crypto/rand (ADR-035 2.2 item 1). It is never derived
// from caller input.
func NewSessionUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	u := fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
	if !claudecode.ValidUUID(u) {
		return "", errors.New("claudecode: drew an invalid uuid")
	}
	return strings.ToLower(u), nil
}
