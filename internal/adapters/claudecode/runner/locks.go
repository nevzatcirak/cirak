package runner

import (
	"errors"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// Locks holds the per-session writer locks of the allowlisted Claude sessions
// for the whole writer lifetime (§2). It uses the same directory, the same
// validation and the same flock as the OpenCode ACL (execution.AcquireOwnership);
// the namespace is the full string "claudecode:<uuid>", hashed into the lock file
// name, so it cannot collide with an "opencode:ses_..." ID.
type Locks struct {
	own  *execution.Ownership
	ids  map[string]bool
	lazy *execution.SessionLocks // single-user root admission (slice S3): the lock is taken at the first send_prompt
}

// NewLazyLocks is the lock set of the single-user root admission: nothing is held at start and Ensure takes the lock of
// a root-admitted session when its first prompt is admitted (ADR-021 A1 section 3.4).
func NewLazyLocks(dir string) (*Locks, error) {
	l, err := execution.OpenSessionLocks(dir)
	if err != nil {
		return nil, err
	}
	return &Locks{ids: map[string]bool{}, lazy: l}, nil
}

// Ensure holds the lock of the session: an allowlisted one already is, a root-admitted one is taken now.
func (l *Locks) Ensure(id string) error {
	if l == nil {
		return errors.New("runner: no writer locks")
	}
	if l.ids[id] {
		return nil
	}
	if l.lazy == nil {
		return errors.New("runner: the session is not in the allowlist")
	}
	return l.lazy.AcquireClaude(id)
}

// AcquireLocks takes the lock of every session or fails (and releases what it
// took) if any is held by another writer.
func AcquireLocks(dir string, sessions []claudecode.Session) (*Locks, error) {
	l := &Locks{ids: map[string]bool{}}
	if len(sessions) == 0 {
		return l, nil
	}
	ids := make([]string, 0, len(sessions))
	for _, s := range sessions {
		if _, err := claudecode.ParseSessionID(s.ID); err != nil {
			return nil, errors.New("runner: invalid session id in the allowlist")
		}
		ids = append(ids, s.ID)
	}
	own, err := execution.AcquireOwnership(dir, ids)
	if err != nil {
		return nil, err
	}
	l.own = own
	for _, id := range ids {
		l.ids[id] = true
	}
	return l, nil
}

// Held reports whether this process holds the lock of the session.
func (l *Locks) Held(id string) bool { return l != nil && l.ids[id] }

// Close releases every lock.
func (l *Locks) Close() {
	if l != nil && l.own != nil {
		l.own.Close()
		l.own = nil
		l.ids = map[string]bool{}
	}
	if l != nil && l.lazy != nil {
		l.lazy.Close()
		l.lazy = nil
	}
}
