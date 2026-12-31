package dashboard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// LANG-1 (D205, D206): the language of a page is the gate's one word, the menu, the frame and Home read the catalogue, and a page whose own words are not in it yet says so.

func langGet(t *testing.T, path, tag string, headers ...string) (string, http.Header) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if tag != "-" {
		req.Header.Set(langHeader, tag)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	quietHandler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s (%s) = %d", path, tag, w.Code)
	}
	return w.Body.String(), w.Header()
}

func TestHomeAndTheFrameSpeakTurkishWhenTheGateSaysTr(t *testing.T) {
	b, h := langGet(t, "/", "tr", operatorHeader, "ada")
	for _, want := range []string{
		`<html lang="tr">`, `<title>Genel bakış - Cirak</title>`, `<a href="/" aria-current="page">Ana sayfa</a>`, `>Projeler</a>`, `>Geçmiş</a>`, `>Ayarlar</a>`,
		`>İçeriğe geç</a>`, `<nav aria-label="Ana menü">`, `aria-label="Hesabınız, ada"`, `<h1 id="h-main">Sizi bekleyen iş yok</h1>`,
		`class="home-status label">Sunucu sorunsuz, 4 ajan hazır</p>`, `>Chat&#39;ten bir iş başlatın</h2>`, `>Bu cümleyi kopyalayın</button>`, `>Devam etmeye hazır</h2>`, `>En son bitenler</h2>`,
		`<script type="application/json" id="i18n-words">`, `"today":"bugün"`,
	} {
		if !strings.Contains(oldNav(b), want) {
			t.Errorf("the Turkish Home lacks %q", want)
		}
	}
	for _, not := range []string{`>Home</a>`, `Skip to content`, `Nothing waits for you`, `Server fine`, `Ready to go on`, `<html lang="en">`} {
		if strings.Contains(oldNav(b), not) {
			t.Errorf("the Turkish Home still holds the English %q", not)
		}
	}
	if cc := h.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q: no-store stays", cc)
	}
	if v := strings.Join(h.Values("Vary"), ","); !strings.Contains(v, "Accept-Language") || !strings.Contains(v, "Cookie") {
		t.Errorf("Vary = %q: the page depends on the language the gate chose from them", v)
	}
}

func TestEnglishIsTheDefaultAndNothingElseIsALanguage(t *testing.T) {
	want, _ := langGet(t, "/", "en", operatorHeader, "ada")
	if !strings.Contains(want, `<html lang="en">`) || !strings.Contains(oldNav(want), `>Home</a>`) || strings.Contains(want, "i18n-words") {
		t.Error("English Home changed: lang en, English menu, no words block")
	}
	for _, tag := range []string{"-", "", "fr", "TR", "tr-TR", " tr", "tr\x00", "<script>", strings.Repeat("tr", 50)} {
		if got, _ := langGet(t, "/", tag, operatorHeader, "ada"); got != want {
			t.Errorf("the language header %q gave something other than English", tag)
		}
	}
}

func TestEveryPageOfTheFrameIsTurkishAndOnlyTheConvertedOnesClaimItsBody(t *testing.T) {
	// the pages whose own words are still English say so on their <main>; Home does not
	for _, c := range []struct {
		path       string
		bodyIsEN   bool
		wantMenuTR string
	}{
		{"/", false, `>Ana sayfa</a>`}, {"/history", true, `>Geçmiş</a>`}, {"/projects", true, `>Projeler</a>`}, {"/settings", true, `>Ayarlar</a>`}, {"/account", true, `>Ana sayfa</a>`},
		{"/sessions", true, `>Ana sayfa</a>`}, {"/executions", true, `>Ana sayfa</a>`},
	} {
		b, _ := langGet(t, c.path, "tr", operatorHeader, "ada")
		if !strings.Contains(b, `<html lang="tr">`) || !strings.Contains(oldNav(b), c.wantMenuTR) {
			t.Errorf("%s: the frame is not Turkish", c.path)
		}
		hasEN := regexp.MustCompile(`<main id="content"[^>]* lang="en"`).MatchString(b)
		if hasEN != c.bodyIsEN {
			t.Errorf("%s: main says its words are English = %v, want %v", c.path, hasEN, c.bodyIsEN)
		}
		en, _ := langGet(t, c.path, "en", operatorHeader, "ada")
		if strings.Contains(en, `<main id="content" tabindex="-1" class="wrap" lang=`) || regexp.MustCompile(`<main[^>]* lang=`).MatchString(en) {
			t.Errorf("%s: English has a lang on main", c.path)
		}
	}
}

