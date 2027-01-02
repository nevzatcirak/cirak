package releasecheck

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	adaptersclaude "github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/archives"
	"github.com/nevzatcirak/cirak/internal/cleanup"
	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/projects"
)

// NOTES-31 (task #2997): the rc.31 part of docs/RELEASE_NOTES.md is written for a person, in the shape of rc.30's, says what is on main and names no setting that does not exist.

func rc31Part(t *testing.T) string {
	t.Helper()
	src := read(t, releaseNotes)
	i, j := strings.Index(src, "\n## v0.1.0-rc.31"), strings.Index(src, "\n## v0.1.0-rc.30")
	if i < 0 || j < i {
		t.Fatal("the rc.31 part must come before rc.30")
	}
	return src[i:j]
}

func TestTheRc31PartHasTheFiveHeadingsInOrderAndSaysTheWayUpFirst(t *testing.T) {
	part := rc31Part(t)
	last := -1
	for _, h := range []string{"### Before you upgrade", "### What you will see", "### What is off in this release", "### Going back to rc.30", "### Known limits"} {
		i := strings.Index(part, h)
		if i < 0 || i < last {
			t.Fatalf("the rc.31 part lacks %q, or has it out of order", h)
		}
		last = i
	}
	up := part[strings.Index(part, "### Before you upgrade"):strings.Index(part, "### What you will see")]
	for _, w := range []string{"From rc.30, `cirak upgrade --channel rc` asks the new program first", "adds no setting to the configuration file", "`CIRAK_APPS`", "outside** `CIRAK_DATA`",
		"first-install.sh upgrade --image", "--apps-dir DIR", "--set-apps-dir DIR", "there is no new key"} {
		if !strings.Contains(up, w) {
			t.Errorf("the way up does not say %q", w)
		}
	}
}

