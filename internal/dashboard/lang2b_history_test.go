package dashboard

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// LANG-2b (task #2711, D206, D209): History in both languages. The English page stays byte for byte (the S5 tests); the Turkish page is the same template with the catalogue's words, its
// <main> no longer says lang="en", and the sentences of the list are whole sentences of the catalogue (Turkish puts the verb last), never English pieces glued to Turkish ones.

func histGetLang(t *testing.T, h HistorySource, rows []Session, path, lang string) string {
	t.Helper()
	o := Options{History: h, Now: func() time.Time { return histNow }, AgentWorkspaces: []AgentWorkspace{{Path: "/work/kindi", Label: "kindi", Project: "login-keycloak"}}}
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set(langHeader, lang)
	NewHandlerOptions(&fakeSource{rows: rows}, nil, o).ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("GET %s (%s): %d", path, lang, w.Code)
	}
	return w.Body.String()
}

func TestHistoryInTurkishSaysItsStatesAndItsNotes(t *testing.T) {
	if b := histGetLang(t, nil, histRows, "/history", "tr"); !strings.Contains(b, "Gösterilecek geçmiş yok") || !strings.Contains(b, "Bu Bridge geçmişi saklamıyor") {
		t.Error("the History that is not kept")
	}
	b := histGetLang(t, &fakeHistory{read: HistoryRead{Since: time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)}}, histRows, "/history", "tr")
	for _, w := range []string{"Bu gün hiçbir şey çalışmadı.", "Geçmiş 29 Aralık 2026 tarihinde başladı."} {
		if !strings.Contains(b, w) {
			t.Errorf("the empty Turkish day has not %q", w)
		}
	}
	b = histGetLang(t, &fakeHistory{read: HistoryRead{Since: time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)}}, histRows, "/history?day=2026-12-28", "tr")
	if !strings.Contains(b, "Geçmiş 29 Aralık 2026 tarihinde başladı.") {
		t.Error("the day before the History began, in Turkish")
	}
	if b := histGetLang(t, &fakeHistory{read: HistoryRead{}}, histRows, "/history?day=2020-01-01", "tr"); !strings.Contains(b, "O gün saklanan son 90 günün dışında; bu yüzden bugün gösteriliyor.") {
		t.Error("a day out of reach, in Turkish")
	}
}

// LAYOUT-4: the Turkish History, as drawn: the days are Bugün, Dün and a date; the outcomes are words; "Daha eski" below.
func TestHistoryInTurkishAsDrawn(t *testing.T) {
	b := histGetLang(t, &fakeHistory{read: multiDay()}, histRows, "/history", "tr")
	for _, want := range []string{`<h1 id="h-main">Geçmiş</h1>`, `<h2 class="days-h">Bugün</h2>`, `<h2 class="days-h">Dün</h2>`, `<h2 class="days-h">26 Aralık Cumartesi</h2>`, `<span class="days-out ">bitti</span><span class="days-took">1 sa</span>`,
		`<span class="days-out ob-failed">hata</span><span class="days-took">10 dk</span>`, `>Daha eski</a>`} {
		if !strings.Contains(b, want) {
			t.Errorf("the Turkish History lacks %q", want)
		}
	}
}
