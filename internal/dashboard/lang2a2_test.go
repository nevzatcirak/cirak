package dashboard

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// LANG-2a-2 (#2757, D232): the GitHub pages (#2743) speak the page's language, from the catalogue, with the words D232 chose.

func ghGet(t *testing.T, f fakeProjectPages, path, lang string) (int, string) {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", path, nil)
	if lang != "" {
		req.Header.Set(langHeader, lang)
	}
	NewHandlerOptions(NullSource{}, nil, Options{Projects: f}).ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

func ghPubModel() ProjectPagesModel {
	m := pubModel()
	m.ReadKey = &ReadKeyPage{Set: true, Expires: "2027-03-28", FormOn: true}
	m.Publish.TokenExpires = "2027-03-28"
	rows := append([]ProjectPageRow(nil), m.Rows...)
	rows[0].PublishOn = true // api is on, with no yes to a public repository: "api needs your yes"
	m.Rows = rows
	return m
}

var ghPaths = []string{"/settings/publishing", "/settings/publishing/key", "/settings/publishing/readkey", "/settings/publishing/on", "/settings/publishing/public"}

func TestTheGitHubPagesSpeakTurkishWithTheWordsOfD232AndSayNoEnglish(t *testing.T) {
	f := fakeProjectPages{m: ghPubModel()}
	var all strings.Builder
	for _, p := range ghPaths {
		code, b := ghGet(t, f, p, "tr")
		if code != 200 {
			t.Fatalf("%s = %d", p, code)
		}
		all.WriteString(b)
		if regexp.MustCompile(`<main[^>]* lang=`).MatchString(b) || strings.Contains(b, `lang="en"`) {
			t.Errorf("%s claims English", p)
		}
		if !strings.Contains(b, `<html lang="tr">`) || !strings.Contains(b, "<title>GitHub - Cirak</title>") {
			t.Errorf("%s: not a Turkish page", p)
		}
		for _, not := range []string{"Agents may", "Add the", "Replace the", "Cancel", "Works until", "Turn on", "Turn off", "Back to GitHub", "New key", "Skip to content", "No project", "your yes", "fine-grained token"} {
			if strings.Contains(b, not) {
				t.Errorf("%s still says %q", p, not)
			}
		}
		for _, old := range []string{"jeton", "Jeton", "Yayın ", "yayın "} { // D232: yayınlama / anahtar, never "yayın" as a noun and never "jeton"
			if strings.Contains(b, old) {
				t.Errorf("%s has the word %q that D232 did not choose", p, old)
			}
		}
	}
	b := all.String()
	for _, want := range []string{
		"<h1 id=\"h-main\">GitHub</h1>", "<h2>Anahtarlar</h2>", "Yayınlama<span class=\"sub\">28 Mart 2027 tarihine kadar geçerli</span>", "Özel projeleri okuma<span class=\"sub\">28 Mart 2027 tarihine kadar geçerli</span>",
		"<h2>Ajanlar yayınlayabilir</h2>", "api için evetiniz gerekiyor", "Herkese açık projeler", "<summary>Ajanlar GitHub&#39;da neler yapabilir</summary>",
		"Yayınlama anahtarını değiştirin", "Özel projeleri okuma anahtarını değiştirin", "Yeni anahtar", "Geçerlilik sonu", "Bu anahtarı kaldır", "GitHub&#39;a dön",
		"Tüm Cirak için aç", "Bu sunucudaki bir program anahtarı okuyabilir", "Herkese açık depolar", "Evet, yine de yayınla", "Cirak onu yalnızca bir proje eklenirken",
		"Chat&#39;in bir ajanın branch&#39;ini", "taslak bir PR açmasını", "<a href=\"/settings\">Ayarlar</a>", "İçeriğe geç",
	} {
		if !strings.Contains(b, want) {
			t.Errorf("the Turkish GitHub pages lack %q", want)
		}
	}
}

func TestTheGitHubPagesKeepTheirEnglishAndTheDateInBothLanguages(t *testing.T) {
	f := fakeProjectPages{m: ghPubModel()}
	_, e := ghGet(t, f, "/settings/publishing", "en")
	for _, want := range []string{"Works until 28 March 2027", "api needs your yes", "<h2>Keys</h2>", "Agents may publish", "What agents can do on GitHub"} {
		if !strings.Contains(e, want) {
			t.Errorf("English lacks %q", want)
		}
	}
	if regexp.MustCompile(`<main[^>]* lang=`).MatchString(e) {
		t.Error("English page claims a language")
	}
	// the day, the month's own name, the year: the same rule as every date of the console
	if got := pubDate(i18n.TR, "2027-12-05"); got != "5 Aralık 2027" {
		t.Errorf("pubDate tr = %q", got)
	}
	if got := pubDate(i18n.EN, "2027-12-05"); got != "5 December 2027" {
		t.Errorf("pubDate en = %q", got)
	}
	if got := pubDate(i18n.TR, "<b>x</b>"); got != "<b>x</b>" {
		t.Errorf("pubDate of a non-date = %q", got)
	}
	// every state of a key, in both languages
	for _, c := range []struct {
		p      PublishPage
		en, tr string
	}{
		{PublishPage{}, "Not set", "Girilmemiş"},
		{PublishPage{TokenSet: true}, "Set, with no end date", "Girilmiş, bitiş tarihi yok"},
		{PublishPage{TokenSet: true, TokenExpires: "2027-03-28", TokenExpired: true}, "Ended on 28 March 2027", "28 Mart 2027 tarihinde sona erdi"},
		{PublishPage{TokenUnusable: true}, "Cannot be used: set it again", "Kullanılamıyor: yeniden girin"},
		{PublishPage{TokenUnusable: true, TokenNotRegular: true}, "Remove it on the host", "Onu ana makinede kaldırın"},
	} {
		p := c.p
		m := projectModel()
		m.Publish = &p
		for lang, want := range map[string]string{"en": c.en, "tr": c.tr} {
			if _, b := ghGet(t, fakeProjectPages{m: m}, "/settings/publishing", lang); !strings.Contains(b, want) {
				t.Errorf("%+v (%s) lacks %q", c.p, lang, want)
			}
		}
	}
}

func TestTheNotesOfTheGitHubPagesAreTurkishToo(t *testing.T) {
	problem := projectModel()
	problem.Publish = &PublishPage{Problem: true}
	readOnly := projectModel()
	readOnly.Publish = nil
	readOnly.ReadKey = &ReadKeyPage{FormOn: true}
	for _, c := range []struct {
		name, path string
		f          fakeProjectPages
		code       int
		want       string
	}{
		{"unread", "/settings/publishing", fakeProjectPages{err: errors.New("down")}, 503, "Şu an okunamadı. Hiçbir şey değiştirilmedi."},
		{"off", "/settings/publishing/key", fakeProjectPages{m: projectModel()}, 200, "Bu Bridge&#39;de yayınlama açık değil."},
		{"problem", "/settings/publishing", fakeProjectPages{m: problem}, 200, "Yayınlama durumu şu an okunamadı. Hiçbir şey değiştirilmedi."},
		{"readkey off", "/settings/publishing/readkey", fakeProjectPages{m: projectModel()}, 200, "Bu Bridge&#39;de yayınlama açık değil."},
		{"the reading key alone", "/settings/publishing", fakeProjectPages{m: readOnly}, 200, "Özel projeleri okuma"},
	} {
		code, b := ghGet(t, c.f, c.path, "tr")
		if code != c.code || !strings.Contains(b, c.want) {
			t.Errorf("%s: %d, lacks %q", c.name, code, c.want)
		}
		if strings.Contains(b, "Nothing was changed") || strings.Contains(b, "not switched on") {
			t.Errorf("%s: English leaked", c.name)
		}
	}
}

// P2-1 of #2734: the types and names in the closed text are placeholders, never part of the translator's sentence.
func TestThePlaceholdersOfTheLongTextAreInNoSentence(t *testing.T) {
	for _, l := range []i18n.Lang{i18n.EN, i18n.TR} {
		f, ok := i18n.Raw(l, "ghp.how")
		if !ok || strings.Contains(f[0], "<type>") || strings.Contains(f[0], "<workspace>") || !strings.Contains(f[0], "{0}") || !strings.Contains(f[0], "{1}") {
			t.Errorf("%s: ghp.how must take its branch names as {0} and {1}: %q", l, f)
		}
		_, b := ghGet(t, fakeProjectPages{m: ghPubModel()}, "/settings/publishing", string(l))
		if !strings.Contains(b, "&lt;type&gt;/cirak-&lt;workspace&gt;") || !strings.Contains(b, "&lt;type&gt;/cirak-&lt;workspace&gt;-&lt;agent&gt;") {
			t.Errorf("%s: the branch names are not in the text", l)
		}
	}
}

func TestThePublishScriptsWordsAreTheCataloguesAndEveryGitHubPageCarriesThem(t *testing.T) {
	js, err := os.ReadFile("assets/dashboard-publish.js")
	if err != nil {
		t.Fatal(err)
	}
	// a sentence the script keeps in English (the project card shares it) is the catalogue's English; a sentence with no English in the script comes from the page alone
	called := map[string]bool{}
	for _, m := range regexp.MustCompile(`\bw\('([a-z_]+)'(?:, '((?:[^'\\]|\\.)*)')?`).FindAllStringSubmatch(string(js), -1) {
		called[m[1]] = true
		if m[2] != "" {
			en, ok := i18n.Raw(i18n.EN, "ghp.js."+m[1])
			if !ok || strings.ReplaceAll(m[2], `\'`, `'`) != en[0] {
				t.Errorf("ghp.js.%s: the script says %q, the catalogue %q", m[1], m[2], en)
			}
		}
	}
	for _, m := range regexp.MustCompile(`\n    ([a-z_]+): '((?:[^'\\]|\\.)*)',?`).FindAllStringSubmatch(string(js), -1) { // the WHY table
		called[m[1]] = true
		if m[2] != "" {
			en, ok := i18n.Raw(i18n.EN, "ghp.js."+m[1])
			if !ok || strings.ReplaceAll(m[2], `\'`, `'`) != en[0] {
				t.Errorf("ghp.js.%s: the script says %q, the catalogue %q", m[1], m[2], en)
			}
		}
	}
	var want, got []string
	for _, k := range pubScriptWords {
		want = append(want, strings.TrimPrefix(k, "ghp.js."))
		for _, l := range []i18n.Lang{i18n.EN, i18n.TR} {
			if f, ok := i18n.Raw(l, k); !ok || f[0] == "" {
				t.Errorf("%s has no %s", k, l)
			}
		}
	}
	for k := range called {
		got = append(got, k)
	}
	sort.Strings(want)
	sort.Strings(got)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("the script uses %v, the page carries %v", got, want)
	}
	for _, c := range []struct{ lang, a, b string }{
		{"tr", `"keysaved":"Anahtar kaydedildi. Bir daha gösterilmez."`, `"mayon":"Ajanlar {0} projesini yayınlayabilir."`},
		{"en", `"keysaved":"The key is saved. It is not shown again."`, `"mayon":"Agents may publish {0}."`},
	} {
		for _, p := range ghPaths {
			_, b := ghGet(t, fakeProjectPages{m: ghPubModel()}, p, c.lang)
			i := strings.Index(b, `<script type="application/json" id="pub-words">`)
			if i < 0 || !strings.Contains(b[i:], c.a) || !strings.Contains(b[i:], c.b) {
				t.Errorf("%s (%s): the page does not carry the script's words", p, c.lang)
			}
		}
	}
}

