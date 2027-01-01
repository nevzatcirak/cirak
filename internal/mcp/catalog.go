package mcp

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/security"
)

// ADR-022 section 6.1 to 6.3 and slice S3: the read-only list_catalog tool.
//
// Which sessions it lists: exactly the sessions the existing authorization lists
// (the immutable operator ACL, through the same bounded discovery as find_sessions).
// The lifecycle roots add the "root" label and filter; they widen nothing, and the
// per-root existing_tools flag (O2) still grants nothing (slice S9). Claude Code
// entries are omitted from this catalog, not guessed: list_catalog lists OpenCode
// only (the ADR-021 adapter is wired for list_sessions and the dashboard).

// catalogDeadline is the one total deadline of a list_catalog call (ADR-022 6.1). A
// variable only so a test can shorten it; nothing else changes it.
var catalogDeadline = 10 * time.Second

// ArchiveOverlay is the READ-ONLY view of the Bridge archive overlay (ADR-022 D16 Q1
// option B, Q5). Nothing in this package can write it. The production implementation
// is EmptyArchiveOverlay: no persistence exists yet (slice S8, then S6), so nothing is
// overlay-archived. An error means the answer is unknown and fails the whole call: a
// session whose archive state is unknown is never listed or hidden by a guess.
type ArchiveOverlay interface {
	Archived(ctx context.Context, sessionID string) (bool, error)
}

// EmptyArchiveOverlay is the production overlay of slice S3: nothing is archived.
type EmptyArchiveOverlay struct{}

// Archived implements ArchiveOverlay.
func (EmptyArchiveOverlay) Archived(context.Context, string) (bool, error) { return false, nil }

// CatalogConfig enables list_catalog. A Server whose Catalog is nil does not
// register the tool (ADR-022 3.1: absent lifecycle configuration, no lifecycle
// tools), so the tool set of an existing deployment is unchanged.
type CatalogConfig struct {
	// Roots are the validated lifecycle roots; an entry's "root" is the one that
	// lexically contains its directory (the directory is already authorized by the
	// ACL, whose check resolves symlinks). Required.
	Roots *security.LifecycleRoots
	// Overlay is read-only. Nil means EmptyArchiveOverlay.
	Overlay ArchiveOverlay
	// Profiles lists the harness profiles by name and description only (ADR-038 A2 HP1, 2.5). Nil: the catalog has no "profiles". It has no write method and the
	// type it returns has no field in which a secret or a profile body could travel; no tool of this package creates, changes or reads a profile.
	Profiles ProfileLister
	// Projects lists the projects Chat may open by name (ADR-022 A1 WP3): a name and a state word, nothing else. Nil: the catalog has no "projects".
	Projects ProjectOpenLister
}

// CatalogProject is one project Chat may name in create_session{project}: its registry name and one state word, `bound` (it has a workspace that is admitted now) or `bindable`
// (it is cloned and a new workspace can be made for it). No path, URL, remote, template or profile.
type CatalogProject struct {
	Name  string `json:"name"`
	State string `json:"state"`
	// Workspaces are the project's workspaces with their agents (SHARE-1, ADR-022 A2 section 6): only for a bound project. Until named workspaces (A2 slice 2) there is one, `main`.
	Workspaces []CatalogWorkspace `json:"workspaces,omitempty"`
	// Room is the room of the project's next session (ROOM, D222); absent when not known.
	Room *ProjectRoom `json:"room,omitempty"`
	// Ceiling (RESOURCES-BY-JOB, D227) is the most a workspace of the project may be given in create_session's resources: the person's values, else what the template gives. Left out:
	// not known.
	Ceiling *CatalogCeiling `json:"ceiling,omitempty"`
}

// CatalogCeiling is a project's ceiling: memory in MiB, whole CPUs, agents at once and disk in GiB.
type CatalogCeiling struct {
	MemoryMiB int `json:"memory_mib"`
	CPUs      int `json:"cpus"`
	Agents    int `json:"agents"`
	DiskGiB   int `json:"disk_gib"`
}

