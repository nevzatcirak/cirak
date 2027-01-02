package dashboard

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// D270 (#3263, DQ-3255-1): the name of a session is STORED. The Bridge keeps a small record (session id to name) in its state directory beside its other records, 0600, at most
// nameStoreMax rows, written once when a session is first listed and never worked out again. A row whose session is not listed any more stays nameStoreKeep, so that its name is not given
// away at once; over the bound the oldest unlisted go first. Unreadable or broken: the names are worked out as in #3245 and the file is not written over (one log line). No title, path or
// text is in it: an id, a name of the desk's list and a day.
const (
	nameStoreMax   = 500
	nameStoreKeep  = 30 * 24 * time.Hour
	nameStoreTouch = 24 * time.Hour // a row that is listed again is marked at most once in this time: the file is not written at every page
	nameStoreBytes = 256 << 10      // a file over this is broken
)

type nameRow struct {
	Name string `json:"n"`
	Seen int64  `json:"s"` // unix seconds the session was last listed
}

type nameStoreFile struct {
	Rows map[string]nameRow `json:"rows"`
}

// nameStore is the record. It is nil-safe: no path means no store (the names are worked out as in #3245).
type nameStore struct {
	path   string
	mu     sync.Mutex
	rows   map[string]nameRow
	loaded bool
	broken bool
}

func newNameStore(path string) *nameStore {
	if path == "" || !filepath.IsAbs(path) {
		return nil
	}
	return &nameStore{path: path}
}

// load reads the file once. A file that does not exist is an empty record; one that cannot be read, is over its bound or is not ours marks the store broken.
func (s *nameStore) load() {
	if s.loaded {
		return
	}
	s.loaded, s.rows = true, map[string]nameRow{}
	b, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return
	}
	var f nameStoreFile
	if err != nil || len(b) > nameStoreBytes || json.Unmarshal(b, &f) != nil {
		s.broken = true
		log.Printf("dashboard: the record of session names cannot be read; names are worked out without it and it is not written over")
		return
	}
	for id, r := range f.Rows {
		if id != "" && r.Name != "" {
			s.rows[id] = r
		}
	}
}

// names gives the name of every listed session: a stored one as it is, a new one worked out by the order of #3245 among the names already in the place (the project agents', and every stored
// one, listed or not) and written. taken is the project agents' names. With no usable store it is sessionAgentNames.
func (s *nameStore) names(pool []nameIn, taken map[string]bool, now time.Time) map[string]string {
	if s == nil {
		return sessionAgentNames(pool, taken)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	if s.broken {
		return sessionAgentNames(pool, taken)
	}
	out := map[string]string{}
	listed := map[string]bool{}
	var fresh []nameIn
	used := map[string]bool{}
	for n := range taken {
		used[n] = true
	}
	for _, r := range s.rows {
		used[r.Name] = true
	}
	changed := false
	for _, r := range pool {
		if r.ID == "" || listed[r.ID] {
			continue
		}
		listed[r.ID] = true
		if row, ok := s.rows[r.ID]; ok {
			out[r.ID] = row.Name
			if now.Unix()-row.Seen >= int64(nameStoreTouch/time.Second) {
				row.Seen = now.Unix()
				s.rows[r.ID], changed = row, true
			}
			continue
		}
		fresh = append(fresh, r)
	}
	for id, name := range sessionAgentNames(fresh, used) {
		out[id] = name
		if len(s.rows) < nameStoreMax || s.dropOldestUnlisted(listed) {
			s.rows[id], changed = nameRow{Name: name, Seen: now.Unix()}, true
		}
	}
	for id, r := range s.rows { // an unlisted row stays 30 days
		if !listed[id] && now.Sub(time.Unix(r.Seen, 0)) > nameStoreKeep {
			delete(s.rows, id)
			changed = true
		}
	}
	if changed {
		s.write()
	}
	return out
}

// dropOldestUnlisted makes room for one row: the unlisted row seen longest ago goes. False when every row is a listed session.
func (s *nameStore) dropOldestUnlisted(listed map[string]bool) bool {
	var ids []string
	for id := range s.rows {
		if !listed[id] {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return false
	}
	sort.Slice(ids, func(a, b int) bool {
		x, y := s.rows[ids[a]], s.rows[ids[b]]
		if x.Seen != y.Seen {
			return x.Seen < y.Seen
		}
		return ids[a] < ids[b]
	})
	delete(s.rows, ids[0])
	return true
}

// write replaces the file (a temporary file beside it, then a rename; 0600). A failure is one log line: the names of this run stay in memory.
func (s *nameStore) write() {
	b, err := json.Marshal(nameStoreFile{Rows: s.rows})
	if err == nil {
		tmp := s.path + ".tmp"
		if err = os.WriteFile(tmp, b, 0o600); err == nil {
			if err = os.Rename(tmp, s.path); err != nil {
				_ = os.Remove(tmp)
			}
		}
	}
	if err != nil {
		log.Printf("dashboard: the record of session names cannot be written: %v", err)
	}
}
