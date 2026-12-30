package directory

import (
	"context"
	"errors"
	"sync"
	"time"
)

// The rules of ADR-044 section 3.3 and section 4, put on any adapter.
const (
	// MaxTTL is the oldest answer that is accepted: no view of another person's work is served from an answer older than a minute, and none at all once the directory has failed.
	MaxTTL = 60 * time.Second
	// DefaultMaxDepth is the chain's cut: a manager nine levels above a person does not see them (directory.max_depth).
	DefaultMaxDepth = 8
)

// Warning codes, as the People page and the audit line say them.
const (
	WarnNoAdministrator = "directory_named_no_administrator" // an answer that named none was not accepted; the previous set stays
	WarnChainCut        = "chain_cut"                        // a chain was longer than MaxDepth
	WarnLoop            = "loop"                             // a chain ran into itself
)

// Options are the settings of a Resolver. The zero value is the defaults of the record.
type Options struct {
	Issuer   string                         // the issuer a Person call is made with (one issuer)
	TTL      time.Duration                  // 0 is MaxTTL; more than MaxTTL is refused
	MaxDepth int                            // 0 is DefaultMaxDepth
	Now      func() time.Time               // for the tests
	Warn     func(code, sub, detail string) // the audit line; nil writes none
}

// Managers is a person's chain after the core's cuts, nearest first. Cut is that it was cut at MaxDepth. Loop holds the people of a loop the chain ran into, when it did: nobody in
// the loop (and nobody above it) sees the person through it, so Subs holds only those before the loop.
type Managers struct {
	Subs []string
	Cut  bool
	Loop []string
}

// Looped says the chain ran into itself.
func (m Managers) Looped() bool { return m.Loop != nil }

// Status is what the People page says about the directory.
type Status struct {
	Reachable bool     // the last call to it was answered
	Warnings  []string // codes that stand, see the Warn constants
}

type chainEntry struct {
	m  Managers
	at time.Time
}
type personEntry struct {
	p  Person
	at time.Time
}

// Resolver is the core on top of a Directory. It is safe for concurrent use.
type Resolver struct {
	d  Directory
	o  Options
	mu sync.Mutex

	chains  map[string]chainEntry
	persons map[string]personEntry
	admins  []string
	adminAt time.Time
	adminOK time.Time // when the directory last named an administrator: the bound of KeepAdministrators counts from it
	hasAdm  bool
	gen     uint64 // bumped by every failure: an answer read before it is not stored after it

	reachable bool
	warnings  map[string]bool
}

// New makes a Resolver and reads the administrators once: a directory that cannot be reached, or one that names none, is refused (section 4: nobody can remove the last administrator, and
// a start with no administrator in the first read is refused with a closed reason).
func New(ctx context.Context, d Directory, o Options) (*Resolver, error) {
	if d == nil {
		return nil, errors.New("directory: no directory")
	}
	if o.TTL == 0 {
		o.TTL = MaxTTL
	}
	if o.TTL < 0 || o.TTL > MaxTTL {
		return nil, errors.New("directory: the cache's age is at most 60 seconds")
	}
	if o.MaxDepth == 0 {
		o.MaxDepth = DefaultMaxDepth
	}
	if o.MaxDepth < 1 {
		return nil, errors.New("directory: max_depth is at least 1")
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	r := &Resolver{d: d, o: o, chains: map[string]chainEntry{}, persons: map[string]personEntry{}, warnings: map[string]bool{}}
	list, err := d.Administrators(ctx)
	if err != nil {
		return nil, ErrUnavailable
	}
	if len(list) == 0 {
		return nil, ErrNoAdministrator
	}
	r.admins, r.adminAt, r.adminOK, r.hasAdm, r.reachable = append([]string(nil), list...), o.Now(), o.Now(), true, true
	return r, nil
}

func (r *Resolver) fresh(at time.Time) bool {
	age := r.o.Now().Sub(at)
	return age >= 0 && age < r.o.TTL
}

func (r *Resolver) warn(code, sub, detail string) {
	r.mu.Lock()
	r.warnings[code] = true
	f := r.o.Warn
	r.mu.Unlock()
	if f != nil {
		f(code, sub, detail)
	}
}

// KeepAdministrators is how long the previous administrators stay when the directory's answers name none (D204): an hour from the last answer that named one.
const KeepAdministrators = time.Hour

// failed is an unreachable directory: nothing it said before is served again (section 3.3), and the page says so.
func (r *Resolver) failed() {
	r.mu.Lock()
	r.chains, r.persons = map[string]chainEntry{}, map[string]personEntry{}
	r.admins, r.hasAdm = nil, false
	r.reachable = false
	r.gen++
	r.mu.Unlock()
}

// okAt says the directory answered, unless it failed since the request began (gen): the later failure stands.
func (r *Resolver) okAt(gen uint64) {
	r.mu.Lock()
	if r.gen == gen {
		r.reachable = true
	}
	r.mu.Unlock()
}

// Status is the directory's state for the People page and for the notice "The directory cannot be reached; you see your own work."
func (r *Resolver) Status() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := Status{Reachable: r.reachable}
	for _, c := range []string{WarnNoAdministrator, WarnChainCut, WarnLoop} {
		if r.warnings[c] {
			s.Warnings = append(s.Warnings, c)
		}
	}
	return s
}

