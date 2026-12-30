package team

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/access"
	"github.com/nevzatcirak/cirak/internal/directory"
)

type fakeWork struct {
	mu      sync.Mutex
	lines   map[string][]Line
	conv    map[string]string
	stopped []string
	stopErr error
}

func (w *fakeWork) Owners(context.Context) ([]string, error) {
	var out []string
	for k := range w.lines {
		out = append(out, k)
	}
	return out, nil
}
func (w *fakeWork) Lines(_ context.Context, o string) ([]Line, error) { return w.lines[o], nil }
func (w *fakeWork) Conversation(_ context.Context, o, p, a string) (string, error) {
	return w.conv[o+"/"+p+"/"+a], nil
}
func (w *fakeWork) Stop(_ context.Context, o, p, a string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stopped = append(w.stopped, o+"/"+p+"/"+a)
	return w.stopErr
}

type memBook struct {
	mu   sync.Mutex
	es   []Entry
	fail bool
}

func (b *memBook) Record(_ context.Context, e Entry) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fail {
		return errors.New("disk full")
	}
	b.es = append(b.es, e)
	return nil
}
func (b *memBook) Entries(_ context.Context, o string) ([]Entry, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []Entry
	for _, e := range b.es {
		if e.Owner == o {
			out = append(out, e)
		}
	}
	return out, nil
}

var t0 = time.Date(2026, 12, 30, 14, 3, 0, 0, time.UTC)

// ceo manages vp manages dev; elif manages nobody and is managed by nobody; admin administers.
type rig struct {
	s    *Service
	f    *directory.Fake
	w    *fakeWork
	b    *memBook
	clk  *time.Time
	tick func(time.Duration)
}

