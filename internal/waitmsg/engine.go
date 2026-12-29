package waitmsg

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/nevzatcirak/cirak/internal/owner"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// The limits of ADR-043 section 4 and 5: one waiting message per session, five per project, the text at most 8 KiB, six messages per session and twenty per project in an hour, a life of
// thirty minutes by default and four hours at most.
const (
	MaxBytes          = 8 << 10
	DefaultTTL        = 30 * time.Minute
	MinTTL            = 5 * time.Minute
	MaxTTL            = 4 * time.Hour
	PerProjectWaiting = 5
	PerSessionHour    = 6
	PerProjectHour    = 20
)

// The closed words of ADR-043 section 6 (none of them from a harness's text).
const (
	CodeWaitingExists = "message_waiting_exists"
	CodeKeyConflict   = "message_key_conflict"
	CodeTooLong       = "message_too_long"
	CodeText          = "message_text"
	CodeLimit         = "message_limit"
	CodeNotFound      = "message_not_found"
	CodeNotHeld       = "message_not_held"
	CodeTakenBack     = "message_taken_back"
	CodeExpired       = "message_expired"
	CodeUnavailable   = "message_unavailable"
)

// Error is a refusal with a closed word and a sentence.
type Error struct{ Code, Message string }

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func fail(code, format string, a ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, a...)}
}

// Host is what the engine needs of the Bridge: which execution of a session is running now, how an execution stands, and the ORDINARY prompt (the same admission, the same routing).
type Host interface {
	// Active is the id of the session's running (not ended) execution, or "" when the session is idle.
	Active(ctx context.Context, session string) (string, error)
	// State is the state of an execution: found false when the Bridge does not know it (after a restart); unresolved true when its end is not known.
	State(ctx context.Context, execution string) (state string, unresolved, found bool)
	// Send sends text to the session as an ordinary prompt with the key; on a refusal code is the closed word of the refusal (for example SESSION_BUSY).
	Send(ctx context.Context, session, text, key, from string) (execution string, code string, err error)
}

// Event is one line of the record's own audit: never the text.
type Event struct {
	Name        string // submitted, sent, held, taken_back, expired, replaced, refused
	Project     string
	Session     string
	MessageID   string
	From        string
	Bytes       int
	SHA8        string
	Way         string
	Outcome     string
	ExecutionID string
}

// Config makes an Engine. Dir is the registry directory (`<Dir>/<project>/waiting_messages.json`).
type Config struct {
	Dir   string
	Host  Host
	TTL   time.Duration
	Now   func() time.Time
	NewID func() string
	Audit func(Event)
}

// Engine holds the messages of every project.
type Engine struct {
	cfg  Config
	st   store
	mu   sync.Mutex
	busy map[string]bool // message ids being sent right now
	poke chan struct{}
}

// New makes the engine. A life outside five minutes and four hours is the default (the bound is not the caller's to move).
func New(cfg Config) *Engine {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.NewID == nil {
		cfg.NewID = func() string {
			var b [8]byte
			_, _ = rand.Read(b[:])
			return "msg_" + hex.EncodeToString(b[:])
		}
	}
	if cfg.TTL < MinTTL || cfg.TTL > MaxTTL {
		cfg.TTL = DefaultTTL
	}
	if cfg.Audit == nil {
		cfg.Audit = func(Event) {}
	}
	return &Engine{cfg: cfg, st: store{dir: cfg.Dir}, busy: map[string]bool{}, poke: make(chan struct{}, 1)}
}

// Request is one message to leave for a session.
type Request struct {
	Project, Session, From, Text, Key string
	// Owner is the person the message belongs to (ADR-044 P1), as the record stores it: "" is the fixed owner.
	Owner string
}

// Result says where a message is. State is waiting, held or sent; ExecutionID is set once it is sent.
type Result struct {
	MessageID   string
	State       string
	Behind      string
	ExecutionID string
	From        string
	Since       time.Time
	Expires     time.Time
	Bytes       int
	Replay      bool
}

func sha8(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:8]) }

