package mcp

import (
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/repository"
)

type FindInput struct {
	RepositoryID    string `json:"repository_id,omitempty"`
	WorkspaceID     string `json:"workspace_id,omitempty"`
	ParentSessionID string `json:"parent_session_id,omitempty"`
	Limit           int    `json:"limit,omitempty"`
	Offset          int    `json:"offset,omitempty"`
}
type RepositoryInput struct {
	RepositoryID string `json:"repository_id"`
}
type Repositories struct {
	Repositories []repository.Repository `json:"repositories"`
}
type FoundSessions struct {
	Sessions   []Session `json:"sessions"`
	NextOffset *int      `json:"next_offset,omitempty"`
}
type Capabilities struct {
	HarnessInstanceID      string   `json:"harness_instance_id"`
	PrimaryAgents          []string `json:"primary_agents"`
	Subagents              []string `json:"subagents"`
	NativeDelegation       string   `json:"native_delegation"`
	ChildSessionInspection bool     `json:"child_session_inspection"`
	NativeSessionCreation  bool     `json:"native_session_creation"`
	BridgeSessionCreation  bool     `json:"bridge_session_creation"`
	Evidence               string   `json:"evidence"`
	Guidance               string   `json:"guidance"`
	// ADR-030 S1: the configured allowlist/default view and the live model inventory. Additive and
	// omitted when no routing configuration is present.
	AllowedModels []string       `json:"allowed_models,omitempty"`
	AllowedAgents []AllowedAgent `json:"allowed_agents,omitempty"`
	DefaultModel  string         `json:"default_model,omitempty"`
	DefaultAgent  string         `json:"default_agent,omitempty"`
	Models        []LiveModel    `json:"models,omitempty"`
	// ClaudeCode is the ADR-021 §9 block, present only for a claudecode: session.
	ClaudeCode *ClaudeCapabilities `json:"claudecode,omitempty"`
}

// directoryEvidence is request-local. Sharing it never claims an atomic native snapshot.
type directoryEvidence struct {
	status      map[string]opencode.Status
	statusOK    bool
	permissions map[string]bool
	// permissionCounts counts this directory's pending requests per authorized
	// member (ADR-024 S1; get_session only). Count only: no ID, tool or pattern.
	permissionCounts map[string]int
	permissionsOK    bool
	repository       *repository.Repository
	workspace        *repository.Workspace
	// history holds completed F-5 checks by session ID. A session whose state
	// would be idle and that has no completed check is reported unknown.
	history map[string]historyEvidence
}

// workspaceBound reports whether OpenCode routes the session's own requests by
// its workspaceID rather than by its directory (H4A-F2-FOLLOWUP).
func workspaceBound(v opencode.Session) bool { return v.WorkspaceID != "" }