// Person is who a sub is, from an answer of at most a minute old.
func (r *Resolver) Person(ctx context.Context, sub string) (Person, error) {
	r.mu.Lock()
	if e, ok := r.persons[sub]; ok && r.fresh(e.at) {
		r.mu.Unlock()
		return e.p, nil
	}
	gen, began := r.gen, r.o.Now()
	r.mu.Unlock()
	p, err := r.d.Person(ctx, r.o.Issuer, sub)
	if err == nil || errors.Is(err, ErrUnknown) {
		r.okAt(gen)
	}
	if err != nil {
		if errors.Is(err, ErrUnknown) {
			return Person{}, ErrUnknown
		}
		r.failed()
		return Person{}, ErrUnavailable
	}
	r.mu.Lock()
	if r.gen == gen { // no failure since the request began: a success read before a failure is not stored after it
		r.persons[sub] = personEntry{p: p, at: began}
	}
	r.mu.Unlock()
	return p, nil
}

// cutChain puts the two cuts on an adapter's chain. A person's own sub in the chain, or a sub that comes twice, is a loop: the chain ends before the first person of the loop.
func cutChain(sub string, raw []string, max int) Managers {
	var m Managers
	looped := false
	seen := map[string]int{sub: -1}
	for i, s := range raw {
		first, dup := seen[s]
		if !dup {
			seen[s] = i
			continue
		}
		looped = true
		if first < 0 { // the person's own place again: the person and the whole chain up to here are the loop, so none of it sees them
			m.Loop = append([]string{sub}, raw[:i]...)
		} else {
			m.Subs, m.Loop = append([]string{}, raw[:first]...), append([]string{}, raw[first:i]...)
		}
		break
	}
	if !looped {
		m.Subs = append([]string(nil), raw...)
	}
	if len(m.Subs) > max {
		m.Subs, m.Cut = m.Subs[:max], true
	}
	return m
}

// Managers is the chain of a person, cut. An unreachable directory is ErrUnavailable and nothing older is served.
func (r *Resolver) Managers(ctx context.Context, sub string) (Managers, error) {
	r.mu.Lock()
	if e, ok := r.chains[sub]; ok && r.fresh(e.at) {
		r.mu.Unlock()
		return e.m, nil
	}
	gen, began := r.gen, r.o.Now()
	r.mu.Unlock()
	raw, err := r.d.Chain(ctx, sub)
	if err != nil {
		if errors.Is(err, ErrUnknown) {
			r.okAt(gen)
			return Managers{}, ErrUnknown
		}
		r.failed()
		return Managers{}, ErrUnavailable
	}
	r.okAt(gen)
	m := cutChain(sub, raw, r.o.MaxDepth)
	if m.Cut {
		r.warn(WarnChainCut, sub, "chain cut at the depth")
	}
	if m.Looped() {
		r.warn(WarnLoop, sub, "a loop in the chain")
	}
	r.mu.Lock()
	if r.gen == gen {
		r.chains[sub] = chainEntry{m: m, at: began}
	}
	r.mu.Unlock()
	return m, nil
}

