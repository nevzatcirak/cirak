package dashboard

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// LAYOUT-1 (#3088, D248): buttons and the sheet.

func TestTheButtonsAreFortyFourPixelsHighWithTheCornerOfTheFieldsAndARedRemove(t *testing.T) {
	css := cssComment.ReplaceAllString(readCSS(t, embeddedCSS), "")
	rules := map[string]string{}
	for _, r := range flatRules(css) {
		rules[r.Sel] = r.Body
	}
	if !strings.Contains(rules[".btn"], "min-height: var(--hit)") || !strings.Contains(rules[".btn"], "border-radius: var(--space-2)") {
		t.Errorf(".btn: %s", rules[".btn"])
	}
	if !regexp.MustCompile(`--hit:\s*44px`).MatchString(css) || !regexp.MustCompile(`--space-2:\s*8px`).MatchString(css) {
		t.Error("--hit is not 44 px or --space-2 is not 8 px")
	}
	if !strings.Contains(rules[".btn--danger"], "color: var(--error)") || !strings.Contains(rules[".btn--plain, .btn--danger"], "background: none") {
		t.Errorf("red text for removing: %q / %q", rules[".btn--danger"], rules[".btn--plain, .btn--danger"])
	}
	if !strings.Contains(rules[".btn:active"], "border-color: var(--primary)") || !strings.Contains(rules[".btn--primary:active"], "var(--primary-active)") {
		t.Error("the pressed state is not clear")
	}
	if !strings.Contains(rules[".btn--primary"], "background: var(--primary)") {
		t.Error("the filled button is not filled")
	}
}

func TestAnythingThatTakesSomethingAwayIsRedTextAndNeverTheFilledButton(t *testing.T) {
	for file, id := range map[string]string{"projects_remove.go": `id="pr-go"`, "workspaces.go": `id="ws-remove"`, "archived.go": `id="arc-delete"`, "projects_publish.go": `id="pub-forget-`, "profiles.go": `data-delete=`} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		m := regexp.MustCompile(`<button class="([^"]*)"[^>]*` + regexp.QuoteMeta(id)).FindStringSubmatch(string(b))
		if m == nil || m[1] != "btn btn--danger" {
			t.Errorf("%s %s: %v", file, id, m)
		}
	}
}

// a part of a page (a form, a list item, a footer; a section or a details once its forms are taken out, each form being a part of its own) has at most one filled button. The templates are read as
// text: the branches of one {{if}} ... {{else}} are alternatives, so the most of any one branch is what counts.
func TestAPartOfAPageHasAtMostOneFilledButton(t *testing.T) {
	entries, _ := os.ReadDir(".")
	filled := regexp.MustCompile(`class="[^"]*btn--primary[^"]*"`)
	form := regexp.MustCompile(`(?s)<form[ >].*?</form>`)
	join := regexp.MustCompile("`[ \\t]*\\+[^`\\n]*?\\+[ \\t]*`")
	most := func(p string) int {
		n := 0
		for _, branch := range strings.Split(p, "{{else") {
			if c := len(filled.FindAllString(branch, -1)); c > n {
				n = c
			}
		}
		return n
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		b, _ := os.ReadFile(e.Name())
		// B's P3-1 of #3096: a template split by "` + expr + `" is one template: the joins are taken out before the raw strings are read
		b = join.ReplaceAll(b, []byte("\n"))
		for _, m := range regexp.MustCompile("(?s)`[^`]*`").FindAll(b, -1) {
			for _, tag := range []string{"form", "li", "footer", "section", "details"} {
				for _, p := range regexp.MustCompile(`(?s)<`+tag+`[ >].*?</`+tag+`>`).FindAll(m, -1) {
					text := string(p)
					if tag == "section" || tag == "details" {
						text = form.ReplaceAllString(text, "")
					}
					if n := most(text); n > 1 {
						if len(text) > 120 {
							text = text[:120]
						}
						t.Errorf("%s: %d filled buttons in one <%s>: %s", e.Name(), n, tag, text)
					}
				}
			}
		}
	}
}