func (s *Server) inspectDirectory(ctx context.Context, v opencode.Session, members ...string) directoryEvidence {
	d := directoryEvidence{status: map[string]opencode.Status{}, permissions: map[string]bool{}, permissionCounts: map[string]int{}, history: map[string]historyEvidence{}}
	if !workspaceBound(v) {
		// Directory-scoped native reads load (bootstrap) the OpenCode instance for
		// v.Directory. A workspace-bound session lives in its workspace's instance,
		// so these reads would boot a local instance that is otherwise not needed
		// and prove nothing about the session (R2-PR16-REVIEW, H4A-F2-VERIFY). They
		// are skipped; statusOK and permissionsOK stay false, so state is unknown.
		c := s.Client.WithDirectory(v.Directory)
		status, se := c.Status(ctx)
		permissions, pe := c.Permissions(ctx)
		// A 2xx JSON null decodes to a nil map without error; it is not an empty
		// status map and must not support absence inference (R2-PR16-REVIEW).
		d.statusOK, d.permissionsOK = se == nil && status != nil, pe == nil
		if len(members) == 0 {
			members = []string{v.ID}
		}
		allowed := map[string]bool{}
		for _, id := range members {
			allowed[id] = true
			if value, ok := status[id]; ok {
				d.status[id] = value
			}
		}
		for _, p := range permissions {
			if allowed[p.SessionID] {
				d.permissions[p.SessionID] = true
				d.permissionCounts[p.SessionID]++
			}
		}
	}
	// Retain only this directory's authorized members, not the full native inventory.
	r, w, e := repository.Inspect(ctx, v.Directory, s.Policy, v.ID)
	if e == nil {
		d.repository = &r
		d.workspace = &w
	}
	return d
}
func (s *Server) view(v opencode.Session, d directoryEvidence, parentVisible bool) Session {
	out := sessionView(v)
	out.HarnessInstanceID = s.Client.InstanceID()
	out.NativeProjectID = v.ProjectID
	out.NativeWorkspaceID = v.WorkspaceID
	if parentVisible {
		out.ParentSessionID = "opencode:" + v.ParentID
	}
	if d.statusOK {
		native, listed := d.status[v.ID]
		if !listed && v.WorkspaceID == "" {
			// OpenCode drops idle sessions from its per-directory status map and
			// reports idle for absent ones. Absence counts only from this successful
			// read of the session's own directory-scoped client. Permission and
			// guard evidence below can still override it.
			//
			// A workspace-bound session is excluded: OpenCode routes its
			// session-bound requests by workspaceID, while /session/status has no
			// session ID and is served by the ?directory= instance, so the session
			// can be busy elsewhere and still be absent here (R2-PR16-REVIEW).
			// Its state stays unknown.
			native.Type = "idle"
			out.NativeStateInferredFromAbsence = true
		}
		out.NativeState = native.Type
		switch out.NativeState {
		case "idle":
			out.State = "idle"
		case "busy", "retry":
			out.State = "running"
		}
	}
	if !d.permissionsOK {
		out.State = "unknown"
	} else if d.permissions[v.ID] {
		out.State = "waiting_for_permission"
	}
	// F-5: idle needs a completed history check without an unfinished
	// assistant message. Anything else is unknown, never idle.
	if out.State == "idle" {
		h := d.history[v.ID]
		if !h.checked || h.unfinished {
			out.State = "unknown"
		}
		out.NativeUnfinishedMessage = h.checked && h.unfinished
	}
	// A session guarded by this Bridge is never idle, whatever native status says.
	if s.Runs != nil {
		if held, executionState := s.Runs.SessionGuard(v.ID); held {
			out.State = guardedState(executionState, d.permissionsOK, d.permissions[v.ID])
			if s.Runs.LifecycleGuard(v.ID) {
				out.GuardReason = "archive"
			}
		}
	}
	out.Repository = d.repository
	out.Workspace = d.workspace
	return out
}

// guardedState maps a held execution to session state: permission evidence first
// (as for unguarded sessions), then the execution; native status is ignored.
func guardedState(executionState string, permissionsOK, pending bool) string {
	if !permissionsOK {
		return "unknown"
	}
	if pending {
		return "waiting_for_permission"
	}
	switch executionState {
	case "submitting", "running":
		return "running"
	case "waiting_for_permission":
		return "waiting_for_permission"
	}
	return "unknown"
}
func (s *Server) describe(ctx context.Context, v opencode.Session, _ *opencode.Client) Session {
	visible := false
	if opencode.ValidID(v.ParentID, "ses") {
		_, _, e := s.authorized(ctx, v.ParentID)
		visible = e == nil
	}
	d := s.inspectDirectory(ctx, v)
	if s.needsHistory(v, d) {
		// Full history, as admission reads it: get_session is authoritative.
		check, cancel := context.WithTimeout(ctx, unfinishedBudget)
		d.history[v.ID] = s.checkUnfinished(check, v, 0)
		cancel()
	}
	runGuardWindowHook()
	out := s.view(v, d, visible)
	// ADR-024 S1: only while waiting for permission and only when the permission read
	// succeeded; otherwise the field is absent (never a fabricated zero). A guarded execution
	// can report waiting while the measured count is zero (its cached state lags the read);
	// that measured zero is reported, not omitted (review #208).
	if out.State == "waiting_for_permission" && d.permissionsOK {
		n := d.permissionCounts[v.ID]
		out.PendingPermissionCount = &n
		if n > 0 {
			out.PendingPermissionNote = execution.PendingNotVerifiedNote
		}
	}
	return out
}

