package mcp

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"regexp"

	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/owner"
)

// RESOURCES-BY-JOB part 2 (task #2781, D227 item 3): set_workspace_resources changes what a workspace that exists has, inside the project's ceiling. The Bridge's service decides what
// may change now: a raise of memory (after the host's room was asked) and the CPUs at once, a lowering of memory of a running workspace at its next start, the agents at the next run,
// the disk only upwards (after the host's disk sum was asked). Nothing is ever taken from under a working agent without the answer saying so.

// ResourcesSetter is the Bridge's service the tool calls (cmd/cirak adapts the workspace runtime to it).
type ResourcesSetter interface {
	SetResources(ctx context.Context, r SetResourcesRequest) (SetResourcesResult, error)
}

// SetResourcesRequest is one change: the project, the workspace by name (`main` when none was given) and the fields to change (0: as they are).
type SetResourcesRequest struct {
	Project, Workspace string
	Resources          Resources
}

// SetResourcesResult is what the workspace has after the change, where its values come from, when the change counts (Applied: now, at_next_start or unchanged) and the closed words of
// what the answer must say besides (setResourcesNotes).
type SetResourcesResult struct {
	Resources Resources
	From      string
	Applied   string
	Notes     []string
}

// SetResourcesInput is the set_workspace_resources request.
type SetResourcesInput struct {
	Project        string     `json:"project" jsonschema:"a project name from list_catalog"`
	Workspace      string     `json:"workspace,omitempty" jsonschema:"the project's workspace by name; default main"`
	Resources      *Resources `json:"resources" jsonschema:"the fields to change, each optional (as it is when left out), at most the project's ceiling; disk only upwards"`
	IdempotencyKey string     `json:"idempotency_key"`
}

// SetResourcesOutput is its answer.
type SetResourcesOutput struct {
	Workspace string        `json:"workspace"`
	Resources ResourcesInfo `json:"resources" jsonschema:"what the workspace is to have: what it has once applied says now (FIX-2865)"`
	Applied   string        `json:"applied"`
	Notes     []string      `json:"notes,omitempty"`
	Replayed  bool          `json:"replayed,omitempty"`
}

const setResourcesDescription = "Change what a project's workspace that exists has (memory_mib, cpus, agents at once, disk_gib), by the job, at most the project's ceiling (list_catalog's ceiling; more is workspace_over_ceiling: the person raises it in the Cirak console). " +
	"Each field optional, as it is when left out. A memory raise (after the host's free memory is asked) and the CPUs count at once; a memory lowering of a running workspace counts at its next start; agents count from the next run; disk only upwards (after the host's disk is asked). " +
	"applied says when it counts (now, at_next_start, unchanged) and notes say what else to know, e.g. that a working agent is slowed. idempotency_key (8 to 128 characters): the same key returns the recorded answer. Unavailable under CIRAK_READ_ONLY."

var setApplied = map[string]bool{"now": true, "at_next_start": true, "unchanged": true}

// setResourcesNotes are the only sentences an answer can carry, by their closed word.
var setResourcesNotes = map[string]string{
	"memory_waits":    "The memory is lowered at the workspace's next start: memory is never taken from a running workspace's agents.",
	"agent_slowed":    "An agent is working now: fewer CPUs slow it; nothing is stopped.",
	"agents_next_run": "The agents at once count from the next run; the runs now go on.",
	"disk_quota":      "This host bounds each workspace's disk with its own quota, set outside Cirak: the quota itself is not changed.",
}

// The closed words of a change that cannot be made.
const (
	ReasonDiskDown    = "workspace_disk_down"
	ReasonNoWorkspace = "workspace_not_found"
	// ReasonChoiceKept (FIX-2865): the provider refused the change and the earlier choice could not be written back; the new one stays recorded, and a start applies it.
	ReasonChoiceKept = "workspace_choice_kept"
)

// keptWord is the shape of the provider's closed word a workspace_choice_kept names: lower-case letters and underscores, nothing else reaches Chat.
var keptWord = regexp.MustCompile(`^[a-z][a-z_]{0,47}$`)

func setResourcesRefusal(err error) error {
	var we *WorkspaceError
	if errors.As(err, &we) {
		switch we.Reason {
		case ReasonDiskDown:
			return execution.Fail("FORBIDDEN", ReasonDiskDown+": a workspace's disk can only be raised, never lowered (its files would not fit)")
		case ReasonNoWorkspace:
			return execution.Fail("FORBIDDEN", ReasonNoWorkspace+": the project has no workspace of that name; a new one is made by create_session, with resources")
		case ReasonChoiceKept:
			why := "the change was refused"
			var inner *WorkspaceError
			if errors.As(we.Err, &inner) && keptWord.MatchString(inner.Reason) {
				why = "the change was refused (" + inner.Reason + ")"
			}
			return execution.Fail("UPSTREAM_FAILURE", ReasonChoiceKept+": "+why+" and the earlier choice could not be written back: the new choice stays recorded and is applied at the workspace's next start; call again with the earlier values to undo it")
		}
	}
	return workspaceRefusal(err)
}

