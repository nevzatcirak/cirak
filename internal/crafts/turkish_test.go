package crafts

import (
	"strings"
	"testing"
)

// NAMES-TR (D243): a Turkish title chooses the agent's name too.

func pickOf(title string) string { return Pick(Words(title), func(string) bool { return false }) }

// matchedOf is the craft of the first word of a title that has one ("" when none): the title chooses somebody.
func matchedOf(title string) string {
	for _, w := range Words(title) {
		for _, c := range List {
			if c.chooses(w) {
				return c.Name
			}
		}
	}
	return ""
}

func TestTurkishTitlesChooseTheNameOfTheirWork(t *testing.T) {
	for name, titles := range map[string][]string{
		"nightingale": {"Ana sayfayı yeniden çiz", "Arayüz düzeni", "Grafikleri güncelle", "Stil dosyası"},
		"cezeri":      {"Altyapıyı kur", "Dağıtım betiği", "Derleme hatası olmasın", "Kurulumu anlat"},
		"kindi":       {"Güvenlik açığı", "Giriş ekranı", "Kimlik doğrulama", "Yetkileri daralt", "Şifre sıfırlama"},
		"popper":      {"Testleri çalıştır", "Sınama senaryosu", "Deneme sürümü", "Test kapsamı"},
		"katipcelebi": {"Belgeyi güncelle", "Dokümanlar eksik", "Kılavuzu yaz", "Notları toparla"},
		"hopper":      {"Düzeltmesi gereken yer", "Hata ayıklama", "Onar bunu", "Tamir et"},
		"sinan":       {"Mimariyi çiz", "Tasarım belgesi", "Planı gözden geçir"},
		"curie":       {"Araştırmayı bitir", "İncelemeyi yap", "Analizi çıkar"},
		"harezmi":     {"Sıralama algoritmasını düzelt", "Algoritmanın karmaşıklığı", "Ayrıştırıcıyı yaz", "Mantığı çöz"},
		"amdahl":      {"Performansı ölç", "Hızı artır", "Yavaş açılıyor", "Gecikmeyi azalt"},
		"shannon":     {"Verileri aktar", "Veritabanı şeması", "Ağ bağlantısı kopuyor", "Protokolü anlat"},
		"turing":      {"Özellik isteği", "Yeni ekran", "Ekleme yapılacak"},
		"lovelace":    {"Entegrasyonu tamamla", "Bağlantı noktası", "Birleştirme betiği"},
		"arf":         {"Matematik modeli", "Formülü doğrula", "Hesaplamayı yap"},
		"biruni":      {"Ölçümleri topla", "Ölç ve kaydet", "İzleme paneli"},
		"noether":     {"Sadeleştirme turu", "Temizlik günü", "Yeniden adlandır"},
		"euler":       {"Graf yapısı", "Ağaç dolaşımı", "Bağımlılıkları çıkar"},
		"gauss":       {"İstatistik raporu", "Tahmin modeli", "Olasılık hesabı"},
	} {
		if len(titles) < 3 {
			t.Errorf("%s: only %d titles", name, len(titles))
		}
		for _, title := range titles {
			if got := pickOf(title); got != name {
				t.Errorf("%q chooses %q, want %q", title, got, name)
			}
		}
	}
}

func TestTurkishTitlesThatAreAboutNothingChooseNobody(t *testing.T) {
	for _, title := range []string{"Toplantı", "Notion ayarı", "Ağustos raporu", "Müşteri görüşmesi", "Haftalık rapor", "Yemek listesi", "Kahve molası", "Doğum günü", "Seyahat bilgisi", "Bugün öğle arası"} {
		if got := matchedOf(title); got != "" {
			t.Errorf("%q chooses %q", title, got)
		}
	}
}

