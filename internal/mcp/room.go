package mcp

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/access"
	"github.com/nevzatcirak/cirak/internal/projects"
)

// ROOM (D222, task #2759): a repository that cannot get a workspace is never shown as ready without a word. Two limits, said apart everywhere: "this server has room for N
// workspaces" (the lifecycle file's max_workspaces, running plus stopped) and "this project may have N workspaces" (the console's number on the project's page). The room of the
// next session is asked with the functions that refuse it (count, free disk, disk sum, memory, starts in the hour), before a session is opened.

// The words of the tool descriptions on the two limits (item 4 of the task): what each is, and where it is changed.
const (
	roomTwoLimits = "Two limits of workspaces, said apart: this server has room for a number of workspaces, running and stopped (max_workspaces in the lifecycle file; the operator changes it), " +
		"and each project may have its own number of workspaces (set in the Cirak console, on the project's page, next to its limits)."
	roomListWords = "`workspaces` is this server's workspaces against its limit; each project's `room` is its own workspaces against its own number (`project`) and whether its next session " +
		"would get a workspace now (`next`: room or no_room; then `reason`: server_full, disk_free, disk_sum, memory or starts, and the refusal's `sentence`). " + roomTwoLimits
	roomCatalogWords = "`room` is this server's workspaces against its limit and every workspace you may see (id, name, project, agents, state, last_used, disk_gib), the ones asleep " +
		"longest first; each project carries its own `room`. Read only: removing a workspace is the person's, on the Cirak console's Workspaces page. " + roomTwoLimits
)

// RoomCount is a number of workspaces against its limit: used, limit and the room that is left (never below zero).
type RoomCount struct {
	Used  int `json:"used"`
	Limit int `json:"limit"`
	Room  int `json:"room"`
}

// ProjectRoom is the room of a project's next session: the project's own workspaces against its own number (absent when not known), whether the next session would get a
// workspace (`room`) or be refused (`no_room`), and then the closed word of the bound that refuses and the plain sentence of that refusal.
type ProjectRoom struct {
	Project  *RoomCount `json:"project,omitempty"`
	Next     string     `json:"next"`
	Reason   string     `json:"reason,omitempty"`
	Sentence string     `json:"sentence,omitempty"`
}

// The words of a room.
const (
	RoomNext = "room"    // the next session gets a workspace (or the running one)
	RoomNone = "no_room" // it would be refused, for Reason
	// the bound that refuses
	RoomServerFull = "server_full" // this server has as many workspaces as max_workspaces allows
	RoomDiskFree   = "disk_free"   // the disk that holds the workspaces has too little free
	RoomDiskSum    = "disk_sum"    // the disk limits of the workspaces would pass host_disk_gib
	RoomMemory     = "memory"      // the memory limits of the running workspaces would pass host_memory_mib
	RoomStarts     = "starts"      // the starts of the last hour are at workspace_start_per_hour
	RoomUnknown    = "unknown"     // the bounds could not be read: the session is not refused for it, it may be at its start
)

var roomReasons = map[string]bool{RoomServerFull: true, RoomDiskFree: true, RoomDiskSum: true, RoomMemory: true, RoomStarts: true, RoomUnknown: true}

// WorkspaceRow is one workspace of the server as list_catalog shows it (read only): id, name and project (empty: no project), its agents, state word, when it was last used (RFC 3339;
// for a stopped one, since when it sleeps) and its disk limit.
type WorkspaceRow struct {
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	Project  string `json:"project,omitempty"`
	Agents   int    `json:"agents"`
	State    string `json:"state"`
	LastUsed string `json:"last_used,omitempty"`
	DiskGiB  int    `json:"disk_gib"`
}

// RoomSource is the Bridge's room: false when it cannot say (the answer then carries no room).
type RoomSource interface {
	ServerRoom(ctx context.Context) (RoomCount, bool)
	ProjectRoom(ctx context.Context, project string) (ProjectRoom, bool)
	// Workspaces are the server's workspaces, the ones that sleep longest first.
	Workspaces(ctx context.Context) ([]WorkspaceRow, bool)
}

const (
	maxRoomLimit    = 64  // max_workspaces is 1 to 64; a project's number is 1 to 16
	maxRoomSentence = 600 // a refusal's sentence is fixed text with numbers and labels
	maxAsleepNamed  = 8
	maxCatalogRows  = 64
)

var (
	roomIDShape   = regexp.MustCompile(`^ws_[a-z2-7]{26}$`)
	roomNameShape = regexp.MustCompile(`^[a-z][a-z0-9-]{0,15}$`)
	roomStates    = map[string]bool{"running": true, "stopped": true, "creating": true, "failed": true, "unknown": true}
)

// cleanCount keeps a count within its bounds; false: not one to tell.
func cleanCount(c RoomCount) (RoomCount, bool) {
	if c.Used < 0 || c.Limit < 1 || c.Limit > maxRoomLimit || c.Used > 1<<16 {
		return RoomCount{}, false
	}
	return RoomCount{Used: c.Used, Limit: c.Limit, Room: max(c.Limit-c.Used, 0)}, true
}