func TestTheNeedsOfAPersonAreSaidInTurkish(t *testing.T) {
	rows := []sessionRow{
		{Href: "/sessions/a", State: "waiting_for_permission", Title: "Fix the build"},
		{Href: "/sessions/b", State: "waiting_for_input", Title: "x", WaitingQuestion: "Which branch?"},
		{Href: "/sessions/c", State: "waiting_for_input", Title: "Quiet one"},
	}
	got, total := homeNeeds(i18n.TR, rows)
	if total != 3 || len(got) != 3 {
		t.Fatalf("needs = %d/%d", len(got), total)
	}
	wants := [][3]string{
		{"Bir oturum bir izin istiyor", "\u201cFix the build\u201d hakkında. Siz yanıtlayana kadar devam etmez.", "Ne istediğine bakın"},
		{"Bir oturum bir soru soruyor", "\u201cx\u201d hakkında. Which branch?", "Yanıtlayın"},
		{"Bir oturum bir soru soruyor", "\u201cQuiet one\u201d hakkında. Yanıtınızı bekliyor.", "Yanıtlayın"},
	}
	for i, w := range wants {
		if got[i].Title != w[0] || got[i].Sub != w[1] || got[i].Link != w[2] {
			t.Errorf("need %d = %q / %q / %q, want %q", i, got[i].Title, got[i].Sub, got[i].Link, w)
		}
	}
	for n, want := range map[int]string{0: "Sizi bekleyen iş yok", 1: "Bir iş sizi bekliyor", 2: "İki iş sizi bekliyor", 3: "Üç iş sizi bekliyor", 9: "Dokuz iş sizi bekliyor", 10: "10 iş sizi bekliyor", 42: "42 iş sizi bekliyor"} {
		if got := homeHeading(i18n.TR, n); got != want {
			t.Errorf("homeHeading(tr, %d) = %q, want %q", n, got, want)
		}
	}
	for n, want := range map[int]string{0: "Nothing waits for you", 1: "One thing waits for you", 9: "Nine things wait for you", 10: "10 things wait for you"} {
		if got := homeHeading(i18n.EN, n); got != want {
			t.Errorf("homeHeading(en, %d) = %q, want %q", n, got, want)
		}
	}
}

func TestDurationsAndStatesAreCatalogueWords(t *testing.T) {
	for _, c := range []struct {
		ms     int64
		en, tr string
	}{{100, "under a second", "bir saniyeden az"}, {8000, "8 s", "8 sn"}, {120000, "2 min", "2 dk"}, {3900000, "1 h 5 min", "1 sa 5 dk"}} {
		if got := durWords(i18n.EN, c.ms); got != c.en {
			t.Errorf("durWords(en, %d) = %q, want %q", c.ms, got, c.en)
		}
		if got := durWords(i18n.TR, c.ms); got != c.tr {
			t.Errorf("durWords(tr, %d) = %q, want %q", c.ms, got, c.tr)
		}
	}
	b, _ := langGet(t, "/", "tr", operatorHeader, "ada")
	if !strings.Contains(b, ">Uyuyor<") || strings.Contains(b, ">Idle<") || strings.Contains(b, ">Asleep<") {
		t.Error("the idle agents' states are not Turkish")
	}
}

