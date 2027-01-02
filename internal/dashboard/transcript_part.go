package dashboard

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// ADR-041 T3 (D86 item 1, Q2, Q6): the per-item route of the transcript page,
// GET /session/claudecode/<id>/transcript/output/<execution_id>:<seq>/{input|output}. It answers ONE tool call's input (the command) or output,
// resolved by the Source from the Bridge's own history store by the execution id and the record's sequence number: never from a path in the
// request (ADR-031 invariant 5). The text is cleaned, redacted (the dashboard's rules, then the e-mail rule of Q2), capped at 4 KiB and escaped by
// the template. It is the only place the console shows a tool's input or output (invariant 8: the transcript page itself carries neither).

// The two parts of a tool call the route answers.
const (
	TranscriptPartInput  = "input"
	TranscriptPartOutput = "output"
	// TranscriptPartBoth (V6-2b) is the page of both parts of one call, each asked of the Source on its own and shown as its own route shows it.
	TranscriptPartBoth = "both"
)

// TranscriptPart is one input or output of one tool call. Tool and Text are raw: the page cleans, redacts and caps them. Recorded is false when the
// store holds no such part (an output whose result was never written, for example): the page then says "not recorded", never a guess.
type TranscriptPart struct {
	Tool     string
	Text     string
	Recorded bool
}

// TranscriptPartSource is an optional, read-only capability of a Source, separate from Source (like TranscriptModelSource), so the proof that the
// dashboard cannot mutate is unchanged. ErrNotFound for a session the dashboard does not list and for an item the store does not hold.
type TranscriptPartSource interface {
	TranscriptPart(ctx context.Context, harness, id, execution string, seq int64, part string) (TranscriptPart, error)
}

const (
	// trPartMax is the cap of the text shown (D86 Q2: each tool output capped at 4 KiB; the input is the same class, Q6).
	trPartMax = 4096
	// trPartScan bounds what the rules scan: a hostile part of any size costs one scan of this many bytes. When it cuts, the run of non-whitespace
	// it cut into is dropped before the rules run (dropCutRun), because a redaction that collapses an earlier match can move a straddling value
	// into the shown 4 KiB (review #1357 P2-2); the shown 4 KiB is cut only AFTER the rules ran.
	trPartScan = 64 << 10
	// trPartToolRunes bounds the tool name.
	trPartToolRunes = 64
	// trPartSeqDigits bounds the sequence half of an item (the gate's transcriptSeqMax).
	trPartSeqDigits = 9
)

