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

// D186 (task #2446): v0.1.0 has four relations; sharing a machine comes after v0.1.0 and has its own table (section 11) with its own three.
var adr044Cols = []string{"its owner", "their manager", "the administrator", "anyone else"}

var adr044ShareCols = []string{"the machine's owner", "a guest of the share", "anyone else"}

var adr044Words = map[string]bool{"yes": true, "logged": true, "told": true, "write": true, "no": true}

type adr044Row struct {
	name  string
	cells map[string]string
}

func adr044Table(t *testing.T) []adr044Row { return adr044TableOf(t, "who-table", adr044Cols) }

func adr044ShareTable(t *testing.T) []adr044Row {
	return adr044TableOf(t, "share-table", adr044ShareCols)
}

func adr044TableOf(t *testing.T, marker string, adr044Cols []string) []adr044Row {
	t.Helper()
	src := read(t, adr044)
	i, j := strings.Index(src, "<!-- "+marker+":begin -->"), strings.Index(src, "<!-- "+marker+":end -->")
	if i < 0 || j < i {
		t.Fatalf("the table must sit between <!-- %s:begin --> and <!-- %s:end -->", marker, marker)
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
		"act: set a person's share of the server", "act: change who manages whom",
	} {
		if !have[want] {
			t.Errorf("the table has no row %q", want)
		}
	}
}

func TestTheWhoSeesTableIsClosedByDefault(t *testing.T) {
	for _, r := range adr044Table(t) {
		if v := r.cells["anyone else"]; v != "no" {
			t.Errorf("row %q: anyone else must be no, got %q", r.name, v)
		}
		if strings.HasPrefix(r.name, "act:") {
			if v := r.cells["their manager"]; v != "no" {
				t.Errorf("row %q: a manager only looks, got %q", r.name, v)
			}
		}
		// D186: the rows about a share are not in the table of v0.1.0 (they are in the table of section 11)
		if strings.Contains(r.name, "a share") && !strings.Contains(r.name, "share of the server") || strings.Contains(r.name, "share one's") {
			t.Errorf("row %q is about a share: it belongs to the table of section 11 (after v0.1.0)", r.name)
		}
	}
}

// D186: sharing a machine is after v0.1.0, with its own table: a closed one, no agent runs there, only the machine's owner can be told by root.
func TestTheShareTableOfSection11IsClosedAndRunsNoAgent(t *testing.T) {
	src := read(t, adr044)
	if i, j := strings.Index(src, "<!-- share-table:begin -->"), strings.Index(src, "## 11. After v0.1.0"); j < 0 || i < j {
		t.Fatal("the table of a share must sit inside section 11, after v0.1.0")
	}
	rows := adr044ShareTable(t)
	if len(rows) != 8 {
		t.Fatalf("%d rows in the share table", len(rows))
	}
	for _, r := range rows {
		for _, c := range adr044ShareCols {
			if !adr044Words[r.cells[c]] {
				t.Errorf("row %q, column %q: %q is not a closed word", r.name, c, r.cells[c])
			}
		}
		if r.cells["anyone else"] != "no" {
			t.Errorf("row %q: anyone else must be no", r.name)
		}
		if r.name == "act: start an agent on a shared machine" {
			for _, c := range adr044ShareCols {
				if r.cells[c] != "no" {
					t.Errorf("D186: no agent runs on a shared machine, %q is %q", c, r.cells[c])
				}
			}
		}
		if r.cells["a guest of the share"] == "told" || (r.cells["the machine's owner"] == "yes" && strings.Contains(r.name, "files and output")) {
			t.Errorf("row %q: the owner is told (root), the guest is not", r.name)
		}
	}
	want := map[string][3]string{
		"see: state and job of a build or test there":      {"yes", "yes", "no"},
		"see: the guest's files and output on the machine": {"told", "yes", "no"},
		"see: a share and its terms":                       {"yes", "yes", "no"},
		"act: share one's own machine":                     {"yes", "no", "no"},
		"act: accept or refuse a share offered to oneself": {"no", "yes", "no"},
		"act: leave a share":                               {"no", "yes", "no"},
		"act: end a share":                                 {"yes", "no", "no"},
	}
	seen := 0
	for _, r := range rows {
		if w, ok := want[r.name]; ok {
			seen++
			for i, c := range adr044ShareCols {
				if r.cells[c] != w[i] {
					t.Errorf("row %q, column %q: %q, want %q", r.name, c, r.cells[c], w[i])
				}
			}
		}
	}
	if seen != len(want) {
		t.Errorf("found %d of the %d pinned share rows", seen, len(want))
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
func TestTheRowsOfStateJobResultsLimitsAndMachinesArePinned(t *testing.T) {
	want := map[string][4]string{ // owner, manager, administrator, anyone else
		"see: state":    {"yes", "yes", "yes", "no"},
		"see: job":      {"yes", "yes", "yes", "no"},
		"see: results":  {"yes", "yes", "yes", "no"},
		"see: limits":   {"yes", "yes", "yes", "no"},
		"see: machines": {"yes", "no", "yes", "no"},
		"act: set a person's share of the server": {"no", "no", "yes", "no"},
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

// D186 (task #2446) and the P3 of #2435: the split of v0.1.0 and after is said, the login is asked from the person, and the numbers and conditions the record states are pinned by their phrase.
func TestTheRecordSplitsV010AndAfterAndPinsItsNumbers(t *testing.T) {
	src := read(t, adr044)
	for _, w := range []string{
		"### 0.1 What v0.1.0 holds, and what comes after (D186)", "nobody's token or API key goes to a machine somebody else shares; nobody uses another person's login",
		"**no agent runs and nobody signs in**", "build, test and running the app", "each with their own container and their own sign-in", "joining one's own machines stays in",
		"**file sync**", "**remote commands**", "- **File sync:**", "- **Remote commands:**", "D186: on a machine somebody else shares **no agent runs and nobody signs in**; only **build, test and running the app**", "the first container there shows **\"This machine needs your sign-in\"**", "## 11. After v0.1.0: sharing a machine", "**v0.1.0 needs P0, P1, P2, P3, P6, P4 and P7, in this order**", "**before P4 starts**",
		"This machine needs your sign-in", "no token box in the console", "not stored or logged** by Cirak", "**another person there is asked for their own**", "never another person's default",
		"DQ-SU-13: a guest's Claude login on another person's machine (**answered by D186: no**)", "DQ-SU-7: the order, server share or own machines first (**answered by D186**)",
		"**Cirak itself holds none** of a guest's credential", "proposed in PR #2393", "the claims-only fallback",
		// the numbers and conditions of the record (P3-5 of #2435): a change of any of them must change this test too
		"caches the answer for at most 60 seconds", "**a manager nine levels above a person does not see them**", "`directory.max_depth`, default 8,", "running work gets 30 minutes", "**re-asked every hour**",
		"**No view of another person's work is served from an answer older than 60 seconds**",
	} {
		if !strings.Contains(src, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
	for _, bad := range []string{"after one sentence that the machine's owner could reach that login", "the guest signs in there", "would make a share useless", "may be allowed", "Date: 2026-12-28. Status", "`f2911209` (2026-12-28):"} {
		if strings.Contains(src, bad) {
			t.Errorf("the record still says %q", bad)
		}
	}
	// the share lives in section 11 and nowhere before it
	i := strings.Index(src, "## 11. After v0.1.0")
	for _, w := range []string{"1. **Offer**", "**The guest's yes.**", "11.2 The steps"} {
		if k := strings.Index(src, w); k < 0 || k < i {
			t.Errorf("%q must be in section 11", w)
		}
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
