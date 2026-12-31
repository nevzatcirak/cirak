package dashboard

import (
	"strings"
	"testing"
	"time"
)

// FIX-2731 P2-1 (task #2788, E's #2736): dashboard-time.js reads its day words ("bugün", "dün", "sizin saatinizle …") from the page's #i18n-words; a Turkish page that has a localised time and
// not that element said "Son çalışma today, 14:33". Every page that carries a <time data-loc> or a [data-utc-day] for the script carries the words, in every language but English.
func TestEveryTurkishPageWithALocalTimeCarriesTheScriptsWords(t *testing.T) {
	m := fit3Model()
	m.Rows[0].Workspaces[0].State = "stopped"
	read := histEntries()
	pages := map[string]string{
		"home":    func() string { b, _ := langGet(t, "/", "tr", operatorHeader, "ada"); return b }(),
		"agent":   turkishGet(t, NewHandlerOptions(&fakeSource{}, nil, Options{Projects: fakeProjectPages{m: m}, Now: func() time.Time { return v2Now }}), "/projects/login-keycloak/main/popper"),
		"history": histGetLang(t, &fakeHistory{read: read}, histRows, "/history", "tr"),
	}
	for name, b := range pages {
		if !strings.Contains(b, `data-loc="`) && !strings.Contains(b, `data-utc-day=`) {
			t.Errorf("%s: no localised time on the page: the fixture no longer tests anything", name)
			continue
		}
		if !strings.Contains(b, `<script type="application/json" id="i18n-words">`) || !strings.Contains(b, `"today":"bugün"`) || !strings.Contains(b, `"yesterday":"dün"`) {
			t.Errorf("%s: a Turkish page with a localised time has no #i18n-words: the script writes English day words", name)
		}
		if strings.Count(b, `id="i18n-words"`) > 1 {
			t.Errorf("%s: the words are on the page more than once", name)
		}
	}
	// English pages carry none: the script's own words are the catalogue's English
	b := histGetLang(t, &fakeHistory{read: read}, histRows, "/history", "en")
	if strings.Contains(b, `id="i18n-words"`) {
		t.Error("an English page carries the words block")
	}
}

// FIX-2731 P3-3: "bir saat" is lower-case in the catalogue; the stop note that begins with it carries the capital on the page.
func TestTheTurkishStopNoteOfAnHourBeginsWithACapital(t *testing.T) {
	m := s3Model()
	m.Rows[0].Workspaces[1].IdleStopMinutes = 60
	b := projectsTR(t, m, "/projects/api")
	wantAll(t, "the Turkish stop note of an hour", b, "Bir saat iş olmadığı için durduruldu. Hiçbir şey kaybolmadı.")
	wantNone(t, "the Turkish stop note of an hour", b, "bir saat iş olmadığı")
}
