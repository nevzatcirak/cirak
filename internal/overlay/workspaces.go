package overlay

// ADR-038 W1 (section 6.4): workspaces.json, the record of the workspaces a provider created. A SEPARATE strict file, version 1, beside the
// overlay's other files, under the same overlay.lock and overlayMu, with a private temporary file, fsync, rename and directory fsync, and its own
// bounds, exactly the discipline of deleted.json. It lives in workspace.state_dir (an overlay directory of its own), so an older binary that
// opens that directory sees only a file it does not know and ignores it: a rollback keeps host mode working. A file that is invalid is an
// error, never an empty state: every workspace operation that depends on it refuses (fail closed); a host root never reads it.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/nevzatcirak/cirak/internal/owner"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// WorkspacesFileName is the record of provider-created workspaces.
	WorkspacesFileName = "workspaces.json"
	// MaxWorkspaceRecords and MaxWorkspacesBytes bound the file. A record is not evictable: a put past the count is a refusal.
	MaxWorkspaceRecords     = 256
	MaxWorkspacesBytes      = 256 << 10
	workspacesFormatVersion = 1
	// MaxTemplateVersion and maxWorkspaceOptions bound the template state of a record.
	MaxTemplateVersion  = 1000000
	maxWorkspaceOptions = 128
	maxOptionLen        = 200
)

// WorkspaceRecord is one workspace: its ID, template, root, worker, state, timestamps and the receipt of its export (opaque, empty until archived).
type WorkspaceRecord struct {
	ID        string
	Template  string
	Root      string
	Worker    string
	State     string
	CreatedAt time.Time
	UpdatedAt time.Time
	Receipt   string
	// ADR-038 A1 section 2 (TW1): the template version the workspace was made from (0: never recorded, which is template version 1: every earlier file), the options it
	// chose (sorted, distinct; the canonical names of workspace.Options) and the options an update removed, which it must be asked about again.
	TemplateVersion int
	Options         []string
	AsksAgain       []string
	// ADR-038 A2 HP2: the profile the workspace was rendered from, its version then (the stale marker compares it with the current one) and the names of the files bound
	// into the workspace under /run/secrets (sorted, distinct; never a value). Empty: no profile was rendered, which is every earlier file.
	Profile        string
	ProfileVersion int
	ProfileFiles   []string
	// ADR-022 A1 WP1: the binding to a cloned project: its registry name, the `remote` when it was bound and the identity of the project directory then. Empty: the workspace of a
	// configured templated root, which is every earlier file.
	Project       string
	ProjectRemote string
	RootDev       uint64
	RootIno       uint64
	// SPLIT-1 (ADR-022 A2 section 3.1): the workspace's name in its project. Empty is `main`, which is every earlier file; a name is never stored as "main".
	ProjectWorkspace string
	// LIMITS-1 (ADR-022 A2 section 5.1): the limits the workspace's container was made with. All zero: none recorded, which is every earlier file.
	Limits WorkspaceLimits
	// RESOURCES-BY-JOB (task #2781, D227): what Chat chose for this workspace when it was made, each field optional (0 is "not chosen": the project's value). The zero value is no
	// choice, which is every earlier file; Limits stays what the container carries.
	Chosen WorkspaceChoice
	// ADR-042 M0 (section 9 and 11): the workspace's owner and the machine it lives on. Read from a file they are always owner.Fixed and owner.Machine (absent is those, which is
	// every earlier file); empty in a record a caller builds means the same. Neither is written for those values, so the file keeps its bytes; anything else is refused.
	Owner   string
	Machine string
	// K8S-6 (D197 DQ-2633-2 (a)): the seed's marker (`copying`, `done`), the layout (2, or 0 for layout 1) and the agents of a workspace whose files are not on this host (a Kubernetes
	// workspace's claim). Empty: none, which is every earlier file and every Docker workspace (whose marker and layout are files of its directory). Set by SetWorkspaceSeed only; a
	// PutWorkspace keeps them.
	Seed   string
	Layout int
	Agents []string
	// HOME-WORDS (#2884, D237 (3), D245 item 8): per agent of the workspace, the first request a person gave it (the first line, at most 200 characters, written ONCE by the Bridge:
	// RecordFirstRequest) and its short job (at most 18 characters: SetShortJob). Nil: none, which is every earlier file. A Put keeps them.
	FirstRequests map[string]string
	ShortJobs     map[string]string
	// AgentModels is the model each agent was last ASKED to use (MODEL-PER-AGENT-2, D225: the model of create_session or of a prompt that named one); RanModels is the model its last run
	// really used, as the harness said it. Both are the Bridge's own writes and never come from an agent.
	AgentModels map[string]string
	RanModels   map[string]string
}

// WorkspaceLimits are the four container limits of a workspace record: memory in MiB, whole CPUs, processes and disk in GiB. The bounds are the templates' (8 CPUs, 32 GiB, 4096
// processes, 200 GiB); a record holds all four or none.
type WorkspaceLimits struct {
	MemoryMiB int `json:"memory_mib"`
	CPUs      int `json:"cpus"`
	PIDs      int `json:"pids"`
	DiskGiB   int `json:"disk_gib"`
}

