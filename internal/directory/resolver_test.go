package directory

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }
func newClock() *clock               { return &clock{t: time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)} }

// org: ceo manages vp manages lead manages dev; admin is alone.
func org() *Fake {
	return NewFake().Add("ceo", "Ceo").Add("vp", "Vp").Add("lead", "Lead").Add("dev", "Dev").Add("admin", "Admin").
		SetManager("vp", "ceo").SetManager("lead", "vp").SetManager("dev", "lead").SetAdministrators("admin")
}

func mk(t *testing.T, f *Fake, c *clock, mod ...func(*Options)) *Resolver {
	t.Helper()
	o := Options{Issuer: "https://idp.example", Now: c.now}
	for _, m := range mod {
		m(&o)
	}
	r, err := New(context.Background(), f, o)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestTheWholeChainSeesNearestFirstAtAnyLevel(t *testing.T) {
	r := mk(t, org(), newClock())
	ctx := context.Background()
	m, err := r.Managers(ctx, "dev")
	if err != nil || !reflect.DeepEqual(m.Subs, []string{"lead", "vp", "ceo"}) || m.Cut || m.Loop != nil {
		t.Fatalf("%+v %v", m, err)
	}
	for _, mgr := range []string{"lead", "vp", "ceo"} {
		if !r.IsManagerOf(ctx, mgr, "dev") {
			t.Errorf("%s is not a manager of dev", mgr)
		}
	}
	for _, c := range [][2]string{{"dev", "lead"}, {"lead", "lead"}, {"admin", "dev"}, {"ceo", "admin"}, {"", "dev"}, {"ceo", ""}, {"ghost", "dev"}} {
		if r.IsManagerOf(ctx, c[0], c[1]) {
			t.Errorf("%q is a manager of %q", c[0], c[1])
		}
	}
	// a person without a manager is seen by themselves and the administrator only
	if m, _ := r.Managers(ctx, "ceo"); len(m.Subs) != 0 {
		t.Errorf("the top: %+v", m)
	}
}

func TestTheChainIsCutAtDepthEightAndTheNinthDoesNotSee(t *testing.T) {
	f := NewFake().SetAdministrators("p0")
	for i := 0; i <= 10; i++ {
		f.Add(fmt.Sprintf("p%d", i), "P")
		if i > 0 {
			f.SetManager(fmt.Sprintf("p%d", i-1), fmt.Sprintf("p%d", i)) // p10 is the top
		}
	}
	r := mk(t, f, newClock())
	ctx := context.Background()
	m, err := r.Managers(ctx, "p0")
	if err != nil || len(m.Subs) != 8 || !m.Cut || m.Subs[7] != "p8" {
		t.Fatalf("%+v %v", m, err)
	}
	if !r.IsManagerOf(ctx, "p8", "p0") || r.IsManagerOf(ctx, "p9", "p0") || r.IsManagerOf(ctx, "p10", "p0") {
		t.Error("the eighth level sees and the ninth does not")
	}
	if st := r.Status(); !contains(st.Warnings, WarnChainCut) {
		t.Errorf("no warning: %+v", st)
	}
	// the depth is a setting
	r2 := mk(t, f, newClock(), func(o *Options) { o.MaxDepth = 10 })
	if !r2.IsManagerOf(ctx, "p10", "p0") {
		t.Error("with depth 10 the tenth sees")
	}
	if _, err := New(ctx, f, Options{MaxDepth: -1}); err == nil {
		t.Error("a negative depth was accepted")
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func TestALoopGivesSightToNobodyThroughIt(t *testing.T) {
	// a manages b manages a; m manages x; x is managed by a (x -> a -> b -> a ...)
	f := NewFake().Add("a", "A").Add("b", "B").Add("m", "M").Add("x", "X").Add("admin", "Ad").SetAdministrators("admin").
		SetManager("a", "b").SetManager("b", "a").SetManager("x", "a").SetManager("a", "b")
	f.SetManager("b", "a")
	r := mk(t, f, newClock())
	ctx := context.Background()
	if r.IsManagerOf(ctx, "a", "b") || r.IsManagerOf(ctx, "b", "a") {
		t.Error("a person of a loop sees the other")
	}
	if r.IsManagerOf(ctx, "a", "x") || r.IsManagerOf(ctx, "b", "x") {
		t.Error("somebody below a loop is seen through it")
	}
	m, _ := r.Managers(ctx, "x")
	if len(m.Subs) != 0 || len(m.Loop) == 0 {
		t.Errorf("x: %+v", m)
	}
	if st := r.Status(); !contains(st.Warnings, WarnLoop) {
		t.Errorf("no loop warning: %+v", st)
	}
	// a manager above the loop's entrance is kept: m -> x2 -> a <-> b: m manages x2 (before the loop)
	f.Add("x2", "X2").SetManager("x2", "m").SetManager("m", "a")
	_ = f
	// chain of x2 is m, a, b, a: m is before the loop
	m2, _ := r.Managers(ctx, "x2")
	if !reflect.DeepEqual(m2.Subs, []string{"m"}) || !reflect.DeepEqual(m2.Loop, []string{"a", "b"}) {
		t.Errorf("x2: %+v", m2)
	}
	if !r.IsManagerOf(ctx, "m", "x2") || r.IsManagerOf(ctx, "a", "x2") {
		t.Error("the manager before the loop lost sight, or one of the loop gained it")
	}
	// a person who is their own manager
	f.Add("self", "S").SetManager("self", "self")
	if m, _ := r.Managers(ctx, "self"); len(m.Subs) != 0 || r.IsManagerOf(ctx, "self", "self") {
		t.Errorf("self: %+v", m)
	}
}

func TestCutChainIsAPureFunctionOfTheChain(t *testing.T) {
	for _, c := range []struct {
		name       string
		sub        string
		raw        []string
		max        int
		subs, loop []string
		cut        bool
	}{
		{"plain", "d", []string{"c", "b", "a"}, 8, []string{"c", "b", "a"}, nil, false},
		{"empty", "d", nil, 8, nil, nil, false},
		{"own place", "a", []string{"b", "a", "b"}, 8, nil, []string{"a", "b"}, false},
		{"repeat", "x", []string{"m", "a", "b", "a"}, 8, []string{"m"}, []string{"a", "b"}, false},
		{"repeat at the start", "x", []string{"a", "b", "a"}, 8, nil, []string{"a", "b"}, false},
		{"cut", "d", []string{"c", "b", "a"}, 2, []string{"c", "b"}, nil, true},
		{"exactly the depth", "d", []string{"c", "b"}, 2, []string{"c", "b"}, nil, false},
		{"cut after a loop's start", "d", []string{"p", "o", "q", "r", "q"}, 1, []string{"p"}, []string{"q", "r"}, true},
	} {
		m := cutChain(c.sub, c.raw, c.max)
		if len(m.Subs) != len(c.subs) || (len(c.subs) > 0 && !reflect.DeepEqual(m.Subs, c.subs)) || len(m.Loop) != len(c.loop) || (len(c.loop) > 0 && !reflect.DeepEqual(m.Loop, c.loop)) || m.Cut != c.cut {
			t.Errorf("%s: %+v, want subs %v loop %v cut %v", c.name, m, c.subs, c.loop, c.cut)
		}
	}
}

func TestACachedAnswerIsServedForLessThanAMinuteAndNeverLonger(t *testing.T) {
	f, c := org(), newClock()
	r := mk(t, f, c)
	ctx := context.Background()
	r.IsManagerOf(ctx, "lead", "dev")
	n := f.Calls()
	c.add(59 * time.Second)
	r.IsManagerOf(ctx, "lead", "dev")
	if f.Calls() != n {
		t.Error("an answer of 59 seconds was read again")
	}
	c.add(time.Second) // exactly 60 s: not accepted
	r.IsManagerOf(ctx, "lead", "dev")
	if f.Calls() == n {
		t.Error("an answer of 60 seconds was served")
	}
	// the manager changes: the old manager loses sight within the minute
	f.SetManager("dev", "vp")
	c.add(61 * time.Second)
	if r.IsManagerOf(ctx, "lead", "dev") || !r.IsManagerOf(ctx, "vp", "dev") {
		t.Error("the change did not reach")
	}
	for _, ttl := range []time.Duration{61 * time.Second, -time.Second, time.Hour} {
		if _, err := New(ctx, f, Options{TTL: ttl}); err == nil {
			t.Errorf("a cache age of %v was accepted", ttl)
		}
	}
	if _, err := New(ctx, f, Options{TTL: 10 * time.Second}); err != nil {
		t.Errorf("a shorter age: %v", err)
	}
}

func TestAnUnreachableDirectoryFailsClosedAndServesNothingItSaidBefore(t *testing.T) {
	f, c := org(), newClock()
	r := mk(t, f, c)
	ctx := context.Background()
	if !r.IsManagerOf(ctx, "vp", "dev") || !r.IsAdministrator(ctx, "admin") {
		t.Fatal("setup")
	}
	f.SetUnavailable(true)
	c.add(61 * time.Second)
	if r.IsManagerOf(ctx, "vp", "dev") || r.IsAdministrator(ctx, "admin") {
		t.Error("a person sees through a directory that cannot be reached")
	}
	if _, err := r.Managers(ctx, "dev"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Managers: %v", err)
	}
	if _, err := r.Administrators(ctx); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Administrators: %v", err)
	}
	if _, err := r.Reports(ctx, "ceo"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Reports: %v", err)
	}
	if r.Status().Reachable {
		t.Error("the status says it is reachable")
	}
	// even within the minute of an answer that was good, once it has failed, nothing is served from it
	f.SetUnavailable(false)
	r.IsManagerOf(ctx, "vp", "dev")
	n := f.Calls()
	f.SetUnavailable(true)
	if _, err := r.Person(ctx, "lead"); err == nil {
		t.Error("an unreachable directory answered for a person it had not been asked about")
	}
	if r.IsManagerOf(ctx, "vp", "dev") {
		t.Error("an answer from before the failure was served")
	}
	_ = n
	// it comes back
	f.SetUnavailable(false)
	if !r.IsManagerOf(ctx, "vp", "dev") || !r.Status().Reachable {
		t.Error("it did not recover")
	}
}

func TestTheDirectoryThatNamesNoAdministratorIsRefusedAtTheStartAndKeptAtTheLast(t *testing.T) {
	ctx := context.Background()
	if _, err := New(ctx, NewFake(), Options{}); !errors.Is(err, ErrNoAdministrator) {
		t.Errorf("start with none: %v", err)
	}
	f := org()
	f.SetUnavailable(true)
	if _, err := New(ctx, f, Options{}); !errors.Is(err, ErrUnavailable) {
		t.Errorf("start unreachable: %v", err)
	}
	f.SetUnavailable(false)
	c := newClock()
	var lines []string
	r := mk(t, f, c, func(o *Options) { o.Warn = func(code, sub, d string) { lines = append(lines, code) } })
	f.SetAdministrators() // the provider's answer names nobody
	c.add(61 * time.Second)
	got, err := r.Administrators(ctx)
	if err != nil || !reflect.DeepEqual(got, []string{"admin"}) {
		t.Fatalf("the last administrator did not stay: %v %v", got, err)
	}
	if !r.IsAdministrator(ctx, "admin") {
		t.Error("the last administrator lost the role")
	}
	if !contains(r.Status().Warnings, WarnNoAdministrator) || len(lines) == 0 || lines[0] != WarnNoAdministrator {
		t.Errorf("no warning: %+v %v", r.Status(), lines)
	}
	// a real change is taken
	f.SetAdministrators("ceo")
	c.add(61 * time.Second)
	if got, _ := r.Administrators(ctx); !reflect.DeepEqual(got, []string{"ceo"}) || r.IsAdministrator(ctx, "admin") {
		t.Errorf("the change was not taken: %v", got)
	}
	// after a failure the previous set is gone: an empty answer then is refused, not served
	f.SetUnavailable(true)
	c.add(61 * time.Second)
	r.Administrators(ctx)
	f.SetUnavailable(false).SetAdministrators()
	if got, err := r.Administrators(ctx); err == nil || len(got) != 0 {
		t.Errorf("after a failure an empty answer was served: %v %v", got, err)
	}
}

func TestAPersonWhoIsGoneStopsEveryViewOfTheirsWithinAMinute(t *testing.T) {
	f, c := org(), newClock()
	r := mk(t, f, c)
	ctx := context.Background()
	if !r.IsManagerOf(ctx, "vp", "dev") {
		t.Fatal("setup")
	}
	if rep, _ := r.Reports(ctx, "vp"); !reflect.DeepEqual(rep, []string{"dev", "lead"}) {
		t.Fatalf("reports: %v", rep)
	}
	f.Deactivate("vp")
	c.add(61 * time.Second)
	if r.IsManagerOf(ctx, "vp", "dev") {
		t.Error("a manager who is gone still sees")
	}
	if rep, err := r.Reports(ctx, "vp"); err != nil || len(rep) != 0 {
		t.Errorf("a manager who is gone has reports: %v %v", rep, err)
	}
	f.Deactivate("admin")
	if r.IsAdministrator(ctx, "admin") {
		c.add(61 * time.Second)
		if r.IsAdministrator(ctx, "admin") {
			t.Error("an administrator who is gone still administers")
		}
	}
	if _, err := r.Person(ctx, "nobody"); !errors.Is(err, ErrUnknown) {
		t.Errorf("an unknown person: %v", err)
	}
	if _, err := r.Managers(ctx, "nobody"); !errors.Is(err, ErrUnknown) {
		t.Errorf("the chain of an unknown person: %v", err)
	}
	if !r.Status().Reachable {
		t.Error("an unknown person made the directory unreachable")
	}
}

func TestReportsKeepOnlyThoseTheManagerMaySeeAfterTheCuts(t *testing.T) {
	f := NewFake().Add("top", "Top").SetAdministrators("top")
	prev := "top"
	for i := 1; i <= 10; i++ {
		s := fmt.Sprintf("l%d", i)
		f.Add(s, s).SetManager(s, prev)
		prev = s
	}
	r := mk(t, f, newClock())
	rep, err := r.Reports(context.Background(), "top")
	if err != nil || len(rep) != 8 {
		t.Fatalf("%v %v", rep, err)
	}
	if contains(rep, "l9") || contains(rep, "l10") || !contains(rep, "l8") {
		t.Errorf("the ninth level is a report: %v", rep)
	}
}

// The rule "nothing outside an adapter": the core and the interface name no provider, and nothing outside this package and cmd imports an adapter's directory.
func TestNoFileOutsideAnAdapterNamesAProviderOrImportsOne(t *testing.T) {
	providers := []string{"keycloak", "shyntr", "okta", "auth0", "azure", "google", "github", "ldap", "scim"}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		b, _ := os.ReadFile(e.Name())
		low := strings.ToLower(string(b))
		for _, p := range providers {
			if strings.Contains(low, p) {
				t.Errorf("%s names %q", e.Name(), p)
			}
		}
	}
	root := filepath.Join("..", "..")
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(p, ".go") {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		if strings.HasPrefix(rel, "internal"+string(filepath.Separator)+"directory"+string(filepath.Separator)) || strings.HasPrefix(rel, "cmd"+string(filepath.Separator)) {
			return nil
		}
		b, _ := os.ReadFile(p)
		if strings.Contains(string(b), `"github.com/nevzatcirak/cirak/internal/directory/`) {
			t.Errorf("%s imports an adapter", rel)
		}
		return nil
	})
}

