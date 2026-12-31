package cleanup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// The closed words a refusal carries.
const (
	CodeInvalid  = "INVALID_INPUT"
	CodeNotFound = "NOT_FOUND"
	CodeConflict = "CONFLICT"
	CodeIdem     = "IDEMPOTENCY_CONFLICT"
	CodeLimit    = "LIMIT"
	CodeInternal = "INTERNAL"

	ReasonKind       = "cleanup_kind"
	ReasonTarget     = "cleanup_target"
	ReasonKey        = "cleanup_key"
	ReasonCaller     = "cleanup_caller"
	ReasonUnknown    = "cleanup_unknown"
	ReasonRate       = "cleanup_rate"
	ReasonPending    = "cleanup_pending"
	ReasonNotPending = "cleanup_not_pending"
	ReasonDamaged    = "cleanup_damaged"
	ReasonFacts      = "cleanup_facts"
	ReasonStore      = "cleanup_store"
)

// Error is a refusal: a closed code and a closed reason, never a text of the asker's.
type Error struct{ Code, Reason string }

func (e *Error) Error() string { return e.Code + ": " + e.Reason }

// Facts is what the Bridge reads of the thing, afresh each time: what goes, what stays, what stands against it now, and the fingerprint that tells whether it changed.
type Facts struct {
	Exists  bool
	Goes    []string
	Stays   []string
	Against []string
	Print   string
}

// Event is one line for History: who, which kind and target, what happened. Never the reason's text.
type Event struct {
	Event, ID, Kind, Target, Caller, State, Word, By string
}

// Service makes, shows and decides requests. Facts reads the thing; Exec runs the removal's own code and returns "" or the closed word of its refusal.
type Service struct {
	Dir   string
	Facts func(ctx context.Context, kind, target string) (Facts, error)
	Exec  func(ctx context.Context, kind, target, operator string) (word string, err error)
	Audit func(Event)
	Now   func() time.Time

	MaxPerHour int           // requests one caller may make in an hour (default 6)
	MaxPending int           // requests that wait at once (default 10)
	Expiry     time.Duration // how long one waits (default 24 h)

	mu sync.Mutex
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) perHour() int {
	if s.MaxPerHour > 0 {
		return s.MaxPerHour
	}
	return 6
}

func (s *Service) pendingMax() int {
	if s.MaxPending > 0 {
		return s.MaxPending
	}
	return 10
}

func (s *Service) expiry() time.Duration {
	if s.Expiry > 0 {
		return s.Expiry
	}
	return 24 * time.Hour
}

func (s *Service) audit(e Event) {
	if s.Audit != nil {
		s.Audit(e)
	}
}

func (s *Service) auditOf(event string, r Record) {
	s.audit(Event{Event: event, ID: r.ID, Kind: r.Kind, Target: r.Target, Caller: r.Caller, State: r.State, Word: r.Word, By: r.By})
}

// CleanReason makes the asker's text safe to keep: valid UTF-8, no control character (a line break becomes a space), cut at MaxReason bytes on a character.
func CleanReason(in string) string {
	var b strings.Builder
	for _, r := range strings.ToValidUTF8(in, "") {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			b.WriteByte(' ')
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == 0x2028 || r == 0x2029 || r == 0xfeff || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069):
		default:
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if len(out) > MaxReason {
		out = out[:MaxReason]
		for !utf8.ValidString(out) {
			out = out[:len(out)-1]
		}
	}
	return out
}

func newID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func loadErr(err error) *Error {
	if err == ErrDamaged {
		return &Error{CodeInternal, ReasonDamaged}
	}
	return &Error{CodeInternal, ReasonStore}
}

// settle moves what ended by itself: a pending request past its time is expired, a "deciding" left by a stop is unknown. It reports whether the file changed.
func (s *Service) settle(f *file, now time.Time) bool {
	changed := false
	for i := range f.Entries {
		e := &f.Entries[i]
		switch e.State {
		case StatePending:
			if at, _ := time.Parse(time.RFC3339, e.Expires); !now.Before(at) {
				e.State = StateExpired
				changed = true
				s.auditOf("cleanup_ended", *e)
			}
		case StateDeciding:
			if at, _ := time.Parse(time.RFC3339, e.Decided); now.Sub(at) > decidingLimit {
				e.State = StateUnknown
				changed = true
				s.auditOf("cleanup_ended", *e)
			}
		}
	}
	return changed
}

