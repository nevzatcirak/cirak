package dashboard

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"unicode/utf8"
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
	// trPartScan bounds what the rules scan: a hostile part of any size costs one scan of this many bytes. A value that straddles this cut starts
	// past trPartMax-len(value) and so can never reach the shown 4 KiB, which is cut only AFTER the rules ran.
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

// partText is the one path a part's text takes to the page: bound the scan, clean, redact (the dashboard's rules, then the e-mail rule), and only
// then cap at trPartMax, so a secret is replaced whole before any cut.
func (d *dash) partText(s string) (text string, cut bool) {
	s, scanCut := capBytes(s, trPartScan)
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
}

// transcriptPartPage serves the per-item route. Every identifier was validated by the caller; the item and the part are validated here, before the
// Source is asked.
func (d *dash) transcriptPartPage(w http.ResponseWriter, r *http.Request, harness, id, item, part string) {
	src, ok := d.src.(TranscriptPartSource)
	execution, seq, valid := parseTranscriptItem(item)
	if !ok || harness != harnessClaudeCode || !valid || (part != TranscriptPartInput && part != TranscriptPartOutput) {
		http.Error(w, notFoundText, http.StatusNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), requestBound)
	defer cancel()
	p, err := src.TranscriptPart(ctx, harness, id, execution, seq, part)
	switch {
	case errors.Is(err, ErrNotFound):
		http.Error(w, notFoundText, http.StatusNotFound)
		return
	case err != nil:
		w.Header().Set("Retry-After", "5")
		http.Error(w, unavailableText, http.StatusServiceUnavailable)
		return
	}
	tool, _ := capBytes(cleanTranscriptText(p.Tool), 4*trPartToolRunes)
	tool, _ = d.red.Redact(tool)
	tool = truncRunes(tool, trPartToolRunes)
	if tool == "" {
		tool = "tool"
	}
	label := "Output"
	if part == TranscriptPartInput {
		label = "Input"
	}
	v := &trPartView{BackHref: transcriptHref(harness, id), ID: truncRunes(id, 128), Item: item, PartLabel: label,
		Heading: label + " of a " + tool + " call", Recorded: p.Recorded,
		Note: "Shown on request only, never inside the transcript page. Masking is best effort (known credential shapes and e-mail addresses); the 4 KiB cap is the limit."}
	if p.Recorded {
		v.Text, v.Cut = d.partText(p.Text)
	}
	pg := page{Title: label + " " + truncRunes(item, 64) + " - Cirak", Active: "sessions", TranscriptPart: v}
	d.render(ctx, w, http.StatusOK, pg)
}
