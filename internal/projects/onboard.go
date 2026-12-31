package projects

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/access"
	"github.com/nevzatcirak/cirak/internal/owner"
)

// ADR-033 S2: the onboarding service. It validates the request (the one validation of S1), registers or reuses the project, records the state "cloning",
// starts the clone and returns: git runs detached from the request and its outcome is recorded in the registry and in the idempotency record. It keeps the idempotency records and the hourly counter in memory, like create_session: a restart forgets them, and a
// project left in state "cloning" by a restart is never cloned again by the Bridge. Nothing here deletes a repository, a directory or a registry entry.

const (
	onboardRegistryMax = 10000
	onboardWindow      = time.Hour
)

// OnboardInput is one onboarding request. There is no field for a URL, a credential, a path or a token: the remote is <org>/<repo>, the destination is
// <clone_root>/<name>, and the credential lives in the operator's helper.
type OnboardInput struct {
	Name           string
	Remote         string
	Harnesses      []string
	IdempotencyKey string
}

// OnboardResult is the state of an onboarding: the registry entry as it stands, whether the repository is on disk (never true in the answer that starts
// the clone), and whether this answer repeats an earlier request with the same idempotency key.
type OnboardResult struct {
	Entry  Entry
	Cloned bool
	Replay bool
	// KeyForgotten: a key of its own that an earlier project of this name left was removed before this one was registered (PROJECT-KEY, D211: nothing is left behind without saying so).
	KeyForgotten bool
}

type onboardRecord struct {
	fp    [32]byte
	name  string
	ready chan struct{} // closed once the request is admitted (the clone started) or refused
	// under Service.mu
	settled bool // out or err is final
	out     *OnboardResult
	err     *Error
	// keyForgotten is set before the clone starts and read after it settled (the result says it).
	keyForgotten bool
}

// Finished is the end of one clone that was started: what the audit line of the outcome needs. Err is nil on success.
type Finished struct {
	Name, Remote, State, KeyHash string
	Err                          *Error
	// Phase is "clone" for a clone that ran and "sessions" for a session step that ran alone (ADR-033 S3); Steps is the project's step words at the end.
	Phase string
	Steps map[string]string
}

// Service is the onboarding service of one writer process.
type Service struct {
	cfg     *Config
	reg     *Registry
	cl      *Cloner
	enabled map[string]bool
	now     func() time.Time
	sem     chan struct{} // one clone at a time (the writer-lock pattern); held until the clone ends

	stopping context.Context // ends when Close is called: a running clone is stopped
	stop     context.CancelFunc
	running  sync.WaitGroup

	mu       sync.Mutex
	recs     map[string]*onboardRecord
	order    []string
	posts    []time.Time
	closed   bool
	onFinish func(Finished)
	// ADR-033 S3 (SetSessions): nil means the service behaves as in S2.
	sessions    SessionCreator
	claudeReady func(dir string) bool
	// ForgetKey removes a key of its own that an earlier project of this name left, when a NEW entry is made (PROJECT-KEY, D211); true when there was one. Nil: nothing to ask.
	ForgetKey func(name string) bool
}

// NewService builds the service. enabled names the harnesses the process runs (as Open's).
func NewService(cfg *Config, reg *Registry, cl *Cloner, enabled map[string]bool) *Service {
	stopping, stop := context.WithCancel(context.Background())
	return &Service{cfg: cfg, reg: reg, cl: cl, enabled: enabled, now: time.Now, sem: make(chan struct{}, 1), stopping: stopping, stop: stop, recs: map[string]*onboardRecord{}}
}

// OnFinish sets the observer of every started clone's end (the audit line of the outcome). It is called from the clone's own goroutine.
func (s *Service) OnFinish(fn func(Finished)) {
	s.mu.Lock()
	s.onFinish = fn
	s.mu.Unlock()
}

// Close stops a running clone (its process group is killed, so no git outlives the Bridge unbounded), waits until its outcome is recorded and refuses
// further requests. It must run before the registry is closed.
func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.stop()
	s.running.Wait()
}

func invalid(msg string) *Error { return fail("INVALID_INPUT", "", msg) }