func newRig(t *testing.T) *rig {
	t.Helper()
	f := directory.NewFake().Add("ceo", "Ceo").Add("vp", "Vp").Add("dev", "Dev Demir").Add("elif", "Elif").Add("admin", "Admin").
		SetManager("vp", "ceo").SetManager("dev", "vp").SetAdministrators("admin")
	now := t0
	r, err := directory.New(context.Background(), f, directory.Options{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	w := &fakeWork{lines: map[string][]Line{
		"dev":  {{Project: "login", Agent: "hopper", State: "working", Title: "Fix the sign-in " + strings.Repeat("x", 100)}},
		"vp":   {{Project: "plan", Agent: "ada", State: "idle", Title: "Plan"}},
		"ceo":  {{Project: "c", Agent: "z", State: "idle", Title: "Ceo's"}},
		"elif": {{Project: "e", Agent: "k", State: "working", Title: "Elif's"}},
	}, conv: map[string]string{"dev/login/hopper": "the whole conversation"}}
	b := &memBook{}
	rg := &rig{f: f, w: w, b: b, clk: &now}
	rg.tick = func(d time.Duration) { now = now.Add(d) }
	rg.s = New(r, w, b, func() time.Time { return now })
	return rg
}

func TestAManagerSeesStateAndJobOfThoseBelowThemAndNothingOfOthers(t *testing.T) {
	g := newRig(t)
	ctx := context.Background()
	v, err := g.s.Team(ctx, "ceo")
	if err != nil || len(v.Members) != 2 || v.Members[0].Sub != "dev" || v.Members[1].Sub != "vp" {
		t.Fatalf("%+v %v", v, err)
	}
	if v.Members[0].Name != "Dev Demir" || len(v.Members[0].Lines[0].Title) != TitleMax || v.Members[0].Lines[0].State != "working" {
		t.Errorf("the member: %+v", v.Members[0])
	}
	if len(v.Own) != 1 || v.Own[0].Title != "Ceo's" {
		t.Errorf("own: %+v", v.Own)
	}
	for _, m := range v.Members {
		if m.Sub == "elif" || m.Sub == "admin" {
			t.Errorf("a person nobody manages is on the Team: %s", m.Sub)
		}
	}
	// a person with no reports has an empty Team, and the dev sees nobody
	if v, _ := g.s.Team(ctx, "dev"); len(v.Members) != 0 || len(v.Own) != 1 {
		t.Errorf("dev: %+v", v)
	}
	if _, err := g.s.Team(ctx, ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("no person: %v", err)
	}
	// the Team page carries no conversation: the type has no field for it
	if _, ok := any(Member{}).(interface{ Conversation() string }); ok {
		t.Error("a Member has a conversation")
	}
}

func TestAManagerWhoOpensAConversationIsLoggedFirstAndTheOwnerReadsItFree(t *testing.T) {
	g := newRig(t)
	ctx := context.Background()
	got, err := g.s.OpenConversation(ctx, "ceo", "dev", "login", "hopper")
	if err != nil || got != "the whole conversation" {
		t.Fatalf("%q %v", got, err)
	}
	if len(g.b.es) != 1 || g.b.es[0] != (Entry{Owner: "dev", Viewer: "ceo", What: "see: conversation", Agent: "hopper", At: t0}) {
		t.Fatalf("the line: %+v", g.b.es)
	}
	// the owner reads their own: no line
	if _, err := g.s.OpenConversation(ctx, "dev", "dev", "login", "hopper"); err != nil || len(g.b.es) != 1 {
		t.Errorf("the owner: %v, %d lines", err, len(g.b.es))
	}
	// the administrator: logged too
	if _, err := g.s.OpenConversation(ctx, "admin", "dev", "login", "hopper"); err != nil || len(g.b.es) != 2 || g.b.es[1].Viewer != "admin" {
		t.Errorf("the administrator: %v %+v", err, g.b.es)
	}
	// nobody else: as if it did not exist, and no line
	for _, who := range []string{"elif", "vp2", ""} {
		if _, err := g.s.OpenConversation(ctx, who, "dev", "login", "hopper"); !errors.Is(err, ErrNotFound) {
			t.Errorf("%q: %v", who, err)
		}
	}
	if len(g.b.es) != 2 {
		t.Errorf("a refused look wrote a line: %+v", g.b.es)
	}
	// a manager of somebody else's person (dev's peer elif has none): vp is dev's manager, ceo above: both. elif is not
	// the history of the person shows the lines, newest first, to them only
	g.tick(time.Hour)
	g.s.OpenConversation(ctx, "vp", "dev", "login", "hopper")
	h, err := g.s.History(ctx, "dev", "dev")
	if err != nil || len(h) != 3 || h[0].Viewer != "vp" || h[1].Viewer != "ceo" || h[2].Viewer != "admin" {
		t.Errorf("history: %+v %v", h, err)
	}
	for _, who := range []string{"ceo", "admin", "elif"} {
		if _, err := g.s.History(ctx, who, "dev"); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s reads dev's history: %v", who, err)
		}
	}
	// the Team page counts the openings: "they see it too"
	if v, _ := g.s.Team(ctx, "ceo"); v.Members[0].Openings != 3 {
		t.Errorf("openings: %d", v.Members[0].Openings)
	}
}

func TestNothingIsShownWhenTheLineCannotBeWritten(t *testing.T) {
	g := newRig(t)
	g.b.fail = true
	got, err := g.s.OpenConversation(context.Background(), "ceo", "dev", "login", "hopper")
	if !errors.Is(err, ErrNotLogged) || got != "" {
		t.Errorf("%q %v", got, err)
	}
	// the owner needs no line, so the owner still reads
	if _, err := g.s.OpenConversation(context.Background(), "dev", "dev", "login", "hopper"); err != nil {
		t.Errorf("the owner: %v", err)
	}
	if err := g.s.Stop(context.Background(), "admin", "dev", "login", "hopper"); !errors.Is(err, ErrNotLogged) || len(g.w.stopped) != 0 {
		t.Errorf("the administrator's stop without its line: %v %v", err, g.w.stopped)
	}
}

func TestOnlyTheOwnerAndTheAdministratorStopAnAgentAndAManagerNever(t *testing.T) {
	g := newRig(t)
	ctx := context.Background()
	if err := g.s.Stop(ctx, "ceo", "dev", "login", "hopper"); !errors.Is(err, ErrNotFound) || len(g.w.stopped) != 0 {
		t.Errorf("a manager stopped: %v %v", err, g.w.stopped)
	}
	if err := g.s.Stop(ctx, "elif", "dev", "login", "hopper"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a stranger: %v", err)
	}
	if err := g.s.Stop(ctx, "dev", "dev", "login", "hopper"); err != nil || len(g.b.es) != 0 {
		t.Errorf("the owner: %v %d", err, len(g.b.es))
	}
	if err := g.s.Stop(ctx, "admin", "dev", "login", "hopper"); err != nil || len(g.b.es) != 1 || g.b.es[0].What != "act: stop an agent" {
		t.Errorf("the administrator: %v %+v", err, g.b.es)
	}
	if len(g.w.stopped) != 2 {
		t.Errorf("stopped: %v", g.w.stopped)
	}
}

func TestAnUnreachableDirectoryShowsEachTheirOwnWorkAndTheNotice(t *testing.T) {
	g := newRig(t)
	ctx := context.Background()
	g.f.SetUnavailable(true)
	g.tick(2 * time.Minute)
	v, err := g.s.Team(ctx, "ceo")
	if err != nil || len(v.Members) != 0 || v.Notice != NoticeUnreachable || len(v.Own) != 1 {
		t.Errorf("team: %+v %v", v, err)
	}
	if _, err := g.s.OpenConversation(ctx, "ceo", "dev", "login", "hopper"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a manager reads through a directory that is down: %v", err)
	}
	if _, err := g.s.OpenConversation(ctx, "admin", "dev", "login", "hopper"); !errors.Is(err, ErrNotFound) {
		t.Errorf("the administrator reads through a directory that is down: %v", err)
	}
	// the owner continues
	if _, err := g.s.OpenConversation(ctx, "dev", "dev", "login", "hopper"); err != nil {
		t.Errorf("the owner: %v", err)
	}
	p, err := g.s.People(ctx, "admin")
	if err != nil || len(p.People) != 0 || p.Notice != NoticeUnreachable || len(p.Own) != 0 {
		t.Errorf("people: %+v %v", p, err)
	}
}

func TestThePeoplePageIsTheAdministratorsAndSaysLoopsAndCuts(t *testing.T) {
	g := newRig(t)
	ctx := context.Background()
	if _, err := g.s.People(ctx, "ceo"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a manager sees People: %v", err)
	}
	if _, err := g.s.People(ctx, ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("nobody sees People: %v", err)
	}
	g.s.OpenConversation(ctx, "ceo", "dev", "login", "hopper")
	p, err := g.s.People(ctx, "admin")
	if err != nil || len(p.People) != 4 {
		t.Fatalf("%+v %v", p, err)
	}
	by := map[string]Person{}
	for _, x := range p.People {
		by[x.Sub] = x
	}
	if d := by["dev"]; d.Manager != "Vp" || d.Openings != 1 || len(d.Chain) != 2 || d.Note != "" || len(d.Lines) != 1 {
		t.Errorf("dev: %+v", d)
	}
	if e := by["elif"]; e.Manager != "" || e.Note != "" {
		t.Errorf("elif: %+v", e)
	}
	// a loop
	g.f.Add("a", "Ann").Add("b", "Bo").SetManager("a", "b").SetManager("b", "a")
	g.w.lines["a"], g.w.lines["b"] = []Line{{Title: "A"}}, []Line{{Title: "B"}}
	g.tick(2 * time.Minute)
	p, _ = g.s.People(ctx, "admin")
	for _, x := range p.People {
		if x.Sub == "a" && x.Note != "loop between Ann and Bo" {
			t.Errorf("the loop note: %q", x.Note)
		}
	}
	found := false
	for _, w := range p.Warnings {
		if w == directory.WarnLoop {
			found = true
		}
	}
	if !found {
		t.Errorf("warnings: %v", p.Warnings)
	}
}

func TestACutChainIsSaidOnThePeoplePage(t *testing.T) {
	f := directory.NewFake().SetAdministrators("p0")
	w := &fakeWork{lines: map[string][]Line{"p0": {{Title: "x"}}}, conv: map[string]string{}}
	for i := 0; i < 11; i++ {
		s := string(rune('a' + i))
		f.Add(s, s)
		if i > 0 {
			f.SetManager(string(rune('a'+i-1)), s)
		}
	}
	f.Add("p0", "P0")
	r, _ := directory.New(context.Background(), f, directory.Options{})
	w.lines["a"] = []Line{{Title: "bottom"}}
	p, err := New(r, w, &memBook{}, nil).People(context.Background(), "p0")
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range p.People {
		if x.Sub == "a" && x.Note != "chain cut at 8 levels" {
			t.Errorf("the cut note: %q", x.Note)
		}
	}
}

// The words of the table are the table's: a cell changed in access changes what the views do (here, by reading the cells the views depend on).
func TestTheViewsDependOnTheCellsOfTheRecord(t *testing.T) {
	for _, c := range []struct {
		rel access.Relation
		row access.Row
		v   access.Verdict
	}{
		{access.Manager, access.RowSeeState, access.Yes}, {access.Manager, access.RowSeeJob, access.Yes},
		{access.Manager, access.RowSeeConversation, access.Logged}, {access.Administrator, access.RowSeeConversation, access.Logged},
		{access.Manager, access.RowActStop, access.No}, {access.Administrator, access.RowActStop, access.Logged}, {access.Owner, access.RowActStop, access.Yes},
	} {
		if got := access.Allow(c.rel, c.row); got != c.v {
			t.Errorf("%v %s: %v, want %v", c.rel, c.row, got, c.v)
		}
	}
}

func TestNobodyIsNobodysOwnerAndATitleIsClippedAtEighty(t *testing.T) {
	g := newRig(t)
	ctx := context.Background()
	if _, err := g.s.OpenConversation(ctx, "", "", "p", "a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an empty person opened an empty person's work: %v", err)
	}
	if err := g.s.Stop(ctx, "", "", "p", "a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an empty person stopped: %v", err)
	}
	g.w.lines["dev"] = []Line{{Title: strings.Repeat("é", 80)}, {Title: strings.Repeat("é", 81)}, {Title: "  padded  "}}
	v, _ := g.s.Team(ctx, "ceo")
	var got []Line
	for _, m := range v.Members {
		if m.Sub == "dev" {
			got = m.Lines
		}
	}
	if len(got) != 3 || len([]rune(got[0].Title)) != 80 || len([]rune(got[1].Title)) != 80 || got[2].Title != "padded" {
		t.Errorf("titles: %+v", got)
	}
}