// Administrators is the set of administrators. An answer that names none is not accepted: the previous set stays (and a warning stands); an unreachable directory is ErrUnavailable.
func (r *Resolver) Administrators(ctx context.Context) ([]string, error) {
	r.mu.Lock()
	if r.hasAdm && r.fresh(r.adminAt) {
		out := append([]string(nil), r.admins...)
		r.mu.Unlock()
		return out, nil
	}
	prev, had, gen, began := append([]string(nil), r.admins...), r.hasAdm, r.gen, r.o.Now()
	r.mu.Unlock()
	list, err := r.d.Administrators(ctx)
	if err != nil {
		r.failed()
		return nil, ErrUnavailable
	}
	r.okAt(gen)
	if len(list) == 0 {
		r.warn(WarnNoAdministrator, "", "an answer that named no administrator was not accepted")
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.gen != gen {
			return nil, ErrUnavailable
		}
		// D204: the previous set is kept for KeepAdministrators after the last answer that named one, and no longer; after it nobody administers until a non-empty answer
		if !had || began.Sub(r.adminOK) >= KeepAdministrators || began.Before(r.adminOK) {
			r.admins, r.hasAdm = nil, false
			return nil, ErrNoAdministrator
		}
		r.adminAt = began
		return prev, nil
	}
	r.mu.Lock()
	if r.gen == gen {
		r.admins, r.adminAt, r.adminOK, r.hasAdm = append([]string(nil), list...), began, began, true
	}
	r.mu.Unlock()
	return append([]string(nil), list...), nil
}

// IsAdministrator says sub administers: named by the directory and active. Fails closed.
func (r *Resolver) IsAdministrator(ctx context.Context, sub string) bool {
	list, err := r.Administrators(ctx)
	if err != nil {
		return false
	}
	named := false
	for _, a := range list {
		if a == sub {
			named = true
		}
	}
	if !named {
		return false
	}
	p, err := r.Person(ctx, sub)
	return err == nil && p.Active
}

// IsManagerOf says manager is above person in the chain, at any level within the cut, and is active. Fails closed: an error, a loop, a person nobody manages and a manager who is
// gone all say no. Nobody manages themselves.
func (r *Resolver) IsManagerOf(ctx context.Context, manager, person string) bool {
	if manager == "" || person == "" || manager == person {
		return false
	}
	m, err := r.Managers(ctx, person)
	if err != nil {
		return false
	}
	found := false
	for _, s := range m.Subs {
		if s == manager {
			found = true
		}
	}
	if !found {
		return false
	}
	p, err := r.Person(ctx, manager)
	return err == nil && p.Active
}

// Reports is everybody below sub whom sub may see: the adapter's list, kept for each person whose own cut chain holds sub (so a report nine levels below, or below a loop, is not
// one), and empty for a manager who is gone.
func (r *Resolver) Reports(ctx context.Context, sub string) ([]string, error) {
	p, err := r.Person(ctx, sub)
	if err != nil {
		return nil, err
	}
	if !p.Active {
		return nil, nil
	}
	r.mu.Lock()
	gen := r.gen
	r.mu.Unlock()
	all, err := r.d.Reports(ctx, sub)
	if err != nil {
		if errors.Is(err, ErrUnknown) {
			return nil, ErrUnknown
		}
		r.failed()
		return nil, ErrUnavailable
	}
	r.okAt(gen)
	var out []string
	for _, s := range all {
		if r.IsManagerOf(ctx, sub, s) {
			out = append(out, s)
		}
	}
	r.mu.Lock()
	failedSince := r.gen != gen
	r.mu.Unlock()
	if err := ctx.Err(); err != nil || failedSince { // a directory that failed in the middle gives no list that looks whole (FIX-2670, P3-2)
		return nil, ErrUnavailable
	}
	return out, nil
}
