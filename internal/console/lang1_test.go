package console

import (
	"net/http"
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
