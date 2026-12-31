package claudecode

import (
	"sort"
	"strings"
	"sync"
	"time"
)

// LOGIN-ENDED (#2951): what a run says when the Claude login ended. Only the CLI's own fields count, never a word of an agent:
//
//   - an assistant event whose `error` is "authentication_failed" (the message the CLI writes for a failed API call; the same enum word api_retry carries, see execution.ClaudeRetryCause);
//   - a result with is_error true and an `api_error_status` of 401 (a 403 is a refused permission, not an ended login), or whose `result` text is one of the CLI's sentences for an ended login (loginPhrase).
//
// A system/api_retry with a 401 alone is NOT enough: the CLI retries an expired token itself and refreshes it (ADR-017 section A2.5 lists the silent retries).
// UNVERIFIED on the pinned binary: the shapes above are what the repository's documents and the maintainer's report give; no transcript of a terminal and no credential file was read
// for this (the task forbids it). A shape that differs reads as "not ended": the run is a failed run as before.

// LoginEndedWord is the run's own reason word (the stop_reason of an execution, the refusal of the next start).
const LoginEndedWord = "claude_login_ended"

// loginAssistantError is the `error` word of an assistant event for a login that ended.
const loginAssistantError = "authentication_failed"

// loginPhrases are the CLI's sentences for an ended login, lower case, matched inside a result text that the CLI itself marked is_error.
var loginPhrases = []string{"please run /login", "login expired", "login reached its time limit", "sign in again to continue"}

// maxLoginText bounds what is looked at of a result text.
const maxLoginText = 512

// loginPhrase says s (a result text) holds one of the CLI's sentences for an ended login.
func loginPhrase(s string) bool {
	if len(s) > maxLoginText {
		s = s[:maxLoginText]
	}
	s = strings.ToLower(s)
	for _, p := range loginPhrases {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

// loginResult says an error result is the ended login's.
func loginResult(r *ResultInfo) bool {
	if r == nil {
		return false
	}
	if r.APIErrorStatus != nil && *r.APIErrorStatus == 401 {
		return true
	}
	return r.LoginText
}

// Logins are the closed words of the logins a run can use: the operator's own `claude` login (single_user), the ADR-035 worker's, and the credentials a container workspace is given.
const (
	LoginHost      = "host"
	LoginWorker    = "worker"
	LoginContainer = "container"
)

// LoginEnd is one login that ended and has not been seen to work since.
type LoginEnd struct {
	Login string // one of the closed words above
	At    time.Time
	// Told says the next start was already refused once for this ending (so the one after it tries again: nothing here reads a credential, so a new sign-in is found by trying). The page keeps saying it until a run of the login works.
	Told bool
}

// LoginEnds remembers, for each login and not for each agent, that it ended. In memory only: a restart tries again, which is what a person who signed in meanwhile wants.
// The zero value is not usable; nil is: a nil *LoginEnds remembers nothing.
type LoginEnds struct {
	mu  sync.Mutex
	set map[string]LoginEnd
}

// NewLoginEnds makes an empty record.
func NewLoginEnds() *LoginEnds { return &LoginEnds{set: map[string]LoginEnd{}} }

// Mark records that login ended at t: a new ending, so the next start is refused once for it again.
func (l *LoginEnds) Mark(login string, t time.Time) {
	if l == nil || login == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.set[login] = LoginEnd{Login: login, At: t}
}

// Clear forgets login: a run of it worked.
func (l *LoginEnds) Clear(login string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.set, login)
}

// Refuse is the question of a start: true once for each ending, before a run is spent; the start after it is let through (and ends the login again, or works and clears it).
func (l *LoginEnds) Refuse(login string) bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.set[login]
	if !ok {
		return false
	}
	if e.Told {
		return false // tried again: a run that works clears it, a run that ends the login marks it afresh
	}
	e.Told = true
	l.set[login] = e
	return true
}

// Ended lists the logins that ended, oldest first, for the pages that say it.
func (l *LoginEnds) Ended() []LoginEnd {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]LoginEnd, 0, len(l.set))
	for _, e := range l.set {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].At.Equal(out[j].At) {
			return out[i].At.Before(out[j].At)
		}
		return out[i].Login < out[j].Login
	})
	return out
}
