package mcp

import (
	"context"
	"regexp"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// RUN-RECORD (task #2784, D229 item 1): the execution maps are memory only (ADR-021 "Restart behavior"), so after a restart a run that had ended answered NOT_FOUND. The history store keeps,
// per execution id, the turn's start, its end (state, row, cost) or a restart_gap. When the memory has no such execution, status and result of a Claude Code run are read from there, marked as
// read from the record, with what a record cannot give named as missing. Nothing of the live run comes back from a record: no guard, no key, no right (the caller's right to the session is asked
// as for any read, by claudeSession), and a run the restart cut is "unknown" with its own note, never "completed" and never NOT_FOUND.

// executionGoneMessage is what a run answers when neither the memory nor the history record has it: an OpenCode run lives in the Bridge's memory only (ADR-010), so after a restart it is read
// through its session.
const executionGoneMessage = "execution not found: the Bridge keeps a run in memory and a Claude Code run's end in its history record; after a restart an OpenCode run is read through its session (get_session, read_session_history)"

var executionIDShape = regexp.MustCompile(`^[0-9a-f]{32}$`)

// recordMissing are the fields of a live execution a record does not hold.
var recordMissing = []string{"permission_denials", "exit", "liveness", "stop_reason", "stop_detail", "left_processes", "model"}

// The notes of a recorded answer (closed texts).
const (
	recordNoteEnded   = "Read from the Bridge's history record: the Bridge's memory of this run is gone (it restarted). The fields named in missing are not in the record."
	recordNoteCut     = "The Bridge restarted while this run worked. How it ended is not known: the record holds its start and the restart, not an end."
	recordNoteNoEnd   = "Read from the Bridge's history record: it holds this run's start and no end. How it ended is not known."
	recordEndedByCut  = "bridge_restart"
	recordSourceLabel = "history_record"
)

// recordedExecution finds an execution of a Claude Code session in the history store when the Bridge's memory has none. It reads only the records the store keeps (bounded: a run older than
// what it kept is gone and is NOT_FOUND as before). ok is false when the id is not found in any session.
func (s *Server) recordedExecution(ctx context.Context, id string) (execution.Execution, bool) {
	if s.Claude == nil || !executionIDShape.MatchString(id) {
		return execution.Execution{}, false
	}
	for _, sess := range s.Claude.Sessions() {
		if ctx.Err() != nil {
			return execution.Execution{}, false
		}
		res, err := s.Claude.History(sess.ID)
		if err != nil {
			continue
		}
		if x, ok := executionFromRecords(sess.ID, id, res.Records); ok {
			return x, true
		}
	}
	return execution.Execution{}, false
}

// executionFromRecords builds the execution of id from the records of one session; ok is false when the session's records do not hold it.
func executionFromRecords(session, id string, recs []claudecode.Record) (execution.Execution, bool) {
	var start, end, gap *claudecode.Record
	for i := range recs {
		r := &recs[i]
		if r.ExecutionID != id {
			continue
		}
		switch r.Kind {
		case claudecode.KindTurnStart:
			if start == nil {
				start = r
			}
		case claudecode.KindTurnEnd:
			end = r
		case claudecode.KindRestartGap:
			gap = r
		}
	}
	if start == nil && end == nil && gap == nil {
		return execution.Execution{}, false
	}
	x := execution.Execution{ID: id, SessionID: session, State: "unknown"}
	note := &execution.RecordNote{Source: recordSourceLabel, Missing: append([]string(nil), recordMissing...)}
	if start != nil {
		x.Started, x.Updated = start.At, start.At
	}
	switch {
	case end != nil:
		t := end.At
		x.State, x.Updated, x.Ended = end.State, end.At, &t
		x.CostUSDReported = end.CostUSD
		note.Note = recordNoteEnded
	case gap != nil:
		x.Updated = gap.At
		note.EndedBy, note.Note = recordEndedByCut, recordNoteCut
	default:
		note.Note = recordNoteNoEnd
	}
	if x.Started.IsZero() {
		x.Started = x.Updated
	}
	x.Record = note
	x = withRunCost(x, recs)
	return x, true
}

// withRunCost sets cost_usd_run from the session's records when the run's own spend is known (RUN-COST).
func withRunCost(x execution.Execution, recs []claudecode.Record) execution.Execution {
	if rc, ok := claudecode.RunCosts(recs)[x.ID]; ok && rc.RunKnown {
		c := rc.Run
		x.CostUSDRun = &c
	}
	return x
}

// recordedCall serves get_execution_status and get_execution_result for a run read from the record. The caller's right to the session is asked as for any read.
func (s *Server) recordedCall(ctx context.Context, name string, a args, x execution.Execution) (any, error) {
	if _, e := s.claudeSession(ctx, x.SessionID); e != nil {
		return nil, e
	}
	return s.claudeExecutionServe(ctx, name, a, x)
}
