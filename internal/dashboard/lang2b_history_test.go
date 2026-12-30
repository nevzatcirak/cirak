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

func TestHistoryInTurkish(t *testing.T) {
	read := histEntries()
	read.Gaps = []HistoryGap{{From: time.Date(2026, 12, 29, 7, 0, 0, 0, time.UTC), To: time.Date(2026, 12, 29, 7, 30, 0, 0, time.UTC), Why: "full"}}
	read.Skipped = 2
	b := histGetLang(t, &fakeHistory{read: read}, histRows, "/history", "tr")
	for _, w := range []string{"<title>Geçmiş - Cirak</title>", `<h1 id="h-main">Salı</h1>`, ">Pazartesi</a>", ">Ajanların yaptığı her şey</a>", "2026-12-29, UTC gününe göre",
		"<summary>Başka bir gün</summary>", `<label for="hday">Gün</label>`, `type="submit">Göster</button>`, `aria-label="Gün, her ajan için bir satır"`, `aria-label="Neler oldu"`,
		"Kindi, login-keycloak içinde başladı: Testing sign-in", "Kindi izin istiyor: Testing sign-in", "Kindi devam etti: Testing sign-in", "Kindi bitirdi: Testing sign-in", "Other job başladı<", "Other job başarısız oldu",
		"UTC 07:00 ile 07:30 arasında kayıtlar eksik: geçmiş doluydu.", "Geçmişin 2 satırı okunamadı.", `aria-label="Kindi, gün boyunca"`} {
		if !strings.Contains(b, w) {
			t.Errorf("the Turkish History has not %q", w)
		}
	}
	main := b[strings.Index(b, "<main"):]
	main = main[:strings.Index(main, ">")]
	if strings.Contains(main, `lang="en"`) {
		t.Errorf("the converted History still says its words are English: %s", main)
	}
	// the closed foot "Everything since the Bridge started" is the old overview, still English (a limitation of LANG-2b): it says so with its own lang="en"
	foot := strings.Index(b, `<details class="rest" id="since" lang="en">`)
	if foot < 0 {
		t.Fatal("the English foot of the Turkish History does not say it is English")
	}
	b = b[:foot]
	for _, en := range []string{"Everything an agent did", "by the UTC day", "Another day", "What happened", " started", " finished", "could not be read", "Entries are missing"} {
		if strings.Contains(b, en) {
			t.Errorf("the Turkish History says %q", en)
		}
	}
}

func TestHistoryInTurkishSaysItsStatesAndItsNotes(t *testing.T) {
	if b := histGetLang(t, nil, histRows, "/history", "tr"); !strings.Contains(b, "Gösterilecek geçmiş yok") || !strings.Contains(b, "Bu Bridge geçmişi saklamıyor") {
		t.Error("the History that is not kept")
	}
	b := histGetLang(t, &fakeHistory{read: HistoryRead{Since: time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)}}, histRows, "/history", "tr")
	for _, w := range []string{"Bu gün hiçbir şey çalışmadı.", "Burada yalnızca Bridge üzerinden geçen işler listelenir.", "Geçmiş bu gün, UTC 09:00 saatinde başladı."} {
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

func TestALiveDayEndsWithNowInTurkish(t *testing.T) {
	read := histEntries()
	read.Entries = append(read.Entries, HistoryEntry{T: time.Date(2026, 12, 29, 9, 50, 0, 0, time.UTC), Session: "opencode:ses_a", Title: "Testing sign-in", State: "running"})
	b := histGetLang(t, &fakeHistory{read: read}, histRows, "/history", "tr")
	if !strings.Contains(b, `text-anchor="end">Şimdi</text>`) || strings.Contains(b, ">Now<") {
		t.Error("the end of a live day is not Şimdi")
	}
	if en := histGetLang(t, &fakeHistory{read: read}, histRows, "/history", "en"); !strings.Contains(en, `text-anchor="end">Now</text>`) {
		t.Error("the end of a live day is not Now in English")
	}
}
