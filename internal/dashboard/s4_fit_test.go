package dashboard

import (
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"testing"
)

// #804 P3-1: fitMarshaled used to re-marshal the WHOLE item after every dropped part, so an escape-heavy message cost
// O(parts x bytes) (about 200 ms for one such message, about 8 s for a hostile window). The fit is linear now: each part and
// diff is marshaled once and the sizes are summed. The test measures the bytes the fit allocates (a proxy for the
// marshaling work that does not depend on the machine's speed): the quadratic form allocated about 72 MiB here, the linear one about 13 MiB.
func TestFitMarshaledIsLinearForAnEscapeHeavyMessage(t *testing.T) {
	parts := make([]PartLine, TimelineMaxParts)
	for i := range parts {
		parts[i] = PartLine{ID: fmt.Sprintf("p%d", i), Type: "text", Text: strings.Repeat("<", TimelineTextBytes)} // ~48 KiB marshaled each
	}
	m := MessageItem{Role: "assistant", Parts: parts}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	fitMarshaled(&m)
	runtime.ReadMemStats(&after)
	if alloc := after.TotalAlloc - before.TotalAlloc; alloc > 24<<20 {
		t.Fatalf("fitMarshaled allocated %d MiB for one 50-part escape-heavy message: it is not linear", alloc>>20)
	}
	b, _ := json.Marshal(m)
	if len(b) > TimelineItemMarshaledBytes || !m.Truncated || len(m.Parts) == 0 || m.PartsMore+len(m.Parts) != TimelineMaxParts {
		t.Fatalf("fit: %d bytes, truncated %v, %d parts shown, %d more", len(b), m.Truncated, len(m.Parts), m.PartsMore)
	}
}

// the linear fit drops exactly what the quadratic one dropped: the same parts, then the same diffs, in the same order.
func fitMarshaledQuadratic(m *MessageItem) {
	for {
		b, err := json.Marshal(m)
		if err == nil && len(b) <= TimelineItemMarshaledBytes {
			return
		}
		switch {
		case len(m.Parts) > 0:
			m.Parts = m.Parts[:len(m.Parts)-1]
			m.PartsMore++
		case len(m.Diffs) > 0:
			m.Diffs = m.Diffs[:len(m.Diffs)-1]
			m.DiffsMore++
		default:
			return
		}
		m.Truncated = true
	}
}

func TestFitMarshaledMatchesTheReferenceFit(t *testing.T) {
	esc := []string{"<", "a", "&", "\x01", "é", `"`}
	for seed := 0; seed < 60; seed++ {
		var parts []PartLine
		for i := 0; i < 1+seed%50; i++ {
			unit := esc[(seed+i)%len(esc)]
			n := 200 + (seed*977+i*313)%TimelineTextBytes
			parts = append(parts, PartLine{ID: fmt.Sprintf("p%d", i), Type: "text", Title: strings.Repeat(unit, (seed+i)%500), Text: strings.Repeat(unit, n)})
		}
		var diffs []DiffLine
		for i := 0; i < (seed*7)%TimelineMaxDiffFiles; i++ {
			diffs = append(diffs, DiffLine{File: strings.Repeat(esc[(seed+i)%len(esc)], 1+(i*131)%1024), Additions: i, Deletions: seed})
		}
		if seed%9 == 0 { // diffs alone over the cap: the parts are all gone first
			parts = nil
			for i := 0; i < TimelineMaxDiffFiles; i++ {
				diffs = append(diffs, DiffLine{File: strings.Repeat("\x02", 1024)})
			}
		}
		a := MessageItem{Role: "user", DiffState: "changes", Parts: append([]PartLine(nil), parts...), Diffs: append([]DiffLine(nil), diffs...)}
		b := MessageItem{Role: "user", DiffState: "changes", Parts: append([]PartLine(nil), parts...), Diffs: append([]DiffLine(nil), diffs...)}
		fitMarshaled(&a)
		fitMarshaledQuadratic(&b)
		ja, _ := json.Marshal(a)
		jb, _ := json.Marshal(b)
		if string(ja) != string(jb) {
			t.Fatalf("seed %d: the linear fit differs from the reference (parts %d vs %d, diffs %d vs %d)", seed, len(a.Parts), len(b.Parts), len(a.Diffs), len(b.Diffs))
		}
	}
}