// CatalogWorkspace is one workspace of a project: its name and state word, and its agents.
type CatalogWorkspace struct {
	Name   string         `json:"name"`
	State  string         `json:"state"`
	Agents []CatalogAgent `json:"agents"`
	// MemoryMiB is the workspace's memory limit and AgentsAtOnce the runs that may work in it at once (MEMORY-GATE, D224 (2)): its max_runs, or the default of its memory, one agent
	// per GB. Zero (left out): not known. A run starts only while the host has one run's memory free, besides.
	MemoryMiB    int `json:"memory_mib,omitempty"`
	AgentsAtOnce int `json:"agents_at_once,omitempty"`
	// CPUs and DiskGiB are the workspace's other limits, and ResourcesFrom where its values come from: chosen (by Chat when it was made), project or template (RESOURCES-BY-JOB).
	// Left out: not known (a workspace made before limits were recorded).
	CPUs          int    `json:"cpus,omitempty"`
	DiskGiB       int    `json:"disk_gib,omitempty"`
	ResourcesFrom string `json:"resources_from,omitempty"`
}

// The bounds of a catalog workspace's numbers: what a template may say (32 GiB memory, 16 runs); a value outside them is not told.
const (
	catalogMaxMemoryMiB = 32 << 10
	catalogMaxRuns      = 16
)

// CatalogAgent is one agent of a workspace: its name, its directory in the container's own terms (/work/<agent>; never a host path) and whether a run holds a slot in it now.
type CatalogAgent struct {
	Name      string `json:"name"`
	Directory string `json:"directory"`
	Running   bool   `json:"running"`
	// Model is the model the agent was last asked to use; ModelRan the model of its last run that named one and ModelRanShort its readable form ("Opus 5.6"): each absent when it is not known, and the asked
	// model is never shown in place of the one that ran (MODEL-PER-AGENT-2).
	Model         string `json:"model,omitempty"`
	ModelRan      string `json:"model_ran,omitempty"`
	ModelRanShort string `json:"model_ran_short,omitempty"`
}

// CleanCatalogProject keeps what Chat may be told: every word is checked against its closed set, a name that is not an agent's or a directory that is not /work or below it is dropped, so a
// source can never put free text, a host path or a secret in front of Chat.
func CleanCatalogProject(p CatalogProject) CatalogProject {
	var out []CatalogWorkspace
	for _, w := range p.Workspaces {
		if !agentName.MatchString(w.Name) {
			continue
		}
		cw := CatalogWorkspace{Name: w.Name, State: w.State, Agents: []CatalogAgent{}}
		if w.MemoryMiB > 0 && w.MemoryMiB <= catalogMaxMemoryMiB {
			cw.MemoryMiB = w.MemoryMiB
		}
		if w.AgentsAtOnce > 0 && w.AgentsAtOnce <= catalogMaxRuns {
			cw.AgentsAtOnce = w.AgentsAtOnce
		}
		if w.CPUs > 0 && w.CPUs <= maxResCPUs {
			cw.CPUs = w.CPUs
		}
		if w.DiskGiB > 0 && w.DiskGiB <= maxResDiskGiB {
			cw.DiskGiB = w.DiskGiB
		}
		if resourcesFrom[w.ResourcesFrom] {
			cw.ResourcesFrom = w.ResourcesFrom
		}
		if !workspaceStates[cw.State] {
			cw.State = "unknown"
		}
		for _, a := range w.Agents {
			if agentName.MatchString(a.Name) && (a.Directory == "/work" || strings.HasPrefix(a.Directory, "/work/") && len(a.Directory) <= 40 && !strings.Contains(a.Directory, "..") && !strings.ContainsAny(a.Directory, "\x00\n\r")) {
				a.Model, a.ModelRan = claudecode.RanModel(a.Model), claudecode.RanModel(a.ModelRan) // a model name only, in the shape of a model id: no other text reaches Chat from a source
				a.ModelRanShort = claudecode.ShortModelName(a.ModelRan)
				cw.Agents = append(cw.Agents, a)
			}
		}
		out = append(out, cw)
	}
	p.Workspaces = out
	if c := p.Ceiling; c != nil && (c.MemoryMiB < 1 || c.MemoryMiB > maxResMemoryMiB || c.CPUs < 1 || c.CPUs > maxResCPUs || c.Agents < 1 || c.Agents > maxResAgents || c.DiskGiB < 1 || c.DiskGiB > maxResDiskGiB) {
		p.Ceiling = nil
	} else if c != nil {
		cc := *c
		p.Ceiling = &cc
	}
	return p
}

