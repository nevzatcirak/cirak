package dashboard

import (
	"encoding/json"
	"strings"
	"testing"
)

// #814 P3-2 / #815 P3-1 and #815 P3-2: the handler's second redaction pass covers EVERY text field it renders: the tool name
// and the status of a message part, the tool name, status and title of an expanded part (a Source that does not redact is the
// case), and NewMessageItem / NewExpandedPart redact the status as well.
func TestS5SecondPassRedactsToolAndStatusOfEveryRenderedPart(t *testing.T) {
	src := &tlSource{}
	src.build = func(p TimelinePage) (Timeline, error) {
		if p.Expand != "" {
			return Timeline{Expanded: &ExpandedItem{ID: "msg_a2", Role: "assistant", Parts: []ExpandedPart{{ID: "prt_a2", Type: "tool", Kind: "output",
				Tool: plantedGhp, Status: plantedAnt, Title: "t " + plantedAKIA, Text: "o " + plantedBearer}}}}, nil
		}
		m := MessageItem{Role: "assistant", Parts: []PartLine{{ID: "prt_a2", Type: "tool", Tool: plantedGhp, Status: plantedAnt, Title: "x", HasOutput: true}}}
		return Timeline{Items: []TimelineItem{{Source: SourceNative, Kind: "assistant_message", Time: s4At(1), TimeSource: "message_created", ID: "msg_a2", Pos: "msg_a2", Message: &m}}}, nil
	}
	h := s4Handler(src, nil)
	for _, target := range []string{s4Page, s4JSON, s4Expand} {
		code, body, _ := v2Get(t, h, target)
		if code != 200 {
			t.Fatalf("%s: %d", target, code)
		}
		s4Check(t, target, body)
	}
	// the item and the expanded part constructors redact the status too
	m := NewMessageItem(nil, "assistant", []PartLine{{ID: "p", Type: "tool", Tool: "bash", Status: plantedAnt}}, "", nil)
	e := NewExpandedPart(nil, ExpandedPart{ID: "p", Type: "tool", Tool: "bash", Status: plantedAnt, Kind: "output", Text: "x"})
	b, _ := json.Marshal([]any{m, e})
	if strings.Contains(string(b), "sk-ant-") {
		t.Fatalf("a status survived the constructors: %s", b)
	}
	if m.Redactions != 1 || e.Redactions != 1 {
		t.Fatalf("redaction counts %d %d, want 1 and 1", m.Redactions, e.Redactions)
	}
}