// parallel performs at most four jobs concurrently, with no per-session goroutine.
func parallel(ctx context.Context, n int, fn func(int)) {
	jobs := make(chan int)
	var wg sync.WaitGroup
	for worker := 0; worker < 4; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				if ctx.Err() == nil {
					fn(i)
				}
			}
		}()
	}
send:
	for i := 0; i < n; i++ {
		select {
		case jobs <- i:
		case <-ctx.Done():
			break send
		}
	}
	close(jobs)
	wg.Wait()
}

// discovered is one authorized session: the projected view and the native record it
// came from (the catalog reads the native time and metadata, nothing else adds a call).
type discovered struct {
	view   Session
	native opencode.Session
}

func (s *Server) discover(ctx context.Context) ([]Session, error) {
	out, _, e := s.discoverParts(ctx)
	return out, e
}

// discoverParts is discover and the parts that were left out of the list, each with its closed reason (G2-CAT, task #2181): a list_sessions answer says which harness's part is missing
// instead of leaving the caller to take a short list for the whole.
func (s *Server) discoverParts(ctx context.Context) ([]Session, []Unavailable, error) {
	var unavailable []Unavailable
	var failed int
	all, e := s.discoverNativeCounting(ctx, &failed)
	if e == nil && failed > 0 { // a project or a root whose listing failed: the OpenCode part is a short list, and says so
		unavailable = append(unavailable, Unavailable{Part: PartOpenCodeSessions, Reason: WhyPartial})
	}
	if e != nil {
		if !s.openCodeUnavailable(ctx, e) {
			return nil, nil, e
		}
		unavailable = append(unavailable, Unavailable{Part: PartOpenCodeSessions, Reason: openCodeReason(e)})
		// Task #1694: a slow or absent OpenCode makes the OpenCode part unavailable, as a failed Claude discovery makes the Claude part unavailable (claudeViews): one
		// harness's whole part is left out and logged, never a partial set of it, and the Claude sessions are still listed.
		slog.Warn("opencode discovery unavailable", "event", "opencode_discovery_unavailable")
		all = nil
	}
	out := make([]Session, 0, len(all))
	for _, d := range all {
		out = append(out, d.view)
	}
	if s.Claude != nil {
		var u *Unavailable
		out, u = s.mergeClaudePart(ctx, out)
		if u != nil {
			unavailable = append(unavailable, *u)
		}
	}
	return out, unavailable, nil
}

// openCodeUnavailable is whether a failed native discovery leaves out only the OpenCode part: the Claude adapter is on, the caller is still waiting (a caller that gave up gets
// its error, never a list), and the failure is the upstream's (unreachable, a 5xx, or the native deadline). Any other failure (an ACL over the bound, a refusal) still fails the call.
func (s *Server) openCodeUnavailable(ctx context.Context, e error) bool {
	return s.Claude != nil && ctx.Err() == nil && envelope(e).Code == "UPSTREAM_FAILURE"
}

// maxDiscovered bounds both discovery sources: the ACL list and the candidates a native listing yields under the
// allowed roots (ADR-012: 1000 entries). Past the bound discovery FAILS, it never lists a partial set.
const maxDiscovered = 1000

// maxProjects bounds the native project list one discovery may enumerate (R4-DISC). Past the bound discovery fails
// explicitly, like the session bound; a single failing project is different: it is skipped with a reason (partial).
const maxProjects = 64

