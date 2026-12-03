package dashboard

import (
	"encoding/json"
	"strings"
	"testing"
)

// the expand route's data: same redactor, same cap, redact BEFORE the cut.
func TestExpandedPartRedactsThenCaps(t *testing.T) {
	secret := "AKIA" + strings.Repeat("Z", 16)
	text := strings.Repeat("o", TimelineTextBytes-9) + secret + " tail " + strings.Repeat("t", 500)
	p := NewExpandedPart(nil, ExpandedPart{ID: "prt_1", Type: "tool", Tool: "bash", Status: "completed", Kind: "output",
		Title: "echo " + plantedGhp, Text: text})
	if strings.Contains(p.Text, "AKIA") || strings.Contains(p.Text, "ZZZZ") || strings.Contains(p.Title, "ghp_") {
		t.Fatalf("a planted value survived: title %q text tail %q", p.Title, p.Text[len(p.Text)-30:])
	}
	if len(p.Text) > TimelineTextBytes || p.TruncatedBytes == 0 || p.Redactions != 2 {
		t.Fatalf("%d bytes, %d dropped, %d redactions", len(p.Text), p.TruncatedBytes, p.Redactions)
	}
}

func TestExpandedItemHonoursTheItemCaps(t *testing.T) {
	var parts []ExpandedPart
	for i := 0; i < 80; i++ {
		parts = append(parts, ExpandedPart{ID: "p", Type: "tool", Kind: "output", Text: strings.Repeat("<", TimelineTextBytes)})
	}
	it := NewExpandedItem(nil, "msg_1", "assistant", parts)
	b, _ := json.Marshal(it)
	if len(it.Parts) == 0 || len(it.Parts) > TimelineMaxParts || len(b) > TimelineItemMarshaledBytes || it.More+len(it.Parts) != 80 {
		t.Fatalf("%d parts, %d more, %d bytes", len(it.Parts), it.More, len(b))
	}
	text := 0
	for _, p := range it.Parts {
		text += len(p.Text)
	}
	if text > TimelineItemBytes {
		t.Fatalf("the texts of the item are %d bytes, over the %d budget", text, TimelineItemBytes)
	}
}
