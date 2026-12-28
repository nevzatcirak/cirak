package history

import (
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// Recorder writes entries to a Store without ever making its caller wait: Record puts the entry on a bounded queue and returns; one goroutine writes. A full queue
// drops the entry and the store is told (a "busy" gap). The writer also prunes the store once a day. Nothing here can stop a job: it neither blocks nor panics into
// the caller, and a store that fails is logged once per kind of failure and then kept quiet until it works again.
type Recorder struct {
	st    *Store
	ch    chan Entry
	mu    sync.RWMutex
	shut  bool
	done  chan struct{}
	stop  chan struct{}
	drops atomic.Int64
	first atomic.Int64 // unix nanoseconds of the first entry dropped since the last gap was noted
	// PruneEvery is the interval of the removal of old days (a day by default).
	pruneEvery time.Duration
	lastErr    string
}

// QueueSize is the entries that may wait for the writer.
const QueueSize = 256

// StartRecorder starts the writer. Close it to drain the queue.
func StartRecorder(st *Store) *Recorder { return startRecorder(st, 24*time.Hour) }

func startRecorder(st *Store, pruneEvery time.Duration) *Recorder {
	r := &Recorder{st: st, ch: make(chan Entry, QueueSize), done: make(chan struct{}), stop: make(chan struct{}), pruneEvery: pruneEvery}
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
		if r.drops.Add(1) == 1 {
			r.first.Store(r.st.now().UnixNano())
		}
	}
}

// Dropped is how many entries were dropped because the queue was full.
func (r *Recorder) Dropped() int64 { return r.drops.Load() }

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
	close(r.stop)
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
	if r.drops.Load() == 0 {
		return
	}
	if first := r.first.Swap(0); first != 0 {
		r.st.NoteGap(time.Unix(0, first), "busy")
	}
	r.drops.Store(0)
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
