package projects

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"
)

// ADR-033 S2: the onboarding service. It validates the request (the one validation of S1), registers or reuses the project, clones through the Cloner and
// records the state at each step. It keeps the idempotency records and the hourly counter in memory, like create_session: a restart forgets them, and a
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

// OnboardResult is the outcome of an onboarding: the registry entry as it stands, whether the repository was cloned by this request, and whether the
// answer is a recorded outcome returned again for the same idempotency key.
type OnboardResult struct {
	Entry  Entry
	Cloned bool
	Replay bool
}

type onboardRecord struct {
	fp   [32]byte
	done chan struct{}
	out  *OnboardResult
	err  *Error
}

// Service is the onboarding service of one writer process.
type Service struct {
	cfg     *Config
	reg     *Registry
	cl      *Cloner
	enabled map[string]bool
	now     func() time.Time
	sem     chan struct{} // one clone at a time (the writer-lock pattern)

	mu    sync.Mutex
	recs  map[string]*onboardRecord
	order []string
	posts []time.Time
}

// NewService builds the service. enabled names the harnesses the process runs (as Open's).
func NewService(cfg *Config, reg *Registry, cl *Cloner, enabled map[string]bool) *Service {
	return &Service{cfg: cfg, reg: reg, cl: cl, enabled: enabled, now: time.Now, sem: make(chan struct{}, 1), recs: map[string]*onboardRecord{}}
}

func invalid(msg string) *Error { return fail("INVALID_INPUT", "", msg) }

// Onboard registers (or reuses) the project and clones it. Order, with the reason for each step: the writer role and the input are checked with no state
// touched; the idempotency lookup comes next, so a recorded outcome is returned before any cap; then the hourly cap, the one-clone-at-a-time lock, the
// project and destination rules (all refusals that change nothing), and only then the state is written and git runs.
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
	rec, owner, ierr := s.reserve(keyHash, fp)
	if ierr != nil {
		return OnboardResult{}, ierr
	}
	if !owner {
		select {
		case <-rec.done:
		case <-ctx.Done():
			return OnboardResult{}, &Error{Code: "UPSTREAM_TIMEOUT", Message: "an identical request is in flight; wait and retry", Retryable: true}
		}
		if rec.err != nil {
			return OnboardResult{}, rec.err
		}
		out := *rec.out
		out.Replay = true
		return out, nil
	}
	effect := false
	defer func() {
		if p := recover(); p != nil {
			select {
			case <-rec.done:
			default:
				if effect {
					s.finish(keyHash, rec, nil, fail("UNKNOWN_OUTCOME", "internal", "the Bridge failed during the clone; look at the project's directory; it is not retried"))
				} else {
					s.abandon(keyHash, rec, fail("INTERNAL", "", "panic during onboard_repository"))
				}
			}
			panic(p)
		}
	}()
	refuse := func(e *Error) (OnboardResult, error) {
		s.abandon(keyHash, rec, e)
		return OnboardResult{}, e
	}
	// the hourly cap, then the one-clone-at-a-time lock
	if s.postsInWindow() >= s.cfg.OnboardPerHour {
		return refuse(&Error{Code: "SESSION_LIMIT", Reason: "onboard_per_hour", Message: "projects.onboard_per_hour reached; retry after the window", Retryable: true})
	}
	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	case <-ctx.Done():
		return refuse(&Error{Code: "UPSTREAM_TIMEOUT", Message: "another onboarding is in progress; retry", Retryable: true})
	}
	// the project rules: a name that exists is reused only when it is the same remote and nothing was cloned (or the last clone failed)
	prev := StateRegistered
	existing, exists := s.reg.Get(in.Name)
	if exists {
		if existing.Remote != rem.String() {
			return refuse(fail("CONFLICT", "project_exists", "a project with this name exists for another remote"))
		}
		if existing.State != StateRegistered && existing.State != StateCloneFailed {
			return refuse(fail("CONFLICT", "project_state", "the project is "+existing.State+" and is never cloned again by the Bridge; if a clone was lost, look at its directory first"))
		}
		prev = existing.State
	} else if s.reg.Len() >= s.cfg.MaxProjects {
		return refuse(&Error{Code: "SESSION_LIMIT", Reason: "max_projects", Message: "projects.max_projects reached"})
	}
	if perr := s.cl.Preflight(in.Name); perr != nil {
		return refuse(perr)
	}
	if !exists {
		if _, aerr := s.reg.Add(in.Name, in.Remote, hs, false); aerr != nil {
			return refuse(invalid(aerr.Error()))
		}
	}
	if serr := s.reg.SetState(in.Name, prev, StateCloning); serr != nil {
		return refuse(&Error{Code: "UPSTREAM_FAILURE", Reason: "registry_write", Message: "the project registry could not be written; nothing was cloned", Retryable: true})
	}
	s.notePost()
	effect = true
	cerr := s.cl.Run(context.WithoutCancel(ctx), in.Name, rem) // a client that disconnects does not abort a clone half way: the outcome is recorded
	switch {
	case cerr == nil:
		if serr := s.reg.SetState(in.Name, StateCloning, StateCloned); serr != nil {
			e := fail("UNKNOWN_OUTCOME", "registry_write", "the repository was cloned but the registry could not be updated; the project stays in state cloning; it is not retried")
			s.finish(keyHash, rec, nil, e)
			return OnboardResult{}, e
		}
		entry, _ := s.reg.Get(in.Name)
		out := OnboardResult{Entry: entry, Cloned: true}
		s.finish(keyHash, rec, &out, nil)
		return out, nil
	case cerr.Reason == "git_unavailable":
		// nothing ran: the state goes back and the key is free again
		_ = s.reg.SetState(in.Name, StateCloning, prev)
		s.abandon(keyHash, rec, cerr)
		return OnboardResult{}, cerr
	default:
		_ = s.reg.SetState(in.Name, StateCloning, StateCloneFailed)
		s.finish(keyHash, rec, nil, cerr)
		return OnboardResult{}, cerr
	}
}

func (s *Service) reserve(key string, fp [32]byte) (*onboardRecord, bool, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec, ok := s.recs[key]; ok {
		if rec.fp != fp {
			return nil, false, fail("IDEMPOTENCY_CONFLICT", "", "the idempotency key was used with a different input")
		}
		return rec, false, nil
	}
	rec := &onboardRecord{fp: fp, done: make(chan struct{})}
	s.recs[key] = rec
	return rec, true, nil
}

// finish records an outcome after git was started: the same key and input return it again and never run git again.
func (s *Service) finish(key string, rec *onboardRecord, out *OnboardResult, err *Error) {
	s.mu.Lock()
	rec.out, rec.err = out, err
	close(rec.done)
	s.order = append(s.order, key)
	for len(s.recs) > onboardRegistryMax && len(s.order) > 0 {
		delete(s.recs, s.order[0])
		s.order = s.order[1:]
	}
	s.mu.Unlock()
}

// abandon drops a record whose request was refused without any effect: waiters get the same error and a retry is a fresh request.
func (s *Service) abandon(key string, rec *onboardRecord, err *Error) {
	s.mu.Lock()
	rec.err = err
	close(rec.done)
	if s.recs[key] == rec {
		delete(s.recs, key)
	}
	s.mu.Unlock()
}

func (s *Service) postsInWindow() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	cut := s.now().Add(-onboardWindow)
	i := 0
	for i < len(s.posts) && !s.posts[i].After(cut) {
		i++
	}
	s.posts = s.posts[i:]
	return len(s.posts)
}

func (s *Service) notePost() {
	s.mu.Lock()
	s.posts = append(s.posts, s.now())
	s.mu.Unlock()
}
