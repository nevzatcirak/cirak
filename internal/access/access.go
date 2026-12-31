// Package access is the one place that decides who sees and who acts (ADR-044 section 2, slice P0/P1). It holds the table of the record as code, closed by default:
// a row the table does not name, a relation it does not know, a tool or a route that no row or open list names, is refused. Every console route (the gate) and every Chat tool
// (the MCP server) asks it before anything is read or done; lists are filtered through Visible/Filter; a refusal of a thing the person may not see is ErrNotFound, which callers
// answer as if the thing did not exist (no answer that confirms it).
//
// Today there is one person (owner.Fixed), who owns everything and is the administrator ("the first administrator is the person that exists today", ADR-044 section 4), so every
// answer is the one of before; a second person is still refused by internal/owner (owners_not_supported). Nothing here reads a directory: Manager is a relation the later
// slices (P0 of the record's own numbering, the directory) will fill; until then nobody is anybody's manager.
package access

import "errors"

// Relation is what a person is to a thing. The zero value is Anyone's closed sibling: not a relation at all, refused everywhere.
type Relation int

const (
	// Owner is the person whose agent, job or machine it is.
	Owner Relation = iota + 1
	// Manager is any person above the owner in the chain (the directory, not built yet).
	Manager
	// Administrator is the person the directory names as such (today: the one person).
	Administrator
	// Anyone is everybody else.
	Anyone
)

// Verdict is a cell of the table.
type Verdict int

const (
	// No: the person may not.
	No Verdict = iota
	// Yes: the person may.
	Yes
	// Logged: the person may, and a line is written in the owner's history.
	Logged
	// Write: the person may set and replace, never read (D90).
	Write
)

// Row is a row of the table of ADR-044 section 2, in the record's words.
type Row string

// The rows of the table.
const (
	RowSeeState         Row = "see: state"
	RowSeeJob           Row = "see: job"
	RowSeeConversation  Row = "see: conversation"
	RowSeeChanges       Row = "see: changes"
	RowSeeResults       Row = "see: results"
	RowSeeSecrets       Row = "see: secrets"
	RowSeeLimits        Row = "see: limits"
	RowSeeMachines      Row = "see: machines"
	RowActStop          Row = "act: stop an agent"
	RowActSend          Row = "act: send a message to an agent"
	RowActMerge         Row = "act: merge"
	RowActStart         Row = "act: start an agent"
	RowActRemoveProject Row = "act: remove a project" // PROJECT-REMOVE (D230 (2)): a row of its own, the owner's yes as removing a workspace
	RowActSetShare      Row = "act: set a person's share of the server"
	RowActWhoManages    Row = "act: change who manages whom"
)

// Rows are all the rows, in the record's order.
var Rows = []Row{RowSeeState, RowSeeJob, RowSeeConversation, RowSeeChanges, RowSeeResults, RowSeeSecrets, RowSeeLimits, RowSeeMachines,
	RowActStop, RowActSend, RowActMerge, RowActStart, RowActRemoveProject, RowActSetShare, RowActWhoManages}

// table is [owner, manager, administrator, anyone] per row: the table of the record, cell for cell (access_test.go parses the record and compares).
var table = map[Row][4]Verdict{
	RowSeeState:         {Yes, Yes, Yes, No},
	RowSeeJob:           {Yes, Yes, Yes, No},
	RowSeeConversation:  {Yes, Logged, Logged, No},
	RowSeeChanges:       {Yes, Logged, Logged, No},
	RowSeeResults:       {Yes, Yes, Yes, No},
	RowSeeSecrets:       {Write, No, No, No},
	RowSeeLimits:        {Yes, Yes, Yes, No},
	RowSeeMachines:      {Yes, No, Yes, No},
	RowActStop:          {Yes, No, Logged, No},
	RowActSend:          {Yes, No, No, No},
	RowActMerge:         {Yes, No, No, No},
	RowActStart:         {Yes, No, No, No},
	RowActRemoveProject: {Yes, No, No, No},
	RowActSetShare:      {No, No, Yes, No},
	RowActWhoManages:    {No, No, No, No},
}

// Allow is the table: what a relation may do on a row. A row or a relation it does not know is No.
func Allow(rel Relation, row Row) Verdict {
	cells, ok := table[row]
	if !ok || rel < Owner || rel > Anyone {
		return No
	}
	return cells[rel-Owner]
}

// ErrNotFound is the refusal: the caller answers as if the thing did not exist.
var ErrNotFound = errors.New("not found")

// fixed is owner.Fixed, written here so that this package imports nothing and every package may import it. A test (TestTheFixedOwnerIsTheOwnerPackages) pins the two together.
const fixed = "default"