func TestTheFakeIsADirectory(t *testing.T) {
	var _ Directory = (*Fake)(nil)
	f := org()
	ctx := context.Background()
	if rep, _ := f.Reports(ctx, "ceo"); !reflect.DeepEqual(rep, []string{"dev", "lead", "vp"}) {
		t.Errorf("reports: %v", rep)
	}
	if _, err := f.Chain(ctx, "ghost"); !errors.Is(err, ErrUnknown) {
		t.Errorf("%v", err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := f.Person(cctx, "i", "dev"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("a cancelled context: %v", err)
	}
}

// FIX-2670 (R2670-D P2-1): an answer that was read before a failure is not stored after it, and its age counts from before the request.
func TestAnAnswerReadBeforeAFailureIsNotCachedAfterIt(t *testing.T) {
	ctx := context.Background()
	for _, op := range []string{"person", "chain"} {
		f := org()
		c := newClock()
		r := mk(t, f, c)
		var inFlight bool
		// the read of "vp" finishes; before the core stores it, another call fails (the directory is down), and vp is deactivated at the provider
		f.OnAnswer(func(o string) {
			if o != op || inFlight {
				return
			}
			inFlight = true
			f.OnAnswer(nil)
			f.SetUnavailable(true)
			r.Person(ctx, "ceo") // a failed call: the core drops everything it said before
			f.Deactivate("vp")
		})
		if op == "person" {
			r.Person(ctx, "vp")
		} else {
			r.Managers(ctx, "vp")
		}
		before := f.Calls()
		// the directory is still down: the old call's answer must not be served from the cache
		if op == "person" {
			if p, err := r.Person(ctx, "vp"); err == nil {
				t.Errorf("%s: served %+v with the directory down", op, p)
			}
		} else if m, err := r.Managers(ctx, "vp"); err == nil {
			t.Errorf("%s: served %+v with the directory down", op, m)
		}
		if f.Calls() == before {
			t.Errorf("%s: no call reached the directory: the answer came from the cache", op)
		}
	}
}

func TestTheAgeOfAnAnswerCountsFromBeforeTheRequest(t *testing.T) {
	ctx := context.Background()
	f := org()
	c := newClock()
	r := mk(t, f, c)
	f.OnAnswer(func(op string) {
		if op == "person" {
			f.OnAnswer(nil)
			c.add(50 * time.Second) // a slow answer
		}
	})
	r.Person(ctx, "vp")
	n := f.Calls()
	c.add(11 * time.Second) // 61 s after the request began, 11 after it ended
	r.Person(ctx, "vp")
	if f.Calls() == n {
		t.Error("an answer begun 61 s ago was served from the cache")
	}
}

// FIX-2670 (P3-2): a directory that fails in the middle of Reports is ErrUnavailable, not a shorter list with no error.
func TestReportsSaysUnavailableWhenTheDirectoryFailsInTheMiddle(t *testing.T) {
	ctx := context.Background()
	f := org()
	r := mk(t, f, newClock())
	f.OnAnswer(func(op string) {
		if op == "chain" {
			f.OnAnswer(nil)
			f.SetUnavailable(true)
		}
	})
	got, err := r.Reports(ctx, "ceo")
	if !errors.Is(err, ErrUnavailable) || len(got) != 0 {
		t.Errorf("%v %v", got, err)
	}
	if r.Status().Reachable {
		t.Error("the status still says reachable")
	}
}

// FIX-2670 (D204, DQ-2670-1): the previous administrators are kept for at most an hour while the directory names none; after it, nobody administers until a non-empty answer.
func TestThePreviousAdministratorsAreKeptForAnHourAtMost(t *testing.T) {
	ctx := context.Background()
	f := org()
	c := newClock()
	r := mk(t, f, c)
	f.SetAdministrators()
	for i := 0; i < 59; i++ { // every minute an empty answer: kept
		c.add(61 * time.Second)
		if got, err := r.Administrators(ctx); err != nil || !reflect.DeepEqual(got, []string{"admin"}) {
			t.Fatalf("minute %d: %v %v", i, got, err)
		}
	}
	c.add(2 * time.Minute) // past the hour since the last good answer
	if got, err := r.Administrators(ctx); !errors.Is(err, ErrNoAdministrator) || len(got) != 0 {
		t.Fatalf("after an hour: %v %v", got, err)
	}
	if r.IsAdministrator(ctx, "admin") {
		t.Error("an administrator after the bound")
	}
	f.SetAdministrators("ceo") // a non-empty answer ends it
	c.add(61 * time.Second)
	if got, err := r.Administrators(ctx); err != nil || !reflect.DeepEqual(got, []string{"ceo"}) {
		t.Errorf("recovery: %v %v", got, err)
	}
}

func TestTheBoundOfTheAdministratorsIsExactlyAnHour(t *testing.T) {
	ctx := context.Background()
	for d, wantKept := range map[time.Duration]bool{time.Hour - time.Second: true, time.Hour: false} {
		f := org()
		c := newClock()
		r := mk(t, f, c)
		f.SetAdministrators()
		c.add(d)
		got, err := r.Administrators(ctx)
		if wantKept != (err == nil && len(got) == 1) {
			t.Errorf("%v: kept=%v, got %v %v", d, wantKept, got, err)
		}
	}
}

func TestAnAdministratorsAnswerReadBeforeAFailureIsNotStoredAfterIt(t *testing.T) {
	ctx := context.Background()
	for _, empty := range []bool{false, true} {
		f := org()
		c := newClock()
		r := mk(t, f, c)
		c.add(61 * time.Second)
		if empty {
			f.SetAdministrators()
		} else {
			f.SetAdministrators("ceo")
		}
		f.OnAnswer(func(op string) {
			if op == "administrators" {
				f.OnAnswer(nil)
				f.SetUnavailable(true)
				r.Person(ctx, "ceo") // the failure: everything said before is dropped
			}
		})
		got, err := r.Administrators(ctx)
		if empty && err == nil {
			t.Errorf("empty answer across a failure kept the old set: %v", got)
		}
		n := f.Calls()
		if got, err := r.Administrators(ctx); err == nil {
			t.Errorf("empty=%v: served %v with the directory down", empty, got)
		}
		if f.Calls() == n {
			t.Errorf("empty=%v: came from the cache", empty)
		}
	}
}

func TestTheAgeOfAChainCountsFromBeforeTheRequest(t *testing.T) {
	ctx := context.Background()
	f := org()
	c := newClock()
	r := mk(t, f, c)
	f.OnAnswer(func(op string) {
		if op == "chain" {
			f.OnAnswer(nil)
			c.add(50 * time.Second)
		}
	})
	r.Managers(ctx, "vp")
	n := f.Calls()
	c.add(11 * time.Second)
	r.Managers(ctx, "vp")
	if f.Calls() == n {
		t.Error("a chain begun 61 s ago was served from the cache")
	}
}
