package dashboard

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

// V6-4 (D265, docs/design/console-v6): History is days, each a list of the SAME row as Home's (one component, D267 point 4): who, the project, the job, how it went and how long, and the hour
// it began in the reader's own day. No two texts of a row touch; the page is in the look (`v6`), and the old row's rules are gone.
func TestHistoryRowsAreTheRowOfHomeInTheReadersOwnDay(t *testing.T) {
	_, body := histGet(t, &fakeHistory{read: multiDay()}, histRows, "/history?tz=Europe/Istanbul")
	rows := regexp.MustCompile(`(?s)<li><a class="row[^"]*" href="[^"]*">.*?</a></li>`).FindAllString(body, -1)
	if len(rows) < 4 {
		t.Fatalf("%d rows of the one component in %s", len(rows), body)
	}
	tagless, text := regexp.MustCompile(`<[^>]*>`), regexp.MustCompile(`>([^<>]*[^<>\s][^<>]*)<`)
	for _, r := range rows {
		for _, class := range []string{`<span class="face"`, `<b class="one">`, `<small class="one">`, `<span class="w">`, `<span class="t num">`, `<time datetime=`} {
			if !strings.Contains(r, class) {
				t.Errorf("the row lacks %s: %s", class, r)
			}
		}
		ms := text.FindAllStringSubmatchIndex(r, -1)
		for i := 1; i < len(ms); i++ {
			if gap := tagless.ReplaceAllString(r[ms[i-1][3]:ms[i][2]], ""); !strings.ContainsAny(gap, " \n\t") {
				t.Errorf("two texts touch: %q and %q", r[ms[i-1][2]:ms[i-1][3]], r[ms[i][2]:ms[i][3]])
			}
		}
	}
	// the hour is written in the zone the page was asked in: the first job of 28 December began at 09:00 UTC, 12:00 in Istanbul
	if !regexp.MustCompile(`datetime="2026-12-28T09:00:00Z"[^>]*>12:00</time>`).MatchString(body) {
		t.Errorf("the hour of a job is not in the reader's zone: %s", regexp.MustCompile(`datetime="2026-12-28[^<]*<`).FindString(body))
	}
	if !regexp.MustCompile(`<main id="content" tabindex="-1" class="wrap v6">`).MatchString(body) {
		t.Error("History is not in the look")
	}
	for _, gone := range []string{`days-row"`, "days-name", "days-job", "days-out", "days-took", "days-end", "days-text"} {
		if strings.Contains(body, gone) || strings.Contains(body, "days-row ") {
			t.Errorf("the old row's class %s is still used", gone)
		}
	}
}

// a job of a session the Bridge does not list has no page to open: its row is not a link, and with no project it says "no project", never an empty place
func TestAHistoryRowWithNoPageIsNotALinkAndHasAPlace(t *testing.T) {
	r := HistoryRead{Entries: []HistoryEntry{{T: histNow.Add(-time.Hour), Session: "claudecode:zzz", Title: "Lost job", State: "completed"}}}
	_, body := histGet(t, &fakeHistory{read: r}, nil, "/history")
	if !strings.Contains(body, `<div class="row">`) || strings.Contains(body, `<a class="row" href="">`) || !strings.Contains(body, `<small class="one">no project</small>`) {
		t.Errorf("row: %s", regexp.MustCompile(`(?s)<li><(a|div) class="row.*?</li>`).FindString(body))
	}
}
