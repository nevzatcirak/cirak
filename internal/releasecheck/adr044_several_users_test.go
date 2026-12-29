package releasecheck

import (
	"regexp"
	"strings"
	"testing"
)

// SEVERAL-USERS (task #2355, #2362; D176, D179): ADR-044 holds ONE table of who sees and who acts, and a test can be made from it.
// This file is that test for the document: the table is parsed, its words are closed, and the rules the record states (closed by default,
// nobody but the owner acts on an agent, a secret is never read, the manager relation is not Cirak's to change) hold in every row.
// When the access code is built (slice P1 of the record) its table-driven test reads the same table.

const adr044 = "docs/adr/ADR-044-several-users.md"

var adr044Cols = []string{"its owner", "their manager", "the administrator", "owner of the machine", "a guest of the share", "anyone else"}

var adr044Words = map[string]bool{"yes": true, "logged": true, "told": true, "write": true, "no": true}

type adr044Row struct {
	name  string
	cells map[string]string
}

func adr044Table(t *testing.T) []adr044Row {
	t.Helper()
	src := read(t, adr044)
	i, j := strings.Index(src, "<!-- who-table:begin -->"), strings.Index(src, "<!-- who-table:end -->")
	if i < 0 || j < i {
		t.Fatal("the who-sees table must sit between <!-- who-table:begin --> and <!-- who-table:end -->")
	}
	var rows []adr044Row
	header := false
	for _, ln := range strings.Split(src[i:j], "\n") {
		if !strings.HasPrefix(ln, "|") || strings.HasPrefix(ln, "|---") || strings.HasPrefix(ln, "| ---") {
			continue
		}
		parts := strings.Split(strings.Trim(ln, "| "), "|")
		for k := range parts {
			parts[k] = strings.TrimSpace(strings.Trim(strings.TrimSpace(parts[k]), "`"))
		}
		if !header {
			header = true
			if len(parts) != len(adr044Cols)+1 {
				t.Fatalf("the header has %d columns, want %d", len(parts), len(adr044Cols)+1)
			}
			for k, c := range adr044Cols {
				if parts[k+1] != c {
					t.Fatalf("column %d is %q, want %q", k+1, parts[k+1], c)
				}
			}
			continue
		}
		if len(parts) != len(adr044Cols)+1 {
			t.Fatalf("row %q has %d cells, want %d", parts[0], len(parts), len(adr044Cols)+1)
		}
		r := adr044Row{name: parts[0], cells: map[string]string{}}
		for k, c := range adr044Cols {
			r.cells[c] = parts[k+1]
		}
		rows = append(rows, r)
	}
	return rows
}

func TestTheWhoSeesTableHasEveryRowAndOnlyClosedWords(t *testing.T) {
	rows := adr044Table(t)
	have := map[string]bool{}
	for _, r := range rows {
		have[r.name] = true
		for c, v := range r.cells {
			if !adr044Words[v] {
				t.Errorf("row %q, column %q: %q is not one of yes, logged, told, write, no", r.name, c, v)
			}
		}
	}
	for _, want := range []string{
		"see: state", "see: job", "see: conversation", "see: changes", "see: results", "see: secrets", "see: limits", "see: machines",
		"act: stop an agent", "act: send a message to an agent", "act: merge", "act: start an agent",
		"act: set a person's share of the server", "act: share one's own machine", "act: end a share",
		"see: a share and its terms", "act: accept or refuse a share offered to oneself", "act: leave a share",
		"act: change who manages whom",
	} {
		if !have[want] {
			t.Errorf("the table has no row %q", want)
		}
	}
}

func TestTheWhoSeesTableIsClosedByDefault(t *testing.T) {
	for _, r := range adr044Table(t) {
		if v := r.cells["a guest of the share"]; v != "no" && !strings.Contains(r.name, "share") {
			t.Errorf("row %q: a guest of a share is anyone else outside the rows about a share, got %q", r.name, v)
		}
		if v := r.cells["anyone else"]; v != "no" {
			t.Errorf("row %q: anyone else must be no, got %q", r.name, v)
		}
		if strings.HasPrefix(r.name, "act:") {
			if v := r.cells["their manager"]; v != "no" {
				t.Errorf("row %q: a manager only looks, got %q", r.name, v)
			}
			if v := r.cells["owner of the machine"]; v != "no" {
				t.Errorf("row %q: the owner of a machine acts only on the share, got %q", r.name, v)
			}
			if v := r.cells["a guest of the share"]; v != "no" && !strings.Contains(r.name, "share") {
				t.Errorf("row %q: a guest acts only on a share, got %q", r.name, v)
			}
		}
	}
}

func TestNobodyButTheOwnerActsOnAnAgentAndNobodyReadsASecret(t *testing.T) {
	for _, r := range adr044Table(t) {
		switch r.name {
		case "act: send a message to an agent", "act: merge", "act: start an agent":
			for _, c := range adr044Cols[1:] {
				if r.cells[c] != "no" {
					t.Errorf("row %q: %q must be no, got %q", r.name, c, r.cells[c])
				}
			}
			if r.cells["its owner"] != "yes" {
				t.Errorf("row %q: the owner acts", r.name)
			}
		case "see: secrets":
			if r.cells["its owner"] != "write" {
				t.Errorf("row %q: a secret is written and never read, even by its owner", r.name)
			}
			for _, c := range adr044Cols[1:] {
				if r.cells[c] != "no" {
					t.Errorf("row %q: %q must be no, got %q", r.name, c, r.cells[c])
				}
			}
		case "act: stop an agent":
			if r.cells["the administrator"] != "logged" {
				t.Errorf("row %q: an administrator's stop is written where the person sees it", r.name)
			}
		case "act: change who manages whom":
			for _, c := range adr044Cols {
				if r.cells[c] != "no" {
					t.Errorf("row %q: who manages whom is the identity provider's, %q must be no, got %q", r.name, c, r.cells[c])
				}
			}
		}
	}
}