var literalHTMLLang = regexp.MustCompile(`<html lang="[a-z]{2}">`)

// fixedEnglishPages is the number of page templates whose main still says its words are English (ContentEN). A page that is converted takes it out of its template and lowers this number; it
// can never rise: a new page is written with the catalogue, or this test fails (LANG-1 item 2).
const fixedEnglishPages = 14 // 11 + the GitHub publishing page (#2743, written on main in English before the catalogue); LANG-2a (#2730) converts it and lowers this. +2: the archived list and page (#2723, PR 1; DESIGN-QUESTION: convert them with the catalogue in a LANG slice)

func TestNoPageHoldsAFixedHTMLLangAndTheFixedEnglishOnlyFalls(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal("no source")
	}
	contentEN, templates := 0, 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, rerr := os.ReadFile(f)
		if rerr != nil {
			t.Fatal(rerr)
		}
		s := string(b)
		if literalHTMLLang.MatchString(s) {
			t.Errorf("%s has a fixed <html lang>: it reads {{.Lang}}", f)
		}
		if strings.Contains(s, "<!doctype html>") {
			templates++
			if !strings.Contains(s, `<html lang="{{.Lang}}">`) {
				t.Errorf("%s is a page without <html lang=\"{{.Lang}}\">", f)
			}
		}
		contentEN += strings.Count(s, "{{with .ContentEN}}")
	}
	if templates < 10 {
		t.Errorf("only %d page templates found: the scan lost them", templates)
	}
	if contentEN != fixedEnglishPages {
		t.Errorf("%d pages still say their words are English, the bound is %d: lower it when a page is converted, never raise it", contentEN, fixedEnglishPages)
	}
}

func TestTheScriptsEnglishWordsAreTheCataloguesEnglish(t *testing.T) {
	js, err := os.ReadFile("assets/dashboard-time.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range scriptWords {
		f, ok := i18n.Raw(i18n.EN, k)
		if !ok {
			t.Fatalf("the script's key %q is not in the catalogue", k)
		}
		if strings.HasPrefix(k, "time.ago.") { // the relative times are written by the core script from one rule: "{0} " + unit + " ago"
			core, _ := os.ReadFile("assets/dashboard.js")
			if f[0] != "{0} "+strings.TrimPrefix(k, "time.ago.")+" ago" || !strings.Contains(string(core), "(W['ago.' + u] || '{0} ' + u + ' ago')") {
				t.Errorf("dashboard.js has not the English words of %q (%q) as its default", k, f[0])
			}
			continue
		}
		if !strings.Contains(string(js), "W."+scriptKey(k)+"||'"+f[0]+"'") && !strings.Contains(string(js), "(W."+scriptKey(k)+"||'"+f[0]+"')") {
			t.Errorf("dashboard-time.js has not the English words of %q (%q) as its default", k, f[0])
		}
	}
	if w := wordsOf(i18n.EN); w != nil {
		t.Errorf("English has a words block: %v", w)
	}
	if w := wordsOf(i18n.TR); len(w) != len(scriptWords) || w["yesterday"] != "dün" {
		t.Errorf("the Turkish words = %v", w)
	}
}