// Onboard registers (or reuses) the project and starts its clone; it never waits for git (the caller follows the state with list_projects, or by repeating
// the request with the same key). Order, with the reason for each step: the writer role and the input are checked with no state touched; the idempotency
// lookup comes next, so a recorded outcome is returned before any cap; then the one-clone-at-a-time slot (refused, not waited for), the project and
// destination rules and the hourly cap, which is checked and reserved in one step (all refusals that change nothing); only then the state is written and
// git is started.
func (s *Service) Onboard(ctx context.Context, in OnboardInput) (OnboardResult, error) {
	if !s.reg.Writable() {
		return OnboardResult{}, fail("FORBIDDEN", "read_only", "this process cannot write the project registry")
	}
	if err := ValidKey(in.IdempotencyKey); err != nil {
		return OnboardResult{}, invalid(err.Error())
	}
	if err := ValidName(in.Name); err != nil {
		return OnboardResult{}, invalid(err.Error())
	}
	rem, err := ParseRemote(in.Remote, s.cfg.RemoteAllow)
	if err != nil {
		return OnboardResult{}, invalid(err.Error())
	}
	harnesses := in.Harnesses
	if len(harnesses) == 0 {
		harnesses = s.cfg.DefaultHarnesses
	}
	hs, err := ParseHarnesses(harnesses, s.enabled)
	if err != nil {
		return OnboardResult{}, invalid(err.Error())
	}
	if len(hs) == 0 {
		return OnboardResult{}, invalid("a project needs at least one harness")
	}
	sum := sha256.Sum256([]byte(in.IdempotencyKey))
	keyHash := hex.EncodeToString(sum[:])
	fp := sha256.Sum256([]byte(strings.Join([]string{in.Name, rem.String(), strings.Join(hs, ",")}, "\x00")))
	rec, owner, ierr := s.reserve(keyHash, fp, in.Name)
	if ierr != nil {
		return OnboardResult{}, ierr
	}
	if !owner {
		return s.repeat(ctx, rec)
	}
	handedOff, slot, reserved := false, false, false
	var postAt time.Time
	defer func() {
		if handedOff {
			return
		}
		if p := recover(); p != nil {
			s.abandon(keyHash, rec, fail("INTERNAL", "", "panic during onboard_repository"))
			defer panic(p)
		}
		if reserved {
			s.unreservePost(postAt)
		}
		if slot {
			<-s.sem
			s.running.Done()
		}
	}()
	refuse := func(e *Error) (OnboardResult, error) {
		s.abandon(keyHash, rec, e)
		return OnboardResult{}, e
	}
	select {
	case s.sem <- struct{}{}:
	default:
		return refuse(&Error{Code: "SESSION_LIMIT", Reason: "clone_in_progress", Message: "another clone is running; follow it with list_projects and retry when it ends", Retryable: true})
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		<-s.sem
		return refuse(&Error{Code: "UPSTREAM_FAILURE", Reason: "shutting_down", Message: "the Bridge is stopping; nothing was cloned", Retryable: true})
	}
	s.running.Add(1)
	s.mu.Unlock()
	slot = true
	// the project rules: a name that exists is reused only when it is the same remote and nothing was cloned (or the last clone failed)
	prev := StateRegistered
	sessionsOnly := false
	keyForgotten := false
	existing, exists := s.reg.Get(in.Name)
	if exists {
		if o, _ := s.reg.OwnerOf(in.Name); !sameOwner(o, personOf(ctx)) { // FIX-2620 (R2620-A P3-2): the service refuses what is not the person's, whoever asked before it
			return refuse(&Error{Code: "FORBIDDEN", Reason: "project_not_yours", Message: "this project is not yours"})
		}
		if existing.Remote != rem.String() {
			return refuse(fail("CONFLICT", "project_exists", "a project with this name exists for another remote"))
		}
		switch {
		case existing.State == StateRegistered || existing.State == StateCloneFailed:
		case existing.State == StateCloned && s.retryable(existing):
			// ADR-033 S3: the repository is already on disk; only the session step is tried again (no clone, no clone cap)
			sessionsOnly = true
		default:
			return refuse(fail("CONFLICT", "project_state", "the project is "+existing.State+" and is never cloned again by the Bridge, and it has no session step left to try; if a clone or a session was lost, look at it first"))
		}
		prev = existing.State
	} else if s.reg.Len() >= s.cfg.MaxProjects {
		return refuse(&Error{Code: "SESSION_LIMIT", Reason: "max_projects", Message: "projects.max_projects reached"})
	}
	if !sessionsOnly {
		if perr := s.cl.Preflight(in.Name); perr != nil {
			return refuse(perr)
		}
		postAt, reserved = s.reservePost()
		if !reserved {
			return refuse(&Error{Code: "SESSION_LIMIT", Reason: "onboard_per_hour", Message: "projects.onboard_per_hour reached; retry after the window", Retryable: true})
		}
		if !exists {
			if s.ForgetKey != nil {
				keyForgotten = s.ForgetKey(in.Name)
				rec.keyForgotten = keyForgotten
			}
			if _, aerr := s.reg.AddOwned(personOf(ctx), in.Name, in.Remote, hs, false); aerr != nil {
				return refuse(invalid(aerr.Error()))
			}
		}
		if serr := s.reg.SetState(in.Name, prev, StateCloning); serr != nil {
			return refuse(&Error{Code: "UPSTREAM_FAILURE", Reason: "registry_write", Message: "the project registry could not be written; nothing was cloned", Retryable: true})
		}
	}
	entry, _ := s.reg.Get(in.Name)
	handedOff = true
	cctx, cancel := context.WithCancel(context.WithoutCancel(ctx)) // the request ending never aborts the clone; only Close does
	unhook := context.AfterFunc(s.stopping, cancel)
	close(rec.ready) // before the goroutine: it may abandon the record, which closes ready only when still open
	go func() {
		defer s.running.Done()
		defer func() { <-s.sem }()
		defer cancel()
		defer unhook()
		if sessionsOnly {
			s.sessionsOnly(cctx, keyHash, rec, in.Name)
			return
		}
		s.clone(cctx, keyHash, rec, in.Name, rem, prev, postAt)
	}()
	return OnboardResult{Entry: entry, Cloned: sessionsOnly, KeyForgotten: keyForgotten}, nil
}