// ProjectOpenLister is the read-only source of that list.
type ProjectOpenLister interface {
	ChatProjects(ctx context.Context) []CatalogProject
}

// maxCatalogProjects bounds the list.
const maxCatalogProjects = 200

// CatalogProfile is one profile as Chat sees it: a name and one short description, nothing else.
type CatalogProfile struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// ProfileLister is the read-only source of the profile list.
type ProfileLister interface {
	ChatProfiles() []CatalogProfile
}

// maxCatalogProfiles bounds the list (the store holds at most 32).
const maxCatalogProfiles = 32

func (c *CatalogConfig) overlay() ArchiveOverlay {
	if c == nil || c.Overlay == nil {
		return EmptyArchiveOverlay{}
	}
	return c.Overlay
}

// CatalogInput is the list_catalog request. Every filter is optional and an exact match.
type CatalogInput struct {
	Root            string `json:"root,omitempty"`
	State           string `json:"state,omitempty"`
	UpdatedSince    string `json:"updated_since,omitempty"`
	CreatedByBridge *bool  `json:"created_by_bridge,omitempty"`
	HarnessName     string `json:"harness_name,omitempty"`
	IncludeArchived bool   `json:"include_archived,omitempty"`
	Limit           int    `json:"limit,omitempty"`
	Offset          int    `json:"offset,omitempty"`
}

// SessionRef is the first step toward an instance-qualified session identity (ADR-022
// 6.2). It is not the ADR-012 versioned ID: Harness is the "harness:<hash>" identity of the
// native instance and SessionID the existing "opencode:<id>" form.
type SessionRef struct {
	Harness   string `json:"harness"`
	SessionID string `json:"session_id"`
}

// CatalogEntry is one listed session.
type CatalogEntry struct {
	SessionRef  SessionRef `json:"session_ref"`
	HarnessName string     `json:"harness_name"`
	Directory   string     `json:"directory"`
	// Root is the lifecycle root that contains Directory; omitted when none does.
	Root  string `json:"root,omitempty"`
	Title string `json:"title"`
	State string `json:"state"`
	// UpdatedAt is the native time.updated; omitted when the session carries none.
	UpdatedAt string `json:"updated_at,omitempty"`
	// CreatedByBridge is a best-effort provenance LABEL (metadata.hb_origin), never an authority.
	CreatedByBridge bool `json:"created_by_bridge"`
	// Archived is true only for an overlay-archived session, which is listed only with
	// include_archived. It is always present (false for every other row), so a client can tell
	// "not archived" from "the field is not supported".
	Archived bool `json:"archived"`
}

// CatalogWindow is the page the aggregates describe.
type CatalogWindow struct {
	Offset   int `json:"offset"`
	Limit    int `json:"limit"`
	Returned int `json:"returned"`
}

// CatalogAggregates are computed from the returned page only and say so; they are not
// whole-fleet totals (ADR-022 6.2).
type CatalogAggregates struct {
	Scope   string         `json:"scope"`
	Window  CatalogWindow  `json:"window"`
	Total   int            `json:"total"`
	ByState map[string]int `json:"by_state"`
	ByRoot  map[string]int `json:"by_root"`
}