// Relations are what person is to a thing owned by thingOwner ("" is the fixed owner: a record that stores none). Today the one person is its owner and the administrator; the
// directory adds Manager later.
func Relations(person, thingOwner string) []Relation {
	if thingOwner == "" {
		thingOwner = fixed
	}
	var rels []Relation
	if person != "" && person == thingOwner {
		rels = append(rels, Owner)
	}
	if isAdministrator(person) {
		rels = append(rels, Administrator)
	}
	if len(rels) == 0 {
		rels = append(rels, Anyone)
	}
	return rels
}

// isAdministrator: until the directory names others, the person that exists today.
func isAdministrator(person string) bool { return person == fixed }

// Relate is the first relation of Relations (the owner, else the administrator, else anyone).
func Relate(person, thingOwner string) Relation { return Relations(person, thingOwner)[0] }

func rank(v Verdict) int {
	switch v {
	case Yes:
		return 3
	case Write:
		return 2
	case Logged:
		return 1
	}
	return 0
}

// Check is the verdict of person on a thing of thingOwner for row, the most permissive of the person's relations; No gives ErrNotFound.
func Check(person, thingOwner string, row Row) (Verdict, error) {
	best := No
	for _, rel := range Relations(person, thingOwner) {
		v := Allow(rel, row)
		if v == Logged { // R2509-A P2-1: "logged" promises a line in the owner's history and nothing writes it yet, so it is refused until the line is written (the slice that writes it lifts this)
			continue
		}
		if rank(v) > rank(best) {
			best = v
		}
	}
	if best == No {
		return No, ErrNotFound
	}
	return best, nil
}

// Visible says person may see (or act on) a thing of thingOwner on row.
func Visible(person, thingOwner string, row Row) bool {
	_, err := Check(person, thingOwner, row)
	return err == nil
}

// Filter keeps the items person may see: a list is filtered, never refused.
func Filter[T any](person string, row Row, items []T, ownerOf func(T) string) []T {
	out := make([]T, 0, len(items))
	for _, it := range items {
		if Visible(person, ownerOf(it), row) {
			out = append(out, it)
		}
	}
	return out
}

// ToolRows names the row of every Chat tool that touches a person's thing. A tool in neither ToolRows nor OpenTools does not exist for anybody (closed by default).
// Archive, unarchive, close and delete have no row of their own in the record: they take the strictest acting row (only the owner), DQ-P0-1.
var ToolRows = map[string]Row{
	"list_repositories": RowSeeState, "get_repository": RowSeeState, "find_sessions": RowSeeState, "list_sessions": RowSeeState, "get_session": RowSeeState,
	"list_projects": RowSeeState, "get_execution_status": RowSeeState, "wait_execution": RowSeeState, "list_catalog": RowSeeState, "get_harness_capabilities": RowSeeState,
	"read_session_history": RowSeeConversation, "get_execution_result": RowSeeConversation,
	"send_prompt": RowActSend, "send_message": RowActSend, "resolve_message": RowActSend, "reply_permission": RowActSend,
	"interrupt_execution": RowActStop,
	"create_session":      RowActStart, "onboard_repository": RowActStart,
	"archive_session": RowActStart, "unarchive_session": RowActStart, "close_session": RowActStart, "delete_session": RowActStart,
	"publish_branch":          RowActMerge,
	"catch_up_branch":         RowActMerge,
	"set_workspace_resources": RowActStart, // RESOURCES-BY-JOB part 2: as create_session, which makes the workspace this changes
	// CLEAN-UP-REQUEST (#2780): a request removes nothing; asking is as strict as the removal it asks for (the owner's row), reading it is a look at state.
	"request_cleanup": RowActStart, "get_cleanup_request": RowSeeState,
	"get_agent_diff": RowSeeConversation, // AGENT-DIFF: the agent's own change is its work, as its conversation is: the strictest row that is only reading
}

// OpenTools hold nothing of a person's. There are none: list_catalog lists the sessions the ACL authorizes and get_harness_capabilities inspects a session (R2509-A P1-1), so both are
// rows. A tool is open only by being named here, and a test refuses a second person every tool of ToolRows and OpenTools that is not named open on purpose.
var OpenTools = map[string]bool{}

// ToolRow is the row of a tool.
func ToolRow(name string) (Row, bool) { r, ok := ToolRows[name]; return r, ok }

// ToolAllowed says person may call the tool on a thing of thingOwner; an unknown tool is refused.
func ToolAllowed(person, thingOwner, name string) bool {
	if OpenTools[name] {
		return person != ""
	}
	row, ok := ToolRows[name]
	return ok && Visible(person, thingOwner, row)
}