// sessionsOnly runs the session step of an already cloned project (ADR-033 S3) and records the outcome like a clone's.
func (s *Service) sessionsOnly(ctx context.Context, keyHash string, rec *onboardRecord, name string) {
	var out *OnboardResult
	var serr *Error
	defer func() {
		s.mu.Lock()
		observe := s.onFinish
		s.mu.Unlock()
		if observe != nil {
			entry, _ := s.reg.Get(name)
			observe(Finished{Name: name, Remote: entry.Remote, State: entry.State, KeyHash: keyHash, Err: serr, Phase: "sessions", Steps: entry.Steps})
		}
		s.finish(keyHash, rec, out, nil) // the recorded outcome is the project as it stands; a step problem is in the audit line
	}()
	serr = s.runSessions(ctx, name)
	entry, _ := s.reg.Get(name)
	out = &OnboardResult{Entry: entry, Cloned: true, KeyForgotten: rec.keyForgotten}
}

// clone runs git for an admitted request and records the outcome.
func (s *Service) clone(ctx context.Context, keyHash string, rec *onboardRecord, name string, rem Remote, prev string, postAt time.Time) {
	var out *OnboardResult
	var cerr, serr *Error // serr: a session-step problem (ADR-033 S3), reported in the audit line, never the clone's outcome
	defer func() {
		if p := recover(); p != nil { // there is no request to unwind into: an escaped panic would end the Bridge
			out, cerr = nil, fail("UNKNOWN_OUTCOME", "internal", "the Bridge failed during the clone; look at the project's directory; it is not retried")
			_ = s.reg.SetState(name, StateCloning, StateCloneFailed)
		}
		s.mu.Lock()
		observe := s.onFinish
		s.mu.Unlock()
		if observe != nil {
			entry, _ := s.reg.Get(name)
			reported := cerr
			if reported == nil {
				reported = serr
			}
			observe(Finished{Name: name, Remote: entry.Remote, State: entry.State, KeyHash: keyHash, Err: reported, Phase: "clone", Steps: entry.Steps})
		}
		if cerr != nil && cerr.Reason == "git_unavailable" {
			s.abandon(keyHash, rec, cerr) // nothing ran: the key is free again
			return
		}
		s.finish(keyHash, rec, out, cerr)
	}()
	cerr = s.cl.Run(ctx, name, rem)
	switch {
	case cerr == nil:
		if serr := s.reg.SetState(name, StateCloning, StateCloned); serr != nil {
			cerr = fail("UNKNOWN_OUTCOME", "registry_write", "the repository was cloned but the registry could not be updated; the project stays in state cloning; it is not retried")
			return
		}
		serr = s.runSessions(ctx, name) // ADR-033 S3: the clone itself succeeded; a session-step problem is reported, never turned into a failed clone
		entry, _ := s.reg.Get(name)
		out = &OnboardResult{Entry: entry, Cloned: true, KeyForgotten: rec.keyForgotten}
	case cerr.Reason == "git_unavailable":
		// nothing ran: the state and the hourly count go back
		_ = s.reg.SetState(name, StateCloning, prev)
		s.unreservePost(postAt)
	default:
		_ = s.reg.SetState(name, StateCloning, StateCloneFailed)
	}
}