func TestTheSheetOpensFromTheLinksThatLeadToASmallFormPageAndOnlyThere(t *testing.T) {
	_, b := getProjects(t, removeModel(), "/projects/cirak")
	if !strings.Contains(b, `id="pr-link" href="/projects/cirak/remove" data-sheet="Close"`) || !strings.Contains(b, `<script src="/dashboard-sheet.js"></script>`) {
		t.Error("the project page does not open the removal in the sheet")
	}
	if strings.Index(b, `<script src="/dashboard-sheet.js">`) < strings.Index(b, `<script src="/dashboard-projects.js">`) {
		t.Error("the sheet script stands before the page's own")
	}
	m := removeModel()
	m.RemoveOn = false
	if _, b = getProjects(t, m, "/projects/cirak"); strings.Contains(b, "dashboard-sheet.js") || strings.Contains(b, "data-sheet") {
		t.Error("the sheet where there is nothing to open")
	}
	_, b = apGet(t, apSource(true), "/projects/api/old-tests/hopper", "")
	wantAll(t, "the agent's page", b, `href="/projects/api/old-tests/hopper/archive" data-sheet="Close"`, `<script src="/dashboard-sheet.js"></script>`)
	_, b = getProjects(t, removeModel(), "/projects/cirak/remove")
	if strings.Contains(b, "dashboard-sheet.js") {
		t.Error("the page of the form loads the sheet (it is the page the sheet shows)")
	}
}

func TestTheSheetHasItsOwnRulesAndSlidesFromTheRightOrUp(t *testing.T) {
	b, err := os.ReadFile("assets/dashboard-sheet.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	for _, want := range []string{"position: fixed; inset: 0 0 0 auto; width: min(100%, 30rem); height: 100dvh", "::backdrop", "inset: auto 0 0; width: 100%", "max-height: 92dvh", "border-radius: 18px 18px 0 0", "@keyframes sheet-side", "@keyframes sheet-below", "prefers-reduced-motion", "env(safe-area-inset-bottom)"} {
		if !strings.Contains(css, want) {
			t.Errorf("the sheet's rules lack %q", want)
		}
	}
	if strings.Contains(mustAsset(t, "assets/dashboard.css"), ".sheet") {
		t.Error("the sheet's rules are in the stylesheet every page loads")
	}
	if len(css) > 4096 {
		t.Errorf("%d bytes", len(css))
	}
}

func TestTheSheetsCloseWordIsInBothLanguages(t *testing.T) {
	if i18n.EN.T("sheet.close") != "Close" || i18n.TR.T("sheet.close") != "Kapat" {
		t.Error("the word")
	}
	_, b := getProjects(t, removeModel(), "/projects/cirak")
	if strings.Contains(b, `data-sheet="sheet.close"`) {
		t.Error("the key is shown")
	}
}

// part 2: Settings beside its list.

func TestSettingsRowsOpenBesideTheListOnAWideScreenAndAreLinksEverywhereElse(t *testing.T) {
	_, b := apGet(t, apSource(true), "/settings", "")
	wantAll(t, "Settings", b, `<div class="settings-split">`, `<div class="pane" id="pane"`, `href="/dashboard-sheet.css"`, `<script src="/dashboard-pane.js"></script>`, ` data-pane>`)
	if strings.Index(b, `id="pane"`) < strings.Index(b, `class="srows"`) {
		t.Error("the pane stands before the list")
	}
	if !strings.Contains(b, ` href="/`) || strings.Contains(b, `data-pane><span class="sname">Appearance`) {
		t.Error("rows")
	}
}

func TestThePaneScriptIsGetOnlyAndKeepsThePlainLinkWhenItCannot(t *testing.T) {
	js := mustAsset(t, "assets/dashboard-pane.js")
	for _, want := range []string{"min-width: 64rem", "wide.matches", "window.location.assign(a.href)", "redirect: 'error'", "aria-current", "!skip.test(src)"} {
		if !strings.Contains(js, want) {
			t.Errorf("the script lacks %q", want)
		}
	}
	if len(js) > 4096 {
		t.Errorf("%d bytes", len(js))
	}
	css := mustAsset(t, "assets/dashboard-sheet.css")
	for _, want := range []string{".settings-split", "grid-template-columns: minmax(16rem, 22rem) minmax(0, 1fr)", "min-width: 64rem", ".pane[hidden]"} {
		if !strings.Contains(css, want) {
			t.Errorf("the rules lack %q", want)
		}
	}
}