// The endings: a word of at least five letters is a stem; a shorter one is the whole word or the word with a named ending; nothing else.
func TestTurkishWordsCarryEndingsButTheShortOnesOnlyTheNamedOnes(t *testing.T) {
	for _, c := range []struct {
		t, w string
		want bool
	}{
		{"sayfa", "sayfasini", true}, {"duzelt", "duzeltmesi", true}, {"algoritma", "algoritmasini", true}, {"sayfa", "say", false},
		{"test", "test", true}, {"test", "testi", true}, {"test", "testler", true}, {"test", "testlerin", false}, {"test", "testing", false}, {"test", "testere", false},
		{"ag", "ag", true}, {"ag", "agi", true}, {"ag", "aglar", true}, {"ag", "agustos", false}, {"ag", "agac", false},
		{"notlar", "notlari", true}, {"notlar", "notion", false}, {"mantik", "mantigi", true}, {"mantik", "mantikli", true}, {"ag", "age", false}, {"plan", "plane", false}, {"hiz", "hizli", false}, {"yeni", "yeniden", false}, {"plan", "toplanti", false},
	} {
		if got := turkishMatch(c.t, c.w); got != c.want {
			t.Errorf("turkishMatch(%q, %q) = %v, want %v", c.t, c.w, got, c.want)
		}
	}
}

// A word belongs to one name only, as before, also across the Turkish words and the stems: no Turkish word of one craft matches any word, English or Turkish, of another.
func TestNoTurkishWordOfOneCraftMatchesAWordOfAnother(t *testing.T) {
	for _, a := range List {
		seen := map[string]bool{}
		for _, tw := range a.Turkish {
			if tw != strings.ToLower(tw) || len(tw) < 2 || strings.Trim(tw, "abcdefghijklmnopqrstuvwxyz") != "" || seen[tw] {
				t.Errorf("the Turkish word %q of %s is not plain or twice", tw, a.Name)
			}
			seen[tw] = true
			for _, b := range List {
				if a.Name == b.Name {
					continue
				}
				for _, x := range append(append([]string{}, b.Words...), b.Turkish...) {
					if turkishMatch(tw, x) {
						t.Errorf("%s's %q matches %s's %q", a.Name, tw, b.Name, x)
					}
				}
			}
		}
		if len(a.Turkish) < 2 {
			t.Errorf("%s has %d Turkish words", a.Name, len(a.Turkish))
		}
	}
}

// No English title changes its name: the English words are exact as before, and no Turkish word matches an English word of any other craft or a common English word (checked over a list, and over
// every English word of the list), so the pick of an English title is the old rule's.
func TestEnglishTitlesKeepTheirNames(t *testing.T) {
	old := func(w string) string {
		for _, c := range List {
			for _, cw := range c.Words {
				if cw == w {
					return c.Name
				}
			}
		}
		return ""
	}
	english := "the a an of to for and or with without in on page pages display review reviews pass passing failing latest later plain panel table list item items step steps user users name names file files line lines repository branch commit merge pull push release version notes note notion agent agents session sessions task tasks plan plans planning planner design designer designs test tests tested testing fix fixed fixes fixing add adds added adding new news data database network graph graphs tree trees stat stats state states status config setting settings key keys token tokens cache caches log logs logging time times date dates day days week weeks month months year years hour hours minute minutes second seconds not nothing note nota hat hats hate style styles styling gravity grave agent agile agent ago age ages agree aggregate aggressive plane planet planes testing tester teste stile stilt"
	for _, w := range strings.Fields(english) {
		for _, c := range List {
			for _, tw := range c.Turkish {
				if turkishMatch(tw, w) && old(w) != c.Name {
					t.Errorf("the English word %q is matched by %s's Turkish word %q", w, c.Name, tw)
				}
			}
		}
	}
	for _, c := range []struct{ title, want string }{
		{"tests for the parser", "popper"}, {"Docs: traefik", "katipcelebi"}, {"fix the login", "hopper"}, {"login page", "kindi"}, {"ui polish", "nightingale"}, {"security review", "kindi"},
		{"something else entirely", "nightingale"}, {"", "nightingale"}, {"design the data model", "sinan"}, {"add a graph", "turing"}, {"Notion notes", "katipcelebi"},
	} {
		if got := pickOf(c.title); got != c.want {
			t.Errorf("%q chooses %q, want %q", c.title, got, c.want)
		}
	}
}