// listNativeProjects returns the sessions of every project whose worktree lies under an allowed root, plus the
// sessions of each configured root's own project and (via the per-root scoped query) the global project. OpenCode
// 1.19.4 exposes GET /project (all projects, independent of the server cwd) and
// GET /session?scope=project&directory=<directory> (all sessions of the project containing that directory); the
// plain GET /session only lists the server's current project (R4-DISC). A server without /project (404) keeps the
// pre-R4-DISC current-project list.
//
// The global project is why the per-root query exists: a non-git directory's global project has the literal
// worktree "/" upstream, so a worktree filter alone drops every session outside a git repository (review #866 P1-1,
// #867 P1-1). The root's own scoped query resolves the project that contains the root, global or a git top level
// above it, which also covers a root below its repository's toplevel (P2-2). Every listed session is still only a
// candidate: rootCandidates and authorized() re-check it per call.
//
// failed counts the projects and roots whose scoped listing was tried and did not answer (FIX-2185, task #2202): the list is then short, and the caller is told so with the closed word
// `partial`. A project left out by the policy (a worktree that is not a real path under the roots) is not a failure and is not counted.
func (s *Server) listNativeProjects(ctx context.Context) (listed []opencode.Session, notes []string, failed int, err error) {
	projects, e := s.Client.Projects(ctx)
	if e != nil {
		var he *opencode.HTTPError
		if errors.As(e, &he) && he.Status == 404 {
			listed, e2 := s.Client.ListLimit(ctx, maxDiscovered+1)
			if e2 != nil {
				return nil, nil, 0, e2
			}
			s.projects404Once.Do(func() {
				log.Printf("opencode discovery: the server has no /project endpoint; only its current project is listed")
			})
			return listed, nil, 0, nil
		}
		return nil, nil, 0, e
	}
	// The cap applies to the projects that are in scope, not to every project OpenCode ever opened
	// (review #866 P2-1, #867 P2-2): narrowing the roots must be able to make discovery succeed.
	inScope := make([]opencode.Project, 0, len(projects))
	for _, p := range projects {
		if p.Worktree == "" || !s.Policy.UnderRoot(p.Worktree) {
			continue
		}
		if s.OpenCodeRoot != nil && !s.OpenCodeRoot(p.Worktree) { // OC-CREATE (#3166): a project below a root OpenCode is not used for
			continue
		}
		inScope = append(inScope, p)
	}
	if len(inScope) > maxProjects {
		return nil, nil, 0, execution.Fail("INVALID_INPUT", "discovery exceeds 64 OpenCode projects under the allowed roots; narrow acl.roots or list the sessions in acl.sessions")
	}
	seen := map[string]bool{}
	add := func(sessions []opencode.Session) {
		for _, v := range sessions {
			if !seen[v.ID] {
				seen[v.ID] = true
				listed = append(listed, v)
			}
		}
	}
	for _, p := range inScope {
		// Do not boot an instance at a worktree whose real path is outside the roots (review #866 P3-2, #867 P3-1).
		if ok, e := s.Policy.DirectoryAllowed(ctx, p.Worktree); e != nil || !ok {
			notes = append(notes, fmt.Sprintf("project %s skipped: its worktree is not a real path under the allowed roots", p.ID))
			continue
		}
		sessions, e := s.Client.WithDirectory(p.Worktree).ListScoped(ctx, maxDiscovered+1)
		if e != nil {
			// A slow, unreachable or oversized project must not fail the others; the one warning carries the project id
			// and the error class, never session content or a prompt.
			notes = append(notes, fmt.Sprintf("project %s skipped: %v", p.ID, e))
			failed++
			continue
		}
		add(sessions)
	}
	// One scoped query per configured root: the server resolves the project that contains the root, so the global
	// project (worktree "/") and a project whose git top level is above the root are covered without trusting either
	// literal. The root itself is an admitted directory; DirectoryAllowed re-checks its real path.
	for _, root := range s.Policy.Roots {
		if s.OpenCodeRoot != nil && !s.OpenCodeRoot(root) { // OC-CREATE (#3166): OpenCode is not used there; nothing to ask, and nothing that failed
			continue
		}
		if ok, e := s.Policy.DirectoryAllowed(ctx, root); e != nil || !ok {
			notes = append(notes, fmt.Sprintf("root %s skipped: not a real path under the allowed roots", root))
			continue
		}
		sessions, e := s.Client.WithDirectory(root).ListScoped(ctx, maxDiscovered+1)
		if e != nil {
			notes = append(notes, fmt.Sprintf("root %s skipped: %v", root, e))
			failed++
			continue
		}
		add(sessions)
	}
	return listed, notes, failed, nil
}

