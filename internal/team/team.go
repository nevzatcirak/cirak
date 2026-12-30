// Package team is the read-only views of several people (ADR-044 section 8.3, slice P3): the Team of a manager, the People of an administrator and the lines "looked at" that are
// written in the History of the person looked at. It asks the directory (internal/directory) who is whose manager and the table (internal/access) what each relation may do, and
// decides nothing of its own: a cell that says `logged` is a line written first and the data after it, a cell that says `no` is a thing that does not exist for the asker.
//
// Nothing here is switched on: no part of the Bridge builds a Service yet, and the console has no page that calls it (the pages are the next slice).
package team

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/access"
	"github.com/nevzatcirak/cirak/internal/directory"
)

// ErrNotFound is what a person who may not see a thing is told: the same as for a thing that does not exist (no 403 that confirms it).
var ErrNotFound = errors.New("not found")

// ErrNotLogged is a look that was refused because the line that it promises could not be written: nothing is shown without its line.
var ErrNotLogged = errors.New("the line in the owner's history could not be written")

// TitleMax is the longest job title shown (ADR-045: a few plain words, at most 80 signs).
const TitleMax = 80

// Line is one agent of a person as the lists show it: state and job title, nothing of the conversation.
type Line struct {
	Project string
	Agent   string
	State   string // "working" or "idle"
	Title   string
}

// Work is what the views read of a person's work. The Bridge's own sources fill it later; the tests use a fake.
type Work interface {
	// Owners are the people who have work, by their sub.
	Owners(ctx context.Context) ([]string, error)
	// Lines are the agents of one person.
	Lines(ctx context.Context, owner string) ([]Line, error)
	// Conversation is everything the person typed and the agent answered, of one agent.
	Conversation(ctx context.Context, owner, project, agent string) (string, error)
	// Stop stops one agent.
	Stop(ctx context.Context, owner, project, agent string) error
}

// Entry is a line of "looked at" in the History of the owner: who, what, when.
type Entry struct {
	Owner  string // whose history it is written in
	Viewer string
	What   string // a row of the table, in the record's words
	Agent  string
	At     time.Time
}

// Logbook is where the lines are written: the History of the person. Record must have written the line when it returns nil.
type Logbook interface {
	Record(ctx context.Context, e Entry) error
	Entries(ctx context.Context, owner string) ([]Entry, error)
}

// Service is the views.
type Service struct {
	dir  *directory.Resolver
	work Work
	book Logbook
	now  func() time.Time
}

// New makes a Service. now may be nil.
func New(dir *directory.Resolver, work Work, book Logbook, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{dir: dir, work: work, book: book, now: now}
}

// Member is one person of a manager's Team: state and job only, the cells `yes` of the table; what is `logged` is not here.
type Member struct {
	Sub      string
	Name     string
	Lines    []Line
	Openings int // how many times somebody looked at this person's conversation or changes: they see it too
}

// TeamView is the Team page of one manager.
type TeamView struct {
	Members []Member
	// Notice is said at the top when the directory cannot be reached: the manager sees only their own work.
	Notice string
	Own    []Line
}

// NoticeUnreachable is the words of section 3.3.
const NoticeUnreachable = "The directory cannot be reached; you see your own work."

func clip(s string) string {
	if r := []rune(s); len(r) > TitleMax {
		return string(r[:TitleMax])
	}
	return s
}

func cleanLines(in []Line) []Line {
	out := make([]Line, 0, len(in))
	for _, l := range in {
		l.Title = clip(strings.TrimSpace(l.Title))
		out = append(out, l)
	}
	return out
}

// Team is the people below the manager and what the table lets a manager see of them: state, job title and results (`yes`), never the conversation or the changes. The manager's own work
// is always there; an unreachable directory shows nothing of anybody else.
func (s *Service) Team(ctx context.Context, manager string) (TeamView, error) {
	if manager == "" {
		return TeamView{}, ErrNotFound
	}
	own, err := s.work.Lines(ctx, manager)
	if err != nil {
		return TeamView{}, err
	}
	v := TeamView{Own: cleanLines(own)}
	reports, err := s.dir.Reports(ctx, manager)
	if err != nil {
		if errors.Is(err, directory.ErrUnavailable) {
			v.Notice = NoticeUnreachable
			return v, nil
		}
		return v, nil // an unknown person is nobody's manager
	}
	if access.Allow(access.Manager, access.RowSeeState) != access.Yes || access.Allow(access.Manager, access.RowSeeJob) != access.Yes {
		return v, nil // the table says no: nothing is shown
	}
	for _, sub := range reports {
		ls, err := s.work.Lines(ctx, sub)
		if err != nil {
			continue
		}
		name := sub
		if p, err := s.dir.Person(ctx, sub); err == nil && p.Name != "" {
			name = p.Name
		}
		n, _ := s.openings(ctx, sub)
		v.Members = append(v.Members, Member{Sub: sub, Name: name, Lines: cleanLines(ls), Openings: n})
	}
	if !s.dir.Status().Reachable { // a directory that failed while the page was built: the notice and nothing of the others (R2671-D P3-1)
		v.Notice, v.Members = NoticeUnreachable, nil
	}
	return v, nil
}

func (s *Service) openings(ctx context.Context, owner string) (int, error) {
	es, err := s.book.Entries(ctx, owner)
	return len(es), err
}

// relations says what viewer is to a thing of owner, asking the directory once for each: the owner, a manager above them, the administrator.
func (s *Service) relations(ctx context.Context, viewer, owner string) []access.Relation {
	var rels []access.Relation
	if viewer != "" && viewer == owner {
		rels = append(rels, access.Owner)
	}
	if s.dir.IsManagerOf(ctx, viewer, owner) {
		rels = append(rels, access.Manager)
	}
	if s.dir.IsAdministrator(ctx, viewer) {
		rels = append(rels, access.Administrator)
	}
	return rels
}