// LAYOUT-4 (#3131, D254 point 8): a project is one row: its name, one line on its state (waits for you, N agents work, asleep), the faces of its agents, a chevron on a wide page; no counts, no second line.
func TestAProjectIsOneRowWithOneLineOnItsStateAndTheFacesOfItsAgents(t *testing.T) {
	mk := func(name string, agents ...ProjectAgentRow) ProjectPageRow {
		r := projectRow(name)
		r.Workspaces = []ProjectWorkspaceRow{{Name: "main", State: "running", ID: "ws-aaaaaaaa", Agents: agents}}
		return r
	}
	m := ProjectPagesModel{Rows: []ProjectPageRow{
		mk("web", ProjectAgentRow{Name: "kindi", Waiting: true}, ProjectAgentRow{Name: "popper", Running: true}),
		mk("bills", ProjectAgentRow{Name: "shannon", Running: true}, ProjectAgentRow{Name: "harezmi", Running: true}),
		mk("mobile", ProjectAgentRow{Name: "lovelace"}),
		mk("crowd", ProjectAgentRow{Name: "kindi"}, ProjectAgentRow{Name: "popper"}, ProjectAgentRow{Name: "shannon"}, ProjectAgentRow{Name: "harezmi"}),
	}}
	_, b := getProjects(t, m, "/projects")
	for _, want := range []string{
		`<span class="prj-name">web</span><span class="prj-state"><span class="prj-dot prj-waits" aria-hidden="true"></span>Waits for you</span>`,
		`<span class="prj-name">bills</span><span class="prj-state"><span class="prj-dot prj-works" aria-hidden="true"></span>2 agents work</span>`,
		`<span class="prj-name">mobile</span><span class="prj-state">Asleep, wakes when there is work</span>`,
		`<span class="prj-chev" aria-hidden="true">`, `href="/dashboard-days.css"`} {
		if !strings.Contains(b, want) {
			t.Errorf("the list lacks %q", want)
		}
	}
	list := b[strings.Index(b, `id="pj-list"`):]
	list = list[:strings.Index(list, "</ul>")]
	if n := strings.Count(list, `class="prj-row"`); n != 4 || strings.Count(list, `<img class="face"`) != 2+2+1+maxCardFaces {
		t.Errorf("%d rows, %d faces (a project shows at most %d): %s", n, strings.Count(list, `<img class="face"`), maxCardFaces, list)
	}
	for _, bad := range []string{"workspace", "agents,", "<table", "sval"} {
		if strings.Contains(list, bad) {
			t.Errorf("the list still carries %q", bad)
		}
	}
	m.Rows[1].State = "clone_failed"
	if _, b := getProjects(t, m, "/projects"); !strings.Contains(b, `<span class="prj-dot prj-waits" aria-hidden="true"></span>The clone failed`) {
		t.Errorf("a failed clone is not the project's line")
	}
}

// LAYOUT-4 point 11 and 7: a date is on one line, a row is never underlined and hover stays in (hover: hover).
func TestTheDaysAndProjectsRulesKeepDatesWholeAndHoverOnlyWhereThereIsAMouse(t *testing.T) {
	css := mustAsset(t, "assets/dashboard-days.css")
	for _, want := range []string{".days-h {", "white-space: nowrap", ".days-end { flex: none;"} {
		if !strings.Contains(css, want) {
			t.Errorf("lacks %q", want)
		}
	}
	if strings.Contains(css, "underline") {
		t.Error("an underline on a row")
	}
	for _, line := range strings.Split(css, "\n") {
		if strings.Contains(line, ":hover") && !strings.HasPrefix(line, "  ") {
			t.Errorf("a hover rule outside @media (hover: hover): %s", line)
		}
	}
	if strings.Count(css, ":hover") != strings.Count(css, "@media (hover: hover)")*1 && strings.Count(css, ":hover") != 2 {
		t.Error("hover rules are not all inside the media query")
	}
}