func TestOpeningAnothersWorkIsWrittenWhereThatPersonSees(t *testing.T) {
	for _, r := range adr044Table(t) {
		if r.name != "see: conversation" && r.name != "see: changes" {
			continue
		}
		if r.cells["their manager"] != "logged" || r.cells["the administrator"] != "logged" {
			t.Errorf("row %q: a manager and an administrator who open it are logged", r.name)
		}
		if r.cells["owner of the machine"] != "told" {
			t.Errorf("row %q: the owner of the machine can read it with root; the guest is told, got %q", r.name, r.cells["owner of the machine"])
		}
	}
}

func TestTheRecordStatesItsRulesAndAnswersEveryQuestionWithARecommendation(t *testing.T) {
	src := read(t, adr044)
	for _, w := range []string{
		"closed by default", "the last administrator", "owners_not_supported", "fail closed",
		"Cirak places no Claude credential on any machine and keeps none (D185)", "CLAUDE_CONFIG_DIR", "Cirak does not read, copy or log the token", "never a Claude account",
		"UNVERIFIED", "D179", "D176", "D182", "D185", "Effective Oct 8, 2025", "not prohibited by the pages read",
		"already in `console.allowed_identities` (D43)", "no other first sign-in binds", "no manager sees anyone", "the task text included", "the agent's final answer", "refuses to start", "the provider's own ids", "never a Claude account",
	} {
		if !strings.Contains(src, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
	for _, bad := range []string{"**Allowed**", "Allowed by the pages", "swaps the credential", "puts the real credential on the request", "does not need DQ-3"} {
		if strings.Contains(src, bad) {
			t.Errorf("the record still says %q (reviews #2385 P2-4, P2-5, D185)", bad)
		}
	}
	dq := regexp.MustCompile(`(?m)^### (DQ-SU-\d+)\b`).FindAllStringSubmatchIndex(src, -1)
	if len(dq) < 10 {
		t.Fatalf("want at least 10 DESIGN-QUESTIONs, found %d", len(dq))
	}
	for k, m := range dq {
		end := len(src)
		if k+1 < len(dq) {
			end = dq[k+1][0]
		}
		if !strings.Contains(src[m[0]:end], "Recommendation:") {
			t.Errorf("%s has no Recommendation:", src[m[2]:m[3]])
		}
	}
}

// FIX-2376 (review #2385 P2-1, P2-2): the rows that no test pinned. A manager and an administrator see state, job, limits and results and nothing of the conversation unlogged;
// the machine's owner sees state, job, limits and machines; a guest has the rows about a share and nothing else; the share rows are the owner's and the guest's.
func TestTheRowsOfStateJobResultsLimitsMachinesAndShareArePinned(t *testing.T) {
	want := map[string][6]string{ // owner, manager, administrator, owner of the machine, guest, anyone else
		"see: state":                   {"yes", "yes", "yes", "yes", "no", "no"},
		"see: job":                     {"yes", "yes", "yes", "yes", "no", "no"},
		"see: results":                 {"yes", "yes", "yes", "no", "no", "no"},
		"see: limits":                  {"yes", "yes", "yes", "yes", "no", "no"},
		"see: machines":                {"yes", "no", "yes", "yes", "no", "no"},
		"see: a share and its terms":   {"yes", "no", "yes", "yes", "yes", "no"},
		"act: share one's own machine": {"yes", "no", "no", "no", "no", "no"},
		"act: accept or refuse a share offered to oneself": {"no", "no", "no", "no", "yes", "no"},
		"act: leave a share":                      {"no", "no", "no", "no", "yes", "no"},
		"act: end a share":                        {"yes", "no", "no", "no", "no", "no"},
		"act: set a person's share of the server": {"no", "no", "yes", "no", "no", "no"},
	}
	seen := 0
	for _, r := range adr044Table(t) {
		w, ok := want[r.name]
		if !ok {
			continue
		}
		seen++
		for i, c := range adr044Cols {
			if r.cells[c] != w[i] {
				t.Errorf("row %q, column %q: %q, want %q", r.name, c, r.cells[c], w[i])
			}
		}
	}
	if seen != len(want) {
		t.Errorf("found %d of the %d pinned rows", seen, len(want))
	}
}

func TestADescriptionOfTheRowsKeepsTheTaskTextAndTheFinalAnswerInTheConversation(t *testing.T) {
	src := read(t, adr044)
	i := strings.Index(src, "**job** is")
	if i < 0 {
		t.Fatal("the record does not define job")
	}
	def := src[i:]
	if j := strings.Index(def, "\n"); j > 0 {
		def = def[:j]
	}
	for _, w := range []string{"the title only", "the task text included", "the agent's final answer", "**results** are the pull request"} {
		if !strings.Contains(def, w) {
			t.Errorf("the definition of the rows lacks %q", w)
		}
	}
}
