package dashboard

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// V6-2d (#3257, B's P3-1 and P3-4 of #3244): the day headings are the reader's own days and the hours are written in the page's language.
func TestTheDayHeadingsOfTheListAreTheReadersOwnDays(t *testing.T) {
	// 31 December 2026 11:00 UTC is 00:00 of 1 January in Auckland (UTC+13): the step of 10:30 UTC is of "yesterday" there, the one of 11:30 UTC is today
	rows := []any{
		map[string]any{"st": "files", "at": "2026-12-31T11:30:00Z"},
		map[string]any{"st": "think", "at": "2026-12-31T10:30:00Z"},
		map[string]any{"st": "command", "at": "2026-12-29T09:00:00Z"},
		map[string]any{"st": "files", "at": "2025-06-01T09:00:00Z"},
	}
	list := map[string]any{"newest": "2026-12-31T11:30:00Z", "rows": rows}
	cfg := func(tz string) map[string]any {
		return map[string]any{"list": list, "tz": tz, "now": "2026-12-31T12:00:00Z", "lang": "en", "steps": []any{map[string]any{"render": hopperLive(map[string]any{"steps": []any{}})}}}
	}
	shape := func(tz string) string {
		var o []string
		for _, r := range runAgentLive(t, cfg(tz))[0].Rows {
			if r.Cls == "as-day" {
				o = append(o, "["+r.Text+"]")
			} else {
				o = append(o, r.St)
			}
		}
		return strings.Join(o, " ")
	}
	if got := shape("Pacific/Auckland"); got != "files [Yesterday] think [Dec 29, 2026] command [Jun 1, 2025] files" {
		t.Errorf("Auckland: %q", got)
	}
	if got := shape("UTC"); got != "files think [Dec 29] command [Jun 1, 2025] files" {
		t.Errorf("UTC: %q", got)
	}
	// the server's headings (UTC's) are replaced, never kept beside the reader's
	withHead := map[string]any{"newest": "2026-12-31T11:30:00Z", "rows": []any{rows[0], "heading", rows[1], "heading", rows[2], rows[3]}}
	c := cfg("UTC")
	c["list"] = withHead
	n := 0
	for _, r := range runAgentLive(t, c)[0].Rows {
		if r.Cls == "as-day" {
			n++
		}
	}
	if n != 2 {
		t.Errorf("headings: %d, want the 2 of the reader's days", n)
	}
}

func TestTheHoursOfLiveStepsAreWrittenInThePagesLanguage(t *testing.T) {
	list := map[string]any{"newest": "2026-12-31T11:00:00Z", "rows": []any{"think"}}
	for _, lang := range []string{"en", "tr"} {
		r := runAgentLive(t, map[string]any{"list": list, "lang": lang, "now": "2026-12-31T12:00:00Z", "steps": []any{map[string]any{"render": hopperLive(map[string]any{"steps": []any{map[string]any{"kind": "read", "name": "a.go", "at": "2026-12-31T11:59:58Z"}}})}}})
		l := r[0].Locales
		if len(l) == 0 || l[0] != lang {
			t.Errorf("%s: the hour is written in %v", lang, l)
		}
	}
}

// B's P3-3: the server's data-key and the script's key are one format. The key of a step of the REAL page is given to the script with the same step in the live answer: it is that step, not a new one.
func TestTheKeyOfAStepOfThePageIsTheKeyTheScriptMakes(t *testing.T) {
	body := storyPage(t)
	lis := regexp.MustCompile(`<li data-st="([a-z]+)" data-item="[^"]*" data-key="([^"]+)"[^>]*><time datetime="([^"]+)"`).FindAllStringSubmatch(body, -1)
	if len(lis) < 2 {
		t.Fatalf("%d steps with a key in the page", len(lis))
	}
	kind := map[string]string{"files": "read"}
	var rows, live []any
	for _, m := range lis {
		rows = append(rows, map[string]any{"st": m[1], "key": m[2], "at": m[3]})
		k := m[1]
		if kk, ok := kind[k]; ok {
			k = kk
		}
		live = append(live, map[string]any{"kind": k, "name": "x", "at": m[3]})
	}
	list := map[string]any{"newest": "1970-01-01T00:00:00Z", "rows": rows}
	r := runAgentLive(t, map[string]any{"list": list, "now": "2026-12-31T12:00:00Z", "steps": []any{map[string]any{"render": hopperLive(map[string]any{"steps": live})}}})
	n := 0
	for _, row := range r[0].Rows {
		if row.St != "" {
			n++
		}
	}
	if n != len(rows) {
		t.Errorf("the page has %d steps; with the same steps in the live answer the list has %d (a key of another format adds them again)", len(rows), n)
	}
}

// B's P3-2: the page "Open" leads to is in the language of the console it is opened from
func TestThePageOfAPartIsInTheLanguageOfTheConsole(t *testing.T) {
	get := func(target, lang string) string {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		if lang != "" {
			req.Header.Set(langHeader, lang)
		}
		w := httptest.NewRecorder()
		s4Handler(t3Source(), nil).ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("%s %s: %d", target, lang, w.Code)
		}
		return w.Body.String()
	}
	tr := get(t3Base+"exec_1:7/both", "tr")
	wantAll(t, "the Turkish page", tr, "Kayda dön", "Bir Bash çağrısının Girdi", "Bir Bash çağrısının Çıktı", "Yalnızca istenince gösterilir")
	wantNone(t, "the Turkish page", tr, "Back to the transcript", "Shown on request", "of a Bash call", "cut at 4 KiB", "not recorded")
	cut := get(t3Base+"exec_1:9/output", "tr")
	wantAll(t, "the Turkish page of a cut part", cut, "4 KiB&#39;ta kesildi")
	none := get(t3Base+"exec_1:8/output", "tr")
	wantAll(t, "the Turkish page of a part not recorded", none, "kaydedilmemiş")
	wantNone(t, "the Turkish page of a part not recorded", none, "not recorded")
	en := get(t3Base+"exec_1:7/both", "")
	wantAll(t, "the English page", en, "Back to the transcript", "Output of a Bash call", "Input of a Bash call")
}