// the time script writes the words of the page's language: "yesterday" and "from .. to .. your time" come from the JSON block of the page, and the locale of the dates is the page's.
func TestTheTimeScriptSpeaksThePagesLanguage(t *testing.T) {
	words := `{"today":"bugün","yesterday":"dün","yourtime":"sizin saatinizle {0} – {1}"}`
	dom := withID(node("main", nil,
		withID(withText(node("time", map[string]string{"datetime": "2026-12-29T08:18:00Z", "data-loc": "dt"}), "x"), "y"),
		withID(withText(node("time", map[string]string{"datetime": "2026-12-30T08:18:00Z", "data-loc": "dt"}), "x"), "t"),
		withID(node("p", map[string]string{"data-utc-day": "2026-12-30T00:00:00Z", "data-date": "2026-12-30"}), "day"),
		withID(withText(node("time", map[string]string{"datetime": "2026-12-20T08:18:00Z", "data-loc": "dt"}), "x"), "o"),
	), "content")
	for _, c := range []struct {
		name         string
		attrs        map[string]string
		words        bool
		y, t, day, o string
	}{
		{"turkish", map[string]string{"lang": "tr"}, true, "dün, 11:18", "bugün, 11:18", "2026-12-30, sizin saatinizle 03:00 – 03:00", "20 Ara, 11:18"},
		{"english", map[string]string{"lang": "en"}, false, "yesterday, 11:18", "today, 11:18", "2026-12-30, from 03:00 to 03:00 your time", "Dec 20, 11:18"},
	} {
		d := dom
		if c.words {
			d = withID(node("body", nil, dom, withID(withText(node("script", map[string]string{"type": "application/json"}), words), "i18n-words")), "root")
		}
		res := runJS(t, map[string]any{"dom": d, "scripts": []string{scriptTime}, "tz": "Europe/Istanbul", "now": "2026-12-30T12:00:00Z", "htmlAttrs": c.attrs, "steps": []any{map[string]any{"read": []string{"y", "t", "day", "o"}}}})
		if got := res.el(t, 0, "y").Text; got != c.y {
			t.Errorf("%s: yesterday = %q, want %q", c.name, got, c.y)
		}
		if got := res.el(t, 0, "t").Text; got != c.t {
			t.Errorf("%s: today = %q, want %q", c.name, got, c.t)
		}
		if got := res.el(t, 0, "day").Text; got != c.day {
			t.Errorf("%s: the day line = %q, want %q", c.name, got, c.day)
		}
		if got := res.el(t, 0, "o").Text; got != c.o {
			t.Errorf("%s: an older day = %q, want %q (the page's locale writes the month)", c.name, got, c.o)
		}
	}
}

// The phone's menu is four equal places at the foot of the screen (dashboard.css, max-content as the least): a longer word does not wrap or cut, it takes the width of the others. The
// words are held to the longest of today (the Turkish "Ana sayfa", 9) plus one, so a longer translation is seen here before a person sees it on a 320 px screen.
func TestTheMenuWordsStayShortInEveryLanguage(t *testing.T) {
	for _, l := range i18n.Languages {
		for _, it := range navPlaces(l, "overview", true, true, true, true) {
			if n := len([]rune(it.Label)); n == 0 || n > 10 {
				t.Errorf("%s: the menu word %q has %d letters: the phone's menu holds 10", l, it.Label, n)
			}
		}
	}
}

func TestTheMachinesPageHasTheTurkishFrameAndClaimsItsBodyIsEnglish(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/machines", nil)
	req.Header.Set(langHeader, "tr")
	w := httptest.NewRecorder()
	NewHandlerOptions(NullSource{}, nil, Options{Machines: machinesFixture()}).ServeHTTP(w, req)
	b := w.Body.String()
	if w.Code != 200 || !strings.Contains(b, `<html lang="tr">`) || !strings.Contains(oldNav(b), `>Ana sayfa</a>`) || !strings.Contains(b, `class="wrap machines" lang="en"`) {
		t.Errorf("Machines (%d): not the Turkish frame with an English body", w.Code)
	}
}

// statusOf is the words of homeStatus (its second answer, the "plain fine" flag, is read by its own test).
func statusOf(d *dash, agents int) string {
	s, _ := d.homeStatus(context.Background(), agents)
	return s
}