// WorkspaceChoice is what Chat chose for a workspace (RESOURCES-BY-JOB): memory in MiB, whole CPUs, disk in GiB and the agents that may work at once; each 0 or inside the
// templates' bounds (32 GiB, 8 CPUs, 200 GiB, 16 agents). Processes are never chosen.
type WorkspaceChoice struct {
	MemoryMiB int `json:"memory_mib,omitempty"`
	CPUs      int `json:"cpus,omitempty"`
	DiskGiB   int `json:"disk_gib,omitempty"`
	Agents    int `json:"agents,omitempty"`
}

// EffectiveTemplateVersion is the recorded template version, 1 for a record that never stored one.
func (r WorkspaceRecord) EffectiveTemplateVersion() int {
	if r.TemplateVersion == 0 {
		return 1
	}
	return r.TemplateVersion
}

type workspaceEntry struct {
	ID        string `json:"id"`
	Template  string `json:"template"`
	Root      string `json:"root"`
	Worker    string `json:"worker"`
	State     string `json:"state"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	Receipt   string `json:"receipt"`
	// the template state is written only when there is some, so a record without it is byte-identical to every earlier file
	TemplateVersion int      `json:"template_version,omitempty"`
	Options         []string `json:"options,omitempty"`
	AsksAgain       []string `json:"asks_again,omitempty"`
	// the profile state is written only when there is some, so a record without it is byte-identical to every earlier file
	Profile        string   `json:"profile,omitempty"`
	ProfileVersion int      `json:"profile_version,omitempty"`
	ProfileFiles   []string `json:"profile_files,omitempty"`
	// the binding is written only when there is one, so a record without it is byte-identical to every earlier file
	Project       string `json:"project,omitempty"`
	ProjectRemote string `json:"project_remote,omitempty"`
	RootDev       uint64 `json:"root_dev,omitempty"`
	RootIno       uint64 `json:"root_ino,omitempty"`
	// the name is written only for a workspace that is not `main`, so every earlier record (and every `main`) is byte-identical to before (SPLIT-1)
	ProjectWorkspace string `json:"project_workspace,omitempty"`
	// the limits are written only when the workspace has some, so a record without them is byte-identical to every earlier file
	Limits *WorkspaceLimits `json:"limits,omitempty"`
	// the choice is written only when there is one, and only its set fields (RESOURCES-BY-JOB)
	Chosen *WorkspaceChoice `json:"chosen,omitempty"`
	// ADR-042 M0: written only for a second owner or another machine, which are refused, so never: every file stays byte-identical to rc.24's
	Owner   string `json:"owner,omitempty"`
	Machine string `json:"machine,omitempty"`
	// K8S-6: written only when there is a seed state, so every earlier record is byte-identical to before
	Seed   string   `json:"seed,omitempty"`
	Layout int      `json:"layout,omitempty"`
	Agents []string `json:"agents,omitempty"`
	// HOME-WORDS: written only when an agent has one, so every earlier record is byte-identical to before
	FirstRequests map[string]string `json:"first_requests,omitempty"`
	ShortJobs     map[string]string `json:"short_jobs,omitempty"`
	AgentModels   map[string]string `json:"agent_models,omitempty"`
	RanModels     map[string]string `json:"ran_models,omitempty"`
}

type workspacesFile struct {
	Version    int              `json:"version"`
	Workspaces []workspaceEntry `json:"workspaces"`
}

var (
	wsIDPattern       = regexp.MustCompile(`^ws_[a-z2-7]{26}$`)
	wsTemplatePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	wsReceiptPattern  = regexp.MustCompile(`^[A-Za-z0-9._:/+=-]{0,256}$`)
	wsOptionPattern   = regexp.MustCompile(`^[a-z]+(:[a-z0-9._/-]+)+$`)
	wsProfilePattern  = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
	wsProfileFilePat  = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)
	wsNamePattern     = regexp.MustCompile(`^[a-z][a-z0-9-]{0,15}$`) // a workspace's name in its project (ADR-022 A2 3.1, SPLIT-1)
	wsProjectPattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	wsRemotePattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)
	wsStates          = map[string]bool{"creating": true, "running": true, "stopped": true, "dormant": true, "deleted": true, "failed": true}
)

func validWorkspaceRecord(r WorkspaceRecord) error {
	switch {
	case !wsIDPattern.MatchString(r.ID):
		return errors.New("bad workspace ID")
	case !wsTemplatePattern.MatchString(r.Template):
		return errors.New("bad template name")
	case !filepath.IsAbs(r.Root) || filepath.Clean(r.Root) != r.Root || len(r.Root) > 4096 || strings.ContainsAny(r.Root, "\x00\n"):
		return errors.New("bad root")
	case !validWorkspaceWorker(r.Worker):
		return errors.New("bad worker")
	case !wsStates[r.State]:
		return errors.New("bad state")
	case r.CreatedAt.IsZero() || r.UpdatedAt.IsZero() || r.UpdatedAt.Before(r.CreatedAt):
		return errors.New("bad time")
	case !wsReceiptPattern.MatchString(r.Receipt):
		return errors.New("bad receipt")
	case r.TemplateVersion < 0 || r.TemplateVersion > MaxTemplateVersion:
		return errors.New("bad template version")
	case owner.Check(r.Owner) != nil:
		return owner.ErrNotSupported // ADR-042 M0: a second owner
	case owner.CheckMachine(r.Machine) != nil:
		return owner.CheckMachine(r.Machine) // ADR-042 M0: a workspace lives on the server
	}
	if err := validProfileState(r); err != nil {
		return err
	}
	if err := validBindingState(r); err != nil {
		return err
	}
	if err := validSeedState(r); err != nil {
		return err
	}
	if err := validLimits(r.Limits); err != nil {
		return err
	}
	if err := validAgentTexts(r.FirstRequests, maxFirstRequestRunes); err != nil {
		return errors.New("first_requests: " + err.Error())
	}
	if err := validAgentTexts(r.ShortJobs, maxShortJobRunes); err != nil {
		return errors.New("short_jobs: " + err.Error())
	}
	if err := validAgentModels(r.AgentModels); err != nil {
		return errors.New("agent_models: " + err.Error())
	}
	if err := validAgentModels(r.RanModels); err != nil {
		return errors.New("ran_models: " + err.Error())
	}
	if err := validChoice(r.Chosen); err != nil {
		return err
	}
	if err := validOptionSet(r.Options); err != nil {
		return errors.New("options: " + err.Error())
	}
	if err := validOptionSet(r.AsksAgain); err != nil {
		return errors.New("asks_again: " + err.Error())
	}
	return nil
}

// validProfileState accepts no profile at all, or a profile name with a version from 1 and a sorted, distinct list of at most 16 file names.
func validProfileState(r WorkspaceRecord) error {
	if r.Profile == "" {
		if r.ProfileVersion != 0 || len(r.ProfileFiles) != 0 {
			return errors.New("profile state without a profile")
		}
		return nil
	}
	if !wsProfilePattern.MatchString(r.Profile) || r.ProfileVersion < 1 || r.ProfileVersion > 1<<30 || len(r.ProfileFiles) > 16 {
		return errors.New("bad profile state")
	}
	for i, n := range r.ProfileFiles {
		if !wsProfileFilePat.MatchString(n) || (i > 0 && r.ProfileFiles[i-1] >= n) {
			return errors.New("bad profile file list")
		}
	}
	return nil
}

// The bounds of the texts a record keeps per agent (HOME-WORDS): the first request is the first line, cut at a word at 200 characters; the short job is 18.
const (
	maxFirstRequestRunes = 200
	maxShortJobRunes     = 18
)

// validAgentText accepts one line of valid UTF-8 text with no control character, from 1 to max characters.
func validAgentText(t string, max int) bool {
	if t == "" || !utf8.ValidString(t) || utf8.RuneCountInString(t) > max {
		return false
	}
	for _, r := range t {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) { // format characters (bidi controls, zero-width, BOM) could reorder or hide what a row says
			return false
		}
	}
	return true
}

// validAgentTexts accepts no texts, or at most maxSeedAgents agents of the name's shape, each with one valid line of at most max characters.
func validAgentTexts(m map[string]string, max int) error {
	if len(m) > maxSeedAgents {
		return errors.New("too many agents")
	}
	for a, t := range m {
		if !wsNamePattern.MatchString(a) || !validAgentText(t, max) {
			return errors.New("bad entry")
		}
	}
	return nil
}

// validLimits accepts no limits at all, or all four fields from 1 to the templates' bounds.
func validLimits(l WorkspaceLimits) error {
	if l == (WorkspaceLimits{}) {
		return nil
	}
	if l.MemoryMiB < 1 || l.MemoryMiB > 32<<10 || l.CPUs < 1 || l.CPUs > 8 || l.PIDs < 1 || l.PIDs > 4096 || l.DiskGiB < 1 || l.DiskGiB > 200 {
		return errors.New("bad limits")
	}
	return nil
}

// validChoice accepts each field of a choice at 0 (not chosen) or from 1 to the templates' bounds.
func validChoice(c WorkspaceChoice) error {
	for _, f := range [4][2]int{{c.MemoryMiB, 32 << 10}, {c.CPUs, 8}, {c.DiskGiB, 200}, {c.Agents, 16}} {
		if f[0] < 0 || f[0] > f[1] {
			return errors.New("bad choice")
		}
	}
	return nil
}

// validBindingState accepts no binding at all, or a project name with its remote, and the identity of the project directory: an inode is never zero, and the root of a bound workspace
// is exactly `<dir>/<project>`, so a record whose root does not end in its project name is refused.
func validBindingState(r WorkspaceRecord) error {
	if r.ProjectWorkspace != "" && (r.Project == "" || r.ProjectWorkspace == "main" || !wsNamePattern.MatchString(r.ProjectWorkspace)) {
		return errors.New("bad workspace name") // SPLIT-1: a name only with a project, never `main` itself (empty is main)
	}
	if r.Project == "" {
		if r.ProjectRemote != "" || r.RootDev != 0 || r.RootIno != 0 {
			return errors.New("binding state without a project")
		}
		return nil
	}
	if !wsProjectPattern.MatchString(r.Project) || r.Project == "." || r.Project == ".." || !wsRemotePattern.MatchString(r.ProjectRemote) || r.RootIno == 0 || filepath.Base(r.Root) != r.Project {
		return errors.New("bad binding state")
	}
	return nil
}

// maxSeedAgents bounds a record's agents (a project's agents are bounded far below it).
const maxSeedAgents = 64

// validSeedState accepts no seed state, or a bound record's marker with layout 0 (1) or 2, and for layout 2 a sorted, distinct list of agent names.
func validSeedState(r WorkspaceRecord) error {
	switch {
	case r.Seed == "" && (r.Layout != 0 || len(r.Agents) != 0):
		return errors.New("seed state without a seed")
	case r.Seed == "":
		return nil
	case r.Project == "" || r.Seed != "copying" && r.Seed != "done" || r.Layout != 0 && r.Layout != 2 || r.Layout == 0 && len(r.Agents) != 0 || len(r.Agents) > maxSeedAgents:
		return errors.New("bad seed state")
	}
	for i, a := range r.Agents {
		if !wsNamePattern.MatchString(a) || i > 0 && r.Agents[i-1] >= a {
			return errors.New("bad agent list")
		}
	}
	return nil
}

// SetWorkspaceSeed sets the seed state of a bound record (K8S-6) and changes nothing else. The agents are sorted; a marker `done` never goes back to `copying`.
func (s *Store) SetWorkspaceSeed(ctx context.Context, id, seed string, layout int, agents []string) error {
	if !wsIDPattern.MatchString(id) {
		return fail(KindInvalidID, "not a workspace ID", nil)
	}
	agents = slices.Sorted(slices.Values(agents))
	return s.changeWorkspaces(ctx, func(recs map[string]WorkspaceRecord) (bool, error) {
		r, ok := recs[id]
		if !ok {
			return false, fail(KindInvalidID, "no such workspace record", nil)
		}
		if r.Seed == "done" && seed != "done" {
			return false, fail(KindInvalidID, "a finished seed does not go back", nil)
		}
		r.Seed, r.Layout, r.Agents = seed, layout, agents
		if len(agents) == 0 {
			r.Agents = nil
		}
		if err := validSeedState(r); err != nil {
			return false, fail(KindInvalidID, "not a valid seed state: "+err.Error(), nil)
		}
		recs[id] = r
		return true, nil
	})
}

// RecordFirstRequest keeps the first request a person gave an agent of a workspace: written ONCE, so a second call for the same agent changes nothing and reports false. The text is
// one line (the caller cuts it); a text of another shape, an agent name of another shape, an unknown record or one more agent than the bound is refused and nothing is written.
func (s *Store) RecordFirstRequest(ctx context.Context, id, agent, text string) (bool, error) {
	return s.setAgentText(ctx, id, agent, text, maxFirstRequestRunes, false, func(r *WorkspaceRecord) *map[string]string { return &r.FirstRequests })
}

// SetShortJob keeps the short job of an agent (at most 18 characters, one line), replacing an earlier one (D245 item 8; the tool argument that gives it is LIVE-1's).
func (s *Store) SetShortJob(ctx context.Context, id, agent, text string) error {
	_, err := s.setAgentText(ctx, id, agent, text, maxShortJobRunes, true, func(r *WorkspaceRecord) *map[string]string { return &r.ShortJobs })
	return err
}

func (s *Store) setAgentText(ctx context.Context, id, agent, text string, max int, replace bool, field func(*WorkspaceRecord) *map[string]string) (bool, error) {
	if !wsIDPattern.MatchString(id) {
		return false, fail(KindInvalidID, "not a workspace ID", nil)
	}
	if !wsNamePattern.MatchString(agent) || !validAgentText(text, max) {
		return false, fail(KindInvalidID, "not an agent name and one short line of text", nil)
	}
	written := false
	err := s.changeWorkspaces(ctx, func(recs map[string]WorkspaceRecord) (bool, error) {
		r, ok := recs[id]
		if !ok {
			return false, fail(KindInvalidID, "no such workspace record", nil)
		}
		if r.State == "deleted" { // nothing is written into a removed workspace's record, however late the prompt
			return false, nil
		}
		m := field(&r)
		old, has := (*m)[agent]
		if has && (!replace || old == text) {
			return false, nil
		}
		if !has && len(*m) >= maxSeedAgents {
			return false, fail(KindLimit, "too many agents with a text in one workspace", nil)
		}
		n := make(map[string]string, len(*m)+1)
		for k, v := range *m {
			n[k] = v
		}
		n[agent] = text
		*m = n
		recs[id] = r
		written = true
		return true, nil
	})
	return written && err == nil, err
}

// SetAgentModel keeps the model an agent was last asked to use (replacing an earlier one); SetRanModel keeps the model of its last run that named one (a later run whose stream names none leaves the older one). Only the Bridge calls them. A model of
// another shape, an agent name of another shape, an unknown record or a removed workspace's record (nothing is written into it) write nothing.
func (s *Store) SetAgentModel(ctx context.Context, id, agent, model string) error {
	return s.setModel(ctx, id, agent, model, func(r *WorkspaceRecord) *map[string]string { return &r.AgentModels })
}

// SetRanModel: see SetAgentModel.
func (s *Store) SetRanModel(ctx context.Context, id, agent, model string) error {
	return s.setModel(ctx, id, agent, model, func(r *WorkspaceRecord) *map[string]string { return &r.RanModels })
}

func (s *Store) setModel(ctx context.Context, id, agent, model string, field func(*WorkspaceRecord) *map[string]string) error {
	if !validModelName(model) {
		return fail(KindInvalidID, "not a model name", nil)
	}
	_, err := s.setAgentText(ctx, id, agent, model, maxModelRunes, true, field)
	return err
}

// maxModelRunes bounds a kept model id; modelNamePattern is its shape (the stream's own ids: letters, digits, dot, dash, and a [..] tag).
const maxModelRunes = 80

var modelNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._\-\[\]]{0,79}$`)

