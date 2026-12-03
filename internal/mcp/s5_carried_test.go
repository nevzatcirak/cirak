package mcp

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// #814 P3-1: the expand link the page builds for a Claude tool part is the one the source answers. The test follows the page's
// own link through the real handler and the real source (it used to be `.../item/rec_2:rec_2`, which the source refused).
func TestTheClaudeTimelinePagesOwnExpandLinkIsAnswered(t *testing.T) {
	s, _ := newDashServer(t, []string{dashClaude}, nil)
	f := newFakeClaude()
	at0 := time.Unix(1_700_000_100, 0).UTC()
	f.history = claudecode.ReadResult{Records: []claudecode.Record{
		{V: 1, Seq: 1, At: at0, ExecutionID: "e1", Kind: claudecode.KindTurnStart, Prompt: "p"},
		{V: 1, Seq: 2, At: at0, ExecutionID: "e1", Kind: claudecode.KindAssistantBlock, Block: &claudecode.Block{Type: "tool_use", Name: "Bash", Input: "echo " + s4Ghp}},
	}}
	cc := &countingClaude{fakeClaude: f}
	s.Claude = cc
	h := dashboard.NewHandlerOptions(s.DashboardSource(nil), nil, dashboard.Options{})
	get := func(target string) (int, string) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		return rec.Code, rec.Body.String()
	}
	uuid := strings.TrimPrefix(dashClaude, "claudecode:")
	code, page := get("/session/claudecode/" + uuid + "/timeline")
	if code != 200 {
		t.Fatalf("page: %d", code)
	}
	links := regexp.MustCompile(`href="(/session/claudecode/[^"]+/timeline/item/[^"]+)"`).FindAllStringSubmatch(page, -1)
	if len(links) != 1 {
		t.Fatalf("expand links on the page: %v", links)
	}
	before := cc.histories
	code, body := get(strings.ReplaceAll(links[0][1], "&amp;", "&"))
	if code != 200 || !strings.Contains(body, "[redacted]") || strings.Contains(body, "ghp_") {
		t.Fatalf("the page's own expand link %q: %d\n%s", links[0][1], code, body)
	}
	// #814 P3-3 (declined as a change, pinned as a bound): an expand reads the history store ONCE, and the store read itself is
	// bounded (Store.MaxReadBytes, 16 MiB): there is no single-record read in the adapter
	if cc.histories-before != 1 {
		t.Fatalf("an expand read the history %d times, want once", cc.histories-before)
	}
}