// Catalog is the list_catalog result.
type Catalog struct {
	// Harnesses are the harness kinds this catalog can list. A kind that is not here (Claude
	// Code, which list_catalog does not list) is omitted, not guessed.
	Harnesses []string `json:"harnesses"`
	// Profiles are the harness profiles Chat may name, by name and description only (ADR-038 A2 HP1 2.5).
	Profiles []CatalogProfile `json:"profiles,omitempty"`
	// Projects are the projects create_session may open by name (ADR-022 A1 WP3), sorted by name.
	Projects []CatalogProject `json:"projects,omitempty"`
	Sessions []CatalogEntry   `json:"sessions"`
	// Unavailable names a part of the answer that could not be read, or that this tool does not list, and why (G2-CAT, task #2181). Absent when every part asked for was read: an empty
	// sessions list with no entry here is a list that was read and has nothing in it.
	Unavailable []Unavailable     `json:"unavailable,omitempty"`
	NextOffset  *int              `json:"next_offset,omitempty"`
	Aggregates  CatalogAggregates `json:"aggregates"`
	// Room is the server's room for workspaces and its workspaces (ROOM, D222), read only: absent when not known.
	Room *CatalogRoom `json:"room,omitempty"`
}

// CatalogRoom is the server's workspaces against max_workspaces (this server's limit; a project's own number is its room's `project`), and every workspace this caller may see,
// the ones that sleep longest first. Nothing here removes a workspace: that is the person's, on the console's Workspaces page.
type CatalogRoom struct {
	Workspaces RoomCount      `json:"workspaces"`
	List       []WorkspaceRow `json:"list"`
}

var catalogStates = []string{"idle", "running", "waiting_for_permission", "unknown"}

var harnessNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

const maxCatalogRootBytes = 4096

// catalogFilter is a validated list_catalog request.
type catalogFilter struct {
	root         string
	state        string
	since        time.Time
	hasSince     bool
	bridge       *bool
	harness      string
	includeArch  bool
	limit, start int
}

// parseCatalogFilter validates the catalog arguments. Every refusal is INVALID_INPUT
// before any native read.
func parseCatalogFilter(a args) (catalogFilter, error) {
	f := catalogFilter{root: a.Root, state: a.State, bridge: a.CreatedByBridge, harness: a.HarnessName, includeArch: a.IncludeArchived, limit: a.Limit, start: a.Offset}
	bad := func(msg string) (catalogFilter, error) { return catalogFilter{}, execution.Fail("INVALID_INPUT", msg) }
	if f.root != "" && (len(f.root) > maxCatalogRootBytes || !utf8.ValidString(f.root) || !filepath.IsAbs(f.root) || filepath.Clean(f.root) != f.root) {
		return bad("root must be an absolute, clean path")
	}
	if f.state != "" {
		ok := false
		for _, s := range catalogStates {
			ok = ok || s == f.state
		}
		if !ok {
			return bad("state must be one of idle, running, waiting_for_permission, unknown")
		}
	}
	if a.UpdatedSince != "" {
		t, err := time.Parse(time.RFC3339, a.UpdatedSince)
		if err != nil || len(a.UpdatedSince) > 40 {
			return bad("updated_since must be an RFC 3339 time")
		}
		f.since, f.hasSince = t, true
	}
	if f.harness != "" && !harnessNamePattern.MatchString(f.harness) {
		return bad("invalid harness_name")
	}
	if f.limit == 0 {
		f.limit = 50
	}
	return f, nil
}

// catalogUnavailable is the typed result of a catalog read that did not complete: no
// partial page is ever returned in its place.
func catalogUnavailable() error {
	return &execution.Error{Code: "UPSTREAM_TIMEOUT", Message: "catalog read did not complete within its deadline; no partial result is returned", Retryable: true}
}

