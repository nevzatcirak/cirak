package dashboard

import (
	"testing"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// JOB-NO-SHA (#3128): on the live Home "Finished last" read "0b8fee6 Document owner notifications and align …": the line was a commit with its number in front, which says nothing to a
// person. The number goes from the line of a job; the subject stays. One rule (withoutCommitNumber) serves the last answer and the title.
func TestACommitNumberIsNotTheStartOfAJobLineOnHome(t *testing.T) {
	d := &dash{red: testRedactor()}
	for _, c := range []struct{ answer, want string }{
		{"0b8fee6 Document owner notifications and align the notes.", "Document owner notifications and align the notes."},
		{"`0b8fee6` Document owner notifications.", "Document owner notifications."},
		{"0b8fee6: Document owner notifications.", "Document owner notifications."},
		{"(0b8fee6) Document owner notifications.", "Document owner notifications."},
		{"[0b8fee6] Document owner notifications.", "Document owner notifications."},
		{"0b8fee6 - Document owner notifications.", "Document owner notifications."},
		{"0b8fee6a9d1c4e2f7a3b5c8d9e0f1a2b3c4d5e6f Document owner notifications.", "Document owner notifications."},
		{"0b8fee6\nFixed the sign-in.", "Fixed the sign-in."}, // a line that is only the number says nothing: the next line is the job
		// what is no commit number stays as it was
		{"Fixed the sign-in.", "Fixed the sign-in."},
		{"0b8fee Document the notes.", "0b8fee Document the notes."},                                                   // six characters: not a number git shows
		{"defaced the page with a stray rule.", "defaced the page with a stray rule."},                                 // letters only: a word
		{"1234567890 requests were counted.", "1234567890 requests were counted."},                                     // digits only, ten of them: a quantity, not a hash
		{"Revert 0b8fee6 and try again.", "Revert 0b8fee6 and try again."},                                             // a number inside a sentence is the sentence's
		{"0b8fee6a9d1c4e2f7a3b5c8d9e0f1a2b3c4d5e6f7 Document.", "0b8fee6a9d1c4e2f7a3b5c8d9e0f1a2b3c4d5e6f7 Document."}, // 41 characters: longer than any commit number
		{"0b8fee6ZZ Document.", "0b8fee6ZZ Document."},                                                                 // not a token of its own
	} {
		a := ProjectAgentRow{Name: "shannon", Directory: "/work/shannon", Branch: "cirak/shannon", Last: &AgentLast{Answer: c.answer}}
		if got := d.agentDid(a, "portal, main"); got != c.want {
			t.Errorf("answer %q: %q, want %q", c.answer, got, c.want)
		}
	}
	// the title Chat gave, the same rule
	a := ProjectAgentRow{Name: "shannon", Directory: "/work/shannon", Branch: "cirak/shannon", Title: "0b8fee6 Document owner notifications"}
	if got := d.agentDid(a, "portal, main"); got != "Document owner notifications" {
		t.Errorf("title: %q", got)
	}
	if got := agentJob(a); got != "Document owner notifications" {
		t.Errorf("job of the table: %q", got)
	}
}

// The same line, on Home, in both languages: the row's words are the agent's own and are not translated, the rest of the page is.
func TestTheFinishedLastLineHasNoCommitNumberInEitherLanguage(t *testing.T) {
	d := &dash{red: testRedactor()}
	for _, l := range []i18n.Lang{i18n.EN, i18n.TR} {
		a := ProjectAgentRow{Name: "shannon", Directory: "/work/shannon", Branch: "cirak/shannon", LastRun: hlNow, Last: &AgentLast{Answer: "0b8fee6 Document owner notifications and align the notes."}}
		m := ProjectPagesModel{}
		r := projectRow("portal")
		r.Workspaces = []ProjectWorkspaceRow{{Name: "main", State: "stopped", Agents: []ProjectAgentRow{a}}}
		m.Rows = append(m.Rows, r)
		last, _, _, _ := d.homeQuiet(l, m, hlNow)
		var quiet []string
		for _, v := range last {
			quiet = append(quiet, v.Quiet)
		}
		if len(quiet) != 1 || quiet[0] != "Document owner notifications and align the notes." {
			t.Errorf("%v: %q", l, quiet)
		}
	}
}