func find(f *file, id string) int {
	for i := range f.Entries {
		if f.Entries[i].ID == id {
			return i
		}
	}
	return -1
}

// Result is a request with the facts read for it.
type Result struct {
	Record Record
	Facts  Facts
	Replay bool
	// FactsUnavailable says the facts could not be read just now: empty lists then mean nothing (A's P3-6 of #2964).
	FactsUnavailable bool
}

// Request makes a request and nothing else. The same key by the same caller for the same thing is the same request; so is a second request for a thing that already waits.
func (s *Service) Request(ctx context.Context, caller, kind, target, reason, key string) (Result, *Error) {
	switch kind {
	case KindAgent, KindWorkspace, KindProject:
	default:
		return Result{}, &Error{CodeInvalid, ReasonKind}
	}
	if !callerShape.MatchString(caller) {
		return Result{}, &Error{CodeInvalid, ReasonCaller}
	}
	if !validTarget(kind, target) {
		return Result{}, &Error{CodeInvalid, ReasonTarget}
	}
	if !keyShape.MatchString(key) {
		return Result{}, &Error{CodeInvalid, ReasonKey}
	}
	reason = CleanReason(reason)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	f, err := load(s.Dir)
	if err != nil {
		return Result{}, loadErr(err)
	}
	dirty := s.settle(&f, now)
	for _, e := range f.Entries {
		if e.Caller == caller && e.Key == key {
			if e.Kind != kind || e.Target != target || e.Reason != reason {
				return Result{}, &Error{CodeIdem, ""}
			}
			return s.replay(ctx, e, dirty, f)
		}
	}
	for _, e := range f.Entries {
		if e.State == StatePending && e.Kind == kind && e.Target == target {
			return s.replay(ctx, e, dirty, f)
		}
	}
	made, pending := 0, 0
	for _, e := range f.Entries {
		if at, _ := time.Parse(time.RFC3339, e.At); e.Caller == caller && now.Sub(at) < time.Hour {
			made++
		}
		if e.State == StatePending {
			pending++
		}
	}
	if made >= s.perHour() {
		return Result{}, &Error{CodeLimit, ReasonRate}
	}
	if pending >= s.pendingMax() {
		return Result{}, &Error{CodeLimit, ReasonPending}
	}
	facts, ferr := s.Facts(ctx, kind, target)
	if ferr != nil {
		return Result{}, &Error{CodeInternal, ReasonFacts}
	}
	if !facts.Exists {
		return Result{}, &Error{CodeNotFound, ReasonUnknown}
	}
	id, ierr := newID()
	if ierr != nil {
		return Result{}, &Error{CodeInternal, ReasonStore}
	}
	r := Record{ID: id, Kind: kind, Target: target, Caller: caller, Key: key, Reason: reason, Print: facts.Print,
		At: now.Format(time.RFC3339), Expires: now.Add(s.expiry()).Format(time.RFC3339), State: StatePending}
	f.Entries = append(f.Entries, r)
	if serr := save(s.Dir, f); serr != nil {
		return Result{}, &Error{CodeInternal, ReasonStore}
	}
	s.auditOf("cleanup_requested", r)
	return Result{Record: r, Facts: facts}, nil
}

func (s *Service) replay(ctx context.Context, e Record, dirty bool, f file) (Result, *Error) {
	if dirty {
		_ = save(s.Dir, f)
	}
	facts, ferr := s.Facts(ctx, e.Kind, e.Target)
	return Result{Record: e, Facts: facts, Replay: true, FactsUnavailable: ferr != nil}, nil
}