func (s *Server) catalogCall(ctx context.Context, a args) (any, error) {
	if s.Catalog == nil || s.Catalog.Roots == nil {
		return nil, execution.Fail("INVALID_INPUT", "unknown tool")
	}
	f, err := parseCatalogFilter(a)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, catalogDeadline)
	defer cancel()
	timedOut := func(e error) bool {
		return errors.Is(e, context.DeadlineExceeded) || ctx.Err() == context.DeadlineExceeded
	}
	var unavailable []Unavailable
	if f.harness == projects.HarnessClaude {
		unavailable = append(unavailable, Unavailable{Part: PartClaudeSessions, Reason: WhyNotListed}) // list_catalog lists OpenCode only: an empty answer for this filter is not "none"
	}
	// The OpenCode listing gets four fifths of the deadline, so that a server that hangs leaves time for the rest of the answer (G2-CAT, task #2181).
	nctx, ncancel := context.WithTimeout(ctx, catalogDeadline/5*4)
	var failed int
	all, err := s.discoverNativeCounting(nctx, &failed)
	ncancel()
	if err == nil && failed > 0 { // a project or a root whose listing failed: the sessions are a short list, and the answer says so (FIX-2185)
		unavailable = append(unavailable, Unavailable{Part: PartOpenCodeSessions, Reason: WhyPartial})
	}
	if err != nil {
		code := envelope(err).Code
		// The projects, the profiles and their workspaces do not need OpenCode: when the caller still waits and the failure is the upstream's, or its share of the deadline, the answer
		// gives what it can and names the OpenCode part as not read. It is never a short page of that part, and never "no sessions" for a listing that failed. Without anything else to
		// give (no projects, no profiles) the error is unchanged.
		if ctx.Err() == nil && (s.Catalog.Projects != nil || s.Catalog.Profiles != nil) && (code == "UPSTREAM_FAILURE" || code == "UPSTREAM_TIMEOUT" || errors.Is(err, context.DeadlineExceeded)) {
			unavailable = append([]Unavailable{{Part: PartOpenCodeSessions, Reason: openCodeReason(err)}}, unavailable...)
			all = nil
		} else if timedOut(err) {
			return nil, catalogUnavailable()
		} else {
			return nil, err
		}
	}
	overlay := s.Catalog.overlay()
	matched := []CatalogEntry{}
	for _, d := range all {
		v := d.view
		if f.harness != "" && f.harness != v.Harness {
			continue
		}
		if f.state != "" && f.state != v.State {
			continue
		}
		root := s.Catalog.Roots.RootOf(v.Directory)
		if f.root != "" && f.root != root {
			continue
		}
		if f.bridge != nil && *f.bridge != d.native.CreatedByBridge() {
			continue
		}
		updated, hasUpdated := d.native.UpdatedAt()
		if f.hasSince && (!hasUpdated || updated.Before(f.since)) {
			continue // a session with no usable update time cannot satisfy the filter
		}
		// ADR-036 S1: a session whose native deletion was proved is never listed from a stale copy (a label, never an authority).
		if t, ok := overlay.(interface{ Tombstoned(string) bool }); ok && t.Tombstoned(v.SessionID) {
			continue
		}
		archived, e := overlay.Archived(ctx, v.SessionID)
		if e != nil {
			if timedOut(e) {
				return nil, catalogUnavailable()
			}
			return nil, execution.Fail("INTERNAL", "archive overlay unavailable; the catalog is not returned without it")
		}
		if archived && !f.includeArch {
			continue
		}
		entry := CatalogEntry{
			SessionRef:  SessionRef{Harness: v.HarnessInstanceID, SessionID: v.SessionID},
			HarnessName: v.Harness, Directory: v.Directory, Root: root, Title: v.Title, State: v.State,
			CreatedByBridge: d.native.CreatedByBridge(), Archived: archived,
		}
		if hasUpdated {
			entry.UpdatedAt = updated.Format(time.RFC3339)
		}
		matched = append(matched, entry)
	}
	if ctx.Err() != nil {
		return nil, catalogUnavailable()
	}
	sort.Slice(matched, func(i, j int) bool { return matched[i].SessionRef.SessionID < matched[j].SessionRef.SessionID })
	start := f.start
	if start > len(matched) {
		start = len(matched)
	}
	end := start + f.limit
	if end > len(matched) {
		end = len(matched)
	}
	page := matched[start:end]
	out := Catalog{Harnesses: []string{"opencode"}, Sessions: nonnil(page), Unavailable: unavailable}
	if s.Catalog.Profiles != nil {
		for i, p := range s.Catalog.Profiles.ChatProfiles() {
			if i >= maxCatalogProfiles {
				break
			}
			out.Profiles = append(out.Profiles, CatalogProfile{Name: p.Name, Description: p.Description}) // rebuilt field by field
		}
	}
	if s.Catalog.Projects != nil {
		for _, p := range s.Catalog.Projects.ChatProjects(ctx) {
			if len(out.Projects) >= maxCatalogProjects {
				break
			}
			if projects.ValidName(p.Name) != nil || (p.State != "bound" && p.State != "bindable") {
				continue // a source can say nothing but a valid name and one of two words
			}
			cp := CatalogProject{Name: p.Name, State: p.State} // rebuilt field by field
			if p.State == "bound" {
				// LIVE-2 (task #2120): a bound project's workspaces and agents (SHARE-1, SPLIT-1), each word checked again here; the rebuild dropped them, so Chat never saw them
				cp.Workspaces = CleanCatalogProject(CatalogProject{Workspaces: p.Workspaces}).Workspaces
			}
			cp.Room = s.projectRoom(ctx, p.Name)
			out.Projects = append(out.Projects, cp)
		}
	}
	if sr := s.serverRoom(ctx); sr != nil {
		if rows, ok := s.visibleRows(ctx); ok {
			if len(rows) > maxCatalogRows {
				rows = rows[:maxCatalogRows]
			}
			out.Room = &CatalogRoom{Workspaces: *sr, List: rows}
		}
	}
	if end < len(matched) {
		out.NextOffset = &end
	}
	out.Aggregates = CatalogAggregates{Scope: "page", Window: CatalogWindow{Offset: start, Limit: f.limit, Returned: len(page)}, Total: len(page),
		ByState: map[string]int{}, ByRoot: map[string]int{}}
	for _, st := range catalogStates {
		out.Aggregates.ByState[st] = 0
	}
	for _, e := range page {
		out.Aggregates.ByState[e.State]++
		if e.Root != "" {
			out.Aggregates.ByRoot[e.Root]++
		}
	}
	return out, nil
}

