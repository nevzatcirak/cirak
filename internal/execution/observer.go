package execution

import (
	"time"

	"github.com/nevzatcirak/cirak/internal/steps"
)

// CONSOLE-S5a (task #2388): the one hook the History store needs. The manager tells an observer, once per change of an execution's state, a copy of the execution and
// the title its session had when the run began. Nothing else about a run is offered: not the prompt, not the messages, not the output.

// Event is one change of one execution's state.
type Event struct {
	// Execution is a copy: the observer may keep it.
	Execution Execution
	// Title is the native session's title at the start of the run ("" at admission, before the title is read). It can hold a person's words; the observer decides what
	// to keep.
	Title string
}

// SetObserver installs the observer; nil removes it. The observer is called with the run's own lock held, so it MUST NOT block, wait, do I/O, or call the manager: it
// hands the event to a queue and returns (history.Recorder.Record does). A panic in it is caught and ignored: it can never stop a run.
func (m *Manager) SetObserver(f func(Event)) {
	if f == nil {
		m.observer.Store(nil)
		return
	}
	m.observer.Store(&f)
}

// emitLocked tells the observer when the state differs from the one last told. The caller holds x.mu.
func (x *run) emitLocked() {
	if x.mgr == nil || x.view.State == x.emitted {
		return
	}
	x.emitted = x.view.State // remembered whether or not anyone listens, so an observer set later hears changes and not the state it came in on
	if k := steps.OpenCodeKey(x.native); k != "" && terminal(x.view.State) {
		x.mgr.board.Finish(k, steps.EndOf(x.view.State, ""), time.Now().UTC()) // the board says how the run ended (the probe has fed its last steps before the state turns terminal)
	}
	f := x.mgr.observer.Load()
	if f == nil {
		return
	}
	ev := Event{Execution: snapshot(x.view), Title: x.title}
	defer func() { _ = recover() }()
	(*f)(ev)
}