func validModelName(s string) bool { return modelNamePattern.MatchString(s) }

// validAgentModels accepts no models, or at most maxSeedAgents agents of the name's shape, each with a model name.
func validAgentModels(m map[string]string) error {
	if len(m) > maxSeedAgents {
		return errors.New("too many agents")
	}
	for a, v := range m {
		if !wsNamePattern.MatchString(a) || !validModelName(v) {
			return errors.New("bad entry")
		}
	}
	return nil
}

// ForgetAgent removes what the record keeps of one agent: its first request and its short job (HOME-WORDS: the record goes when the agent is deleted, and stays with an archive). An agent with
// neither, and a record that is not there, change nothing and are no error.
func (s *Store) ForgetAgent(ctx context.Context, id, agent string) error {
	if !wsIDPattern.MatchString(id) || !wsNamePattern.MatchString(agent) {
		return fail(KindInvalidID, "not a workspace ID and an agent name", nil)
	}
	return s.changeWorkspaces(ctx, func(recs map[string]WorkspaceRecord) (bool, error) {
		r, ok := recs[id]
		if !ok {
			return false, nil
		}
		_, a := r.FirstRequests[agent]
		_, b := r.ShortJobs[agent]
		_, c := r.AgentModels[agent]
		_, d := r.RanModels[agent]
		if !a && !b && !c && !d {
			return false, nil
		}
		drop := func(m map[string]string) map[string]string {
			n := make(map[string]string, len(m))
			for k, v := range m {
				if k != agent {
					n[k] = v
				}
			}
			if len(n) == 0 {
				return nil
			}
			return n
		}
		r.FirstRequests, r.ShortJobs = drop(r.FirstRequests), drop(r.ShortJobs)
		r.AgentModels, r.RanModels = drop(r.AgentModels), drop(r.RanModels)
		recs[id] = r
		return true, nil
	})
}

