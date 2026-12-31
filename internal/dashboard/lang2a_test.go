package dashboard

import (
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// LANG-2a (#2710): Settings and Health speak the page's language, from the catalogue.

func TestSettingsAndHealthSpeakTurkishAndClaimNoEnglishBody(t *testing.T) {
	b, _ := langGet(t, "/settings", "tr", operatorHeader, "ada")
	for _, want := range []string{`<h1 id="h-main">Ayarlar</h1>`, `<title>Ayarlar - Cirak</title>`, `>Cihazınızı izler</span>`, `>Görünüm</span>`, `>Giriş yapan</span>`, `id="theme-light">Aydınlık</button>`} {
		if !strings.Contains(b, want) {
			t.Errorf("Turkish Settings lacks %q", want)
		}
	}
	for _, not := range []string{`>Appearance<`, `>Follows your device<`, `>Signed in as<`, `>Light</button>`} {
		if strings.Contains(b, not) {
			t.Errorf("Turkish Settings still says %q", not)
		}
	}
	h, _ := langGet(t, "/health", "tr", operatorHeader, "ada")
	for _, want := range []string{`<h1 id="h-main">Sürüm ve sağlık</h1>`, `>Yenile</a>`, `Güncellendi <time`, `0 sn önce`, `<dt>Sürüm</dt>`, `<dt>Derleme</dt>`, `Erişilebilir`, `Claude Code erişilebilirliği`, `<dt>Denetim kaydı</dt>`, `<summary>Bu sayfa neyi gösterir</summary>`} {
		if !strings.Contains(h, want) {
			t.Errorf("Turkish health lacks %q", want)
		}
	}
	if strings.Contains(h, `<dt>Version</dt>`) || strings.Contains(h, ">Reachable<") || strings.Contains(h, `<main id="content" tabindex="-1" class="wrap" lang="en"`) {
		t.Error("Turkish health still has English words or claims an English body")
	}
	// the JSON twin the page polls says the same words as the page
	// the JSON twin the page polls says the same words as the page, and a model kept for one language is never served to the other (one handler, both languages, Turkish first)
	h2 := quietHandler()
	for _, c := range []struct{ lang, want string }{{"tr", `"label":"Sürüm"`}, {"en", `"label":"Version"`}, {"tr", `"label":"Sürüm"`}} {
		req := httptest.NewRequest("GET", "/api/state/health", nil)
		req.Header.Set(langHeader, c.lang)
		req.Header.Set(operatorHeader, "ada")
		w := httptest.NewRecorder()
		h2.ServeHTTP(w, req)
		if !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("the health JSON in %s lacks %s: %.200s", c.lang, c.want, w.Body.String())
		}
	}
}

func TestTheThemeScriptReadsItsWordFromTheButtonNotFromEnglish(t *testing.T) {
	b, err := os.ReadFile("assets/theme.js")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.Contains(s, "getElementById('theme-'+(v||'sys')).textContent") {
		t.Error("the word of the Appearance row is not read from the pressed button")
	}
	for _, en := range []string{"'Follows your device'", "'Light'", "'Dark'"} {
		if strings.Contains(s, en) {
			t.Errorf("theme.js still carries the English word %s", en)
		}
	}
}

func TestTheWordsOfSettingsHelpersAreTurkishToo(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	exp := now.Add(9*24*time.Hour + time.Hour)
	m := ProfilesModel{Profiles: []ProfileRow{{Name: "work", Secrets: []ProfileSecretRow{{Name: "claude_oauth_token", Expires: exp}}}}}
	a := claudeLoginAlert(m, now, i18n.TR)
	if a == nil || a.Title != "Claude girişi 9 gün sonra bitiyor" || a.Text != "8 Ocak tarihinden önce yenileyin, yoksa hiçbir ajan başlayamaz." {
		t.Errorf("Turkish login block = %+v", a)
	}
	if en := claudeLoginAlert(m, now, i18n.EN); en.Text != "Renew it before 8 January, or no agent can start." {
		t.Errorf("English login text = %q", en.Text)
	}
	two := ProfilesModel{Profiles: []ProfileRow{m.Profiles[0], {Name: "ci", Secrets: []ProfileSecretRow{{Name: "claude_oauth_token", Expires: exp.Add(time.Hour)}}}}}
	if a := claudeLoginAlert(two, now, i18n.TR); a.Title != "work için Claude girişi 9 gün sonra bitiyor" {
		t.Errorf("Turkish login block of one of two = %q", a.Title)
	}
	if got := accountHarnesses(ProfilesModel{}, i18n.TR); got != "Henüz yok" {
		t.Errorf("none yet = %q", got)
	}
	if got := publishingOnFor(nil, i18n.TR); got != "Açık, henüz hiçbir proje için değil" {
		t.Errorf("publishing none = %q", got)
	}
	// a health word is a reading in every language: the three that are not leave the row away, in Turkish too
	for _, w := range []string{"Bridge'den veri yok", "Şu an okunamadı", "Henüz okunmadı"} {
		if healthRead(w) {
			t.Errorf("%q is not a reading", w)
		}
	}
	if !healthRead("Her şey yolunda") {
		t.Error("Turkish all-good is a reading")
	}
	for _, c := range []struct {
		left time.Duration
		want string
	}{{30 * time.Minute, "30 dakika kaldı"}, {5 * time.Hour, "5 saat kaldı"}, {72 * time.Hour, "3 gün kaldı"}, {-time.Hour, "Süresi doldu"}} {
		if got := expiryBadgeIn(i18n.TR, now, now.Add(c.left)).Left; got != c.want {
			t.Errorf("token %v = %q, want %q", c.left, got, c.want)
		}
	}
}

