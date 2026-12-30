package directory

import (
	"context"
	"sort"
	"sync"
)

// Fake is a Directory in memory, for the tests of the core and of everything that asks it. It is also the directory of a Bridge that is given a configured list of people (DQ-SU-14),
// until an adapter exists. Its Chain follows the manager pointers as they are, so a loop in them is a loop in its answer (the core cuts it), up to a bound of 64 steps.
type Fake struct {
	mu          sync.Mutex
	people      map[string]Person
	manager     map[string]string
	admins      []string
	unavailable bool
	calls       int
	after       func(op string)
}

// NewFake is an empty directory.
func NewFake() *Fake {
	return &Fake{people: map[string]Person{}, manager: map[string]string{}}
}

// Add adds an active person.
func (f *Fake) Add(sub, name string) *Fake {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.people[sub] = Person{Sub: sub, Name: name, Active: true}
	return f
}

// SetManager says who manages sub ("" removes it).
func (f *Fake) SetManager(sub, manager string) *Fake {
	f.mu.Lock()
	defer f.mu.Unlock()
	if manager == "" {
		delete(f.manager, sub)
	} else {
		f.manager[sub] = manager
	}
	return f
}

// SetAdministrators replaces the administrators.
func (f *Fake) SetAdministrators(subs ...string) *Fake {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.admins = append([]string(nil), subs...)
	return f
}

// Deactivate makes a person gone.
func (f *Fake) Deactivate(sub string) *Fake {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := f.people[sub]; ok {
		p.Active = false
		f.people[sub] = p
	}
	return f
}

// SetUnavailable makes every call fail with ErrUnavailable, or stops that.
func (f *Fake) SetUnavailable(down bool) *Fake {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unavailable = down
	return f
}

// Calls is how many calls reached the fake (a failed one too), for the tests of the cache.
func (f *Fake) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// OnAnswer sets a function called after each call has read its answer and let go of the fake, with the name of the call ("person", "chain", "reports", "administrators"). A test uses it to make
// the directory change or fail between the answer being read and the core storing it. nil stops it.
func (f *Fake) OnAnswer(fn func(op string)) *Fake {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.after = fn
	return f
}

func (f *Fake) answered(op string) {
	f.mu.Lock()
	fn := f.after
	f.mu.Unlock()
	if fn != nil {
		fn(op)
	}
}

func (f *Fake) enter(ctx context.Context) error {
	f.calls++
	if err := ctx.Err(); err != nil {
		return ErrUnavailable
	}
	if f.unavailable {
		return ErrUnavailable
	}
	return nil
}

// Person answers for a known person; the issuer is not looked at (one issuer).
func (f *Fake) Person(ctx context.Context, _, sub string) (Person, error) {
	defer f.answered("person")
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter(ctx); err != nil {
		return Person{}, err
	}
	p, ok := f.people[sub]
	if !ok {
		return Person{}, ErrUnknown
	}
	return p, nil
}

// maxFakeChain bounds the walk of a loop.
const maxFakeChain = 64

// Chain is the managers of sub as the pointers say, nearest first.
func (f *Fake) Chain(ctx context.Context, sub string) ([]string, error) {
	defer f.answered("chain")
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter(ctx); err != nil {
		return nil, err
	}
	if _, ok := f.people[sub]; !ok {
		return nil, ErrUnknown
	}
	var out []string
	for cur := sub; len(out) < maxFakeChain; {
		m, ok := f.manager[cur]
		if !ok {
			break
		}
		out = append(out, m)
		cur = m
	}
	return out, nil
}

// Reports is everybody below sub, all levels, sorted, each once (a loop does not repeat anybody).
func (f *Fake) Reports(ctx context.Context, sub string) ([]string, error) {
	defer f.answered("reports")
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter(ctx); err != nil {
		return nil, err
	}
	if _, ok := f.people[sub]; !ok {
		return nil, ErrUnknown
	}
	below := map[string]bool{}
	for grew := true; grew; {
		grew = false
		for p, m := range f.manager {
			if (m == sub || below[m]) && !below[p] && p != sub {
				below[p], grew = true, true
			}
		}
	}
	out := make([]string, 0, len(below))
	for p := range below {
		out = append(out, p)
	}
	sort.Strings(out)
	return out, nil
}

// Administrators is the list as it was set (it may be empty: the core refuses that).
func (f *Fake) Administrators(ctx context.Context) ([]string, error) {
	defer f.answered("administrators")
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.enter(ctx); err != nil {
		return nil, err
	}
	return append([]string(nil), f.admins...), nil
}