// rootCandidates is the candidate set of root admission: the native sessions with a valid OpenCode ID whose
// listed directory lies lexically under an allowed root. The prefilter can only exclude; each candidate is still
// authorized per call. More than maxDiscovered candidates is an explicit failure.
func (s *Server) rootCandidates(listed []opencode.Session) ([]string, error) {
	seen := map[string]bool{}
	ids := []string{}
	for _, v := range listed {
		if seen[v.ID] || !opencode.ValidID(v.ID, "ses") || !s.Policy.Admits(v.ID) || !s.Policy.UnderRoot(v.Directory) {
			continue
		}
		seen[v.ID] = true
		ids = append(ids, v.ID)
	}
	if len(ids) > maxDiscovered {
		return nil, execution.Fail("INVALID_INPUT", "discovery exceeds 1000 sessions under the allowed roots; narrow acl.roots or list the sessions in acl.sessions")
	}
	return ids, nil
}

func (s *Server) discoverNative(ctx context.Context) ([]discovered, error) {
	return s.discoverNativeCounting(ctx, nil)
}

// discoverNativeCounting is discoverNative that also says, in *failed when it is not nil, how many projects or roots were tried and did not answer: the list is then short (FIX-2185).
func (s *Server) discoverNativeCounting(ctx context.Context, failed *int) ([]discovered, error) {
	all, err := s.discoverNativeAll(ctx, failed)
	if err != nil {
		return nil, err
	}
	return s.keepMine(ctx, all), nil // ADR-044 P1: every list that is made from this holds what the person may see
}