func TestTheRc31PartSaysEachThingAPersonWillFind(t *testing.T) {
	part := rc31Part(t)
	for _, w := range []string{"**Home is one table on a wide screen.**", "\"Show all\"", "**The bar at the bottom of a phone.**", "`9+`", "**Faces for every name.**", "all eighteen",
		"**A Turkish title chooses the agent's name too.**", "**The console in Turkish, further.**", "**An agent's page says why it is empty.**",
		"**The page that removes a project works.**", "**The workspaces page names the agents of a sleeping workspace.**", "is never shown as an agent's job", "a branch name (`cirak/shannon`) or a path", "**Archives can delete themselves.**", "After 90 days", "`archives-policy.json`",
		"`get_agent_diff`", "`diff_changed`", "`catch_up_branch`", "`publish_remote_changed`", "**A question stands in the page.**", "**Room is said before a start.**",
		"`workspace_quota`", "`workspace_disk_full`", "**The first install brings Cirak's parts.**",
		"**The login page**", "**Several users**", "**A file for an agent**", "**Kubernetes workspaces**", "**your own machines**",
	} {
		if !strings.Contains(part, w) {
			t.Errorf("the rc.31 part does not say %q", w)
		}
	}
	if strings.Contains(rc30Part(t), "get_agent_diff") {
		t.Error("what is new in rc.31 was written into rc.30, which is cut")
	}
	src := read(t, releaseNotes)
	if !strings.Contains(src, "## v0.1.0-rc.30 (released 31 December)") || !strings.Contains(src, "## v0.1.0-rc.31 (released 31 December)") || strings.Count(src, "(not cut yet") != 1 {
		t.Error("rc.30 and rc.31 are released (rc.31 is tagged at 477fbe60) and only one part is not cut yet")
	}
	// NOTES-31d (#3039, E's read #3033): the four wordings that did not match the page or the scripts
	part = rc31Part(t)
	for _, w := range []string{`A "Projects" row with "All agents" and one link per project`, `"Show all" and the number`, `"Keep it running" when you were stopping a workspace, "Keep it" for the rest`, `The compose file refuses to start until the line is set (a Bridge started without the parts could not remove, export or publish from a workspace)`} {
		if !strings.Contains(part, w) {
			t.Errorf("the rc.31 part does not say %q", w)
		}
	}
	// FIX-3047 (#3055, E's #3048): the filter sentence stands before what waits for you, starts with a capital, and the question's answers are the buttons that answer
	for _, w := range []string{`. A "Projects" row with "All agents" and one link per project filters by project`, `ask beside the button, you answer with Stop, Stop anyway, Clear or Delete, and the focus is on the safe answer. Escape cancels each of them`, `Stop, Stop anyway, Clear or Delete`} {
		if !strings.Contains(part, w) {
			t.Errorf("the rc.31 part does not say %q", w)
		}
	}
	if i, j := strings.Index(part, `A "Projects" row`), strings.Index(part, "what waits for you stays above the table"); i < 0 || j < 0 || i > j {
		t.Error("the filter sentence must stand before \"what waits for you stays above the table\"")
	}
	// the rc.32 part holds what merged after the tag (#3010 MODEL-PER-AGENT, #3029 RUN-ANSWERS) and no longer says it is empty
	src2 := read(t, releaseNotes)
	a, b2 := strings.Index(src2, "\n## v0.1.0-rc.32"), strings.Index(src2, "\n## v0.1.0-rc.31")
	if a < 0 || b2 < a {
		t.Fatal("the rc.32 part must stand before rc.31")
	}
	p32 := src2[a:b2]
	if strings.Contains(p32, "Nothing is in it yet") {
		t.Error("the rc.32 part still says it is empty")
	}
	for _, w := range []string{"`default`, `opus`, `sonnet` or `haiku`", "`get_harness_capabilities`", "`harness.claude.models`", "`max_minutes`", "`title_note`"} {
		if !strings.Contains(p32, w) {
			t.Errorf("the rc.32 part does not say %q", w)
		}
	}
	for _, not := range []string{`"Show only" links`, `Clear downloads, Delete a secret`, `Without it a workspace starts, but cannot be removed`} {
		if strings.Contains(part, not) {
			t.Errorf("the rc.31 part still says %q", not)
		}
	}
}

func TestTheRc31PartHoldsNoInnerName(t *testing.T) {
	part := rc31Part(t)
	for _, re := range []string{`ADR-\d+`, `\bD\d{2,3}\b`, `(?i)task #\d+`, `#\d{3,5}`, `internal/`, `\.go:\d+`, `UNVERIFIED`, `\bHP\d\b`, `\bS\d[ab]?\b`, `\bDOCKER-\d`, `\b(ONE-LIST|PHONE-BAR|HOME-LIST|LANG-\d|ROOM|AGENT-DIFF|BRANCH-CATCH-UP|NAMES-TR|CONFIRM-IN-PAGE|ARCHIVE-POLICY)\b`} {
		if m := regexp.MustCompile(re).FindString(part); m != "" {
			t.Errorf("the rc.31 part holds an inner name: %q", m)
		}
	}
}

func TestTheRc31PartNamesOnlySettingsThatExist(t *testing.T) {
	part := rc31Part(t)
	paths := map[string]bool{}
	for _, k := range config.Keys {
		paths[k.Path] = true
	}
	n := 0
	for _, m := range regexp.MustCompile("`((?:acl|projects|lifecycle|overlay|writer|token|machines|workspace|console|server|auth|harness|publish|node|settings|limits|liveness|dashboard|doctor)\\.[a-z_.]+)`").FindAllStringSubmatch(part, -1) {
		if strings.HasSuffix(m[1], ".json") { // a file of a folder, not a setting (projects.json)
			continue
		}
		n++
		if !paths[m[1]] {
			t.Errorf("the rc.31 part names a setting that does not exist: %s", m[1])
		}
	}
	if n < 3 {
		t.Errorf("the rc.31 part names %d settings", n)
	}
}

