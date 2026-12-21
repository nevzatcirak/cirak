package dashboard

import (
	"regexp"
	"strings"
	"testing"
)

// Task #1491, item 3. The Health row "Connector token expires" is an absolute time in a <time datetime=...> element, and dashboard.js (JS-5) rewrote EVERY <time> as a
// relative time: a deadline in the future came out as "0 s ago" while the header said "Token expires in 6 d 21 h". An absolute time is marked, and the tick leaves it.

func TestTheHealthExpiryRowIsMarkedAbsoluteAndShowsTheHeadersDeadline(t *testing.T) {
	body := s3Pages(t)["health-remote"]
	row := regexp.MustCompile(`<dt>Connector token expires</dt>\s*<dd>(.*?)</dd>`).FindStringSubmatch(body)
	if row == nil {
		t.Fatalf("no expiry row:\n%s", body)
	}
	tm := regexp.MustCompile(`<time ([^>]*)>([^<]*)</time>`).FindStringSubmatch(row[1])
	if tm == nil || !strings.Contains(tm[1], "data-abs") {
		t.Fatalf("the expiry row's <time> is not marked absolute (the script would rewrite it as \"N s ago\"): %q", row[1])
	}
	badge := regexp.MustCompile(`title="Connector token expiry ([^"]+)"`).FindStringSubmatch(body)
	if badge == nil {
		t.Fatal("no token badge in the header")
	}
	if tm[2] != badge[1] {
		t.Errorf("the row shows %q, the header's deadline is %q", tm[2], badge[1])
	}
	if strings.Contains(row[1], " ago") {
		t.Errorf("the row says ago: %q", row[1])
	}
}

func TestEveryAbsoluteTimeIsMarkedSoTheTickLeavesIt(t *testing.T) {
	// the shared part renderer: an absolute time part carries the mark, a relative one does not
	abs := absTimePart(v2Now)
	if abs.Kind != "abstime" {
		t.Fatalf("kind %q", abs.Kind)
	}
	var b strings.Builder
	if err := pageTemplate.ExecuteTemplate(&b, "parts", []part{abs}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "data-abs") {
		t.Errorf("the parts template does not mark the absolute time element: %s", b.String())
	}
	b.Reset()
	if err := pageTemplate.ExecuteTemplate(&b, "parts", []part{{Kind: "time", ISO: isoTime(v2Now), Abs: fmtTime(v2Now), Rel: "1 min ago"}}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), "data-abs") {
		t.Errorf("a relative time is marked absolute: %s", b.String())
	}
}

// the script: a marked <time> keeps its text through the 30 s tick, an unmarked one is made relative as before
func TestTheScriptTickLeavesAnAbsoluteTimeAlone(t *testing.T) {
	timeEl := func(iso, text string, attrs map[string]string) map[string]any {
		a := map[string]string{"datetime": iso}
		for k, v := range attrs {
			a[k] = v
		}
		return withText(node("time", a), text)
	}
	dom := listDOM()
	dom["children"] = append(dom["children"].([]map[string]any),
		timeEl("2026-11-21T17:47:12Z", "stale text", nil),
		timeEl("2026-11-28T14:40:05Z", "2026-11-28 14:40:05Z", map[string]string{"data-abs": ""}))
	res := runJS(t, map[string]any{"dom": dom, "narrow": true, "steps": []any{map[string]any{"advance": 30000}}})
	var got []string
	for _, tm := range res.Times {
		got = append(got, tm.Text)
	}
	if !containsStr(got, "2026-11-28 14:40:05Z") {
		t.Errorf("the absolute time was rewritten: %v", got)
	}
	if !containsStr(got, "1 min ago") {
		t.Errorf("the relative time was not refreshed: %v", got)
	}
	for _, g := range got {
		if g == "0 s ago" {
			t.Errorf("a future deadline came out as %q", g)
		}
	}
}
