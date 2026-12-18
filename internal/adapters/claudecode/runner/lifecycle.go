package runner

import "github.com/nevzatcirak/cirak/internal/execution"

// ADR-025 A1 (D77): the lifecycle reservation of a Claude session and the archive refusal of a new run, as execution.Manager has them for an
// OpenCode session (ADR-025 4.3, 4.5). The reservation lives in its own table (Executor.lifecycle), never in busy: busy holds execution IDs
// that a verdict, a release and InFlight compare with, and the reservation has no run. Nothing is persisted.

// SetArchiveCheck installs the archive lookup that Send consults inside the critical section of the busy check (keyed by the canonical
// claudecode:<uuid> ID). It must answer from memory only. A nil function removes the check.
func (e *Executor) SetArchiveCheck(f func(session string) bool) {
	if f == nil {
		e.archiveCheck.Store(nil)
		return
	}
	e.archiveCheck.Store(&f)
}

// archivedLocked reports whether the installed lookup says the session is archived. The caller holds e.mu.
func (e *Executor) archivedLocked(session string) bool {
	f := e.archiveCheck.Load()
	return f != nil && (*f)(session)
}

// ReserveLifecycle takes the lifecycle reservation of one session for the duration of a lifecycle change (archive, unarchive). It refuses with
// SESSION_BUSY while a run holds the session's guard, a submission is in admission, or another reservation is held. While it is held, Send
// refuses the session with SESSION_BUSY. The returned release is idempotent; defer it.
func (e *Executor) ReserveLifecycle(session string) (func(), error) {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil, execution.Fail("UNKNOWN_OUTCOME", "manager closed")
	}
	if e.busy[session] != "" || e.lifecycle[session] != "" {
		e.mu.Unlock()
		return nil, execution.Fail("SESSION_BUSY", "session has an active or uncertain execution or a lifecycle change in flight")
	}
	id := token()
	e.lifecycle[session] = id
	e.mu.Unlock()
	return func() {
		e.mu.Lock()
		if e.lifecycle[session] == id {
			delete(e.lifecycle, session)
		}
		e.mu.Unlock()
	}, nil
}

// LifecycleGuard reports whether a lifecycle reservation is held for the session. No I/O.
func (e *Executor) LifecycleGuard(session string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lifecycle[session] != ""
}
