package wshost

import (
	"regexp"
	"testing"
)

var shape = regexp.MustCompile(`^(((code|[1-9][0-9]{3,4})--[a-z2-7]{26})|(pub--[a-z2-7]{26}))\.ws\.nevzatcirak\.com$`)

// FuzzParse: whatever the input, Parse never panics, and what it accepts is exactly a name of the documented shape that Build gives back byte for byte.
func FuzzParse(f *testing.F) {
	for _, s := range []string{"3000--" + lab + "." + dom, "code--" + lab + "." + dom, "pub--" + tok + "." + dom, "", "--", "3000--", "xn--" + lab + "." + dom, "65536--" + lab + "." + dom,
		"03000--" + lab + "." + dom, "3000--" + lab + "." + dom + ".", "3000--" + lab + "." + dom + ":443"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		h, ok := Parse(s, dom)
		if !ok {
			return
		}
		if !shape.MatchString(s) {
			t.Fatalf("%q was accepted but is not of the documented shape", s)
		}
		back, ok := Build(h, dom)
		if !ok || back != s {
			t.Fatalf("%q parsed as %+v and built back as %q", s, h, back)
		}
		if h.Kind == KindPort && !ValidPort(h.Port) {
			t.Fatalf("%q: port %d", s, h.Port)
		}
	})
}

// FuzzLabel: an id is accepted exactly when its body is a label, and the two directions agree.
func FuzzLabel(f *testing.F) {
	for _, s := range []string{"ws_" + lab, "", "ws_", lab} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		l, ok := LabelFromID(s)
		if ok {
			if !ValidLabel(l) || "ws_"+l != s {
				t.Fatalf("%q -> %q", s, l)
			}
			if id, ok := IDFromLabel(l); !ok || id != s {
				t.Fatalf("%q came back as %q", s, id)
			}
		}
		if ValidLabel(s) {
			if _, ok := LabelFromID("ws_" + s); !ok {
				t.Fatalf("a valid label %q was refused as an id", s)
			}
		}
	})
}
