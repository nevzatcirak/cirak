package main

import (
	"context"
	"log"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/nevzatcirak/cirak/internal/dashboard"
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

// sessionNamesFile is the record of the names of sessions (D270): a file beside the history, in the workspace state directory; "" when that is not set.
func sessionNamesFile(env func(string) string) string {
	d := env("CIRAK_WORKSPACE_STATE_DIR")
	if d == "" || !filepath.IsAbs(d) {
		return ""
	}
	return filepath.Join(d, "session-names.json")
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

// historyReader is the dashboard's read-only view of the store (CONSOLE-S5): nil when the History is off or cannot be opened. It only reads entries; it keeps no conversation because the store holds none.
type historyReader struct{ st *history.Store }

func (h historyReader) ReadHistory(_ context.Context, from, to time.Time) (dashboard.HistoryRead, error) {
	res, err := h.st.Read(from, to, "")
	if err != nil {
		return dashboard.HistoryRead{}, err
	}
	out := dashboard.HistoryRead{Since: res.Since, Skipped: res.Skipped, Truncated: res.Truncated}
	for _, e := range res.Entries {
		out.Entries = append(out.Entries, dashboard.HistoryEntry{T: e.T, Session: e.Session, Title: e.Title, State: e.State})
	}
	for _, g := range res.Gaps {
		out.Gaps = append(out.Gaps, dashboard.HistoryGap{From: g.From, To: g.To, Why: g.Why})
	}
	return out, nil
}

// openHistoryReader opens the store for the dashboard (history.Open, as the recorder does: it may create the directory, narrow its mode, write the start mark once and prune days past 90, the same in this process either way; the reader's own use is reading only); an unset state_dir or a store that cannot be opened gives nil (the page then says the History is not kept).
func openHistoryReader(env func(string) string) dashboard.HistorySource {
	dir := historyStoreDir(env)
	if dir == "" {
		return nil
	}
	st, err := history.Open(dir)
	if err != nil {
		log.Printf("history: the console cannot read the store: %v", err)
		return nil
	}
	return historyReader{st}
}