// Unavailable is one part of a listing that was not read (or is not listed here) and the closed word that says why (G2-CAT, task #2181). Both words come from the sets below; no text of an
// upstream, a path or an error is ever in one.
type Unavailable struct {
	Part   string `json:"part"`
	Reason string `json:"reason"`
}

// The parts a listing can leave out, and the reasons.
const (
	PartOpenCodeSessions = "opencode_sessions"
	PartClaudeSessions   = "claude_sessions"

	WhyUpstreamUnavailable = "upstream_unavailable" // the server of that harness did not answer, or answered with a failure
	WhyTimeout             = "timeout"              // it did not answer within its share of the deadline
	WhyError               = "error"                // its discovery failed for another reason
	WhyPartial             = "partial"              // the part was listed, but a project or root of it failed to answer and was left out: the list is short
	WhyNotListed           = "not_listed"           // this tool does not list that harness at all (list_catalog and Claude Code)
)

// openCodeReason is the closed word for a failed OpenCode listing: a deadline is "timeout", anything else the upstream's own failure.
func openCodeReason(err error) string {
	if errors.Is(err, context.DeadlineExceeded) || envelope(err).Code == "UPSTREAM_TIMEOUT" {
		return WhyTimeout
	}
	return WhyUpstreamUnavailable
}
