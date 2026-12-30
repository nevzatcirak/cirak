package dashboard

import (
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// PUBLISH-PAGE (#2713, D210): Settings > GitHub as F-Publishing, F-Key and F-Key-None.

func pubKeyModel() ProjectPagesModel { // key set, two projects, one on: the state of the pictures
	m := projectModel()
	m.Rows[0].Name, m.Rows[1].Name = "cirak", "site"
	m.Rows[0].Remote, m.Rows[1].Remote = "example/lamp", "example/the-site"
	m.Rows[0].PublishOn = true
	m.Publish = &PublishPage{OperatorOn: true, TokenSet: true, TokenExpires: "2027-03-28"}
	return m
}

func TestTheGitHubPageSaysThatTheKeyIsSetAndHasNoBoxOnIt(t *testing.T) {
	w, b := getProjects(t, pubKeyModel(), "/settings/publishing")
	if w.Code != 200 {
		t.Fatalf("%d", w.Code)
	}
	for _, want := range []string{`<h1 id="h-main">GitHub</h1>`, `<h2>Keys</h2>`, `<span class="sname">Publishing<span class="sub">Works until 28 March 2027</span></span>`, `href="/settings/publishing/key">Replace</a>`,
		`<h2>Agents may publish</h2>`, `<span class="sname">cirak<span class="sub">example/lamp</span></span><input id="pub-sw-0" type="checkbox" data-pubsw="cirak" checked>`,
		`<span class="sname">site<span class="sub">example/the-site</span></span><input id="pub-sw-1" type="checkbox" data-pubsw="site">`, `<a href="/settings">Settings</a>`,
		`<a class="srow" id="pub-public-row" href="/settings/publishing/public"><span class="sname">Public projects</span><span class="sval">cirak needs your yes</span></a>`, `<script src="/dashboard-publish.js">`} {
		if !strings.Contains(b, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	// no box: nothing to type into stands on this page, and the key's value or form never does
	if regexp.MustCompile(`<input[^>]*type="(password|text|date)"`).MatchString(b) || strings.Contains(b, "<form") || strings.Contains(b, "pub-token") {
		t.Error("a box or a form stands open on the list")
	}
	// the Bridge's own switch is on: nothing is said of it but in the closed text
	if strings.Contains(b, "Off for the whole Cirak") || strings.Contains(b, `href="/settings/publishing/on">Turn on`) {
		t.Error("an own switch that is on says it is off")
	}
	// everything long is closed behind one link
	i := strings.Index(b, `<details class="rest rest--link"><summary>What agents can do on GitHub</summary>`)
	if i < 0 || strings.Contains(b[:i], "CI before a person has read it") || !strings.Contains(b[i:], "CI before a person has read it") || strings.Contains(b, "ONE repository") {
		t.Error("the long text is not closed behind its one link, or still says ONE repository")
	}
	if !strings.Contains(b[i:], `<a class="lnk" href="/settings/publishing/on">Turn off for the whole Cirak</a>`) {
		t.Error("the Bridge's switch cannot be turned off from the closed text")
	}
}

func TestTheKeyWordsOfTheGitHubPage(t *testing.T) {
	for _, c := range []struct {
		p            PublishPage
		word, button string
	}{
		{PublishPage{TokenSet: true, TokenExpires: "2027-03-28"}, "Works until 28 March 2027", "Replace"},
		{PublishPage{TokenSet: true, TokenExpires: "2026-12-01", TokenExpired: true}, "Ended on 1 December 2026", "Replace"},
		{PublishPage{TokenSet: true, TokenUnusable: true}, "Cannot be used: set it again", "Replace"},
		{PublishPage{TokenSet: true}, "Set, with no end date", "Replace"},
		{PublishPage{}, "Not set", "Add"},
		{PublishPage{TokenSet: true, TokenExpires: "<b>x</b>"}, "Works until &lt;b&gt;x&lt;/b&gt;", "Replace"},
	} {
		m := projectModel()
		p := c.p
		m.Publish = &p
		_, b := getProjects(t, m, "/settings/publishing")
		if !strings.Contains(b, `<span class="sub">`+c.word+`</span>`) || !strings.Contains(b, `">`+c.button+`</a>`) {
			t.Errorf("%+v: lacks %q and %q", c.p, c.word, c.button)
		}
		if strings.Contains(b, "<b>x</b>") || strings.Contains(strings.ToLower(b), "github_pat") {
			t.Errorf("%+v: unescaped text or a token shape", c.p)
		}
	}
}

func TestWithNoKeyThePageSaysSoAndOffersNoSwitch(t *testing.T) {
	m := projectModel()
	m.Publish = &PublishPage{}
	_, b := getProjects(t, m, "/settings/publishing")
	for _, want := range []string{"With a key, agents can put their work on GitHub as a draft. You decide what is merged.", `<span class="sub">Not set</span>`, ">Add</a>", "Add the publishing key first.", "Off for the whole Cirak", `href="/settings/publishing/on">Turn on</a>`} {
		if !strings.Contains(b, want) {
			t.Errorf("lacks %q", want)
		}
	}
	if strings.Contains(b, "data-pubsw") || strings.Contains(b, "dashboard-publish.js") {
		t.Error("a switch or the script stands on a page without a key")
	}
}

func TestTheKeysOwnPageHoldsTheBoxesAndOnlyIt(t *testing.T) {
	_, b := getProjects(t, pubKeyModel(), "/settings/publishing/key")
	for _, want := range []string{`<a href="/settings/publishing">GitHub</a>`, `<h1 id="h-main">Replace the publishing key</h1>`, "The key you have keeps working until you save.", `id="pub-token-form"`, `data-next="1"`, `id="pub-back" href="/settings/publishing" hidden>Back to GitHub`,
		`<label for="pub-token">New key</label><input id="pub-token" name="value" type="password" autocomplete="off"`, "It is never shown again.", `<label for="pub-expires">Works until</label><input id="pub-expires" name="expires" type="date"`,
		"No key yet?", "Contents and Pull requests: read and write.", `href="https://github.com/settings/personal-access-tokens/new" class="lnk" rel="noopener noreferrer">Open GitHub</a>`,
		`id="pub-token-go" hidden>Save</button>`, `href="/settings/publishing">Cancel</a>`, `id="pub-token-clear" hidden>Remove this key</button>`, `<script src="/dashboard-publish.js">`} {
		if !strings.Contains(b, want) {
			t.Errorf("the key page lacks %q", want)
		}
	}
	m := projectModel()
	m.Publish = &PublishPage{}
	_, none := getProjects(t, m, "/settings/publishing/key")
	if !strings.Contains(none, `<h1 id="h-main">Add the publishing key</h1>`) || strings.Contains(none, "keeps working") || strings.Contains(none, "Remove this key") {
		t.Error("the page of a first key talks of replacing or removing")
	}
	m = pubKeyModel()
	m.FormOn = false
	_, off := getProjects(t, m, "/settings/publishing/key")
	if strings.Contains(off, "<form") || strings.Contains(off, "dashboard-publish.js") || !strings.Contains(off, "not switched on") {
		t.Error("a key page with no write surface offers a form")
	}
}

func TestTheBridgesOwnSwitchIsOnAPageOfItsOwnWithTheTwoStatementsInShortWords(t *testing.T) {
	m := pubKeyModel()
	m.Publish.OperatorOn, m.Publish.SameUser = false, true
	_, b := getProjects(t, m, "/settings/publishing/on")
	for _, want := range []string{`<h1 id="h-main">Turn on for the whole Cirak</h1>`, `id="pub-op-form"`, `data-on="0"`, `id="pub-one-repo"`, `id="pub-ruleset"`, "Cirak cannot check either.", `id="pub-op-go" hidden>Turn on</button>`, `href="/settings/publishing">Cancel</a>`} {
		if !strings.Contains(b, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	m.Publish.SameUser = false
	_, free := getProjects(t, m, "/settings/publishing/on")
	if strings.Contains(free, `id="pub-one-repo"`) {
		t.Error("the statements are asked where no program shares the user")
	}
	on := pubKeyModel()
	on.Publish.SameUser = true // the statements are asked only to turn on, even where a program shares the user
	_, off := getProjects(t, on, "/settings/publishing/on")
	if !strings.Contains(off, `<h1 id="h-main">Turn off for the whole Cirak</h1>`) || !strings.Contains(off, `data-on="1"`) || strings.Contains(off, `id="pub-one-repo"`) {
		t.Error("turning off asks the statements again, or the page cannot turn off")
	}
}

func TestThePublicRepositoryYesIsOnAPageOfItsOwnForTheProjectsThatAreOn(t *testing.T) {
	m := pubKeyModel()
	m.Rows[0].Publish = &ProjectPublish{On: true, PublicOK: true}
	_, b := getProjects(t, m, "/settings/publishing/public")
	if !strings.Contains(b, `<h1 id="h-main">Public repositories</h1>`) || !strings.Contains(b, `data-pubyes="cirak" checked>`) || strings.Contains(b, `data-pubyes="site"`) || !strings.Contains(b, "read by everyone the moment it is pushed") {
		t.Errorf("the page of the yes: %s", between(t, b, `<main`, `</main>`))
	}
	if _, list := getProjects(t, m, "/settings/publishing"); !strings.Contains(list, `<span class="sname">Public projects</span><span class="sval">Your yes is given</span>`) {
		t.Error("a project whose yes is given still needs it")
	}
	m.Rows[0].PublishOn = false
	if _, none := getProjects(t, m, "/settings/publishing"); strings.Contains(none, "Public projects") {
		t.Error("the list has the row with no project on")
	}
}

func TestTheGitHubPageSaysWhenItCannotShowAnything(t *testing.T) {
	_, b := getProjects(t, projectModel(), "/settings/publishing") // no Publish: the Bridge has none
	if !strings.Contains(b, `<h1 id="h-main">GitHub</h1>`) || !strings.Contains(b, "Publishing is not switched on for this Bridge.") || strings.Contains(b, "publish.enabled") || strings.Contains(b, "dashboard-publish.js") {
		t.Error("a Bridge without publishing")
	}
	m := pubKeyModel()
	m.Publish.Problem = true
	for _, p := range []string{"/settings/publishing", "/settings/publishing/key", "/settings/publishing/on", "/settings/publishing/public"} {
		_, b := getProjects(t, m, p)
		if !strings.Contains(b, "could not be read just now") || strings.Contains(b, "<form") || strings.Contains(b, "dashboard-publish.js") {
			t.Errorf("%s: a state that cannot be read offers a change", p)
		}
	}
	h := NewHandlerOptions(NullSource{}, nil, Options{})
	for _, p := range []string{"/settings/publishing", "/settings/publishing/key", "/settings/publishing/on", "/settings/publishing/public"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", p, nil))
		if rec.Code != 404 {
			t.Errorf("%s without projects: %d", p, rec.Code)
		}
	}
}

func TestThePublicProjectsRowNamesWhoNeedsTheYes(t *testing.T) {
	row := func(on ...string) string {
		m := pubKeyModel()
		m.Rows = nil
		for _, n := range []string{"alpha", "beta", "gamma"} {
			r := projectRow(n)
			for _, o := range on {
				r.PublishOn = r.PublishOn || o == n
			}
			m.Rows = append(m.Rows, r)
		}
		_, b := getProjects(t, m, "/settings/publishing")
		i := strings.Index(b, `id="pub-public-row"`)
		if i < 0 {
			return ""
		}
		return strings.TrimSuffix(strings.TrimPrefix(between(t, b[i:], `<span class="sval">`, `</span>`), `<span class="sval">`), `</span>`)
	}
	for _, c := range []struct {
		on   []string
		want string
	}{{nil, ""}, {[]string{"alpha"}, "alpha needs your yes"}, {[]string{"alpha", "gamma"}, "alpha and gamma need your yes"}, {[]string{"alpha", "beta", "gamma"}, "3 projects need your yes"}} {
		if got := row(c.on...); got != c.want {
			t.Errorf("on %v: %q, want %q", c.on, got, c.want)
		}
	}
}

// the four small things of #2748 that only the stylesheet and the markup carry
func TestTheGitHubPageLinksBoxesAndButtonsKeepTheirShape(t *testing.T) {
	css := v3CSS(t)
	for _, want := range []string{".lnk, .rest--link > summary { color: var(--primary); font-weight: 500;", ".srow .btn { flex: none; white-space: nowrap; }", ".pform .field > label.check { display: flex;", ".check input { flex: none; width: var(--space-5); height: var(--space-5);", "#pub-result:empty { margin: 0; }"} {
		if !strings.Contains(css, want) {
			t.Errorf("the stylesheet lacks %q", want)
		}
	}
	_, key := getProjects(t, pubKeyModel(), "/settings/publishing/key")
	if !strings.Contains(key, `class="lnk" rel="noopener noreferrer">Open GitHub</a>`) {
		t.Error("Open GitHub is not a link in the link colour")
	}
	m := pubKeyModel()
	m.Publish.OperatorOn, m.Publish.SameUser = false, true
	_, on := getProjects(t, m, "/settings/publishing/on")
	if !strings.Contains(on, `<label class="check"><input id="pub-one-repo" type="checkbox"><span>`) || !strings.Contains(on, `<label class="check"><input id="pub-ruleset" type="checkbox"><span>`) {
		t.Error("the statements are not a box with its text beside it")
	}
}

// CLONE-KEY (D210): the row "Reading private projects" on the GitHub page and the page of its key.

func withReadKey(m ProjectPagesModel, k ReadKeyPage) ProjectPagesModel {
	m.ReadKey = &k
	return m
}

func TestTheReadingKeyRowSaysWhatIsSetAndHasNoBox(t *testing.T) {
	for _, c := range []struct {
		k            ReadKeyPage
		word, button string
	}{
		{ReadKeyPage{FormOn: true}, "Not set", "Add"},
		{ReadKeyPage{FormOn: true, Set: true, Expires: "2027-03-28"}, "Works until 28 March 2027", "Replace"},
		{ReadKeyPage{FormOn: true, Set: true}, "Set, with no end date", "Replace"},
		{ReadKeyPage{FormOn: true, Set: true, Expires: "2026-12-01", Expired: true}, "Ended on 1 December 2026", "Replace"},
		{ReadKeyPage{FormOn: true, Unusable: true}, "Cannot be used: set it again", "Replace"},
	} {
		_, b := getProjects(t, withReadKey(pubKeyModel(), c.k), "/settings/publishing")
		want := `<div class="srow" id="pub-readkey"><span class="sname">Reading private projects<span class="sub">` + c.word + `</span></span><a class="btn" href="/settings/publishing/readkey">` + c.button + `</a></div>`
		if !strings.Contains(b, want) {
			t.Errorf("%+v: the page lacks %q", c.k, want)
		}
		if strings.Contains(b, "<form") || strings.Contains(b, "pub-token") {
			t.Errorf("%+v: a box stands on the list", c.k)
		}
	}
	_, b := getProjects(t, withReadKey(pubKeyModel(), ReadKeyPage{Set: true}), "/settings/publishing")
	if strings.Contains(b, `href="/settings/publishing/readkey"`) || !strings.Contains(b, "Set, with no end date") {
		t.Error("a Bridge that cannot take the key from the console still offers the button")
	}
	_, b = getProjects(t, pubKeyModel(), "/settings/publishing")
	if strings.Contains(b, "Reading private projects") {
		t.Error("the row stands where the Bridge has no store for the key")
	}
}

func TestAnythingTheReadingKeyHoldsIsNotOnThePage(t *testing.T) {
	_, b := getProjects(t, withReadKey(pubKeyModel(), ReadKeyPage{FormOn: true, Set: true, Expires: "2027-03-28"}), "/settings/publishing/readkey")
	for _, want := range []string{`<h1 id="h-main">Replace the key for reading private projects</h1>`, `<form id="pub-token-form" class="pform" data-next="1" action="/clone-key" method="post">`, `type="password"`, `name="expires" type="date"`,
		"Contents: read only", `id="pub-token-clear" hidden>Remove this key</button>`, `<script src="/dashboard-publish.js">`, `href="/settings/publishing">Cancel</a>`} {
		if !strings.Contains(b, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(b, "/publish/token") || strings.Contains(b, "Pull requests") {
		t.Error("the reading key's page speaks of the publishing key")
	}
	_, b = getProjects(t, withReadKey(pubKeyModel(), ReadKeyPage{FormOn: true}), "/settings/publishing/readkey")
	if !strings.Contains(b, "Add the key for reading private projects") || strings.Contains(b, "Remove this key") {
		t.Error("the page of a first key talks of replacing or removing")
	}
	_, b = getProjects(t, withReadKey(pubKeyModel(), ReadKeyPage{Set: true}), "/settings/publishing/readkey")
	if strings.Contains(b, "<form") || strings.Contains(b, "dashboard-publish.js") || !strings.Contains(b, "not switched on") || strings.Contains(b, "With a key, agents") {
		t.Error("a page with no write surface offers a form")
	}
	_, b = getProjects(t, pubKeyModel(), "/settings/publishing/readkey")
	if strings.Contains(b, "<form") || !strings.Contains(b, "Reading private projects is not switched on for this Bridge.") {
		t.Error("a Bridge without the store has a page for it")
	}
}

func TestABridgeThatDoesNotPublishStillHasTheReadingKey(t *testing.T) {
	m := withReadKey(projectModel(), ReadKeyPage{FormOn: true})
	m.Publish = nil
	_, b := getProjects(t, m, "/settings/publishing")
	if !strings.Contains(b, `id="pub-readkey"`) || strings.Contains(b, `id="pub-key"`) || strings.Contains(b, "Agents may publish") || strings.Contains(b, "What agents can do") || strings.Contains(b, "not switched on") || strings.Contains(b, "With a key, agents") {
		t.Errorf("the page of a Bridge without publishing: %s", b)
	}
	_, b = getProjects(t, m, "/settings/publishing/readkey")
	if !strings.Contains(b, `action="/clone-key"`) {
		t.Error("the key's page is gone without publishing")
	}
	m.ReadKey = nil
	_, b = getProjects(t, m, "/settings/publishing")
	if !strings.Contains(b, "Publishing is not switched on for this Bridge.") {
		t.Error("a Bridge with neither says nothing")
	}
}

// FIX-2743 (A's review #2745)

func formTags(b string) []string { return regexp.MustCompile(`<form[^>]*>`).FindAllString(b, -1) }

func TestAKeyThatIsALinkOrAFolderHasItsOwnWordAndNoButtonThatCannotWork(t *testing.T) {
	m := pubKeyModel()
	m.Publish = &PublishPage{OperatorOn: true, TokenNotRegular: true}
	_, list := getProjects(t, m, "/settings/publishing")
	word := "A link or a folder is where the key&#39;s file belongs. Remove it on the host, then add the key."
	if !strings.Contains(list, `<span class="sub">`+word+`</span>`) {
		t.Errorf("the list lacks the word for a link or a folder")
	}
	if strings.Contains(list, "Cannot be used") || strings.Contains(list, `/settings/publishing/key"`) {
		t.Error("the list says the unusable word, or offers a button that cannot work")
	}
	_, key := getProjects(t, m, "/settings/publishing/key")
	if !strings.Contains(key, word) || len(formTags(key)) != 0 || strings.Contains(key, "pub-token") {
		t.Error("the key page offers a form for a key that cannot be saved")
	}
	// an unusable key (not a link or a folder) is still set again
	m.Publish = &PublishPage{OperatorOn: true, TokenSet: true, TokenUnusable: true}
	_, list = getProjects(t, m, "/settings/publishing")
	if !strings.Contains(list, "Cannot be used: set it again") || !strings.Contains(list, `/settings/publishing/key">Replace</a>`) {
		t.Error("an unusable key lost its button")
	}
}

func TestTheClosedTextKeepsTheTwoSentencesAboutTheKey(t *testing.T) {
	_, b := getProjects(t, pubKeyModel(), "/settings/publishing")
	i := strings.Index(b, `<summary>What agents can do on GitHub</summary>`)
	if i < 0 {
		t.Fatal("no closed text")
	}
	for _, want := range []string{"An agent that reads the key can write the other branches of every project the key covers.", "This key is its own entry and never a profile&#39;s login."} {
		if !strings.Contains(b[i:], want) {
			t.Errorf("the closed text lacks %q", want)
		}
	}
}

func TestEveryFormOfTheFourPagesPostsAndItsActionHasNoQuery(t *testing.T) {
	m := pubKeyModel()
	m.Publish.OperatorOn, m.Publish.SameUser = false, true
	seen := 0
	for _, path := range []string{"/settings/publishing", "/settings/publishing/key", "/settings/publishing/on", "/settings/publishing/public"} {
		_, b := getProjects(t, m, path)
		for _, f := range formTags(b) {
			seen++
			if !strings.Contains(f, ` method="post"`) || !regexp.MustCompile(` action="/[^"?#]*"`).MatchString(f) {
				t.Errorf("%s: %s", path, f)
			}
		}
	}
	if seen < 2 {
		t.Fatalf("saw %d forms: the key page and the own-switch page have one each", seen)
	}
}

func TestNoFormStandsOnAPageWhileWritesAreOff(t *testing.T) {
	m := pubKeyModel()
	m.FormOn = false
	m.Publish.OperatorOn, m.Publish.SameUser = false, true
	for _, path := range []string{"/settings/publishing", "/settings/publishing/key", "/settings/publishing/on", "/settings/publishing/public"} {
		_, b := getProjects(t, m, path)
		if len(formTags(b)) != 0 || strings.Contains(b, "dashboard-publish.js") {
			t.Errorf("%s: a form or the script with writes off", path)
		}
	}
}

func TestTheFourPagesAreNeverStored(t *testing.T) {
	for _, path := range []string{"/settings/publishing", "/settings/publishing/key", "/settings/publishing/on", "/settings/publishing/public"} {
		w, _ := getProjects(t, pubKeyModel(), path)
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: Cache-Control %q", path, w.Header().Get("Cache-Control"))
		}
	}
}

func TestAHostileProjectIsLeftOutAndAHostileRemoteIsEscaped(t *testing.T) {
	m := pubKeyModel()
	bad := projectRow(`x"><script>alert(1)</script>`)
	bad.PublishOn = true
	m.Rows = append(m.Rows, bad)
	evil := projectRow("evil")
	evil.Remote = `<img src=x onerror=alert(1)>`
	m.Rows = append(m.Rows, evil)
	for _, path := range []string{"/settings/publishing", "/settings/publishing/public"} {
		_, b := getProjects(t, m, path)
		if strings.Contains(b, "<script>alert") || strings.Contains(b, "<img src=x") || strings.Contains(b, `x"><`) {
			t.Errorf("%s: hostile text stands unescaped", path)
		}
		if path == "/settings/publishing" && strings.Count(b, "data-pubsw=") != 3 {
			t.Errorf("a project with a name outside the closed shape got a switch: %d switches of 3 good ones", strings.Count(b, "data-pubsw="))
		}
	}
}

func TestTheListShowsAtMostTheRowCapOfProjects(t *testing.T) {
	m := pubKeyModel()
	m.Rows = nil
	for i := 0; i < maxProjectPageRows+25; i++ {
		m.Rows = append(m.Rows, projectRow("p"+strings.Repeat("a", 1)+string(rune('a'+i%26))+strings.Repeat("b", i/26)))
	}
	_, b := getProjects(t, m, "/settings/publishing")
	if n := strings.Count(b, "data-pubsw="); n != maxProjectPageRows {
		t.Errorf("%d switches, want the cap %d", n, maxProjectPageRows)
	}
}
