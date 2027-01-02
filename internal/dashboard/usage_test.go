package dashboard

// ADR-023 Amendment A2 section 8 S5 (D75 item 3): tokens and cost per session and execution where the harness declares them, and the branch and
// HEAD chip. A value that is not declared shows the dash (never zero, never a guess), a hostile number is read as not declared, and the branch and HEAD
// pass the page's redactor like every other free-text field.

import (
	"math"
	"net/http"
	"os"
	"strings"
	"testing"
)

func i64(v int64) *int64     { return &v }
func f64(v float64) *float64 { return &v }

func TestS5UndeclaredValuesAreTheDashNeverZero(t *testing.T) {
	for _, u := range []*Usage{nil, {}} {
		if got := tokensText(u); got != noValue {
			t.Errorf("tokensText(%+v) = %q, want the dash", u, got)
		}
		if got := costText(u); got != noValue {
			t.Errorf("costText(%+v) = %q, want the dash", u, got)
		}
	}
	if got := branchText("", ""); got != noValue {
		t.Errorf("branchText empty = %q", got)
	}
	// a DECLARED zero is a zero, not a dash
	if got := costText(&Usage{Cost: f64(0)}); got != "0" {
		t.Errorf("a declared cost of 0 shows %q, want 0", got)
	}
	if got := tokensText(&Usage{Input: i64(0)}); got != "0 in" {
		t.Errorf("a declared 0 input shows %q", got)
	}
	// only the declared parts are listed; an undeclared part is omitted, not zero-filled
	if got := tokensText(&Usage{Input: i64(1500), Output: i64(2)}); got != "1.5k in, 2 out" {
		t.Errorf("tokensText = %q", got)
	}
}

func TestS5AHostileNumberIsReadAsNotDeclared(t *testing.T) {
	for name, u := range map[string]*Usage{
		"negative": {Input: i64(-1), Cost: f64(-0.5)},
		"huge":     {Input: i64(math.MaxInt64), Cost: f64(1e30)},
		"nan":      {Cost: f64(math.NaN())},
		"inf":      {Cost: f64(math.Inf(1))},
	} {
		if got := tokensText(u); got != noValue {
			t.Errorf("%s: tokensText = %q, want the dash", name, got)
		}
		if got := costText(u); got != noValue {
			t.Errorf("%s: costText = %q, want the dash", name, got)
		}
	}
	// one good field survives next to a hostile one
	if got := tokensText(&Usage{Input: i64(-5), Output: i64(7)}); got != "7 out" {
		t.Errorf("tokensText = %q, want only the sane part", got)
	}
}

func TestS5CostSignOnlyWhenTheHarnessStatesTheUnit(t *testing.T) {
	if got := costText(&Usage{Cost: f64(0.0412), CostUnit: "USD"}); got != "$0.0412" {
		t.Errorf("USD cost = %q", got)
	}
	if got := costText(&Usage{Cost: f64(0.0412)}); got != "0.0412" || strings.Contains(got, "$") {
		t.Errorf("a cost without a stated unit = %q, want no currency sign", got)
	}
	if got := costText(&Usage{Cost: f64(1), CostUnit: "EUR<script>"}); got != "1" {
		t.Errorf("an unknown unit is dropped, got %q", got)
	}
}

func TestS5APartialSumSaysSo(t *testing.T) {
	if got := tokensText(&Usage{Input: i64(10), Partial: true}); !strings.Contains(got, "newest messages") {
		t.Errorf("a partial sum must say so: %q", got)
	}
	if got := costText(&Usage{Cost: f64(1), Partial: true}); !strings.Contains(got, "newest messages") {
		t.Errorf("a partial cost must say so: %q", got)
	}
	if got := tokensText(&Usage{Input: i64(10)}); strings.Contains(got, "newest") {
		t.Errorf("a complete sum must not say partial: %q", got)
	}
}

func TestS5BranchChipForms(t *testing.T) {
	for _, c := range []struct{ b, h, want string }{
		{"main", "0123456789abcdef0123", "main @ 0123456789ab"},
		{"main", "", "main"},
		{"", "0123456789abcdef", "0123456789ab"},
		{"", "", noValue},
	} {
		if got := branchText(c.b, c.h); got != c.want {
			t.Errorf("branchText(%q,%q) = %q, want %q", c.b, c.h, got, c.want)
		}
	}
}

// usageSource is a one-session source whose session carries the S5 fields.
func usageSource(mut func(*Session, *[]Execution)) *fakeSource {
	rows := v2Rows()
	s := rows[0]
	execs := v3Execs()
	if mut != nil {
		mut(&s, &execs)
	}
	return &fakeSource{rows: []Session{s}, details: map[string]SessionDetail{"opencode/" + s.ID: {Session: s, Executions: execs}}}
}

func usageGet(t *testing.T, h http.Handler, path string) string {
	t.Helper()
	code, body, _ := v2Get(t, h, path)
	if code != 200 {
		t.Fatalf("GET %s = %d", path, code)
	}
	return body
}

