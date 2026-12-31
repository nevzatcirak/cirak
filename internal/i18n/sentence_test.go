package i18n

import "testing"

// FIX-2731 P3-3 (task #2788): a word that can stand inside a sentence is written lower-case ("bir saat"); a sentence that begins with it carries the capital, in its language's case.
func TestASentenceCarriesItsOwnCapital(t *testing.T) {
	for _, c := range []struct {
		l       Lang
		in, out string
	}{
		{TR, "bir saat iş olmadığı için durduruldu.", "Bir saat iş olmadığı için durduruldu."},
		{TR, "iki saat", "İki saat"}, // the Turkish dotted capital
		{EN, "it stopped", "It stopped"},
		{EN, "iron", "Iron"},
		{TR, "2 saat", "2 saat"},
		{TR, "çok", "Çok"}, {TR, "ılık", "Ilık"}, // a first letter of two bytes
		{TR, "", ""},
		{TR, "Zaten büyük", "Zaten büyük"},
	} {
		if got := c.l.capital(c.in); got != c.out {
			t.Errorf("%s %q: %q, want %q", c.l, c.in, got, c.out)
		}
	}
	if got := TR.Sentence("proj.stopNote", TR.T("proj.idle.hour")); got != "Bir saat iş olmadığı için durduruldu. Hiçbir şey kaybolmadı." {
		t.Errorf("the Turkish note: %q", got)
	}
	if got := EN.Sentence("proj.stopNote", EN.T("proj.idle.hour")); got != "Stopped after an hour without work. Nothing is lost." {
		t.Errorf("the English note: %q", got)
	}
	if got := TR.T("proj.idle.hour"); got != "bir saat" {
		t.Errorf("the word is %q: lower-case, the sentence carries the capital", got)
	}
}