// P3-3 of #2734: a name that is never translated stands in <code> inside the whole sentence.
func TestAConfigKeyAndAClaimStandInCodeOnTheSigninPageInBothLanguages(t *testing.T) {
	for _, c := range []struct{ lang, key, sub string }{
		{"en", "Set <code>console.login_socket</code> to an absolute path", "(its <code>sub</code>: your user"},
		{"tr", "<code>console.login_socket</code> ayarını kendine ait", "(<code>sub</code>: oradaki"},
	} {
		m := LoginPageModel{Mode: "proxy", ReadAs: "proxy", State: "off", SocketOn: false}
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/signin", nil)
		req.Header.Set(langHeader, c.lang)
		NewHandlerOptions(NullSource{}, nil, Options{Signin: fakeSignin{inMenu: true, m: m}}).ServeHTTP(w, req)
		b := w.Body.String()
		if !strings.Contains(b, c.key) {
			t.Errorf("%s: the socket key is not in <code>", c.lang)
		}
		m.SocketOn, m.SettingsOn, m.HasSettings = true, true, true
		w = httptest.NewRecorder()
		NewHandlerOptions(NullSource{}, nil, Options{Signin: fakeSignin{inMenu: true, m: m}}).ServeHTTP(w, req)
		if !strings.Contains(w.Body.String(), c.sub) {
			t.Errorf("%s: the sub label is not in <code>", c.lang)
		}
	}
	// the halves are escaped, and the term is the page's own
	ts := langFuncs["tsplit"].(func(i18n.Lang, string) [2]string)
	if got := ts(i18n.EN, "si.nosocket.key"); got[0] != "Set " || !strings.HasPrefix(got[1], " to an absolute path") {
		t.Errorf("tsplit = %q", got)
	}
}

