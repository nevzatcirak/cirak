package claudecode

import "errors"

// FIX-2841 (task #2854, D's P2-1 of #2850): after a restart the Bridge finds the session of an execution id its memory does not hold (RUN-RECORD, #2784). Reading every session's history for each
// such question held the store's lock (the one BeginTurn, Append and EndTurn take) for up to MaxReadBytes a session, every time. The store now keeps an index execution -> session: a session is
// read ONCE (at most maxIndexScanPerCall sessions per question, the rest on the next one) and BeginTurn keeps the index current, so no later question reads a session again.

const (
	maxIndexScanPerCall  = 16      // sessions read by one FindExecution; the answer says More when others are still to read
	maxIndexedExecutions = 1 << 18 // entries of the index; past it no more are added (a question for a run not in the index is then not found, as for a run the store no longer holds)
)

// execIndex is the store's index; every field is guarded by Store.mu.
type execIndex struct {
	at      map[string]string // execution id -> session uuid
	scanned map[string]bool   // sessions whose records are in the index
	damaged map[string]bool   // sessions whose read said ErrHistoryCorrupt (the records before the damage are in the index)
}

// FoundExecution is the answer of FindExecution.
type FoundExecution struct {
	Session string // the session uuid of the execution; set when Found
	Found   bool
	// More: sessions were left unread by the bound of this call; ask again.
	More bool
	// Damaged: a session of the ones asked has a damaged history, so the execution may be in the part that cannot be read.
	Damaged bool
}

func (s *Store) indexLocked() *execIndex {
	if s.idx == nil {
		s.idx = &execIndex{at: map[string]string{}, scanned: map[string]bool{}, damaged: map[string]bool{}}
	}
	return s.idx
}

// indexExecutionLocked records that exec belongs to session uuid.
func (s *Store) indexExecutionLocked(uuid, exec string) {
	ix := s.indexLocked()
	if _, ok := ix.at[exec]; ok || len(ix.at) >= maxIndexedExecutions {
		return
	}
	ix.at[exec] = uuid
}

// FindExecution finds the session of an execution among uuids. A session is read once (under the lock, one at a time, the lock released between sessions); a session read before, or begun by
// BeginTurn, answers from the index without a read. At most maxIndexScanPerCall sessions are read per call.
func (s *Store) FindExecution(exec string, uuids []string) FoundExecution {
	budget := maxIndexScanPerCall
	for {
		s.mu.Lock()
		ix := s.indexLocked()
		if u, ok := ix.at[exec]; ok {
			s.mu.Unlock()
			return FoundExecution{Session: u, Found: true}
		}
		next := ""
		var out FoundExecution
		for _, u := range uuids {
			if ix.damaged[u] {
				out.Damaged = true
			}
			if next == "" && ValidUUID(u) && !ix.scanned[u] {
				next = u
			}
		}
		if next == "" || budget == 0 {
			out.More = next != ""
			s.mu.Unlock()
			return out
		}
		budget--
		res, err := s.read(next)
		if err == nil || errors.Is(err, ErrHistoryCorrupt) {
			ix.scanned[next] = true
			if err != nil {
				ix.damaged[next] = true
			}
		}
		for _, r := range res.Records {
			if r.ExecutionID != "" {
				s.indexExecutionLocked(next, r.ExecutionID)
			}
		}
		s.mu.Unlock()
	}
}

// readCount is the number of session reads the store made (tests).
func (s *Store) readCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads
}