// sizeKeys is the record of the keys of set_workspace_resources: one change of one key once. Bounded: past it, the oldest record goes (a key of then is new again).
type sizeKeys struct {
	order []string
	by    map[string]sizeRecord
}

type sizeRecord struct {
	fp  [32]byte
	out SetResourcesOutput
}

const maxSizeKeys = 256

func (s *Server) setResourcesCall(ctx context.Context, a args) (any, error) {
	if s.Sizer == nil {
		return nil, execution.Fail("INVALID_INPUT", "unknown tool")
	}
	markWritten(ctx)
	ws := a.Workspace
	if ws == "" {
		ws = "main"
	}
	line := func(outcome string) {
		slog.Info("workspace_resources", "principal", s.auditPrincipal(), owner.Key, owner.OwnerOf(s.auditPrincipal()), "project", auditName(a.Project), "workspace", auditName(ws), "outcome", outcome)
	}
	if s.ReadOnly {
		line("refused:read_only")
		return nil, execution.Fail("FORBIDDEN", "mutations disabled on this bridge")
	}
	if projectShape(a.Project) != nil || !agentName.MatchString(ws) || a.Resources == nil || !validResources(*a.Resources) {
		line("refused:invalid_input")
		return nil, execution.Fail("INVALID_INPUT", "project and workspace are names of their shape, and resources gives at least one of memory_mib (512 to 32768), cpus (1 to 8), agents (1 to 16), disk_gib (1 to 200)")
	}
	if n := len(a.IdempotencyKey); n < 8 || n > 128 {
		line("refused:invalid_input")
		return nil, execution.Fail("INVALID_INPUT", "idempotency_key must be 8 to 128 bytes")
	}
	r := *a.Resources
	fp := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%d/%d/%d/%d", a.Project, ws, r.MemoryMiB, r.CPUs, r.Agents, r.DiskGiB)))
	key := sha256.Sum256([]byte(a.IdempotencyKey))
	k := string(key[:])
	s.sizeMu.Lock()
	if rec, ok := s.sizes.by[k]; ok {
		s.sizeMu.Unlock()
		if rec.fp != fp {
			line("refused:key_conflict")
			return nil, execution.Fail("IDEMPOTENCY_CONFLICT", "idempotency_key was used for another change")
		}
		out := rec.out
		out.Replayed = true
		line("replayed")
		return out, nil
	}
	s.sizeMu.Unlock()
	res, err := s.Sizer.SetResources(ctx, SetResourcesRequest{Project: a.Project, Workspace: ws, Resources: r})
	if err != nil {
		var we *WorkspaceError
		word := "failed"
		if errors.As(err, &we) && we.Reason != "" {
			word = we.Reason
		}
		line("refused:" + auditName(word))
		return nil, setResourcesRefusal(err)
	}
	info := resourcesInfoOf(res.Resources, res.From)
	if info == nil || !setApplied[res.Applied] {
		line("failed")
		return nil, execution.Fail("INTERNAL", "the workspace's resources could not be told")
	}
	out := SetResourcesOutput{Workspace: ws, Resources: *info, Applied: res.Applied}
	for _, n := range res.Notes {
		if t, ok := setResourcesNotes[n]; ok && len(out.Notes) < len(setResourcesNotes) {
			out.Notes = append(out.Notes, t)
		}
	}
	s.sizeMu.Lock()
	if s.sizes.by == nil {
		s.sizes.by = map[string]sizeRecord{}
	}
	if len(s.sizes.order) >= maxSizeKeys {
		delete(s.sizes.by, s.sizes.order[0])
		s.sizes.order = s.sizes.order[1:]
	}
	s.sizes.by[k] = sizeRecord{fp: fp, out: out}
	s.sizes.order = append(s.sizes.order, k)
	s.sizeMu.Unlock()
	line(res.Applied)
	return out, nil
}

// auditName is a name or a closed word as the audit line may carry it: its shape, else "invalid".
func auditName(s string) string {
	if len(s) > 0 && len(s) <= 64 && auditProjectShape.MatchString(s) || agentName.MatchString(s) {
		return s
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c == '_') || len(s) > 64 {
			return "invalid"
		}
	}
	if s == "" {
		return "invalid"
	}
	return s
}
