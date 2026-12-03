package dashboard

// ExpandedPart is the collapsed detail of one part, shown behind the per-item expand route (ADR-031 section 4, item 4).
// Kind says what Text is: "output" (an OpenCode tool part's output) or "input" (a Claude tool_use input: its history store
// keeps no tool output). Text passes the redactor BEFORE its cap and is capped at TimelineTextBytes.
type ExpandedPart struct {
	ID             string `json:"id"`
	Type           string `json:"type"`
	Tool           string `json:"tool,omitempty"`
	Status         string `json:"status,omitempty"`
	Title          string `json:"title,omitempty"`
	Kind           string `json:"kind"`
	Text           string `json:"text,omitempty"`
	TruncatedBytes int    `json:"truncated_bytes,omitempty"`
	Redactions     int    `json:"redactions,omitempty"`
}

// ExpandedItem is the answer to an expand request: one message with the parts that have a collapsed detail.
type ExpandedItem struct {
	ID    string         `json:"id"`
	Role  string         `json:"role,omitempty"`
	Parts []ExpandedPart `json:"parts"`
	// More counts the parts left out to keep the item under its caps.
	More int `json:"more,omitempty"`
}

// NewExpandedPart builds one expanded part: the title and the text pass red (nil: the default list) BEFORE their caps, the
// text is cut to TimelineTextBytes ("truncated, N bytes more") and every other field to its own cap. It is the same
// redact-then-truncate step as NewMessageItem, with the same cap, so the expand route can never show more than the page.
func NewExpandedPart(red *Redactor, p ExpandedPart) ExpandedPart {
	var dropped, n, k int
	p.Text, dropped, n = redactCap(red, p.Text, TimelineTextBytes)
	p.TruncatedBytes = dropped
	p.Title, _, k = redactCap(red, p.Title, 512)
	p.Redactions = n + k
	p.Tool, _, k = redactCap(red, p.Tool, 128)
	p.Redactions += k
	p.Status, _, k = redactCap(red, p.Status, 64)
	p.Redactions += k
	p.ID, _ = CapText(p.ID, 128)
	p.Type, _ = CapText(p.Type, 64)
	p.Kind, _ = CapText(p.Kind, 16)
	return p
}

// NewExpandedItem builds the answer of an expand request from its parts: at most TimelineMaxParts parts, the texts of the
// whole item at most TimelineItemBytes (a part that would not fit is left out and counted in More), and the marshaled item
// at most TimelineItemMarshaledBytes, exactly as a message item.
func NewExpandedItem(red *Redactor, id, role string, parts []ExpandedPart) ExpandedItem {
	id, _ = CapText(id, 256)
	role, _ = CapText(role, 32)
	out := ExpandedItem{ID: id, Role: role, Parts: []ExpandedPart{}}
	budget := TimelineItemBytes
	for i, p := range parts {
		if i >= TimelineMaxParts {
			out.More += len(parts) - i
			break
		}
		p = NewExpandedPart(red, p)
		if len(p.Text) > budget {
			out.More++
			continue
		}
		budget -= len(p.Text)
		out.Parts = append(out.Parts, p)
	}
	for len(out.Parts) > 0 {
		if n, ok := marshaledLen(out); ok && n <= TimelineItemMarshaledBytes {
			break
		}
		out.Parts = out.Parts[:len(out.Parts)-1]
		out.More++
	}
	return out
}