// The script says what the page carries, in the page's language: a saved key, a refusal and the two statements.
func TestThePublishScriptSpeaksTheLanguageOfThePageItIsOn(t *testing.T) {
	tr := func(extra m, els m, acts ...m) pubRun {
		cfg := m{"elements": els, "lang": i18n.TR, "actions": acts}
		for k, v := range extra {
			cfg[k] = v
		}
		return runPubScript(t, cfg)
	}
	r := tr(nil, listEls(false, false, m{"token": goodTok, "expires": "2027-01-31"}), m{"id": "pub-token-form", "event": "submit"})
	if got := r.Text["pub-result"]; got != "Anahtar kaydedildi. Bir daha gösterilmez." {
		t.Errorf("saved: %q", got)
	}
	r = tr(m{"response": m{"status": 422, "body": `{"error_code":"INVALID_INPUT","reason":"classic_token"}`}}, listEls(false, false, m{"token": goodTok, "expires": "2027-01-31"}), m{"id": "pub-token-form", "event": "submit"})
	if got := r.Text["pub-result"]; !strings.HasPrefix(got, "Bu klasik bir anahtar") || !strings.HasSuffix(got, " Hiçbir şey değiştirilmedi.") {
		t.Errorf("refused: %q", got)
	}
	r = tr(m{"response": m{"status": 500, "body": `{}`}}, listEls(false, false, m{"token": goodTok, "expires": "2027-01-31"}), m{"id": "pub-token-form", "event": "submit"})
	if got := r.Text["pub-result"]; got != "Reddedildi (500). Hiçbir şey değiştirilmedi." {
		t.Errorf("a status: %q", got)
	}
	r = tr(nil, listEls(false, false, m{"token": "ghp_short", "expires": "2027-01-31"}), m{"id": "pub-token-form", "event": "submit"})
	if got := r.Text["pub-result"]; got != "Bu ayrıntılı izinli (fine-grained) bir anahtar değil (github_pat_ ile başlamalı). Hiçbir şey değiştirilmedi." || len(r.Calls) != 0 {
		t.Errorf("a bad key: %q", got)
	}
	r = tr(nil, listEls(false, true, m{}), m{"id": "pub-op-form", "event": "submit"})
	if got := r.Text["pub-result"]; got != "Önce iki ifadeyi de işaretleyin. Hiçbir şey değiştirilmedi." || len(r.Calls) != 0 {
		t.Errorf("the statements: %q", got)
	}
	// English with the words of the page is the English it always was
	r = runPubScript(t, m{"elements": listEls(false, false, m{"token": goodTok, "expires": "2027-01-31"}), "actions": []m{{"id": "pub-token-form", "event": "submit"}}})
	if got := r.Text["pub-result"]; got != "The key is saved. It is not shown again." {
		t.Errorf("English saved: %q", got)
	}
}

// D232 on #117: the key a person enters is "anahtar", never "jeton"; publishing is "yayınlama" and never "yayın" alone as the name of the act.
func TestTheTurkishCatalogueHasNoJetonAndNoYayinAsTheNameOfPublishing(t *testing.T) {
	b, err := os.ReadFile("../i18n/locales/tr.json")
	if err != nil {
		t.Fatal(err)
	}
	var cat map[string]any
	if err := json.Unmarshal(b, &cat); err != nil {
		t.Fatal(err)
	}
	for k, v := range cat {
		raw, _ := json.Marshal(v)
		low := strings.ToLower(string(raw))
		if strings.Contains(low, "jeton") || strings.Contains(low, "yayını ") || strings.Contains(low, "yayın ") || strings.Contains(low, `yayın"`) {
			t.Errorf("%s has a word D232 did not choose: %s", k, raw)
		}
	}
	if got, _ := i18n.Raw(i18n.TR, "settings.row.publishing"); got[0] != "GitHub'da yayınlama" {
		t.Errorf("the Settings row: %q", got)
	}
}
