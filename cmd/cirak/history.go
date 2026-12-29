package main

import (
	"log/slog"
	"path/filepath"
	"time"

	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/history"
)

// CONSOLE-S5a (task #2388, D182, ADR-045): the History store of the Bridge. It lives in <workspace.state_dir>/history, beside the profile store and apart from the
// audit journal, and is off while the state directory is not set. It needs no key of its own.

// historyStoreDir is the directory of the store; empty when the state directory is not set (the History is then not kept).
func historyStoreDir(env func(string) string) string {
	d := env("CIRAK_WORKSPACE_STATE_DIR")
	if d == "" || !filepath.IsAbs(d) {
		return ""
	}
	return filepath.Join(d, "history")
}

// historyObserver turns the manager's events into entries: the state and the session's title, nothing of the conversation. It only queues (Recorder.Record never blocks).
func historyObserver(rec *history.Recorder) func(execution.Event) {
	return func(ev execution.Event) {
		at := ev.Execution.Updated
		if at.IsZero() {
			at = time.Now()
		}
		rec.Record(history.Entry{T: at, Exec: ev.Execution.ID, Session: ev.Execution.SessionID, Title: ev.Title, State: ev.Execution.State})
	}
}

// openHistory opens the store and starts the recorder, and hands the manager the observer. A store that cannot be opened is logged and the Bridge starts without
// History: it never refuses to start and never stops a job. The returned function closes the recorder.
func openHistory(env func(string) string, runs *execution.Manager) func() {
	dir := historyStoreDir(env)
	if dir == "" {
		return func() {}
	}
	st, err := history.Open(dir)
	if err != nil {
		slog.Warn("history store", "event", "history_open_failed", "error", err.Error())
		return func() {}
	}
	rec := history.StartRecorder(st)
	runs.SetObserver(historyObserver(rec))
	return func() {
		runs.SetObserver(nil)
		rec.Close()
	}
}