func pubGetTR(t *testing.T, m ProjectPagesModel, lang string) string {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/settings/publishing", nil)
	req.Header.Set(langHeader, lang)
	NewHandlerOptions(NullSource{}, nil, Options{Projects: fakeProjectPages{m: m}}).ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("publishing (%s) = %d", lang, w.Code)
	}
	return w.Body.String()
}

func TestSigninSpeaksTurkishAndKeepsTheStatesWords(t *testing.T) {
	get := func(lang string, f func(*LoginPageModel)) string {
		m := LoginPageModel{Mode: "both", ReadAs: "both", State: "on", SignIn: true, Issuer: "login.example.org", SocketOn: true, SettingsOn: true, HasSettings: true, ClientID: "cirak", Linked: []string{"0123456789ab"}, LinkRoom: true}
		if f != nil {
			f(&m)
		}
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/signin", nil)
		req.Header.Set(langHeader, lang)
		NewHandlerOptions(NullSource{}, nil, Options{Signin: fakeSignin{inMenu: true, m: m}}).ServeHTTP(w, req)
		return w.Body.String()
	}
	b := get("tr", nil)
	for _, want := range []string{`<h1 id="h-main">Giriş</h1>`, `<title>Giriş - Cirak</title>`, `<h2>Konsolu şu an kim koruyor</h2>`, `Konsolu proxy&#39;niz ve sağlayıcınızla giriş birlikte koruyor`,
		`<h2>Sağlayıcıyla giriş açık, GitHub yolunun yanında.</h2>`, `Sağlayıcı: <code>login.example.org</code>`, `<legend>Girişi kapatın</legend>`, `>Bağı kaldır</button>`, `<legend>Bağlamayı onaylayın</legend>`, `<summary>Kaydetme nasıl işler</summary>`} {
		if !strings.Contains(b, want) {
			t.Errorf("Turkish sign-in lacks %q", want)
		}
	}
	for _, not := range []string{"Who guards", "Unlink", "Next step", `lang="en"`, "Sign-ins linked"} {
		if strings.Contains(b, not) {
			t.Errorf("Turkish sign-in still says %q", not)
		}
	}
	if p := get("tr", func(m *LoginPageModel) { m.State, m.SignIn = "tested", false; m.TestGood, m.TestAgeSeconds = true, 150 }); !strings.Contains(p, "2 dakika önce") {
		t.Error("the age of the test is not said in Turkish")
	}
	if n := get("tr", func(m *LoginPageModel) { m.SocketOn = false }); !strings.Contains(n, "Düğmeler nasıl açılır") || !strings.Contains(n, "console.login_socket") {
		t.Error("Turkish no-socket card lacks its closed how-to")
	}
	if e := get("en", nil); strings.Contains(e, "Giriş") || regexp.MustCompile(`<main[^>]* lang=`).MatchString(e) {
		t.Error("English sign-in changed")
	}
}

// MERGE-2731 (#2968, E's P3 in #2948): the Server health row of /settings is in the page's language; the same reading in English and in Turkish.
func TestTheServerHealthRowOfSettingsSpeaksThePagesLanguage(t *testing.T) {
	src := &fakeSource{health: Health{Version: "1.2.3", Reach: []Reachability{{Harness: "opencode", State: "reachable"}, {Harness: "claudecode", State: "reachable"}}}}
	for _, c := range []struct{ tag, want, not string }{{"tr", "Her şey yolunda", "All good"}, {"en", "All good", "Her şey yolunda"}} {
		req := httptest.NewRequest(http.MethodGet, "/settings", nil)
		req.Header.Set(langHeader, c.tag)
		w := httptest.NewRecorder()
		NewHandlerOptions(src, nil, Options{}).ServeHTTP(w, req)
		row := between(t, w.Body.String(), `<li id="set-health">`, `</li>`)
		if !strings.Contains(row, c.want) || strings.Contains(row, c.not) {
			t.Errorf("%s: the Server health row is %q", c.tag, row)
		}
	}
}