// validText is printable text with line breaks: no other control character, valid UTF-8, one to MaxBytes bytes.
func validText(t string) *Error {
	if len(t) > MaxBytes {
		return fail(CodeTooLong, "a message is at most %d bytes", MaxBytes)
	}
	if t == "" || !utf8.ValidString(t) || strings.TrimSpace(t) == "" {
		return fail(CodeText, "a message is printable text")
	}
	for _, r := range t {
		// printable, the plain space, and the three line and tab characters: no other space (a line or paragraph separator, a no-break space) and no control
		if r != '\n' && r != '\r' && r != '\t' && r != ' ' && (unicode.IsControl(r) || !unicode.IsPrint(r)) {
			return fail(CodeText, "a message is printable text")
		}
	}
	return nil
}

func (e *Engine) audit(ev Event) { e.cfg.Audit(ev) }

// Submit leaves a message behind the session's running execution. A session that is idle gets it at once as an ordinary prompt.
func (e *Engine) Submit(ctx context.Context, r Request) (Result, error) {
	if err := validText(r.Text); err != nil {
		return Result{}, err
	}
	active, err := e.cfg.Host.Active(ctx, r.Session)
	if err != nil {
		return Result{}, fail(CodeUnavailable, "the Bridge cannot tell whether the agent is working just now: try again in a minute")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	rec, err := e.st.load(r.Project)
	if err != nil {
		return Result{}, fail(CodeUnavailable, "the messages cannot be read just now")
	}
	now := e.cfg.Now()
	e.expireLocked(&rec, r.Project, now)
	text8, key8 := sha8(r.Text), sha8(r.Key)
	// the same key answers the same message; another text under it is a conflict
	for _, m := range rec.Waiting {
		if m.Session == r.Session && m.Key8 == key8 {
			if m.SHA8 != text8 {
				return Result{}, fail(CodeKeyConflict, "this key was used for another text")
			}
			return resultOf(m, true), nil
		}
	}
	for _, d := range rec.Done {
		if d.Session == r.Session && d.Key8 == key8 {
			if d.SHA8 != text8 {
				return Result{}, fail(CodeKeyConflict, "this key was used for another text")
			}
			return Result{MessageID: d.ID, State: d.Outcome, ExecutionID: d.ExecutionID, From: d.From, Since: d.Created, Bytes: d.Bytes, Replay: true}, nil
		}
	}
	var replaced *Message
	for i, m := range rec.Waiting {
		if m.Session != r.Session {
			continue
		}
		if m.From != r.From || m.State != StateWaiting || e.busy[m.ID] {
			return Result{}, fail(CodeWaitingExists, "a message from %s already waits for this agent (since %s): let it go first, or take it back", m.From, m.Created.UTC().Format(time.RFC3339))
		}
		replaced = &rec.Waiting[i]
	}
	if active != "" {
		waiting, perSession, perProject := 0, 0, 0
		for _, m := range rec.Waiting {
			if replaced != nil && m.ID == replaced.ID {
				continue
			}
			waiting++
		}
		hour := now.Add(-time.Hour)
		for _, m := range rec.Waiting {
			if m.Created.After(hour) {
				perProject++
				if m.Session == r.Session {
					perSession++
				}
			}
		}
		for _, d := range rec.Done {
			if d.Created.After(hour) {
				perProject++
				if d.Session == r.Session {
					perSession++
				}
			}
		}
		if waiting >= PerProjectWaiting {
			return Result{}, fail(CodeLimit, "this project already has %d waiting messages", PerProjectWaiting)
		}
		if perSession >= PerSessionHour || perProject >= PerProjectHour {
			return Result{}, fail(CodeLimit, "too many messages in the last hour for this agent or project")
		}
	}
	id := e.cfg.NewID()
	m := Message{ID: id, Session: r.Session, From: r.From, Text: r.Text, Bytes: len(r.Text), SHA8: text8, Key8: key8, Behind: active, State: StateWaiting, Created: now, Expires: now.Add(e.cfg.TTL), Owner: owner.Stored(owner.Read(r.Owner))}
	if active == "" {
		// nothing is running: it is an ordinary prompt now (there is nothing to wait for), under the caller's own key so that a retry is the same prompt
		e.mu.Unlock()
		exec, code, serr := e.cfg.Host.Send(ctx, r.Session, r.Text, r.Key, r.From)
		next := ""
		if serr != nil && code == "SESSION_BUSY" {
			next, _ = e.cfg.Host.Active(ctx, r.Session) // another prompt won the race for the session between the look and the send
		}
		e.mu.Lock()
		if serr != nil && code == "SESSION_BUSY" {
			// a retryable refusal is never recorded under the key (review #2473 P2-1): the message waits behind the execution that won, as `apply` does; with nothing running any more the
			// refusal is the caller's to retry
			if next == "" {
				return Result{}, serr
			}
			var lerr error
			if rec, lerr = e.st.load(r.Project); lerr != nil {
				return Result{}, fail(CodeUnavailable, "the messages cannot be read just now")
			}
			replaced = nil
			for i, o := range rec.Waiting {
				if o.Session != r.Session {
					continue
				}
				if o.From != r.From || o.State != StateWaiting || e.busy[o.ID] {
					return Result{}, fail(CodeWaitingExists, "a message from %s already waits for this agent (since %s): let it go first, or take it back", o.From, o.Created.UTC().Format(time.RFC3339))
				}
				replaced = &rec.Waiting[i]
			}
			m.Behind = next
		} else {
			rec2, lerr := e.st.load(r.Project)
			if lerr != nil {
				rec2 = record{V: fileVersion}
			}
			outcome := "sent"
			if serr != nil {
				outcome = "refused:" + strings.ToLower(code)
			}
			if replaced != nil {
				e.endLocked(&rec2, r.Project, replaced.ID, "replaced", "")
			}
			rec2.Done = append(rec2.Done, Done{ID: id, Session: m.Session, From: m.From, Bytes: m.Bytes, SHA8: m.SHA8, Key8: m.Key8, Created: now, Ended: e.cfg.Now(), Outcome: outcome, ExecutionID: exec, Owner: m.Owner})
			_ = e.st.save(r.Project, rec2)
			e.audit(Event{Name: "sent", Project: r.Project, Session: m.Session, MessageID: id, From: m.From, Bytes: m.Bytes, SHA8: m.SHA8, Way: "after", Outcome: outcome, ExecutionID: exec})
			if serr != nil {
				return Result{}, serr
			}
			return Result{MessageID: id, State: "sent", ExecutionID: exec, From: m.From, Since: now, Bytes: m.Bytes}, nil
		}
	}
	if replaced != nil {
		e.endLocked(&rec, r.Project, replaced.ID, "replaced", "")
	}
	rec.Waiting = append(rec.Waiting, m)
	if err := e.st.save(r.Project, rec); err != nil {
		return Result{}, fail(CodeUnavailable, "the message cannot be kept just now")
	}
	e.audit(Event{Name: "submitted", Project: r.Project, Session: m.Session, MessageID: id, From: m.From, Bytes: m.Bytes, SHA8: m.SHA8, Way: "after", Outcome: StateWaiting})
	select {
	case e.poke <- struct{}{}:
	default:
	}
	return resultOf(m, false), nil
}

func resultOf(m Message, replay bool) Result {
	return Result{MessageID: m.ID, State: m.State, Behind: m.Behind, From: m.From, Since: m.Created, Expires: m.Expires, Bytes: m.Bytes, Replay: replay}
}

// endLocked moves a message from the waiting list to the done list, without its text. The caller holds e.mu and saves.
func (e *Engine) endLocked(rec *record, project, id, outcome, execution string) {
	for i, m := range rec.Waiting {
		if m.ID != id {
			continue
		}
		now := e.cfg.Now()
		rec.Done = append(rec.Done, Done{ID: m.ID, Session: m.Session, From: m.From, Bytes: m.Bytes, SHA8: m.SHA8, Key8: m.Key8, Created: m.Created, Ended: now, Outcome: outcome, ExecutionID: execution, Owner: m.Owner})
		rec.Waiting = append(rec.Waiting[:i:i], rec.Waiting[i+1:]...)
		name := outcome
		if strings.HasPrefix(outcome, "refused:") {
			name = "refused"
		}
		e.audit(Event{Name: name, Project: project, Session: m.Session, MessageID: m.ID, From: m.From, Bytes: m.Bytes, SHA8: m.SHA8, Way: "after", Outcome: outcome, ExecutionID: execution})
		return
	}
}

// expireLocked ends every message of the record whose life is over.
func (e *Engine) expireLocked(rec *record, project string, now time.Time) {
	for {
		found := ""
		for _, m := range rec.Waiting {
			if !m.Expires.After(now) && !e.busy[m.ID] {
				found = m.ID
				break
			}
		}
		if found == "" {
			return
		}
		e.endLocked(rec, project, found, "expired", "")
	}
}

// View is a waiting or held message as Chat and the agent's page see it: never the text.
type View struct {
	Owner     string // the owner of the message ("" is the fixed owner)
	MessageID string
	From      string
	Since     time.Time
	State     string
	Why       string
	Behind    string
	Bytes     int
	Expires   time.Time
}

// Waiting is the session's waiting or held message, if there is one.
func (e *Engine) Waiting(project, session string) (View, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	rec, err := e.st.load(project)
	if err != nil {
		return View{}, false
	}
	now := e.cfg.Now()
	for _, m := range rec.Waiting {
		if m.Session == session && m.Expires.After(now) {
			return View{Owner: owner.Read(m.Owner), MessageID: m.ID, From: m.From, Since: m.Created, State: m.State, Why: m.Why, Behind: m.Behind, Bytes: m.Bytes, Expires: m.Expires}, true
		}
	}
	return View{}, false
}

// Resolve acts on a message: "take_back" for a waiting or held one, "send_now" for a held one only.
func (e *Engine) Resolve(ctx context.Context, project, session, id, action, who string) (Result, error) {
	e.mu.Lock()
	rec, err := e.st.load(project)
	if err != nil {
		e.mu.Unlock()
		return Result{}, fail(CodeUnavailable, "the messages cannot be read just now")
	}
	e.expireLocked(&rec, project, e.cfg.Now())
	_ = e.st.save(project, rec)
	var m *Message
	for i := range rec.Waiting {
		if rec.Waiting[i].ID == id && rec.Waiting[i].Session == session {
			m = &rec.Waiting[i]
		}
	}
	if m == nil {
		e.mu.Unlock()
		for _, d := range rec.Done {
			if d.ID == id && d.Session == session {
				switch {
				case d.Outcome == "taken_back":
					return Result{}, fail(CodeTakenBack, "this message was taken back")
				case d.Outcome == "expired":
					return Result{}, fail(CodeExpired, "this message expired")
				}
				return Result{MessageID: d.ID, State: d.Outcome, ExecutionID: d.ExecutionID, From: d.From, Since: d.Created, Bytes: d.Bytes, Replay: true}, nil
			}
		}
		return Result{}, fail(CodeNotFound, "no such message for this session")
	}
	if e.busy[id] {
		e.mu.Unlock()
		return Result{}, fail(CodeUnavailable, "this message is being sent")
	}
	switch action {
	case "take_back":
		e.endLocked(&rec, project, id, "taken_back", "")
		err := e.st.save(project, rec)
		e.mu.Unlock()
		if err != nil {
			return Result{}, fail(CodeUnavailable, "the message cannot be changed just now")
		}
		return Result{MessageID: id, State: "taken_back", From: who}, nil
	case "send_now":
		if m.State != StateHeld {
			e.mu.Unlock()
			return Result{}, fail(CodeNotHeld, "this message is not held: only a message the execution's end left held can be sent now")
		}
		e.busy[id] = true
		text, from := m.Text, m.From
		e.mu.Unlock()
		exec, code, serr := e.cfg.Host.Send(ctx, session, text, id, from)
		e.mu.Lock()
		defer e.mu.Unlock()
		delete(e.busy, id)
		rec, lerr := e.st.load(project)
		if lerr != nil {
			return Result{}, fail(CodeUnavailable, "the messages cannot be read just now")
		}
		if serr != nil {
			if code == "SESSION_BUSY" || code == "" {
				return Result{}, serr // the message stays held
			}
			e.endLocked(&rec, project, id, "refused:"+strings.ToLower(code), "")
			_ = e.st.save(project, rec)
			return Result{}, serr
		}
		e.endLocked(&rec, project, id, "sent", exec)
		if err := e.st.save(project, rec); err != nil {
			return Result{}, fail(CodeUnavailable, "the message cannot be changed just now")
		}
		return Result{MessageID: id, State: "sent", ExecutionID: exec, From: from}, nil
	}
	e.mu.Unlock()
	return Result{}, fail(CodeNotFound, "unknown action")
}

type decision struct {
	kind   string // none, send, hold, repoint
	why    string
	behind string
}

// Tick looks at every waiting message once: an expired one ends; one whose execution ended `completed` or `failed` is sent as an ordinary prompt; one whose execution was interrupted, whose
// end is not known or that the Bridge does not know any more (a restart) is held. Only a verdict the Bridge SEES sends: not seeing one never does.
func (e *Engine) Tick(ctx context.Context) {
	e.mu.Lock()
	buckets := e.st.buckets()
	e.mu.Unlock()
	for _, b := range buckets {
		e.tickProject(ctx, b)
	}
}

func (e *Engine) tickProject(ctx context.Context, project string) {
	e.mu.Lock()
	rec, err := e.st.load(project)
	if err != nil {
		e.mu.Unlock()
		slog.Warn("waiting messages: a project's file cannot be read", "project", Bucket(project))
		return
	}
	before := len(rec.Waiting)
	e.expireLocked(&rec, project, e.cfg.Now())
	if len(rec.Waiting) != before {
		_ = e.st.save(project, rec)
	}
	snapshot := append([]Message(nil), rec.Waiting...)
	e.mu.Unlock()
	for _, m := range snapshot {
		if m.State != StateWaiting {
			continue
		}
		d := e.decide(ctx, m)
		if d.kind != "none" {
			e.apply(ctx, project, m, d)
		}
	}
}

func (e *Engine) decide(ctx context.Context, m Message) decision {
	state, unresolved, found := e.cfg.Host.State(ctx, m.Behind)
	switch {
	case !found || unresolved || state == "unknown":
		return decision{kind: "hold", why: "unresolved"}
	case state == "interrupted":
		return decision{kind: "hold", why: "interrupted"}
	case state == "completed" || state == "failed":
		return decision{kind: "send"}
	}
	return decision{kind: "none"}
}

func (e *Engine) apply(ctx context.Context, project string, m Message, d decision) {
	e.mu.Lock()
	rec, err := e.st.load(project)
	if err != nil {
		e.mu.Unlock()
		return
	}
	cur := -1
	for i := range rec.Waiting {
		if rec.Waiting[i].ID == m.ID {
			cur = i
		}
	}
	if cur < 0 || rec.Waiting[cur].State != StateWaiting || e.busy[m.ID] {
		e.mu.Unlock()
		return
	}
	switch d.kind {
	case "hold":
		rec.Waiting[cur].State, rec.Waiting[cur].Why = StateHeld, d.why
		_ = e.st.save(project, rec)
		e.audit(Event{Name: "held", Project: project, Session: m.Session, MessageID: m.ID, From: m.From, Bytes: m.Bytes, SHA8: m.SHA8, Way: "after", Outcome: "held:" + d.why})
		e.mu.Unlock()
	case "send":
		e.busy[m.ID] = true
		e.mu.Unlock()
		exec, code, serr := e.cfg.Host.Send(ctx, m.Session, m.Text, m.ID, m.From)
		e.mu.Lock()
		defer e.mu.Unlock()
		delete(e.busy, m.ID)
		rec, lerr := e.st.load(project)
		if lerr != nil {
			return
		}
		switch {
		case serr == nil:
			e.endLocked(&rec, project, m.ID, "sent", exec)
		case code == "SESSION_BUSY":
			// somebody else sent a prompt first: wait behind that execution instead
			if next, aerr := e.cfg.Host.Active(ctx, m.Session); aerr == nil && next != "" {
				for i := range rec.Waiting {
					if rec.Waiting[i].ID == m.ID {
						rec.Waiting[i].Behind = next
					}
				}
			}
		default:
			e.endLocked(&rec, project, m.ID, "refused:"+strings.ToLower(code), "")
		}
		_ = e.st.save(project, rec)
	default:
		e.mu.Unlock()
	}
}

// Run ticks every interval (and at once after a message is left) until ctx ends.
func (e *Engine) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	e.Tick(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-e.poke:
		}
		e.Tick(ctx)
	}
}