func (s *Server) discoverNativeAll(ctx context.Context, failed *int) ([]discovered, error) {
	budget := s.nativeBudget
	if budget <= 0 {
		budget = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	out := []discovered{}
	if s.Policy == nil {
		return out, nil
	}
	if len(s.Policy.Sessions) > maxDiscovered {
		return nil, execution.Fail("INVALID_INPUT", "discovery ACL exceeds 1000 sessions")
	}
	// At most two discoveries per Server; queueing consumes the same deadline.
	s.discoveryOnce.Do(func() { s.discoverySlots = make(chan struct{}, 2) })
	select {
	case s.discoverySlots <- struct{}{}:
		defer func() { <-s.discoverySlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	ids := []string{}
	if s.Policy.RootAdmission() {
		// ADR-029 A1: no explicit list, so the candidates come from the NATIVE listing. They are only
		// candidates: every one still goes through authorized() below (a per-session read and the per-call
		// directory check), exactly like a listed session. R4-DISC: every project whose worktree is under a
		// root is enumerated, not only the server's current project; a failing project is partial with a reason.
		listed, notes, nfailed, e := s.listNativeProjects(ctx)
		if e != nil {
			return nil, e
		}
		if failed != nil {
			*failed = nfailed
		}
		for _, n := range notes {
			log.Printf("opencode discovery: %s", n)
		}
		if ids, e = s.rootCandidates(listed); e != nil {
			return nil, e
		}
	}
	for id, allowed := range s.Policy.Sessions {
		if !allowed {
			continue
		}
		// ADR-021 wiring: a claudecode: ACL entry (required there when the adapter is on, and
		// harmless when it is off) belongs to the Claude adapter, never to the OpenCode client.
		// Sent to Client.Get it is refused locally ("invalid native session ID", neither FORBIDDEN
		// nor NOT_FOUND) and the whole OpenCode listing would fail (#267 P2-1). The Claude rows are
		// merged by discover() when the adapter is enabled.
		if _, claude := claudeCanonical(id); claude {
			continue
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	metadata := make([]opencode.Session, len(ids))
	errs := make([]error, len(ids))
	parallel(ctx, len(ids), func(i int) { metadata[i], _, errs[i] = s.authorized(ctx, ids[i]) })
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	authorized := map[string]bool{}
	directories := []opencode.Session{}
	// Workspace-bound sessions form their own groups: their evidence comes from
	// no native call, and they must not share a directory's native reads.
	type groupKey struct {
		directory      string
		workspaceBound bool
	}
	directoryIndex := map[groupKey]int{}
	groups := [][]string{}
	for i, id := range ids {
		if errs[i] != nil {
			code := envelope(errs[i]).Code
			if code == "FORBIDDEN" || code == "NOT_FOUND" {
				continue
			}
			return nil, errs[i]
		}
		authorized[id] = true
		v := metadata[i]
		key := groupKey{v.Directory, workspaceBound(v)}
		if _, ok := directoryIndex[key]; !ok {
			directoryIndex[key] = len(directories)
			directories = append(directories, v)
			groups = append(groups, nil)
		}
		groups[directoryIndex[key]] = append(groups[directoryIndex[key]], id)
	}
	evidence := make([]directoryEvidence, len(directories))
	parallel(ctx, len(directories), func(i int) { evidence[i] = s.inspectDirectory(ctx, directories[i], groups[i]...) })
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	// F-5: unguarded sessions whose state would be idle get a bounded latest-page history
	// check, at most four at once, within one phase budget. A check that does
	// not complete leaves the session unknown; it does not fail the listing.
	pending := []int{}
	for i, id := range ids {
		if authorized[id] && s.needsHistory(metadata[i], evidence[directoryIndex[groupKey{metadata[i].Directory, workspaceBound(metadata[i])}]]) {
			pending = append(pending, i)
		}
	}
	checks := make([]historyEvidence, len(pending))
	phase, cancelPhase := context.WithTimeout(ctx, unfinishedBudget)
	parallel(phase, len(pending), func(j int) { checks[j] = s.checkUnfinished(phase, metadata[pending[j]], unfinishedPage) })
	cancelPhase()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	for j, i := range pending {
		v := metadata[i]
		evidence[directoryIndex[groupKey{v.Directory, workspaceBound(v)}]].history[v.ID] = checks[j]
	}
	runGuardWindowHook()
	// Revalidate all paths before projecting either sessions or parent links.
	// This remains a best-effort observation, not an atomic filesystem snapshot.
	for i, id := range ids {
		if !authorized[id] {
			continue
		}
		allowed, e := s.Policy.AllowsContext(ctx, id, metadata[i].Directory)
		if e != nil {
			return nil, workspaceCheckUnavailable()
		}
		if !allowed {
			delete(authorized, id)
		}
	}
	for i, id := range ids {
		if authorized[id] {
			v := metadata[i]
			out = append(out, discovered{view: s.view(v, evidence[directoryIndex[groupKey{v.Directory, workspaceBound(v)}]], authorized[v.ParentID]), native: v})
		}
	}
	return out, nil
}
func (s *Server) discoveryCall(ctx context.Context, name string, a args) (any, error) {
	if name == "get_harness_capabilities" {
		if cid, ok := s.claudeID(a.SessionID); ok {
			return s.claudeCapabilities(ctx, cid)
		}
		id, e := native(a.SessionID)
		if e != nil {
			return nil, e
		}
		v, c, e := s.authorized(ctx, id)
		if e != nil {
			return nil, e
		}
		if workspaceBound(v) {
			// /agent and /doc are directory-scoped and would boot a local instance
			// that does not serve this session (H4A-F2-FOLLOWUP).
			return nil, execution.Fail("INVALID_INPUT", "get_harness_capabilities is unavailable for workspace-bound sessions (native_workspace_id set); their native instance is not reachable by directory")
		}
		agents, e := c.AgentInfos(ctx)
		if e != nil {
			return nil, e
		}
		paths, e := c.Documented(ctx)
		if e != nil {
			return nil, e
		}
		out := Capabilities{HarnessInstanceID: c.InstanceID(), PrimaryAgents: []string{}, Subagents: []string{}, NativeDelegation: "unknown", Evidence: "Live /agent inventory and /doc endpoint declarations; creation/delegation not executed", Guidance: "For large exploration or review tasks, ask the existing native primary agent to use its available native subagents when appropriate and permitted. Claude Chat has no assumed programmable subagent-spawning API. Inspect authorized child sessions; never bypass native permissions."}
		for _, a := range agents {
			if a.Hidden {
				continue
			}
			if a.Mode == "primary" || a.Mode == "all" {
				out.PrimaryAgents = append(out.PrimaryAgents, a.Name)
			}
			if a.Mode == "subagent" || a.Mode == "all" {
				out.Subagents = append(out.Subagents, a.Name)
			}
		}
		sort.Strings(out.PrimaryAgents)
		sort.Strings(out.Subagents)
		out.ChildSessionInspection = paths["/session/{sessionID}/children"]["get"] != nil
		out.NativeSessionCreation = paths["/session"]["post"] != nil
		if s.Routing != nil {
			out.AllowedModels = append([]string{}, s.Routing.AllowedModels...)
			out.DefaultModel = s.Routing.DefaultModel
			out.DefaultAgent = s.Routing.DefaultAgent
			living := map[string]opencode.AgentInfo{}
			for _, a := range agents {
				living[a.Name] = a
			}
			for _, name := range s.Routing.AllowedAgents {
				aa := AllowedAgent{Name: name}
				if a, ok := living[name]; ok {
					aa.Mode = a.Mode
					if p := a.PermissionSummary(); len(p) > 0 {
						aa.Permission, aa.PermissionSource = p, "live"
					}
				}
				if len(aa.Permission) == 0 {
					if p, ok := s.Routing.AgentPermissions[name]; ok && len(p) > 0 {
						aa.Permission, aa.PermissionSource = p, "recorded"
					}
				}
				if len(aa.Permission) == 0 {
					aa.PermissionSource = "unavailable"
				}
				out.AllowedAgents = append(out.AllowedAgents, aa)
			}
			if providers, e := c.ConfigProviders(ctx); e == nil {
				var models []LiveModel
				for _, p := range providers.Providers {
					for id, m := range p.Models {
						mid := m.ID
						if mid == "" {
							mid = id
						}
						if p.ID == "" || mid == "" {
							continue
						}
						models = append(models, LiveModel{ID: p.ID + "/" + mid, Provider: p.ID, Default: p.ID+"/"+mid == s.Routing.DefaultModel, Cost: opencode.ProjectCost(m.Cost)})
					}
				}
				sort.Slice(models, func(i, j int) bool { return models[i].ID < models[j].ID })
				if len(models) > opencode.MaxModels {
					models = models[:opencode.MaxModels]
					out.Evidence += "; live /config/providers (first 500 models)"
				} else {
					out.Evidence += "; live /config/providers"
				}
				out.Models = models
			} else {
				out.Evidence += "; live /config/providers unavailable"
			}
		}
		return out, nil
	}
	all, e := s.discover(ctx)
	if e != nil {
		return nil, e
	}
	if name == "list_repositories" || name == "get_repository" {
		repos := []repository.Repository{}
		seen := map[string]bool{}
		for _, v := range all {
			if v.Repository != nil && !seen[v.Repository.ID] {
				seen[v.Repository.ID] = true
				repos = append(repos, *v.Repository)
			}
		}
		sort.Slice(repos, func(i, j int) bool { return repos[i].ID < repos[j].ID })
		if name == "get_repository" {
			for _, r := range repos {
				if r.ID == a.RepositoryID {
					return s.repositoryView(r), nil
				}
			}
			return nil, execution.Fail("NOT_FOUND", "repository not visible")
		}
		return Repositories{repos}, nil
	}
	matched := []Session{}
	for _, v := range all {
		if a.RepositoryID != "" && (v.Repository == nil || v.Repository.ID != a.RepositoryID) {
			continue
		}
		if a.WorkspaceID != "" && (v.Workspace == nil || v.Workspace.ID != a.WorkspaceID) {
			continue
		}
		if a.ParentSessionID != "" && v.ParentSessionID != a.ParentSessionID {
			continue
		}
		matched = append(matched, v)
	}
	limit := a.Limit
	if limit == 0 {
		limit = 50
	}
	start := a.Offset
	if start > len(matched) {
		start = len(matched)
	}
	end := start + limit
	if end > len(matched) {
		end = len(matched)
	}
	out := FoundSessions{Sessions: matched[start:end]}
	if end < len(matched) {
		out.NextOffset = &end
	}
	return out, nil
}