// FIX-3011 (D's P3-2 of #3013): the numbers the part names are the numbers of the code, not only the words around them.
func TestTheRc31PartNamesTheNumbersTheCodeHas(t *testing.T) {
	part := rc31Part(t)
	num := func(src, re string) string {
		m := regexp.MustCompile(re).FindStringSubmatch(src)
		if m == nil {
			t.Fatalf("the code no longer has %s", re)
		}
		return m[1]
	}
	rows := num(read(t, "internal/dashboard/home.go"), `const maxHomeRows = (\d+)`)
	badge := num(read(t, "internal/dashboard/navigation.go"), `navBadgeMax\s*= (\d+)`)
	diff := mcp.AgentDiffPageMax >> 10
	css := read(t, "internal/dashboard/assets/dashboard.css")
	wide := num(css, `@media \(min-width: (\d+)px\) \{\n\s*\.home-table \{ display: block`)
	for _, w := range []string{
		"at most " + rows + " rows", "`" + badge + "+`", "past " + wordOf(badge), "pages of at most " + strconv.Itoa(diff) + " KiB", "From " + wide + " pixels wide",
		"Under 60 rem",
	} {
		if !strings.Contains(part, w) {
			t.Errorf("the rc.31 part does not say %q, and the code has it so", w)
		}
	}
	if !strings.Contains(css, "(max-width: 60rem)") {
		t.Error("the bar of a phone is no longer under 60 rem")
	}
	if n := len(regexp.MustCompile(`(?m)^[^\n]*\.svg$`).FindAllString(listFaces(t), -1)); n != 18 || !strings.Contains(part, "all eighteen") {
		t.Errorf("the part says all eighteen faces and the folder has %d", n)
	}
}

func wordOf(n string) string {
	return map[string]string{"9": "nine"}[n]
}

func listFaces(t *testing.T) string {
	t.Helper()
	es, err := os.ReadDir("../dashboard/assets/faces")
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, e := range es {
		b.WriteString(e.Name() + "\n")
	}
	return b.String()
}

