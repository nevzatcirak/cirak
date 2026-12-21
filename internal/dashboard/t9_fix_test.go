package dashboard

import (
	"regexp"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// Review #1471 (task #1474): P2-1 the bootstrap is the run the SOURCE marks; P2-2 the header title takes the page's one text path; P3-1 the header of another session is never
// drawn; P3-2 the links of the whole page are counted; P3-3 the listing is asked before the model is read.

func TestTheStripDrawsTheBootstrapTheSourceMarks(t *testing.T) {
	boot := trRunOf(1)
	boot.Prompt = claudecode.CirakBootstrapPrompt
	boot.Bootstrap = true
	body := t8Get(t, t8Model(boot, trRunOf(2)), "/session/claudecode/"+t8UUID)
	if strip := between(t, body, `class="run-strip"`, `</section>`); !strings.Contains(strip, "bootstrap") {
		t.Errorf("a run the source marks as the create bootstrap is not drawn as one: %s", strip)
	}
	// a prompt that merely reads like it, or a run without the mark, is an ordinary run
	plain := trRunOf(1)
	plain.Prompt = claudecode.CirakBootstrapPrompt
	body = t8Get(t, t8Model(plain, trRunOf(2)), "/session/claudecode/"+t8UUID)
	if strip := between(t, body, `class="run-strip"`, `</section>`); strings.Contains(strip, "bootstrap") {
		t.Errorf("the page guessed the bootstrap from a prompt: %s", strip)
	}
	// a later run carrying the mark is not drawn as the bootstrap either (only the first run can be the create run)
	late := trRunOf(2)
	late.Bootstrap = true
	body = t8Get(t, t8Model(trRunOf(1), late), "/session/claudecode/"+t8UUID)
	if strip := between(t, body, `class="run-strip"`, `</section>`); strings.Contains(strip, "bootstrap") {
		t.Errorf("a later run is drawn as the bootstrap: %s", strip)
	}
}

func TestTheHeaderTitleIsCleanedLikeEveryTranscriptText(t *testing.T) {
	src := t8Source(t8Model(trRunOf(1)))
	hostile := "Fix <script>alert(1)</script> \">< img src=x onerror=alert(1)> \u202eevil \x07bell"
	row := src.fakeSource.rows[0]
	row.Title = hostile
	src.fakeSource.rows[0] = row
	src.fakeSource.details["claudecode/"+t8UUID] = SessionDetail{Session: row}
	code, body, _ := trGet(t, src, "/session/claudecode/"+t8UUID)
	if code != 200 {
		t.Fatalf("status %d", code)
	}
	head := between(t, body, `<nav class="breadcrumb"`, `</header>`)
	for _, bad := range []string{"<script>", "<img", "\u202e", "\x07", `onerror=alert(1)>`} {
		if strings.Contains(head, bad) {
			t.Errorf("the header holds %q: %s", bad, head)
		}
	}
	if !strings.Contains(head, "&lt;script&gt;") || !strings.Contains(head, "\uFFFD") {
		t.Errorf("the header is not escaped and cleaned: %s", head)
	}
}

func TestTheHeaderOfAnotherSessionIsNeverDrawn(t *testing.T) {
	src := t8Source(t8Model(trRunOf(1)))
	other := Session{Harness: "claudecode", ID: "00000000-0000-4000-8000-000000000000", Title: "SOMEONE ELSES", Root: "/srv/x", State: "idle", LastActivity: v2Now}
	src.fakeSource.override = &SessionDetail{Session: other}
	for _, p := range []string{"", "/transcript"} {
		code, body, _ := trGet(t, src, "/session/claudecode/"+t8UUID+p)
		if code != 404 || strings.Contains(body, "SOMEONE ELSES") {
			t.Errorf("%q: status %d: the header of another session was served", p, code)
		}
	}
}

// The links of the WHOLE page are the page's own: the breadcrumb, the header buttons, the strip's bars and table link, the filters and the rail; a transcript text is never one.
func TestTheWholePageHasOnlyItsOwnLinks(t *testing.T) {
	r := trRunOf(1, prose("see https://example.org/x and /etc/passwd"), tool("Read", "/r/a.go"))
	r.Prompt = "go to http://evil.example/ now"
	body := t8Get(t, t8Model(r, trRunOf(2)), "/session/claudecode/"+t8UUID)
	sec := body[strings.Index(body, `<section class="transcript cards"`):]
	for _, m := range regexp.MustCompile(`<a\b[^>]*\bhref="([^"]*)"`).FindAllStringSubmatch(sec, -1) {
		h := m[1]
		if strings.Contains(h, "evil.example") || strings.Contains(h, "example.org") || strings.HasPrefix(h, "http") {
			t.Errorf("a transcript text became a link: %s", h)
		}
	}
	if n := strings.Count(strings.ToLower(sec), "<a "); n > 40 {
		t.Errorf("%d links on the page: more than its header, strip, filters and rail", n)
	}
}

func TestTheListingIsAskedBeforeTheModelIsRead(t *testing.T) {
	src := t8Source(t8Model(trRunOf(1)))
	src.fakeSource.detailErr = ErrNotFound
	if code, _, _ := trGet(t, src, "/session/claudecode/"+t8UUID+"/transcript"); code != 404 {
		t.Fatalf("status %d", code)
	}
	if src.calls != 0 {
		t.Errorf("the model of a session the Source does not list was read (%d)", src.calls)
	}
}
