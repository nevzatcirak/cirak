package dashboard

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// LANG-ONTO-MAIN (task #2936): main's frame (#2915) meets LANG-2a. The publishing page's word for a project with a key of its own comes from the catalogue like the rest of the page, in
// both languages; a page LANG-2a converted does not say lang="en" on its <main> any more.
func TestAProjectsOwnKeyIsSaidInThePagesLanguage(t *testing.T) {
	m := pubKeyModel()
	m.Rows[0].Publish = &ProjectPublish{On: true, OwnKey: true, OwnKeyState: ProjectKeyState{Set: true, Repo: "example/lamp", Expires: "2027-03-28"}}
	for tag, want := range map[string]string{
		"en": `<span class="sub">Own key, works until 28 March 2027</span>`,
		"tr": `<span class="sub">Kendi anahtarı, 28 Mart 2027 tarihine kadar geçerli</span>`,
	} {
		h := NewHandlerOptions(NullSource{}, nil, Options{Projects: fakeProjectPages{m: m}})
		req := httptest.NewRequest(http.MethodGet, "/settings/publishing", nil)
		req.Header.Set(langHeader, tag)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		b := w.Body.String()
		if !strings.Contains(b, want) {
			t.Errorf("%s: the own key is not said as %q", tag, want)
		}
		if tag == "tr" && (strings.Contains(b, "Own key") || strings.Contains(b, `class="wrap" lang="en"`)) {
			t.Errorf("tr: English is left on the converted page")
		}
	}
	for _, c := range []struct {
		k      ProjectKeyState
		remote string
		en, tr string
	}{
		{ProjectKeyState{}, "a/b", "Own key, none yet", "Kendi anahtarı, henüz yok"},
		{ProjectKeyState{Set: true, Unusable: true}, "a/b", "Own key, not usable", "Kendi anahtarı, kullanılamıyor"},
		{ProjectKeyState{Unusable: true}, "a/b", "Own key, not usable", "Kendi anahtarı, kullanılamıyor"},                                                                    // a file that is there but not as the Bridge writes it
		{ProjectKeyState{Set: true, Repo: "A/B", Expires: "2027-03-28"}, "a/b", "Own key, works until 28 March 2027", "Kendi anahtarı, 28 Mart 2027 tarihine kadar geçerli"}, // the repository's case does not matter
		{ProjectKeyState{Set: true, Repo: "a/b", Expires: "2026-12-01", Expired: true}, "a/b", "Own key, expired", "Kendi anahtarı, süresi doldu"},
		{ProjectKeyState{Set: true, Repo: "a/b", Expires: "2027-03-28"}, "a/other", "Own key, for another repository", "Kendi anahtarı, başka bir depo için"},
	} {
		if got := projectKeyShort(i18n.EN, c.k, c.remote); got != c.en {
			t.Errorf("%+v en: %q", c.k, got)
		}
		if got := projectKeyShort(i18n.TR, c.k, c.remote); got != c.tr {
			t.Errorf("%+v tr: %q", c.k, got)
		}
	}
}

// The pages LANG-2a converted stand in main's frame and say no lang="en"; the frame's menu speaks the page's language.
func TestTheConvertedPagesStandInTheFrameInTurkish(t *testing.T) {
	b, _ := langGet(t, "/settings", "tr", operatorHeader, "ada")
	if strings.Contains(b, `class="wrap" lang="en"`) {
		t.Error("/settings: a converted page says lang=en")
	}
	if !strings.Contains(b, `<nav class="snav" aria-label="Ayarlar">`) || strings.Contains(b, `aria-label="Settings"`) {
		t.Errorf("/settings: the frame's menu is not Turkish")
	}
}

// main's additions to the project page (MEMORY-GATE's default of agents at once, PROJECT-REMOVE's link and state) speak the page's language on LANG-2b's converted page.
func TestMainsProjectPageAdditionsSpeakTurkish(t *testing.T) {
	if got := projectStateText(i18n.TR, "removing"); got != "Kaldırılıyor" {
		t.Errorf("removing: %q", got)
	}
	m := projectModel()
	m.Rows[0].Limits[0] = ProjectLimit{Value: 2048, Ceiling: 8192}
	m.Rows[0].Limits[4] = ProjectLimit{Value: 2, Ceiling: 16, MemoryDefault: 2}
	h := NewHandlerOptions(NullSource{}, nil, Options{Projects: fakeProjectPages{m: m}})
	req := httptest.NewRequest(http.MethodGet, "/projects/api", nil)
	req.Header.Set(langHeader, "tr")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	b := w.Body.String()
	for _, want := range []string{"2 GB bellek için varsayılan", `id="pl-runs-hint">Boş: çalışma alanının belleğinin her GB&#39;ı için bir ajan, en çok 4 (2 GB için 2).</p>`} {
		if !strings.Contains(b, want) {
			t.Errorf("the Turkish project page lacks %q", want)
		}
	}
	if strings.Contains(b, "the default for") || strings.Contains(b, "one agent per GB") {
		t.Error("English is left on the Turkish project page")
	}
}