// NOTES-31b (task #3030): the paragraphs for what came in since the first text are there, their words are the page's words, and their numbers and file names are the code's.
func TestTheRc31PartSaysWhatCameInSinceTheFirstText(t *testing.T) {
	part := rc31Part(t)
	for _, w := range []string{
		"**Cirak's settings have a Change button.**", "**the operator sets two things**", "`settings.dir`", "`console.settings_socket`", "for the Bridge and for the console", "has no Change button", "a second yes",
		"**How long agents work is set in the console.**", "`limits.claude_worker_max_turns`", "`limits.claude_worker_run_max`",
		"**Your Claude login has ended, said in words.**", "`claude_login_ended`",
		"**Yarn and pnpm install in a workspace, and a run that ran out of memory says so.**", "`registry.yarnpkg.com`", "It ran out of memory (2 GB)",
		"**Chat asks for a clean-up and you say yes.**", "`request_cleanup`", "`get_cleanup_request`",
		"**The word \"cirak\" leads Home.**",
		"**Every new or changed setting, file and folder, for the upgrade script:**", "owner uid 65532", "mode 0755", "mode 0600", "`archives-policy.json`", "`cleanup_requests.json`",
		"after you set how long agents work", "refuses a file that holds `common`",
		"a row says \"Not set up for changes\"", "says \"Set where Cirak is started\"", "says \"Locked by the operator\"", "`" + cleanup.FileName + "`** in `projects.registry_dir`", "`" + archives.PolicyFile + "`** in `workspace.artifact_dir`",
	} {
		if !strings.Contains(part, w) {
			t.Errorf("the rc.31 part does not say %q", w)
		}
	}
	// the words of the page the paragraph quotes are the catalogue's
	en := read(t, "internal/i18n/locales/en.json")
	for _, w := range []string{"Not set up for changes", "Set where Cirak is started", "Locked by the operator", "Cirak's settings", "Waiting for you"} {
		if strings.Contains(part, "\""+w+"\"") && !strings.Contains(en, "\""+w) && !strings.Contains(en, ": \""+w) {
			t.Errorf("the part quotes %q and the catalogue has no such word", w)
		}
	}
	for _, key := range []string{`"skeys.state.no_settings_dir": "Not set up for changes"`, `"skeys.state.set_where_started": "Set where Cirak is started"`, `"skeys.state.locked_by_operator": "Locked by the operator"`} {
		if !strings.Contains(en, key) {
			t.Errorf("the catalogue no longer says %s", key)
		}
	}
	// the numbers and the names of files are the code's
	num := func(src, re string) string {
		m := regexp.MustCompile(re).FindStringSubmatch(src)
		if m == nil {
			t.Fatalf("the code no longer has %s", re)
		}
		return m[1]
	}
	wl := read(t, "internal/dashboard/worklimits.go")
	steps, hours := num(wl, `workMaxSteps\s*= (\d+)`), num(wl, `workMaxHours\s*= (\d+)`)
	sv := read(t, "internal/cleanup/service.go")
	perHour, pending, expiry := num(sv, `(?s)perHour\(\) int \{.*?return (\d+)\n\}`), num(sv, `(?s)pendingMax\(\) int \{.*?return (\d+)\n\}`), num(sv, `(?s)expiry\(\) time.Duration \{.*?return (\d+) \* time.Hour`)
	entries := num(read(t, "internal/cleanup/store.go"), `maxEntries\s*= (\d+)`)
	for _, w := range []string{"up to " + steps + ")", "up to " + hours + ")", "ceiling of a container run is " + hours + " hours", "ask " + perHour + " times an hour", "have " + pending + " waiting", "after " + expiry + " hours", "at most " + entries + " entries",
		"`" + archives.PolicyFile + "`", "`" + adaptersclaude.LoginEndedWord + "`", "`" + projects.FileName + "`"} {
		if !strings.Contains(part, w) {
			t.Errorf("the rc.31 part does not say %q, and the code has it so", w)
		}
	}
}

// FIX-3047-2 (#3063): the rc.32 part names AGENT-WIDE (an agent's page beside the list), says `execution.limits` is absent for a run the Bridge did not start, and says what `title` and `title_note` are.
func TestTheRc32PartHoldsTheAgentPageTheLimitsClauseAndTheTitleWords(t *testing.T) {
	src := read(t, releaseNotes)
	a, b := strings.Index(src, "\n## v0.1.0-rc.32"), strings.Index(src, "\n## v0.1.0-rc.31")
	if a < 0 || b < a {
		t.Fatal("the rc.32 part must stand before rc.31")
	}
	p := src[a:b]
	for _, w := range []string{
		"An agent's page stands beside the list of agents by project", "From 1000 pixels wide", "Projects, of a project's page and of History", "state, branch, time worked and cost",
		"the first request, with its day and time", "one row for each run, the 20 newest", "\"Its work\" shows only where a source gives an agent's work", "No setting changes",
		"`execution.limits` is absent", "a run it did not start (as after a restart)",
		"the answer's `title` stays empty unless something kept it, and `title_note` says why", "or it was not kept",
	} {
		if !strings.Contains(p, w) {
			t.Errorf("the rc.32 part does not say %q", w)
		}
	}
	if strings.Contains(p, "or it was lost") {
		t.Error("the rc.32 part says a title was \"lost\": the answer's own word is \"not kept\"")
	}
	for _, re := range []string{`ADR-\d+`, `\bD\d{2,3}\b`, `#\d{3,5}`, `internal/`, `AGENT-WIDE`} {
		if m := regexp.MustCompile(re).FindString(p); m != "" {
			t.Errorf("the rc.32 part holds an inner name: %q", m)
		}
	}
}
