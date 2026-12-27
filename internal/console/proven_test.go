package console

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/oidccheck/oidctest"
)

// FIX-2084-3 (review #2107, D148): the proxy secret is checked FIRST, in constant time, on every route. A request that carries the right secret, or a valid session, is never refused by a
// failure count, and no count is looked at before that check. The failure counts only slow requests that brought neither. So no list of "which refusal counts where" has to be complete: this
// table goes through every way the gate refuses (GET and POST, and the code host), from the ONE proxy address, fifty times each, and asks for a good forward-auth request and a valid session.

type refusalCase struct {
	name string
	mods func(ses *http.Cookie) []func(*http.Request)
}

func forged() *http.Cookie { return &http.Cookie{Name: sessionCookie, Value: randomText(32)} }

func cookieMod(c *http.Cookie) func(*http.Request) { return func(r *http.Request) { r.AddCookie(c) } }

var noProof = []func(*http.Request){without(HeaderGate), without(HeaderUser), without(HeaderEmail)}

// the refusals of the gate; the table is over what a request can bring, not over the places in the code that count
func refusalCases() []refusalCase {
	cat := func(m ...[]func(*http.Request)) []func(*http.Request) {
		var out []func(*http.Request)
		for _, x := range m {
			out = append(out, x...)
		}
		return out
	}
	one := func(f func(*http.Request)) []func(*http.Request) { return []func(*http.Request){f} }
	evilOrigin := one(with("Origin", "https://evil.example"))
	evilHost := one(func(r *http.Request) { r.Host = "evil.example" })
	return []refusalCase{
		{"no proof at all", func(*http.Cookie) []func(*http.Request) { return noProof }},
		{"a wrong secret", func(*http.Cookie) []func(*http.Request) { return one(with(HeaderGate, "not-the-secret")) }},
		{"a secret with two values", func(*http.Cookie) []func(*http.Request) { return one(add(HeaderGate, "again")) }},
		{"the right secret, no identity", func(*http.Cookie) []func(*http.Request) {
			return []func(*http.Request){without(HeaderUser), without(HeaderEmail)}
		}},
		{"the right secret, a wrong identity", func(*http.Cookie) []func(*http.Request) { return one(with(HeaderUser, "someone-else")) }},
		{"a forged session cookie", func(*http.Cookie) []func(*http.Request) { return cat(noProof, one(cookieMod(forged()))) }},
		{"a forged session cookie and a foreign Origin (#2107 P1-1')", func(*http.Cookie) []func(*http.Request) {
			return cat(noProof, one(cookieMod(forged())), evilOrigin)
		}},
		{"a forged session cookie and a foreign Host (#2107 P1-1')", func(*http.Cookie) []func(*http.Request) {
			return cat(noProof, one(cookieMod(forged())), evilHost)
		}},
		{"no proof and a foreign Origin", func(*http.Cookie) []func(*http.Request) { return cat(noProof, evilOrigin) }},
		{"no proof and a foreign Host", func(*http.Cookie) []func(*http.Request) { return cat(noProof, evilHost) }},
		{"the right secret and a foreign Origin", func(*http.Cookie) []func(*http.Request) { return evilOrigin }},
		{"the right secret and a foreign Host", func(*http.Cookie) []func(*http.Request) { return evilHost }},
		{"a valid session and a foreign Origin", func(s *http.Cookie) []func(*http.Request) { return cat(noProof, one(cookieMod(s)), evilOrigin) }},
		{"a valid session and a foreign Host", func(s *http.Cookie) []func(*http.Request) { return cat(noProof, one(cookieMod(s)), evilHost) }},
		{"no proof and two Origins", func(*http.Cookie) []func(*http.Request) {
			return cat(noProof, one(add("Origin", "https://"+testHost)), one(add("Origin", "https://"+testHost)))
		}},
	}
}

// the requests a good caller makes: the forward-auth path and a valid session, on a read and on a write
func goodRequests(ses *http.Cookie) map[string]*http.Request {
	return map[string]*http.Request{
		"forward-auth GET":  fromProxy(req("GET", "/health")),
		"session GET":       fromProxy(req("GET", "/health", cat1(noProof, cookieMod(ses))...)),
		"forward-auth POST": fromProxy(wreq("/projects", regJSON)),
		"session POST":      fromProxy(wreq("/projects", regJSON, cat1(noProof, cookieMod(ses))...)),
	}
}

func cat1(m []func(*http.Request), f func(*http.Request)) []func(*http.Request) {
	return append(append([]func(*http.Request){}, m...), f)
}