// repeat answers a request whose key and input are already known: the recorded outcome when the clone has ended, otherwise the project as it stands.
func (s *Service) repeat(ctx context.Context, rec *onboardRecord) (OnboardResult, error) {
	select {
	case <-rec.ready:
	case <-ctx.Done():
		return OnboardResult{}, &Error{Code: "UPSTREAM_TIMEOUT", Message: "an identical request is in flight; wait and retry", Retryable: true}
	}
	s.mu.Lock()
	settled, out, err := rec.settled, rec.out, rec.err
	s.mu.Unlock()
	switch {
	case settled && err != nil:
		return OnboardResult{}, err
	case settled:
		res := *out
		res.Replay = true
		return res, nil
	}
	entry, _ := s.reg.Get(rec.name)
	return OnboardResult{Entry: entry, Cloned: entry.State == StateCloned, Replay: true}, nil
}

func (s *Service) reserve(key string, fp [32]byte, name string) (*onboardRecord, bool, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec, ok := s.recs[key]; ok {
		if rec.fp != fp {
			return nil, false, fail("IDEMPOTENCY_CONFLICT", "", "the idempotency key was used with a different input")
		}
		return rec, false, nil
	}
	rec := &onboardRecord{fp: fp, name: name, ready: make(chan struct{})}
	s.recs[key] = rec
	return rec, true, nil
}

// finish records the outcome of a started clone: the same key and input return it again and never run git again.
func (s *Service) finish(key string, rec *onboardRecord, out *OnboardResult, err *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec.settled, rec.out, rec.err = true, out, err
	s.order = append(s.order, key)
	for len(s.recs) > onboardRegistryMax && len(s.order) > 0 {
		delete(s.recs, s.order[0])
		s.order = s.order[1:]
	}
}

// abandon drops a record whose request had no effect: waiters get the same error and a retry is a fresh request.
func (s *Service) abandon(key string, rec *onboardRecord, err *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec.settled, rec.err = true, err
	select {
	case <-rec.ready:
	default:
		close(rec.ready)
	}
	if s.recs[key] == rec {
		delete(s.recs, key)
	}
}

// reservePost checks the hourly cap and counts the clone in one step, so parallel requests cannot all pass the check.
func (s *Service) reservePost() (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	cut := now.Add(-onboardWindow)
	i := 0
	for i < len(s.posts) && !s.posts[i].After(cut) {
		i++
	}
	s.posts = s.posts[i:]
	if len(s.posts) >= s.cfg.OnboardPerHour {
		return time.Time{}, false
	}
	s.posts = append(s.posts, now)
	return now, true
}

// unreservePost gives a reservation back when nothing ran.
func (s *Service) unreservePost(at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := slices.IndexFunc(s.posts, at.Equal); i >= 0 {
		s.posts = slices.Delete(s.posts, i, i+1)
	}
}

// personOf is the person of a request (ADR-044 P2: the owner of what the request makes); a context with none is the fixed owner's, as before.
func personOf(ctx context.Context) string {
	if p, ok := access.PersonFrom(ctx); ok {
		return p
	}
	return owner.Fixed
}

// sameOwner says two owners as a record or a request names them are the same person ("" and the fixed owner are one).
func sameOwner(a, b string) bool { return owner.Read(a) == owner.Read(b) }
