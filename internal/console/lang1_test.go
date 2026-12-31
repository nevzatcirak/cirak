package console

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// LANG-1: the gate is the only hop that sees the cookie and Accept-Language; it sends the dashboard one closed word, and nothing the browser sent under that name or as the cookie itself.
func TestTheGateSendsTheDashboardTheLanguageAsOneClosedWord(t *testing.T) {
	add := func(k, v string) func(*http.Request) { return func(r *http.Request) { r.Header.Add(k, v) } }
	for _, c := range []struct {
		name string
		opts []func(*http.Request)
		want string
	}{
		{"nothing is English", nil, "en"},
		{"Accept-Language tr", []func(*http.Request){with("Accept-Language", "tr-TR,tr;q=0.9,en;q=0.8")}, "tr"},
		{"Accept-Language english first", []func(*http.Request){with("Accept-Language", "en-US,en;q=0.9,tr;q=0.8")}, "en"},
		{"a cookie beats the header", []func(*http.Request){with("Cookie", LangCookie+"=en"), with("Accept-Language", "tr")}, "en"},
		{"a cookie tr over an english header", []func(*http.Request){with("Cookie", "a=1; "+LangCookie+"=tr; b=2"), with("Accept-Language", "en")}, "tr"},
		{"an unknown cookie falls to the header", []func(*http.Request){with("Cookie", LangCookie+"=xx"), with("Accept-Language", "tr")}, "tr"},
		{"a region tag is not a cookie value", []func(*http.Request){with("Cookie", LangCookie+"=tr-TR")}, "en"},
		{"two language cookies are none", []func(*http.Request){add("Cookie", LangCookie+"=tr"), add("Cookie", LangCookie+"=en"), with("Accept-Language", "en")}, "en"},
		{"two language cookies, header tr, are the header's", []func(*http.Request){add("Cookie", LangCookie+"=en; "+LangCookie+"=en"), with("Accept-Language", "tr")}, "tr"},
		{"two Accept-Language headers are none", []func(*http.Request){add("Accept-Language", "tr"), add("Accept-Language", "tr")}, "en"},
		{"a header a client sends under the gate's name is dropped", []func(*http.Request){with(HeaderLang, "tr")}, "en"},
		{"the same, with the header on Connection", []func(*http.Request){with(HeaderLang, "tr"), with("Connection", HeaderLang)}, "en"},
		{"a hostile Accept-Language is English", []func(*http.Request){with("Accept-Language", "tr\x00;q=1")}, "en"},
	} {
		g, up, _ := newGate(t)
		if w := serve(g, req("GET", "/health", c.opts...)); w.Code != 200 {
			t.Fatalf("%s: status %d", c.name, w.Code)
		}
		got := up.last(t)
		if v := got.Header.Values(HeaderLang); len(v) != 1 || v[0] != c.want {
			t.Errorf("%s: %s = %v, want exactly %q", c.name, HeaderLang, v, c.want)
		}
		for _, h := range []string{"Cookie", "Accept-Language"} {
			if v := got.Header.Values(h); len(v) != 0 {
				t.Errorf("%s: %s reached the dashboard: %v", c.name, h, v)
			}
		}
	}
}

// LANG-1b (D209): the language choice is a plain form POST that sets or clears the cookie. It has the write path's checks, calls no upstream, and sets nothing else.
func langPost(body string, mods ...func(*http.Request)) *http.Request {
	r := req("POST", LangPath, append([]func(*http.Request){
		with("Origin", "https://"+testHost), with("Content-Type", "application/x-www-form-urlencoded"), with("Sec-Fetch-Site", "same-origin"),
	}, mods...)...)
	r.Body = io.NopCloser(strings.NewReader(body))
	r.ContentLength = int64(len(body))
	return r
}

func TestTheLanguageFormSetsAndClearsTheCookie(t *testing.T) {
	for _, c := range []struct {
		body   string
		value  string
		maxAge int
	}{{"lang=tr", "tr", langCookieAge}, {"lang=en", "en", langCookieAge}, {"lang=auto", "", -1}} {
		g, up, _ := newGate(t) // no write surface is configured: the route does not need one
		w := serve(g, langPost(c.body))
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/account" {
			t.Fatalf("%s: %d %q, want 303 to /account", c.body, w.Code, w.Header().Get("Location"))
		}
		cs := w.Result().Cookies()
		if len(cs) != 1 || cs[0].Name != LangCookie || cs[0].Value != c.value || cs[0].MaxAge != c.maxAge || cs[0].Path != "/" || !cs[0].Secure || !cs[0].HttpOnly || cs[0].SameSite != http.SameSiteLaxMode {
			t.Errorf("%s: cookies %+v", c.body, cs)
		}
		if up.count() != 0 {
			t.Errorf("%s: %d upstream call(s): the choice is the gate's own", c.body, up.count())
		}
	}
}