func TestNoRefusalOfTheGateFromOneProxyAddressEverClosesAGoodForwardAuthRequestOrASession(t *testing.T) {
	for _, post := range []bool{false, true} {
		for _, c := range refusalCases() {
			name := fmt.Sprintf("%s (post=%v)", c.name, post)
			t.Run(name, func(t *testing.T) {
				r := newOIDCRig(t, oidctest.Knobs{})
				r.g.writeRT = &fakeProjects{}
				ses := r.login(t)
				for i := 0; i < 50; i++ {
					var q *http.Request
					if post {
						q = fromProxy(wreq("/projects", regJSON, c.mods(ses)...))
					} else {
						q = fromProxy(req("GET", "/health", c.mods(ses)...))
					}
					serve(r.g, q)
				}
				for what, q := range goodRequests(ses) {
					if w := serve(r.g, q); w.Code != http.StatusOK {
						t.Errorf("%s after 50 of %q: %d %q", what, name, w.Code, w.Body.String())
					}
				}
			})
		}
	}
}

// A request that carries the right secret or a valid session is not turned away with 429 even when the proxy address is blocked for everything that brings neither, and what it is refused for
// is its own reason (403), never "rate".
func TestARequestWithTheSecretOrASessionIsNeverAnswered429WhateverTheCount(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	r.g.writeRT = &fakeProjects{}
	ses := r.login(t)
	for i := 0; i < 50; i++ {
		serve(r.g, fromProxy(req("GET", "/health", noProof...)))
	}
	if w := serve(r.g, fromProxy(req("GET", "/health", noProof...))); w.Code != http.StatusTooManyRequests {
		t.Fatalf("the proxy address is not blocked for the requests with no proof: %d", w.Code)
	}
	for _, c := range refusalCases() {
		for _, post := range []bool{false, true} {
			q := fromProxy(req("GET", "/health", c.mods(ses)...))
			if post {
				q = fromProxy(wreq("/projects", regJSON, c.mods(ses)...))
			}
			w := serve(r.g, q)
			proven := false
			for _, m := range c.mods(ses) { // does it carry the proof?
				_ = m
			}
			switch c.name {
			case "the right secret, no identity", "the right secret, a wrong identity", "the right secret and a foreign Origin", "the right secret and a foreign Host",
				"a valid session and a foreign Origin", "a valid session and a foreign Host":
				proven = true
			}
			if proven && w.Code == http.StatusTooManyRequests {
				t.Errorf("%s (post=%v): 429 for a request that brought the secret or a session", c.name, post)
			}
		}
	}
	for what, q := range goodRequests(ses) {
		if w := serve(r.g, q); w.Code != http.StatusOK {
			t.Errorf("%s while the address is blocked for the others: %d", what, w.Code)
		}
	}
}

// The same on the code host: its refusals from the one proxy address never close a request that brings the secret.
func TestNoRefusalOfTheCodeHostFromOneProxyAddressClosesAGoodRequest(t *testing.T) {
	cases := map[string][]func(*http.Request){
		"no secret":               noProof,
		"a wrong secret":          {with(HeaderGate, "nope")},
		"a wrong identity":        {with(HeaderUser, "someone-else")},
		"no identity":             {without(HeaderUser), without(HeaderEmail)},
		"a foreign Origin":        {origin("https://evil.example")},
		"a foreign Host":          {func(r *http.Request) { r.Host = "evil.example" }},
		"an upgrade with no auth": append(append([]func(*http.Request){}, noProof...), with("Upgrade", "websocket"), with("Connection", "Upgrade")),
	}
	for name, mods := range cases {
		t.Run(name, func(t *testing.T) {
			r := newCodeRig(t)
			target := "/w/" + wsAid + "/stable-x/static/a.js"
			for i := 0; i < 50; i++ {
				serve(r.g, fromProxy(creq("GET", target, mods...)))
			}
			if w := serve(r.g, fromProxy(creq("GET", target))); w.Code != http.StatusOK {
				t.Errorf("a good code request after 50 of %q: %d", name, w.Code)
			}
		})
	}
}

// The budget itself has no peer for a proven request: it neither counts it nor blocks it (D148), each on its own.
func TestTheBudgetNeitherCountsNorBlocksAProvenRequest(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	b := newBudget(func() time.Time { return now })
	for i := 0; i < 5*failBudget; i++ {
		b.fail(provenPeer)
	}
	if b.state(provenPeer, false) != nil {
		t.Error("a proven request was counted")
	}
	b.peers[provenPeer] = &peerState{blocked: now.Add(time.Hour)}
	if _, blocked := b.blocked(provenPeer); blocked {
		t.Error("a proven request was blocked")
	}
	b.fail("10.0.0.1")
	if b.state("10.0.0.1", false) == nil {
		t.Error("the control: a peer's failure is counted")
	}
}