// trPartItem mirrors the gate's validTranscriptItem (internal/console/gate.go): "<execution_id>:<seq>", the execution id in the shape of an
// item part, one colon, then 1 to 9 decimal digits. A doubled colon, a dot or any other byte is refused.
var trPartItem = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9_-]{0,127}):([0-9]{1,9})$`)

// parseTranscriptItem splits a valid item; seq is at least 1.
func parseTranscriptItem(v string) (execution string, seq int64, ok bool) {
	m := trPartItem.FindStringSubmatch(v)
	if m == nil {
		return "", 0, false
	}
	n, err := strconv.ParseInt(m[2], 10, 64)
	if err != nil || n < 1 || len(m[2]) > trPartSeqDigits {
		return "", 0, false
	}
	return m[1], n, true
}

// capBytes cuts s to at most max bytes on a rune boundary; cut says whether anything was dropped.
func capBytes(s string, max int) (out string, cut bool) {
	if len(s) <= max {
		return s, false
	}
	s = s[:max]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s, true
}

// partText is the one path a part's text takes to the page: bound the scan, drop the run the bound cut into, clean, redact (the dashboard's rules,
// then the e-mail rule), and only then cap at trPartMax, so a secret is replaced whole before any cut.
func (d *dash) partText(s string) (text string, cut bool) {
	s, scanCut := capBytes(s, trPartScan)
	if scanCut {
		s = dropCutRun(s)
	}
	s = cleanTranscriptText(s)
	s, _ = d.red.Redact(s)
	s = emailRule.ReplaceAllString(s, redactedText)
	s, capCut := capBytes(s, trPartMax)
	return s, scanCut || capCut
}

type trPartView struct {
	BackHref  string // the transcript page of the session
	ID        string
	Item      string
	Heading   string // "Output of a Bash call"
	Text      string
	Recorded  bool
	Cut       bool
	PartLabel string
	Note      string
	// Also is the second part of the page of "both" (the output after the input); nil on the route of one part.
	Also  *trPartView
	Known bool // the Source held the part (it named the tool or had its text)
}

// transcriptPartPage serves the per-item route. Every identifier was validated by the caller; the item and the part are validated here, before the
// Source is asked.
func (d *dash) transcriptPartPage(w http.ResponseWriter, r *http.Request, harness, id, item, part string) {
	src, ok := d.src.(TranscriptPartSource)
	execution, seq, valid := parseTranscriptItem(item)
	if !ok || harness != harnessClaudeCode || !valid || (part != TranscriptPartInput && part != TranscriptPartOutput && part != TranscriptPartBoth) {
		http.Error(w, notFoundText, http.StatusNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), requestBound)
	defer cancel()
	l := d.topBarFor(ctx, "sessions").Lang // the page is in the language of the console it is opened from (B's P3-2 of #3244)
	parts := []string{part}
	if part == TranscriptPartBoth {
		parts = []string{TranscriptPartInput, TranscriptPartOutput}
	}
	var views []*trPartView
	for _, one := range parts {
		p, err := src.TranscriptPart(ctx, harness, id, execution, seq, one)
		switch {
		case errors.Is(err, ErrNotFound) && part == TranscriptPartBoth: // one part the store does not hold: the page says so, and is 404 only when neither is there
			p = TranscriptPart{}
		case errors.Is(err, ErrNotFound):
			http.Error(w, notFoundText, http.StatusNotFound)
			return
		case err != nil:
			w.Header().Set("Retry-After", "5")
			http.Error(w, unavailableText, http.StatusServiceUnavailable)
			return
		}
		views = append(views, d.partView(l, harness, id, item, one, p))
	}
	if part == TranscriptPartBoth {
		if !views[0].Known && !views[1].Known {
			http.Error(w, notFoundText, http.StatusNotFound)
			return
		}
		views[0].Also = views[1]
		views[1].Also = nil
	}
	v := views[0]
	label := v.PartLabel
	pg := page{Title: label + " " + truncRunes(item, 64) + " - Cirak", Active: "sessions", TranscriptPart: v}
	d.render(ctx, w, http.StatusOK, pg)
}

// dropCutRun is applied when the scan bound cut the text (review #1357 P2-2): it drops the trailing run of non-whitespace the cut fell into. A redaction
// that collapses a long match earlier in the text moves what follows it forward, so without this a credential the cut split (its prefix too short for
// its rule) could reach the shown 4 KiB. Every shape the rules know that holds no whitespace (sk-ant-, ghp_, github_pat_, AKIA, a bearer value, an
// e-mail address) therefore lies wholly before the last whitespace or wholly in the dropped run; the multi-word shapes are a keyword and such a value
// (dropped with the run) or a private-key block, which its unterminated rule masks to the end. A text with no whitespace at all is dropped whole.
func dropCutRun(s string) string {
	i := strings.LastIndexAny(s, " \t\n\r\f\v")
	if i < 0 {
		return ""
	}
	return s[:i+1]
}

// partView is the page's view of one part: the tool's name cleaned and redacted, the text cleaned, redacted and cut at 4 KiB.
func (d *dash) partView(l i18n.Lang, harness, id, item, part string, p TranscriptPart) *trPartView {
	tool, _ := capBytes(cleanTranscriptText(p.Tool), 4*trPartToolRunes)
	tool, _ = d.red.Redact(tool)
	tool = truncRunes(tool, trPartToolRunes)
	if tool == "" {
		tool = l.T("part.tool")
	}
	label := l.T("part.output")
	if part == TranscriptPartInput {
		label = l.T("part.input")
	}
	v := &trPartView{BackHref: transcriptHref(harness, id), ID: truncRunes(id, 128), Item: item, PartLabel: label, Known: p.Tool != "" || p.Recorded,
		Heading: l.T("part.heading", label, tool), Recorded: p.Recorded,
		Note: l.T("part.note")}
	if p.Recorded {
		v.Text, v.Cut = d.partText(p.Text)
	}
	return v
}
