package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// ADR-031 slice S4: the per-item expand of the production source. It answers TimelinePage.Expand ("<message id>" or
// "<message id>:<part id>") for an ADMITTED session only, with ONE native read of that message (a GET), and returns the
// collapsed detail of its tool parts through the same redact-then-cap step as the page.

// outputText is the text of a tool state's `output`: a string, or (never expected) any other JSON value as its compact
// text. An absent, null or empty output is "" (the part has no collapsed detail).
func outputText(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return ""
	}
	var s string
	if raw[0] == '"' && json.Unmarshal(raw, &s) == nil {
		return s
	}
	return string(raw)
}

// splitItem splits an expand target at its first colon.
func splitItem(item string) (message, part string, hasPart bool) {
	return strings.Cut(item, ":")
}

// openCodeExpand reads the one message and returns the output of its tool parts.
func (d *dashSource) openCodeExpand(ctx context.Context, c *opencode.Client, id string, page dashboard.TimelinePage) (dashboard.Timeline, error) {
	mid, pid, hasPart := splitItem(page.Expand)
	if !opencode.ValidID(mid, "msg") || (hasPart && !opencode.ValidID(pid, "prt")) {
		return dashboard.Timeline{}, dashboard.ErrNotFound
	}
	m, err := c.Message(ctx, id, mid)
	if err != nil {
		return dashboard.Timeline{}, notListed(err)
	}
	// never show a message other than the one asked for, nor one the native server says belongs to another session
	if m.Info.ID != mid || (m.Info.SessionID != "" && m.Info.SessionID != id) {
		return dashboard.Timeline{}, dashboard.ErrNotFound
	}
	var parts []dashboard.ExpandedPart
	found := !hasPart
	for _, raw := range m.Parts {
		var p struct {
			ID    string `json:"id"`
			Type  string `json:"type"`
			Tool  string `json:"tool"`
			State struct {
				Status string          `json:"status"`
				Title  string          `json:"title"`
				Output json.RawMessage `json:"output"`
			} `json:"state"`
		}
		if json.Unmarshal(raw, &p) != nil || p.Type != "tool" {
			continue
		}
		if hasPart && p.ID != pid {
			continue
		}
		found = true
		if text := outputText(p.State.Output); text != "" {
			parts = append(parts, dashboard.ExpandedPart{ID: p.ID, Type: p.Type, Tool: p.Tool, Status: p.State.Status, Title: p.State.Title, Kind: "output", Text: text})
		}
	}
	if !found {
		return dashboard.Timeline{}, dashboard.ErrNotFound
	}
	it := dashboard.NewExpandedItem(page.Redactor, mid, m.Info.Role, parts)
	return dashboard.Timeline{Expanded: &it}, nil
}

// claudeExpand returns the input of one Claude tool_use record (rec_<seq>); the history store keeps no tool output.
func (d *dashSource) claudeExpand(id string, page dashboard.TimelinePage) (dashboard.Timeline, error) {
	rec, _, hasPart := strings.Cut(page.Expand, ":")
	n, err := strconv.ParseInt(strings.TrimPrefix(rec, "rec_"), 10, 64)
	if hasPart || !strings.HasPrefix(rec, "rec_") || err != nil || n < 1 || strconv.FormatInt(n, 10) != strings.TrimPrefix(rec, "rec_") {
		return dashboard.Timeline{}, dashboard.ErrNotFound
	}
	if d.claudeH == nil {
		return dashboard.Timeline{}, dashboard.ErrNotFound
	}
	res, err := d.claudeH.History("claudecode:" + id)
	if err != nil {
		return dashboard.Timeline{}, err
	}
	for _, r := range res.Records {
		if r.Seq != n {
			continue
		}
		var parts []dashboard.ExpandedPart
		role := "assistant"
		switch {
		case r.Kind == claudecode.KindTurnStart:
			role = "user"
		case r.Kind == claudecode.KindAssistantBlock && r.Block != nil && r.Block.Type == "tool_use" && r.Block.Input != "":
			parts = append(parts, dashboard.ExpandedPart{ID: rec, Type: "tool", Tool: r.Block.Name, Kind: "input", Text: r.Block.Input})
		}
		it := dashboard.NewExpandedItem(page.Redactor, rec, role, parts)
		return dashboard.Timeline{Expanded: &it}, nil
	}
	return dashboard.Timeline{}, dashboard.ErrNotFound
}