// flaky is a directory that stops answering after n calls: the page that was being built must not be shown as if it were whole.
type flaky struct {
	directory.Directory
	n int
}

func (f *flaky) gate() error {
	if f.n <= 0 {
		return directory.ErrUnavailable
	}
	f.n--
	return nil
}
func (f *flaky) Person(ctx context.Context, i, s string) (directory.Person, error) {
	if err := f.gate(); err != nil {
		return directory.Person{}, err
	}
	return f.Directory.Person(ctx, i, s)
}
func (f *flaky) Chain(ctx context.Context, s string) ([]string, error) {
	if err := f.gate(); err != nil {
		return nil, err
	}
	return f.Directory.Chain(ctx, s)
}

func TestAPeoplePageBuiltWhileTheDirectoryFailsIsTheNoticeAndNothingOfOthers(t *testing.T) {
	g := newRig(t)
	fl := &flaky{Directory: g.f, n: 2}
	r, err := directory.New(context.Background(), fl, directory.Options{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := New(r, g.w, g.b, nil).People(context.Background(), "admin")
	if err != nil || p.Notice != NoticeUnreachable || len(p.People) != 0 {
		t.Errorf("%+v %v", p, err)
	}
}

// FIX-2670 / R2671-D P3-1: a directory that fails while the Team page is being built gives the notice and none of the others, as the People page does.
func TestATeamPageBuiltWhileTheDirectoryFailsIsTheNoticeAndNothingOfOthers(t *testing.T) {
	g := newRig(t)
	reported := false
	g.f.OnAnswer(func(op string) {
		switch {
		case op == "reports":
			reported = true
		case op == "person" && reported: // the first person read after the reports are known (the names of the members)
			g.f.OnAnswer(nil)
			g.f.SetUnavailable(true)
		}
	})
	v, err := g.s.Team(context.Background(), "ceo")
	if err != nil {
		t.Fatal(err)
	}
	if v.Notice != NoticeUnreachable || len(v.Members) != 0 {
		t.Errorf("%+v", v)
	}
	if len(v.Own) != 1 {
		t.Errorf("the manager's own work is still there: %+v", v.Own)
	}
}