// verdict is the most permissive cell for the viewer on the row (yes over logged over no), and says whether it is `logged`.
func (s *Service) verdict(ctx context.Context, viewer, owner string, row access.Row) (access.Verdict, bool) {
	best := access.No
	for _, rel := range s.relations(ctx, viewer, owner) {
		switch v := access.Allow(rel, row); {
		case v == access.Yes:
			return access.Yes, true
		case v == access.Logged:
			best = access.Logged
		}
	}
	return best, best != access.No
}

// OpenConversation shows one agent's conversation. The owner reads it. A manager or the administrator may, and the line is written in the owner's history FIRST: if it cannot be
// written, nothing is shown (ErrNotLogged). Anybody else is told it does not exist.
func (s *Service) OpenConversation(ctx context.Context, viewer, owner, project, agent string) (string, error) {
	return s.look(ctx, viewer, owner, project, agent, access.RowSeeConversation, func() (string, error) {
		return s.work.Conversation(ctx, owner, project, agent)
	})
}

func (s *Service) look(ctx context.Context, viewer, owner, project, agent string, row access.Row, read func() (string, error)) (string, error) {
	v, ok := s.verdict(ctx, viewer, owner, row)
	if !ok {
		return "", ErrNotFound
	}
	if v == access.Logged {
		e := Entry{Owner: owner, Viewer: viewer, What: string(row), Agent: agent, At: s.now()}
		if err := s.book.Record(ctx, e); err != nil {
			return "", ErrNotLogged
		}
	}
	return read()
}

// Stop stops an agent: the owner may; the administrator may and it is logged; nobody else. A manager never stops anything of somebody else.
func (s *Service) Stop(ctx context.Context, viewer, owner, project, agent string) error {
	v, ok := s.verdict(ctx, viewer, owner, access.RowActStop)
	if !ok {
		return ErrNotFound
	}
	if v == access.Logged {
		e := Entry{Owner: owner, Viewer: viewer, What: string(access.RowActStop), Agent: agent, At: s.now()}
		if err := s.book.Record(ctx, e); err != nil {
			return ErrNotLogged
		}
	}
	return s.work.Stop(ctx, owner, project, agent)
}

// History is a person's own lines of "looked at", newest first: read by that person only (the strict question: no manager, no administrator).
func (s *Service) History(ctx context.Context, viewer, owner string) ([]Entry, error) {
	if !access.Own(viewer, owner) {
		return nil, ErrNotFound
	}
	es, err := s.book.Entries(ctx, owner)
	if err != nil {
		return nil, err
	}
	out := append([]Entry(nil), es...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out, nil
}

// Person is one row of the People page.
type Person struct {
	Sub      string
	Name     string
	Manager  string   // the nearest manager's name, "" when nobody manages them
	Note     string   // "chain cut at 8 levels", "loop between A and B", "" when none
	Lines    []Line   // every agent: the administrator sees every agent, job, result and number
	Openings int      // the count of openings of their work, on the People page
	Chain    []string // the managers, nearest first
}

// PeopleView is the People page of an administrator.
type PeopleView struct {
	People []Person
	// Notice is said when the directory cannot be reached: the administrator sees only their own work.
	Notice   string
	Warnings []string // the directory's warnings that stand (no administrator named, a loop, a cut)
	Own      []Line
}

// People is the administrator's view. Anybody else is told it does not exist. Unreachable: the administrator's own work and the notice, nothing of others.
func (s *Service) People(ctx context.Context, admin string) (PeopleView, error) {
	if admin == "" {
		return PeopleView{}, ErrNotFound
	}
	if !s.dir.IsAdministrator(ctx, admin) {
		if !s.dir.Status().Reachable { // nobody can be confirmed as administrator while the directory is down: each sees their own work and the notice, nothing of others
			own, _ := s.work.Lines(ctx, admin)
			return PeopleView{Notice: NoticeUnreachable, Own: cleanLines(own)}, nil
		}
		return PeopleView{}, ErrNotFound
	}
	own, _ := s.work.Lines(ctx, admin)
	v := PeopleView{Own: cleanLines(own)}
	subs, err := s.work.Owners(ctx)
	if err != nil {
		return v, err
	}
	sort.Strings(subs)
	for _, sub := range subs {
		p := Person{Sub: sub, Name: sub}
		if who, err := s.dir.Person(ctx, sub); err == nil && who.Name != "" {
			p.Name = who.Name
		}
		if m, err := s.dir.Managers(ctx, sub); err == nil {
			p.Chain = m.Subs
			if len(m.Subs) > 0 {
				p.Manager = s.name(ctx, m.Subs[0])
			}
			switch {
			case m.Looped():
				p.Note = "loop between " + strings.Join(s.names(ctx, m.Loop), " and ")
			case m.Cut:
				p.Note = "chain cut at 8 levels"
			}
		}
		if ls, err := s.work.Lines(ctx, sub); err == nil {
			p.Lines = cleanLines(ls)
		}
		p.Openings, _ = s.openings(ctx, sub)
		v.People = append(v.People, p)
	}
	if !s.dir.Status().Reachable {
		v.Notice, v.People = NoticeUnreachable, nil
	}
	v.Warnings = s.dir.Status().Warnings
	return v, nil
}

func (s *Service) name(ctx context.Context, sub string) string {
	if p, err := s.dir.Person(ctx, sub); err == nil && p.Name != "" {
		return p.Name
	}
	return sub
}

func (s *Service) names(ctx context.Context, subs []string) []string {
	out := make([]string, 0, len(subs))
	for _, x := range subs {
		out = append(out, s.name(ctx, x))
	}
	return out
}