// validOptionSet accepts a sorted list of distinct canonical option names within the bounds.
func validOptionSet(opts []string) error {
	if len(opts) > maxWorkspaceOptions {
		return errors.New("too many")
	}
	for i, o := range opts {
		if len(o) > maxOptionLen || !wsOptionPattern.MatchString(o) {
			return errors.New("not a canonical option name")
		}
		if i > 0 && opts[i-1] >= o {
			return errors.New("not sorted and distinct")
		}
	}
	return nil
}

// normalizeOptions returns a sorted copy (distinctness is checked after, so a duplicate is refused, never merged).
func normalizeOptions(opts []string) []string {
	if len(opts) == 0 {
		return nil
	}
	out := append([]string(nil), opts...)
	sort.Strings(out)
	return out
}

func validWorkspaceWorker(w string) bool {
	if len(w) > 64 {
		return false
	}
	for _, c := range w {
		if c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}

// WorkspaceRecords reads workspaces.json now (no cache) under overlayMu, sorted by ID. A missing file is the empty state; anything invalid is an error.
func (s *Store) WorkspaceRecords() ([]WorkspaceRecord, error) {
	ctx, cancel := context.WithTimeout(context.Background(), WriteBound)
	defer cancel()
	if err := s.lockDeleted(ctx); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	recs, err := s.readWorkspacesLocked()
	if err != nil {
		return nil, err
	}
	return sortedWorkspaces(recs), nil
}

// WorkspaceOwner is the owner of the workspace by ID as the file states it ("" is the fixed owner), and false for an ID that is not held or a file that cannot be read (ADR-044 P2: the
// one lookup the Bridge's Owners asks for a workspace).
func (s *Store) WorkspaceOwner(id string) (string, bool) {
	recs, err := s.WorkspaceRecords()
	if err != nil {
		return "", false
	}
	for _, r := range recs {
		if r.ID == id {
			return owner.Stored(r.Owner), true
		}
	}
	return "", false
}

// PutWorkspace inserts or replaces a record by ID. The process must hold the overlay write role; an invalid file or record is a refusal that changes nothing.
func (s *Store) PutWorkspace(ctx context.Context, r WorkspaceRecord) error {
	r.Options, r.AsksAgain = normalizeOptions(r.Options), normalizeOptions(r.AsksAgain)
	if err := validWorkspaceRecord(r); err != nil {
		return fail(KindInvalidID, "not a valid workspace record: "+err.Error(), nil)
	}
	r.CreatedAt, r.UpdatedAt = r.CreatedAt.UTC().Truncate(time.Second), r.UpdatedAt.UTC().Truncate(time.Second)
	return s.changeWorkspaces(ctx, func(recs map[string]WorkspaceRecord) (bool, error) {
		old, ok := recs[r.ID]
		if !ok && len(recs) >= MaxWorkspaceRecords {
			return false, fail(KindLimit, "workspaces.json is at its record bound", nil)
		}
		if r.State == "deleted" { // what a person typed does not outlive the workspace: the tombstone keeps no first request and no short job (an archive row keeps its own facts)
			r.FirstRequests, r.ShortJobs, r.AgentModels, r.RanModels = nil, nil, nil, nil
		} else if r.FirstRequests == nil && r.ShortJobs == nil && r.AgentModels == nil && r.RanModels == nil { // the first requests and short jobs are the Bridge's own writes (RecordFirstRequest, SetShortJob): a Put keeps them
			r.FirstRequests, r.ShortJobs, r.AgentModels, r.RanModels = old.FirstRequests, old.ShortJobs, old.AgentModels, old.RanModels
		}
		if r.Seed == "" { // the seed state is SetWorkspaceSeed's: a Put keeps it
			r.Seed, r.Layout, r.Agents = old.Seed, old.Layout, old.Agents
			if validSeedState(r) != nil { // a seeded record cannot lose its project under its seed state
				return false, fail(KindInvalidID, "not a valid workspace record: the seed state needs its binding", nil)
			}
		}
		recs[r.ID] = r
		return true, nil
	})
}

// ErrNoWorkspaceRecord is UpdateWorkspace's answer for an ID the store does not hold.
var ErrNoWorkspaceRecord = errors.New("no such workspace record")

// UpdateWorkspace changes one record as the file has it, under the store's write lock (FIX-2865): f gets the record and alters it; the result is checked as PutWorkspace checks one and
// written. An error of f, or an invalid result, writes nothing; an ID the store does not hold is ErrNoWorkspaceRecord.
func (s *Store) UpdateWorkspace(ctx context.Context, id string, f func(*WorkspaceRecord) error) (WorkspaceRecord, error) {
	if !wsIDPattern.MatchString(id) {
		return WorkspaceRecord{}, fail(KindInvalidID, "not a workspace ID", nil)
	}
	var out WorkspaceRecord
	err := s.changeWorkspaces(ctx, func(recs map[string]WorkspaceRecord) (bool, error) {
		r, ok := recs[id]
		if !ok {
			return false, ErrNoWorkspaceRecord
		}
		if err := f(&r); err != nil {
			return false, err
		}
		r.Options, r.AsksAgain = normalizeOptions(r.Options), normalizeOptions(r.AsksAgain)
		r.CreatedAt, r.UpdatedAt = r.CreatedAt.UTC().Truncate(time.Second), r.UpdatedAt.UTC().Truncate(time.Second)
		if r.ID != id {
			return false, fail(KindInvalidID, "an update cannot change a record's ID", nil)
		}
		if err := validWorkspaceRecord(r); err != nil {
			return false, fail(KindInvalidID, "not a valid workspace record: "+err.Error(), nil)
		}
		if validSeedState(r) != nil {
			return false, fail(KindInvalidID, "not a valid workspace record: the seed state needs its binding", nil)
		}
		recs[id], out = r, r
		return true, nil
	})
	if err != nil {
		return WorkspaceRecord{}, err
	}
	return out, nil
}

// MarkAsksAgain records the options an update of the workspace's template removed (the answer to ask again), replacing an earlier mark. It changes nothing else: the
// recorded version and options stay as they were, so no update happens by itself (ADR-038 A1 section 2).
func (s *Store) MarkAsksAgain(ctx context.Context, id string, removed []string) error {
	if !wsIDPattern.MatchString(id) {
		return fail(KindInvalidID, "not a workspace ID", nil)
	}
	removed = normalizeOptions(removed)
	if err := validOptionSet(removed); err != nil {
		return fail(KindInvalidID, "not a valid option set: "+err.Error(), nil)
	}
	return s.changeWorkspaces(ctx, func(recs map[string]WorkspaceRecord) (bool, error) {
		r, ok := recs[id]
		if !ok {
			return false, fail(KindInvalidID, "no such workspace record", nil)
		}
		for _, o := range removed {
			if !slices.Contains(r.Options, o) { // what an update removed is something the workspace had chosen (review #1329 P3-4)
				return false, fail(KindInvalidID, "an option the workspace never chose cannot be marked to ask again", nil)
			}
		}
		r.AsksAgain = removed
		recs[id] = r
		return true, nil
	})
}

// AcceptTemplateUpdate is the explicit operator step: the workspace moves to a newer template version with the options the operator picked, and its question is cleared.
// A version that is not higher than the recorded one is refused.
func (s *Store) AcceptTemplateUpdate(ctx context.Context, id string, version int, options []string) error {
	if !wsIDPattern.MatchString(id) {
		return fail(KindInvalidID, "not a workspace ID", nil)
	}
	options = normalizeOptions(options)
	if version < 1 || version > MaxTemplateVersion || validOptionSet(options) != nil {
		return fail(KindInvalidID, "not a valid template version or option set", nil)
	}
	return s.changeWorkspaces(ctx, func(recs map[string]WorkspaceRecord) (bool, error) {
		r, ok := recs[id]
		if !ok {
			return false, fail(KindInvalidID, "no such workspace record", nil)
		}
		if version <= r.EffectiveTemplateVersion() {
			return false, fail(KindInvalidID, "the template version must be higher than the recorded one", nil)
		}
		r.TemplateVersion, r.Options, r.AsksAgain = version, options, nil
		recs[id] = r
		return true, nil
	})
}

// RemoveWorkspace removes a record; an absent record is a no-op (nothing is written).
func (s *Store) RemoveWorkspace(ctx context.Context, id string) error {
	if !wsIDPattern.MatchString(id) {
		return fail(KindInvalidID, "not a workspace ID", nil)
	}
	return s.changeWorkspaces(ctx, func(recs map[string]WorkspaceRecord) (bool, error) {
		if _, ok := recs[id]; !ok {
			return false, nil
		}
		delete(recs, id)
		return true, nil
	})
}

func (s *Store) changeWorkspaces(ctx context.Context, f func(map[string]WorkspaceRecord) (bool, error)) error {
	if err := s.lockDeleted(ctx); err != nil {
		return err
	}
	defer s.mu.Unlock()
	if !s.canWrite {
		return fail(KindUnavailable, "this process does not hold the overlay write role", nil)
	}
	recs, err := s.readWorkspacesLocked()
	if err != nil {
		return err
	}
	write, err := f(recs)
	if err != nil || !write {
		return err
	}
	return s.writeWorkspacesLocked(recs)
}

func sortedWorkspaces(recs map[string]WorkspaceRecord) []WorkspaceRecord {
	out := make([]WorkspaceRecord, 0, len(recs))
	for _, r := range recs {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (s *Store) readWorkspacesLocked() (map[string]WorkspaceRecord, error) {
	recs := map[string]WorkspaceRecord{}
	li, err := s.root.Lstat(WorkspacesFileName)
	if errors.Is(err, os.ErrNotExist) {
		return recs, nil
	}
	if err != nil {
		return nil, fail(KindUnavailable, "workspaces.json cannot be inspected", err)
	}
	if li.Mode()&os.ModeSymlink != 0 || !li.Mode().IsRegular() || li.Mode().Perm() != 0o600 || !ownedByUs(li) || nlink(li) != 1 {
		return nil, fail(KindUnavailable, "workspaces.json must be a private regular single-link file owned by the service user", nil)
	}
	if li.Size() > MaxWorkspacesBytes {
		return nil, fail(KindUnavailable, "workspaces.json is over its size bound", nil)
	}
	f, err := s.root.Open(WorkspacesFileName)
	if err != nil {
		return nil, fail(KindUnavailable, "workspaces.json cannot be opened", err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !os.SameFile(fi, li) {
		return nil, fail(KindUnavailable, "workspaces.json was replaced while opening", nil)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxWorkspacesBytes+1))
	if err != nil || len(data) > MaxWorkspacesBytes {
		return nil, fail(KindUnavailable, "workspaces.json cannot be read within its bound", err)
	}
	if err := decodeWorkspaces(data, recs); err != nil {
		return nil, fail(KindUnavailable, "workspaces.json is invalid", err)
	}
	return recs, nil
}

func decodeWorkspaces(data []byte, recs map[string]WorkspaceRecord) error {
	if err := noDuplicateKeys(data); err != nil {
		return err
	}
	var raw workspacesFile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("trailing data")
	}
	if raw.Version != workspacesFormatVersion || raw.Workspaces == nil {
		return errors.New("not version 1 with workspaces")
	}
	if len(raw.Workspaces) > MaxWorkspaceRecords {
		return errors.New("over its entry bound")
	}
	for _, e := range raw.Workspaces {
		c, err1 := time.Parse(timeLayout, e.CreatedAt)
		u, err2 := time.Parse(timeLayout, e.UpdatedAt)
		r := WorkspaceRecord{ID: e.ID, Template: e.Template, Root: e.Root, Worker: e.Worker, State: e.State, CreatedAt: c, UpdatedAt: u, Receipt: e.Receipt,
			TemplateVersion: e.TemplateVersion, Options: e.Options, AsksAgain: e.AsksAgain, Profile: e.Profile, ProfileVersion: e.ProfileVersion, ProfileFiles: e.ProfileFiles,
			Project: e.Project, ProjectRemote: e.ProjectRemote, RootDev: e.RootDev, RootIno: e.RootIno, ProjectWorkspace: e.ProjectWorkspace, Owner: e.Owner, Machine: e.Machine,
			Seed: e.Seed, Layout: e.Layout, Agents: e.Agents, FirstRequests: e.FirstRequests, ShortJobs: e.ShortJobs, AgentModels: e.AgentModels, RanModels: e.RanModels}
		if e.Limits != nil {
			r.Limits = *e.Limits
			if r.Limits == (WorkspaceLimits{}) { // an object of zeros is not "none": the writer never makes one
				return errors.New("bad entry")
			}
		}
		if e.Chosen != nil {
			r.Chosen = *e.Chosen
			if r.Chosen == (WorkspaceChoice{}) { // an empty choice is not "none": the writer never makes one
				return errors.New("bad entry")
			}
		}
		if err1 != nil || err2 != nil || validWorkspaceRecord(r) != nil {
			return errors.New("bad entry")
		}
		r.Owner, r.Machine = owner.Read(r.Owner), owner.ReadMachine(r.Machine)
		if _, dup := recs[r.ID]; dup {
			return errors.New("duplicate workspace ID")
		}
		recs[r.ID] = r
	}
	return nil
}

func (s *Store) writeWorkspacesLocked(recs map[string]WorkspaceRecord) error {
	out := workspacesFile{Version: workspacesFormatVersion, Workspaces: make([]workspaceEntry, 0, len(recs))}
	for _, r := range sortedWorkspaces(recs) {
		out.Workspaces = append(out.Workspaces, workspaceEntry{ID: r.ID, Template: r.Template, Root: r.Root, Worker: r.Worker, State: r.State,
			CreatedAt: r.CreatedAt.UTC().Format(timeLayout), UpdatedAt: r.UpdatedAt.UTC().Format(timeLayout), Receipt: r.Receipt,
			TemplateVersion: r.TemplateVersion, Options: r.Options, AsksAgain: r.AsksAgain, Profile: r.Profile, ProfileVersion: r.ProfileVersion, ProfileFiles: r.ProfileFiles,
			Project: r.Project, ProjectRemote: r.ProjectRemote, RootDev: r.RootDev, RootIno: r.RootIno, ProjectWorkspace: r.ProjectWorkspace,
			Owner: owner.Stored(r.Owner), Machine: owner.StoredMachine(r.Machine), Seed: r.Seed, Layout: r.Layout, Agents: r.Agents,
			FirstRequests: r.FirstRequests, ShortJobs: r.ShortJobs, AgentModels: r.AgentModels, RanModels: r.RanModels})
		if r.Limits != (WorkspaceLimits{}) {
			l := r.Limits
			out.Workspaces[len(out.Workspaces)-1].Limits = &l
		}
		if r.Chosen != (WorkspaceChoice{}) {
			c := r.Chosen
			out.Workspaces[len(out.Workspaces)-1].Chosen = &c
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(out); err != nil {
		return fail(KindUnavailable, "encode workspaces.json", err)
	}
	if buf.Len() > MaxWorkspacesBytes {
		return fail(KindLimit, "workspaces.json would exceed its size bound", nil)
	}
	name, err := s.writeTmp(buf.Bytes())
	if err != nil {
		return err
	}
	if err := s.root.Rename(name, WorkspacesFileName); err != nil {
		_ = s.root.Remove(name)
		return fail(KindUnavailable, "workspaces.json rename failed; nothing changed", err)
	}
	if err := s.syncDir(); err != nil {
		return fail(KindUncertain, "directory fsync failed after the workspaces.json rename", err)
	}
	return nil
}

// noDuplicateKeys refuses an object with a repeated key at any depth (encoding/json keeps the last one silently).
func noDuplicateKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	return scanDup(dec)
}

func scanDup(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch d {
	case '{':
		seen := map[string]bool{}
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return err
			}
			k, _ := kt.(string)
			if seen[k] {
				return errors.New("duplicate key")
			}
			seen[k] = true
			if err := scanDup(dec); err != nil {
				return err
			}
		}
	case '[':
		for dec.More() {
			if err := scanDup(dec); err != nil {
				return err
			}
		}
	}
	_, err = dec.Token() // the closing delimiter
	return err
}
