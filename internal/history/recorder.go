package history

import (
	"log/slog"
	"sync"
	"time"
)

// Recorder writes entries to a Store without ever making its caller wait: Record puts the entry on a bounded queue and returns; one goroutine writes. A full queue
// drops the entry and the store is told (a "busy" gap). The writer also prunes the store once a day. Nothing here can stop a job: it neither blocks nor panics into
// the caller, and a store that fails is logged once per kind of failure and then kept quiet until it works again.
type Recorder struct {
	st   *Store
	ch   chan Entry
	mu   sync.RWMutex
	shut bool
	done chan struct{}
	// dropMu holds the count of the entries dropped since the gap was last noted and the time of the first one, together: a drop is counted in the gap that
	// is being noted or in the next, never in neither (review #2402 P3-1).
	dropMu sync.Mutex
	drops  int64
	first  time.Time
	// PruneEvery is the interval of the removal of old days (a day by default).
	pruneEvery time.Duration
	lastErr    string
}

// QueueSize is the entries that may wait for the writer.
const QueueSize = 256

// StartRecorder starts the writer. Close it to drain the queue.
func StartRecorder(st *Store) *Recorder { return startRecorder(st, 24*time.Hour) }

func startRecorder(st *Store, pruneEvery time.Duration) *Recorder {
	r := &Recorder{st: st, ch: make(chan Entry, QueueSize), done: make(chan struct{}), pruneEvery: pruneEvery}
	go r.loop()
	return r
}

// Record queues one entry; it never blocks.
func (r *Recorder) Record(e Entry) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.shut {
		return
	}
	select {
	case r.ch <- e:
	default:
		r.dropMu.Lock()
		if r.drops == 0 {
			r.first = r.st.now()
		}
		r.drops++
		r.dropMu.Unlock()
	}
}

// Dropped is how many entries were dropped because the queue was full.
func (r *Recorder) Dropped() int64 {
	r.dropMu.Lock()
	defer r.dropMu.Unlock()
	return r.drops
}

// takeDrops returns the count of the drops and the time of the first, and starts a new count.
func (r *Recorder) takeDrops() (int64, time.Time) {
	r.dropMu.Lock()
	defer r.dropMu.Unlock()
	n, first := r.drops, r.first
	r.drops, r.first = 0, time.Time{}
	return n, first
}

// Close stops taking entries, writes what is queued and ends the writer.
func (r *Recorder) Close() {
	r.mu.Lock()
	if r.shut {
		r.mu.Unlock()
		return
	}
	r.shut = true
	close(r.ch)
	r.mu.Unlock()
	<-r.done
}

func (r *Recorder) loop() {
	defer close(r.done)
	tick := time.NewTicker(r.pruneEvery)
	defer tick.Stop()
	for {
		select {
		case e, ok := <-r.ch:
			if !ok {
				r.flushDrops()
				return
			}
			r.write(e)
			r.flushDrops()
		case <-tick.C:
			if _, err := r.st.Prune(); err != nil {
				r.report("prune", err)
			}
		}
	}
}

func (r *Recorder) flushDrops() {
	if n, first := r.takeDrops(); n > 0 {
		r.st.NoteGap(first, "busy")
	}
}

func (r *Recorder) write(e Entry) {
	defer func() { _ = recover() }() // a fault in the record must never reach a job
	if err := r.st.Append(e); err != nil {
		r.report("append", err)
		return
	}
	r.lastErr = ""
}

// report logs a failure once until the store works again.
func (r *Recorder) report(op string, err error) {
	if r.lastErr == err.Error() {
		return
	}
	r.lastErr = err.Error()
	slog.Warn("history store", "event", "history_"+op+"_failed", "error", err.Error())
}