// LANG-1b: the relative times of the polling lists ("1 min ago") are written in the page's language, from the page's JSON block; English keeps its words.
func TestTheRelativeTimesOfThePollingListsSpeakThePagesLanguage(t *testing.T) {
	words := `{"ago.s":"{0} sn önce","ago.min":"{0} dk önce","ago.h":"{0} sa önce","ago.d":"{0} g önce"}`
	for _, c := range []struct {
		name string
		with bool
		want string
	}{{"turkish", true, "1 dk önce"}, {"english", false, "1 min ago"}} {
		dom := listDOM()
		kids := append(dom["children"].([]map[string]any), withText(node("time", map[string]string{"datetime": "2026-11-21T17:47:12Z"}), "stale text"))
		if c.with {
			kids = append(kids, withID(withText(node("script", map[string]string{"type": "application/json"}), words), "i18n-words"))
		}
		dom["children"] = kids
		res := runJS(t, map[string]any{"dom": dom, "steps": []any{map[string]any{"advance": 30000}}})
		var got []string
		for _, tm := range res.Times {
			got = append(got, tm.Text)
		}
		if !containsStr(got, c.want) {
			t.Errorf("%s: times %v, want %q among them", c.name, got, c.want)
		}
	}
}

// LANG-1b: the account page has "Language and time": a plain form (no script) of three buttons that posts to the gate's own route; the page's language is the pressed one.
func TestTheAccountPageOffersTheLanguageChoiceAsAPlainForm(t *testing.T) {
	for _, c := range []struct{ lang, h, current, other string }{
		{"tr", ">Dil ve saat</h2>", `name="lang" value="tr" lang="tr" aria-current="true"`, `name="lang" value="en" lang="en">`},
		{"en", ">Language and time</h2>", `name="lang" value="en" lang="en" aria-current="true"`, `name="lang" value="tr" lang="tr">`},
	} {
		b, _ := langGet(t, "/account", c.lang, operatorHeader, "ada")
		for _, want := range []string{c.h, c.current, c.other, `<form method="post" action="/account/language">`, `name="lang" value="auto"`, `<section class="account-lang" aria-labelledby="h-lang" lang="` + c.lang + `">`} {
			if !strings.Contains(b, want) {
				t.Errorf("%s: the account page lacks %q", c.lang, want)
			}
		}
		if strings.Contains(b, "<script") && strings.Contains(b[strings.Index(b, "account-lang"):], "<script") {
			t.Errorf("%s: the language form needs no script", c.lang)
		}
	}
}

// LANG-1c: "N more are ready" (HOME-FIT-2, A's P3-2) is a catalogue text with a count, in both languages, and the page says what the catalogue says.
func TestTheCountOfMoreReadyAgentsIsACatalogueText(t *testing.T) {
	if got := i18n.EN.N("home.ready.more", 2); got != "2 more are ready." {
		t.Errorf("en: %q", got)
	}
	if got := i18n.TR.N("home.ready.more", 2); got != "2 tane daha hazır." {
		t.Errorf("tr: %q", got)
	}
	// RC29-EYES (#2813) item 2: one and many
	for _, c := range []struct {
		l    i18n.Lang
		key  string
		n    int
		want string
	}{
		{i18n.EN, "home.ready.more", 1, "1 more is ready."}, {i18n.EN, "home.ready.more", 0, "0 more are ready."}, {i18n.EN, "home.ready.more", 5, "5 more are ready."},
		{i18n.EN, "home.more", 1, "1 more is not listed."}, {i18n.EN, "home.more", 4, "4 more are not listed."},
		{i18n.TR, "home.ready.more", 1, "1 tane daha hazır."}, {i18n.TR, "home.more", 1, "1 tane daha listelenmedi."}, {i18n.TR, "home.more", 4, "4 tane daha listelenmedi."},
	} {
		if got := c.l.N(c.key, c.n); got != c.want {
			t.Errorf("%s %s %d: %q, want %q", c.l, c.key, c.n, got, c.want)
		}
	}
	if strings.Contains(homeTemplateSource(t), "more are ready") {
		t.Error("the page template holds the English words of the count")
	}
}

func homeTemplateSource(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("shell.go")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