// View is one request with the facts read afresh. A pending request whose thing changed (or is gone) since it was made falls here, and says so.
func (s *Service) View(ctx context.Context, id string) (Result, *Error) {
	if !idShape.MatchString(id) {
		return Result{}, &Error{CodeInvalid, ReasonKey}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := load(s.Dir)
	if err != nil {
		return Result{}, loadErr(err)
	}
	dirty := s.settle(&f, s.now())
	i := find(&f, id)
	if i < 0 {
		if dirty {
			_ = save(s.Dir, f)
		}
		return Result{}, &Error{CodeNotFound, ReasonUnknown}
	}
	e := f.Entries[i]
	facts, ferr := s.Facts(ctx, e.Kind, e.Target)
	if e.State == StatePending && ferr == nil && (!facts.Exists || facts.Print != e.Print) {
		f.Entries[i].State = StateChanged
		e = f.Entries[i]
		dirty = true
		s.auditOf("cleanup_ended", e)
	}
	if dirty {
		_ = save(s.Dir, f)
	}
	return Result{Record: e, Facts: facts, FactsUnavailable: ferr != nil}, nil
}

// List is the requests, the newest first, with the states settled.
func (s *Service) List() ([]Record, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := load(s.Dir)
	if err != nil {
		return nil, loadErr(err)
	}
	if s.settle(&f, s.now()) {
		_ = save(s.Dir, f)
	}
	out := make([]Record, 0, len(f.Entries))
	for i := len(f.Entries) - 1; i >= 0; i-- {
		out = append(out, f.Entries[i])
	}
	return out, nil
}

// Decide is the person's yes or no. It is called by the console's routes and by nothing else. A yes reads the facts afresh and, when they are those of the request, runs the removal's own code
// (with its export and its refusals); when they changed it does nothing and the request is "changed".
func (s *Service) Decide(ctx context.Context, kind, id string, yes bool, operator string) (Result, *Error) {
	if !idShape.MatchString(id) {
		return Result{}, &Error{CodeInvalid, ReasonKey}
	}
	if !callerShape.MatchString(operator) {
		return Result{}, &Error{CodeInvalid, ReasonCaller}
	}
	s.mu.Lock()
	f, err := load(s.Dir)
	if err != nil {
		s.mu.Unlock()
		return Result{}, loadErr(err)
	}
	now := s.now()
	dirty := s.settle(&f, now)
	i := find(&f, id)
	if i < 0 {
		if dirty {
			_ = save(s.Dir, f)
		}
		s.mu.Unlock()
		return Result{}, &Error{CodeNotFound, ReasonUnknown}
	}
	if f.Entries[i].Kind != kind { // the path named another kind than the request is: the row of the gate was that of the kind in the path, so this never runs
		if dirty {
			_ = save(s.Dir, f)
		}
		s.mu.Unlock()
		return Result{}, &Error{CodeInvalid, ReasonKind}
	}
	if f.Entries[i].State != StatePending {
		e := f.Entries[i]
		if dirty {
			_ = save(s.Dir, f)
		}
		s.mu.Unlock()
		return Result{Record: e}, &Error{CodeConflict, ReasonNotPending}
	}
	e := &f.Entries[i]
	e.By = operator
	e.Decided = now.Format(time.RFC3339)
	if !yes {
		e.State = StateDeclined
		out := *e
		if serr := save(s.Dir, f); serr != nil {
			s.mu.Unlock()
			return Result{}, &Error{CodeInternal, ReasonStore}
		}
		s.mu.Unlock()
		s.auditOf("cleanup_decided", out)
		return Result{Record: out}, nil
	}
	e.State = StateDeciding
	rec := *e
	if serr := save(s.Dir, f); serr != nil {
		s.mu.Unlock()
		return Result{}, &Error{CodeInternal, ReasonStore}
	}
	s.mu.Unlock()
	s.auditOf("cleanup_decided", rec)

	end, word := StateDone, ""
	facts, ferr := s.Facts(ctx, rec.Kind, rec.Target)
	switch {
	case ferr != nil:
		end, word = StateFailed, ReasonFacts
	case !facts.Exists || facts.Print != rec.Print:
		end = StateChanged
	default:
		w, xerr := s.Exec(ctx, rec.Kind, rec.Target, operator)
		switch {
		case xerr != nil:
			end, word = StateFailed, "cleanup_failed"
		case w != "":
			end, word = StateFailed, w
		}
	}
	return s.finish(rec.ID, end, word)
}

func (s *Service) finish(id, state, word string) (Result, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := load(s.Dir)
	if err != nil {
		return Result{}, loadErr(err)
	}
	i := find(&f, id)
	if i < 0 {
		return Result{}, &Error{CodeNotFound, ReasonUnknown}
	}
	if !wordShape.MatchString(word) && word != "" {
		word = "cleanup_failed"
	}
	f.Entries[i].State, f.Entries[i].Word = state, word
	out := f.Entries[i]
	if serr := save(s.Dir, f); serr != nil {
		return Result{}, &Error{CodeInternal, ReasonStore}
	}
	s.auditOf("cleanup_ended", out)
	return Result{Record: out}, nil
}