func TestS5DetailListAndTwinShowDeclaredValuesAndTheDashOtherwise(t *testing.T) {
	declared := usageSource(func(s *Session, ex *[]Execution) {
		s.Usage = &Usage{Input: i64(12300), Output: i64(450), Cost: f64(0.5), CostUnit: "USD"}
		s.Branch, s.Head = "feat/x", "0123456789abcdef0123456789abcdef01234567"
		(*ex)[0].Usage = &Usage{Cost: f64(0.25), CostUnit: "USD"}
	})
	h := v2Handler(declared)
	page := usageGet(t, h, "/session/opencode/"+declared.rows[0].ID+"/details")
	for _, want := range []string{"Tokens 12.3k in, 450 out", "Cost $0.5", "feat/x @ 0123456789ab", `id="h-branch"`, "Cost $0.25"} {
		if !strings.Contains(page, want) {
			t.Errorf("detail page misses %q", want)
		}
	}
	list := usageGet(t, h, "/sessions")
	if !strings.Contains(list, "Tokens 12.3k in, 450 out, cost $0.5, branch feat/x @ 0123456789ab") {
		t.Errorf("the list line is missing or wrong")
	}
	twin := usageGet(t, h, "/api/state")
	for _, want := range []string{`"tokens_text":"12.3k in, 450 out"`, `"cost_text":"$0.5"`, `"branch_text":"feat/x @ 0123456789ab"`} {
		if !strings.Contains(twin, want) {
			t.Errorf("JSON twin misses %s", want)
		}
	}

	none := v2Handler(usageSource(nil))
	if p := usageGet(t, none, "/api/state"); !strings.Contains(p, `"tokens_text":"—"`) && !strings.Contains(p, `"tokens_text":"—"`) {
		t.Errorf("an undeclared session must show the dash in the twin: %s", p)
	}
	page = usageGet(t, none, "/session/opencode/"+declared.rows[0].ID+"/details")
	if !strings.Contains(page, "Tokens —") || !strings.Contains(page, "Cost —") {
		t.Errorf("an undeclared session must show the dash chips")
	}
	if strings.Contains(page, "Cost 0") || strings.Contains(page, "Tokens 0") {
		t.Errorf("an undeclared value must never be zero-filled")
	}
	// an execution without a declared usage shows no usage text at all
	if strings.Count(page, `<span class="label">Cost `) != 0 {
		t.Errorf("an execution row shows a cost the harness did not declare")
	}
}

func TestS5BranchAndHeadAreRedactedAndCapped(t *testing.T) {
	red, err := NewRedactor([]string{`corp-[0-9a-f]{16}`})
	if err != nil {
		t.Fatal(err)
	}
	row := toRow(Session{Harness: "opencode", ID: "ses_a", Branch: "fix/corp-0123456789abcdef-<img src=x>", Head: strings.Repeat("a", 200)})
	redactRow(red, &row)
	if strings.Contains(row.BranchText, "corp-0123456789abcdef") {
		t.Errorf("a secret-shaped branch name reached the chip: %q", row.BranchText)
	}
	if len([]rune(row.Branch)) > maxBranchRunes+1 || len([]rune(row.Head)) > maxHeadRunes+1 {
		t.Errorf("branch %d / head %d runes exceed the caps", len([]rune(row.Branch)), len([]rune(row.Head)))
	}
	// the template escapes it: no markup reaches the page
	h := NewHandlerOptions(&fakeSource{rows: []Session{{Harness: "opencode", ID: "ses_a", Branch: "<script>alert(1)</script>", Head: "abc"}}}, nil, func() Options { o := v2Opts(); o.Redactor = red; return o }())
	if p := usageGet(t, h, "/sessions"); strings.Contains(p, "<script>alert(1)") {
		t.Errorf("a branch name was rendered as markup")
	}
}

func TestS5NarrowScreenChipsWrapAndNothingScripted(t *testing.T) {
	// 390 px: a long branch or figure must wrap inside the chip row, never push the page wider than the viewport.
	css := readCSS(t, "assets/dashboard.css")
	var wrap, row bool
	for _, r := range flatRules(css) {
		if r.Sel == ".chip--wrap" && strings.Contains(r.Body, "white-space: normal") && strings.Contains(r.Body, "overflow-wrap: anywhere") && strings.Contains(r.Body, "max-width: 100%") {
			wrap = true
		}
		if r.Sel == ".head-chips" && strings.Contains(r.Body, "flex-wrap: wrap") {
			row = true
		}
	}
	if !wrap || !row {
		t.Errorf("the S5 chips need .chip--wrap (normal white-space, overflow-wrap anywhere, max-width 100%%) inside a wrapping .head-chips (wrap=%v row=%v)", wrap, row)
	}
	b, err := os.ReadFile("shell.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{`id="h-tokens"`, `id="h-cost"`, `id="h-branch"`} {
		i := strings.Index(string(b), id)
		if i < 0 || !strings.Contains(string(b)[i-60:i], "chip--wrap") {
			t.Errorf("the chip %s must carry chip--wrap", id)
		}
	}
}
