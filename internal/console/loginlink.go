package console

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/console/loginstate"
)

// FIX-2234 (reviews #2237 and #2238, ADR-031 A4 section 3): a link is never a bearer. The login at the provider only makes a PENDING link, bound to the browser and the operator who asked
// for it; the identity is added by that same person's confirming POST (/login/link/confirm), and the audit has the hash of the subject. A login finished in another browser, or by another
// operator, adds nothing. A pending link ends after ten minutes; one operator has at most one.

const (
	tmplLoginConfirm = "/login/link/confirm"
	linkCookie       = "__Host-cirak_link"
	pendingLinkTTL   = 10 * time.Minute
	maxPendingLinks  = 8
)

type pendingLink struct {
	operator string
	bind     [32]byte // the hash of the cookie value of the browser that asked
	ticket   [32]byte // the hash of the link ticket the socket made
	made     time.Time
	started  bool   // the link route spent the ticket in this browser
	sub      string // set by a fresh login that passed; empty before
}

// linkGate is what the link flow asks of the state beyond LoginStateGate (LOGIN-L2b-2): the spending of a link ticket, the check of a subject, the adding of it and the audit line.
type linkGate interface {
	LinkTicket(ticket string) error
	CanLink(sub string) error
	Link(sub string) error
	AuditLink(action, outcome string, err error, operator, subHash string)
}

func (l *oidcLogin) purgePending(now time.Time) {
	for k, p := range l.pend {
		if now.Sub(p.made) > pendingLinkTTL {
			delete(l.pend, k)
		}
	}
}

// newPending makes the pending link of an operator (it replaces theirs) and returns the value of the cookie that binds it to the browser that is told it.
func (l *oidcLogin) newPending(operator, ticket string) (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.purgePending(now)
	if _, has := l.pend[operator]; !has && len(l.pend) >= maxPendingLinks {
		return "", false
	}
	bind := randomText(32)
	l.pend[operator] = &pendingLink{operator: operator, bind: sha256.Sum256([]byte(bind)), ticket: sha256.Sum256([]byte(ticket)), made: now}
	return bind, true
}

// byCookie is the pending link the request's browser holds: exactly one link cookie, matching, not old. The caller holds l.mu.
func (l *oidcLogin) byCookie(r *http.Request) *pendingLink {
	var val string
	n := 0
	for _, c := range r.Cookies() {
		if c.Name == linkCookie {
			val, n = c.Value, n+1
		}
	}
	if n != 1 || len(val) < 32 || len(val) > 128 {
		return nil
	}
	key := sha256.Sum256([]byte(val))
	now := l.now()
	l.purgePending(now)
	for _, p := range l.pend {
		if subtle.ConstantTimeCompare(p.bind[:], key[:]) == 1 {
			return p
		}
	}
	return nil
}

// startLink is the link route's check: the browser holds the cookie of a pending link whose ticket this is, and the ticket was not spent; then the ticket is spent. A URL alone is useless.
// It returns the operator the link belongs to.
func (l *oidcLogin) startLink(r *http.Request, ticket string) (string, bool) {
	lg, ok := l.o.State.(linkGate)
	if !ok {
		return "", false
	}
	h := sha256.Sum256([]byte(ticket))
	l.mu.Lock()
	p := l.byCookie(r)
	if p == nil || p.started || subtle.ConstantTimeCompare(p.ticket[:], h[:]) != 1 {
		l.mu.Unlock()
		return "", false
	}
	p.started = true
	op := p.operator
	l.mu.Unlock()
	if lg.LinkTicket(ticket) != nil {
		l.dropPending(op)
		return "", false
	}
	return op, true
}

func (l *oidcLogin) dropPending(op string) {
	l.mu.Lock()
	delete(l.pend, op)
	l.mu.Unlock()
}

// holdSub keeps the subject of a fresh login that passed in the pending link of the operator the sealed login names, when this browser holds its cookie and the subject could be linked.
func (l *oidcLogin) holdSub(r *http.Request, op, sub string) bool {
	lg, ok := l.o.State.(linkGate)
	if !ok || lg.CanLink(sub) != nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	p := l.byCookie(r)
	if p == nil || p.operator != op || !p.started || p.sub != "" {
		return false
	}
	p.sub = sub
	return true
}

// confirmLink adds the subject of the pending link of operator, when this browser holds its cookie. It returns the closed reason of a refusal.
func (l *oidcLogin) confirmLink(r *http.Request, operator string) string {
	lg, ok := l.o.State.(linkGate)
	if !ok {
		return "link"
	}
	l.mu.Lock()
	p := l.byCookie(r)
	if p == nil || p.operator != operator || p.sub == "" {
		l.mu.Unlock()
		return "no_pending_link"
	}
	sub := p.sub
	delete(l.pend, operator)
	l.mu.Unlock()
	hash := loginstate.SubHash(l.o.Issuer, sub)
	err := lg.Link(sub)
	out := loginstate.OutcomeDone
	if err != nil {
		out = loginstate.OutcomeRefused
	}
	lg.AuditLink(loginstate.ActionLinked, out, err, operator, hash)
	if err != nil {
		return strings.TrimPrefix(err.Error(), "")
	}
	return ""
}

// serveConfirm is the gate's own template: no socket, the same S5 checks as every login write.
func (g *Gate) serveConfirm(w http.ResponseWriter, r *http.Request, a ProjectAudit) {
	reason := "link"
	if g.oidc != nil {
		reason = g.oidc.confirmLink(r, a.Operator)
	}
	setSecurityHeaders(w.Header())
	w.Header().Set("Content-Type", "application/json")
	if reason != "" {
		a.Outcome, a.Reason = "refused", closedWord(reason)
		g.auditProject(a)
		b, _ := json.Marshal(map[string]any{"error_code": "CONFLICT", "reason": a.Reason})
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write(b)
		return
	}
	a.Outcome = "accepted"
	g.auditProject(a)
	clearCookie(w, linkCookie)
	_, _ = w.Write([]byte("{}"))
}

// closedWord keeps a reason that has the closed shape, else a neutral one.
func closedWord(s string) string {
	if closedReason.MatchString(s) {
		return s
	}
	return "link"
}
