package dashboard

import (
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
	for _, want := range []string{`<h1 id="h-main">Sürüm ve sağlık</h1>`, `>Yenile</a>`, `<dt>Sürüm</dt>`, `<dt>Derleme</dt>`, `Erişilebilir`, `Claude Code erişilebilirliği`, `<dt>Denetim kaydı</dt>`, `<summary>Bu sayfa neyi gösterir</summary>`} {
		if !strings.Contains(h, want) {
			t.Errorf("Turkish health lacks %q", want)
		}
	}
	if strings.Contains(h, `<dt>Version</dt>`) || strings.Contains(h, ">Reachable<") || strings.Contains(h, `<main id="content" tabindex="-1" class="wrap" lang="en"`) {
		t.Error("Turkish health still has English words or claims an English body")
	}
	// the JSON twin the page polls says the same words as the page
	if j, _ := langGet(t, "/api/state/health", "tr", operatorHeader, "ada"); !strings.Contains(j, `"label":"Sürüm"`) {
		t.Errorf("the health JSON is not in the page's language: %.200s", j)
	}
	if e, _ := langGet(t, "/api/state/health", "en", operatorHeader, "ada"); !strings.Contains(e, `"label":"Version"`) {
		t.Error("the English health JSON changed")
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