func TestTheLanguageFormRefusesWhatTheWritePathRefuses(t *testing.T) {
	for _, c := range []struct {
		name string
		r    *http.Request
		want int
	}{
		{"a value off the list", langPost("lang=de"), 400},
		{"a region tag", langPost("lang=tr-TR"), 400},
		{"an empty value", langPost("lang="), 400},
		{"two values", langPost("lang=tr&lang=en"), 400},
		{"an extra field", langPost("lang=tr&x=1"), 400},
		{"no field", langPost(""), 400},
		{"a body too long", langPost("lang=tr&" + strings.Repeat("a", 200)), 413},
		{"no Origin", langPost("lang=tr", without("Origin")), 403},
		{"another Origin", langPost("lang=tr", with("Origin", "https://evil.example")), 403},
		{"a cross-site fetch", langPost("lang=tr", with("Sec-Fetch-Site", "cross-site")), 403},
		{"no secret", langPost("lang=tr", without(HeaderGate)), 403},
		{"no identity", langPost("lang=tr", without(HeaderUser)), 403},
		{"a wrong host", langPost("lang=tr", func(r *http.Request) { r.Host = "evil.example" }), 403},
		{"JSON", langPost(`{"lang":"tr"}`, with("Content-Type", "application/json")), 415},
		// LANG-1c (B's P3-1 in #2734): the route is matched on the RAW request line, so a path that only decodes to it, or ends in a bare `?`, is not the route.
		{"an escaped letter in the path", func() *http.Request {
			r := langPost("lang=tr")
			r.RequestURI = "/account/%6Canguage"
			return r
		}(), 400},
		{"a bare question mark", func() *http.Request {
			r := langPost("lang=tr")
			r.RequestURI = LangPath + "?"
			return r
		}(), 400},
		{"a query", func() *http.Request {
			r := langPost("lang=tr")
			r.URL.RawQuery = "a=1"
			r.RequestURI = LangPath + "?a=1"
			return r
		}(), 400},
	} {
		g, up, _ := newGate(t)
		w := serve(g, c.r)
		if w.Code != c.want {
			t.Errorf("%s: status %d, want %d", c.name, w.Code, c.want)
		}
		if len(w.Result().Cookies()) != 0 || up.count() != 0 {
			t.Errorf("%s: a refusal set a cookie or called upstream", c.name)
		}
	}
	g, up, _ := newGate(t)
	if w := serve(g, req("GET", LangPath)); w.Code == http.StatusOK || up.count() != 0 {
		t.Errorf("a GET of the language route answered %d with %d upstream call(s)", w.Code, up.count())
	}
}

// LANG-1c (B's P3-2 in #2734): a body that is not the one field says "form", not "json": the choice is a form, and the journal's word is read by people.
func TestTheLanguageFormNamesItsOwnBodyInARefusal(t *testing.T) {
	for _, body := range []string{"", "lang=tr&x=1", "lang=de"} {
		var got []string
		g, _, _ := newGate(t, func(o *Options) { o.Observe = func(r string) { got = append(got, r) } })
		if w := serve(g, langPost(body)); w.Code != http.StatusBadRequest {
			t.Fatalf("%q: %d", body, w.Code)
		}
		if len(got) != 1 || got[0] != "form" {
			t.Errorf("%q: reasons %v, want [form]", body, got)
		}
	}
}

// D221 (DQ-LANG-4, decided): the language may be changed while the console is read-only and without the action header; the same-origin checks stay. The write surface is OFF here (newGate
// configures none) and the request carries no X-Cirak-Console-Action.
func TestTheLanguageMayChangeInAReadOnlyConsoleWithoutTheActionHeader(t *testing.T) {
	g, up, _ := newGate(t)
	r := langPost("lang=tr")
	if r.Header.Get(HeaderAction) != "" {
		t.Fatal("the helper sends the action header")
	}
	if w := serve(g, r); w.Code != http.StatusSeeOther || up.count() != 0 {
		t.Errorf("a read-only console refused the language: %d, upstream %d", w.Code, up.count())
	}
	// the same-origin check stays: no Origin, no change
	if w := serve(g, langPost("lang=tr", without("Origin"))); w.Code != http.StatusForbidden {
		t.Errorf("no Origin: %d", w.Code)
	}
}
