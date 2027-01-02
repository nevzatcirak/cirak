package dashboard

// ADR-023 A1.10 item 1 (slice S1): golden HTML snapshots of the pages and states this slice serves, with a fixed
// clock and a fixture source. A change to the markup shows up as a diff of a committed file. To accept an
// intended change run: go test ./internal/dashboard -run TestV2S1Golden -update-golden

import (
	"flag"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var updateGolden = flag.Bool("update-golden", false, "rewrite the golden HTML snapshots under testdata/golden")

func goldenPages(t *testing.T) map[string]string {
	t.Helper()
	pages := v2Pages(t)
	// The audit page with the feed on: one row of every kind of cell.
	opts := v2Opts()
	opts.Audit = fakeAuditOf(AuditEntry{Time: time.Date(2026, 11, 21, 17, 40, 0, 0, time.UTC), Event: "interrupt", Message: "interrupt",
		Attrs: []AuditAttr{{Key: "event", Value: "interrupt"}, {Key: "outcome", Value: "accepted"}, {Key: "session_id", Value: "ses_demo0001"}, {Key: "principal", Value: "operator"}, {Key: "reason", Value: "user"}}})
	_, body, _ := v2Get(t, NewHandlerOptions(&fakeSource{}, nil, opts), "/audit")
	pages["audit-on"] = body
	// The Claude detail page with the console's code-server deep link configured: the code link appears in the header
	// chips and the compact transcript from the history record is listed (desk items 1 and 2 of #1021).
	claudeCode := Session{Harness: "claudecode", ID: "claudecode-4e59c1bd", Title: "Docs pass", Root: "/srv/demo/work/site/docs", State: "unknown", LastActivity: v2Now.Add(-time.Hour)}
	claudeCodeDetail := SessionDetail{Session: claudeCode}
	codeLink := func(roots []string, root string) (string, bool) {
		if root == "/srv/demo/work/site/docs" {
			return "https://code.example.test/?folder=/srv/demo/work/site/docs", true
		}
		return "", false
	}
	_, pages["detail-claude-code"], _ = v2Get(t, NewHandlerOptions(
		&fakeSource{rows: []Session{claudeCode}, details: map[string]SessionDetail{"claudecode/claudecode-4e59c1bd": claudeCodeDetail},
			transcripts: map[string][]TranscriptLine{"claudecode/claudecode-4e59c1bd": {
				{Role: "user", Text: "Fix the flaky retry test", At: v2Now.Add(-2 * time.Hour)},
				{Role: "assistant", Text: "I changed the retry loop to back off and added a timeout.", At: v2Now.Add(-2*time.Hour + time.Minute)},
			}}},
		nil, Options{Now: func() time.Time { return v2Now }, CodeLink: codeLink}), "/session/claudecode/claudecode-4e59c1bd")
	// #1110: the full OpenCode session page (code link, terminal commands, timeline, working tree, turns), the page whose section spacing
	// the maintainer asked for; it is also the page the before/after screenshots of the PR show.
	ocLink := func(roots []string, root string) (string, bool) {
		if root == s2Session().Root {
			return "https://code.example.test/?folder=" + root, true
		}
		return "", false
	}
	_, pages["detail-opencode-full"], _ = v2Get(t, NewHandlerOptions(s2Source(nil, nil), nil, Options{Now: func() time.Time { return v2Now }, CodeLink: ocLink}),
		"/session/opencode/ses_demo0001/details")
	// The Overview with executions (D50, desk item 1): the hero figure, the stacked state bar with its legend and the
	// fleet timeline across all five execution states. Kept as its own golden next to the empty-state overview.html.
	_, pages["overview-executions"], _ = v2Get(t, v2Handler(ov4GoldenSource()), "/history")
	// ADR-023 A2 S5: the session page and the list with declared tokens, cost and branch and HEAD (the undeclared form is every other golden: the dash).
	declared := usageSource(func(s *Session, ex *[]Execution) {
		s.Usage = &Usage{Input: i64(12300), Output: i64(450), Reasoning: i64(0), Cost: f64(0.5), CostUnit: "USD"}
		s.Branch, s.Head = "feat/console-usage", "0123456789abcdef0123456789abcdef01234567"
		(*ex)[0].Usage = &Usage{Cost: f64(0.25), CostUnit: "USD"}
	})
	_, pages["detail-usage-declared"], _ = v2Get(t, v2Handler(declared), "/session/opencode/ses_demo0001"+"/details")
	_, pages["list-usage-declared"], _ = v2Get(t, v2Handler(declared), "/sessions")
	return pages
}

type fakeAuditEntries []AuditEntry

func (f fakeAuditEntries) Entries() []AuditEntry { return f }

func fakeAuditOf(e ...AuditEntry) AuditSource { return fakeAuditEntries(e) }

func TestV2S1GoldenSnapshots(t *testing.T) {
	dir := filepath.Join("testdata", "golden")
	pages := goldenPages(t)
	if *updateGolden {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, body := range pages {
			if err := os.WriteFile(filepath.Join(dir, name+".html"), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("no golden snapshots (run with -update-golden): %v", err)
	}
	if len(entries) != len(pages) {
		t.Errorf("%d golden files for %d pages", len(entries), len(pages))
	}
	for name, body := range pages {
		want, err := os.ReadFile(filepath.Join(dir, name+".html"))
		if err != nil {
			t.Errorf("%s: no golden file", name)
			continue
		}
		if string(want) != body {
			t.Errorf("%s: the rendered page differs from testdata/golden/%s.html (run with -update-golden if the change is intended)", name, name)
		}
	}
}

// The snapshots are produced with a fixed clock: two renders of one page are byte-identical.
func TestV2S1RenderIsDeterministic(t *testing.T) {
	a, b := goldenPages(t), goldenPages(t)
	for name := range a {
		if a[name] != b[name] {
			t.Errorf("%s: two renders differ", name)
		}
	}
	_, _, hdr := v2Get(t, v2Handler(&fakeSource{rows: v2Rows()}), "/")
	if hdr.Get("Content-Type") != "text/html; charset=utf-8" || hdr.Get("Cache-Control") != "no-store" {
		t.Errorf("headers: %v", hdr)
	}
	_ = http.StatusOK
}