// cleanRoom keeps what Chat may be told: the closed words, a count within bounds, a sentence of one line and bounded length.
func cleanRoom(r ProjectRoom) ProjectRoom {
	out := ProjectRoom{}
	if r.Project != nil {
		if c, ok := cleanCount(*r.Project); ok && c.Limit <= 16 {
			out.Project = &c
		}
	}
	if r.Next == RoomNext || r.Next == RoomNone {
		out.Next = r.Next
	}
	if out.Next == RoomNone && roomReasons[r.Reason] {
		out.Reason = r.Reason
		if s := r.Sentence; s != "" && !strings.ContainsAny(s, "\x00\r\n") && len(s) <= maxRoomSentence {
			out.Sentence = s
		}
	}
	return out
}

// cleanRow is a workspace row within its patterns; false drops it.
func cleanRow(w WorkspaceRow) (WorkspaceRow, bool) {
	if !roomIDShape.MatchString(w.ID) || !roomStates[w.State] || w.Agents < 0 || w.Agents > 64 || w.DiskGiB < 0 || w.DiskGiB > 1<<14 {
		return WorkspaceRow{}, false
	}
	if w.Project != "" && (projects.ValidName(w.Project) != nil || !roomNameShape.MatchString(w.Name)) {
		return WorkspaceRow{}, false
	}
	if w.Project == "" && w.Name != "" {
		return WorkspaceRow{}, false
	}
	if w.LastUsed != "" {
		if _, err := time.Parse(time.RFC3339, w.LastUsed); err != nil {
			return WorkspaceRow{}, false
		}
	}
	return w, true
}

func (s *Server) roomSource() RoomSource {
	if s.Projects == nil {
		return nil
	}
	return s.Projects.Room
}

// projectOwners is the owner of every registered project (ADR-044), for the rows a person may see; a workspace of no project, or of a project the registry does not hold, is the fixed owner's.
func (s *Server) projectOwners() map[string]string {
	out := map[string]string{}
	if s.Projects != nil && s.Projects.Registry != nil {
		for _, e := range s.Projects.Registry.List() {
			out[e.Name] = e.Owner
		}
	}
	return out
}

// visibleRows is the server's workspaces this caller may see, cleaned.
func (s *Server) visibleRows(ctx context.Context) ([]WorkspaceRow, bool) {
	src := s.roomSource()
	if src == nil {
		return nil, false
	}
	rows, ok := src.Workspaces(ctx)
	if !ok {
		return nil, false
	}
	person, owners := personOf(s.auditPrincipal()), s.projectOwners()
	out := []WorkspaceRow{}
	for _, w := range rows {
		c, ok := cleanRow(w)
		if ok && access.Visible(person, owners[c.Project], access.RowSeeState) {
			out = append(out, c)
		}
	}
	return out, true
}

// withAsleep is a refusal for the server's room with the workspaces that sleep, longest first (at most eight, only those this caller may see): name, project, since when, disk; and
// the console's page where a person removes them. Chat never removes one.
func (s *Server) withAsleep(ctx context.Context, msg string) string {
	rows, ok := s.visibleRows(ctx)
	if !ok {
		return msg
	}
	var named []string
	for _, w := range rows {
		if w.State != "stopped" || len(named) >= maxAsleepNamed {
			continue
		}
		label, where := w.ID, "no project"
		if w.Project != "" {
			label, where = w.Project+"/"+w.Name, ""
		}
		since := ""
		if t, err := time.Parse(time.RFC3339, w.LastUsed); err == nil {
			since = "asleep since " + t.UTC().Format("2006-01-02")
		} else {
			since = "asleep"
		}
		parts := []string{}
		if where != "" {
			parts = append(parts, where)
		}
		parts = append(parts, since, fmt.Sprintf("%d GiB disk", w.DiskGiB))
		named = append(named, label+" ("+strings.Join(parts, ", ")+")")
	}
	if len(named) == 0 {
		return msg
	}
	return msg + ". Asleep, longest first: " + strings.Join(named, ", ") + ". A sleeping workspace takes a place and its disk; remove the ones you do not need on the Cirak console's Workspaces page (export what you want first)"
}

// projectRoom is the cleaned room of one project, nil when the source cannot say.
func (s *Server) projectRoom(ctx context.Context, project string) *ProjectRoom {
	src := s.roomSource()
	if src == nil {
		return nil
	}
	r, ok := src.ProjectRoom(ctx, project)
	if !ok {
		return nil
	}
	c := cleanRoom(r)
	if c.Next == "" {
		return nil
	}
	return &c
}

// serverRoom is the cleaned room of the server, nil when the source cannot say.
func (s *Server) serverRoom(ctx context.Context) *RoomCount {
	src := s.roomSource()
	if src == nil {
		return nil
	}
	r, ok := src.ServerRoom(ctx)
	if !ok {
		return nil
	}
	c, ok := cleanCount(r)
	if !ok {
		return nil
	}
	return &c
}
