package dashboard

import (
	"os"
	"strings"
	"testing"
)

// PROJECT-KEY (#2717, D211): the key section of one project's Publishing card, the words of the GitHub page and the script. The pages READ through the source; the changes are the script's POSTs.

func TestTheProjectPageHasTheChoiceOfTheKeyAndItsFormAndNeverTheKey(t *testing.T) {
	m := withRow(pubModel(), "api", &ProjectPublish{On: true, PublicOK: true})
	_, body := getProjects(t, m, "/projects/api")
	for _, want := range []string{`id="pub-key-form"`, `data-project="api"`, `action="/projects/api/publish/key"`, `id="pub-key-common" type="radio" name="pub-key-use" value="common" checked`, `id="pub-key-own" type="radio" name="pub-key-use" value="own">`,
		"This project publishes with the common key.", `id="pub-key-result"`, `<script src="/dashboard-publish-key.js">`} {
		if !strings.Contains(body, want) {
			t.Errorf("the project page lacks %q", want)
		}
	}
	if strings.Contains(body, `id="pub-key-value"`) || strings.Contains(body, `id="pub-key-go"`) {
		t.Error("the key's form stands open while the common key is chosen")
	}
	// own chosen, no key: the form of the key, the words, no fall back
	m = withRow(pubModel(), "api", &ProjectPublish{On: true, OwnKey: true})
	_, body = getProjects(t, m, "/projects/api")
	for _, want := range []string{`value="own" checked`, "has chosen a key of its own and has none", "The common key is not used instead.", `id="pub-key-value" class="input" type="password" autocomplete="off"`, `id="pub-key-expires"`, `id="pub-key-go" hidden>Save the key`} {
		if !strings.Contains(body, want) {
			t.Errorf("own, no key: the page lacks %q", want)
		}
	}
	if strings.Contains(body, `id="pub-key-clear"`) {
		t.Error("a button that removes a key nobody set")
	}
	// own, usable: "works until", the removal
	m = withRow(pubModel(), "api", &ProjectPublish{On: true, OwnKey: true, OwnKeyState: ProjectKeyState{Set: true, Repo: "example/api", Expires: "2027-03-28"}})
	m.Rows[0].Remote, m.Rows[1].Remote = "example/api", "example/other"
	_, body = getProjects(t, withRow(m, "api", &ProjectPublish{On: true, OwnKey: true, OwnKeyState: ProjectKeyState{Set: true, Repo: "example/api", Expires: "2027-03-28"}}), "/projects/api")
	if !strings.Contains(body, "publishes with its own key, which works until 28 March 2027.") || !strings.Contains(body, `id="pub-key-clear" hidden>Remove the key`) {
		t.Errorf("own, usable: %q", body[strings.Index(body, `id="pub-key-state"`):][:300])
	}
}

func TestTheWordsOfAProjectsKeyAreOneOfSixAndNeverFallBack(t *testing.T) {
	for _, c := range []struct {
		own          bool
		k            ProjectKeyState
		remote       string
		sentence, sh string
	}{
		{false, ProjectKeyState{}, "a/b", "publishes with the common key", ""},
		{true, ProjectKeyState{}, "a/b", "has chosen a key of its own and has none", "Own key, none yet"},
		{true, ProjectKeyState{Set: true, Repo: "a/b", Expires: "2027-03-28", Unusable: true}, "a/b", "cannot be used", "Own key, not usable"},
		{true, ProjectKeyState{Set: true, Repo: "a/b", Expires: "2026-12-01", Expired: true}, "a/b", "stopped working on 1 December 2026", "Own key, expired"},
		{true, ProjectKeyState{Set: true, Repo: "a/b", Expires: "2027-03-28"}, "a/other", "made for another repository", "Own key, for another repository"},
		{true, ProjectKeyState{Set: true, Repo: "A/B", Expires: "2027-03-28"}, "a/b", "which works until 28 March 2027", "Own key, works until 28 March 2027"},
	} {
		s, sh := ProjectKeyWord(c.own, c.k, c.remote)
		if !strings.Contains(s, c.sentence) || sh != c.sh {
			t.Errorf("%+v: %q / %q", c, s, sh)
		}
		if c.own && !strings.Contains(s, "works until") && !strings.Contains(s, "not used instead") && !strings.Contains(s, "nothing is published") {
			t.Errorf("an own key that does not work says nothing of what happens: %q", s)
		}
	}
}

func TestTheGitHubPageNamesAProjectWithAKeyOfItsOwn(t *testing.T) {
	m := pubKeyModel()
	m.Rows[0].Publish = &ProjectPublish{On: true, OwnKey: true, OwnKeyState: ProjectKeyState{Set: true, Repo: "example/lamp", Expires: "2027-03-28"}}
	_, b := getProjects(t, m, "/settings/publishing")
	if !strings.Contains(b, `<span class="sname">cirak<span class="sub">example/lamp</span><span class="sub">Own key, works until 28 March 2027</span></span>`) {
		t.Error("the project with its own key is not named")
	}
	if strings.Contains(b, "Own key") && strings.Count(b, "Own key") != 1 {
		t.Error("another project is said to have a key of its own")
	}
}

func TestTheKeyCardIsOffWhereTheFormsAreOff(t *testing.T) {
	m := withRow(pubModel(), "api", &ProjectPublish{On: true, OwnKey: true})
	m.FormOn = false
	_, body := getProjects(t, m, "/projects/api")
	if strings.Contains(body, "pub-key-form") || strings.Contains(body, "dashboard-publish-key.js") {
		t.Error("the key's form or script is on a page whose forms are off")
	}
}

func TestTheKeyScriptWritesTextContentOnlyPostsToOneRouteAndStaysUnderItsCap(t *testing.T) {
	b, err := os.ReadFile("assets/" + scriptPublishKey)
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	if len(js) > scriptCap(scriptPublishKey) {
		t.Errorf("%d bytes, the cap is %d", len(js), scriptCap(scriptPublishKey))
	}
	for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function", "localStorage", "sessionStorage", "document.cookie", "XMLHttpRequest", "sendBeacon",
		"http://", "https://", "location.href", "location.assign", "window.open", "console.", "'PUT'", "'DELETE'", "setInterval"} {
		if strings.Contains(js, bad) {
			t.Errorf("the script contains %q", bad)
		}
	}
	if n := strings.Count(js, "fetch("); n != 1 {
		t.Errorf("%d request sites, want exactly one", n)
	}
	if !strings.Contains(js, "'/projects/' + pn + '/publish/key'") || strings.Contains(js, "/publish/token") || strings.Contains(js, "/clone-key") {
		t.Error("the script posts to a route that is not the key's")
	}
	if !strings.Contains(js, "key_exposed:") {
		t.Error("the script does not say why a key is refused where the agent may read it")
	}
	if !strings.Contains(js, "v.value = '';") || strings.Index(js, "v.value = '';") > strings.Index(js, "post(body, 'The key is saved") {
		t.Error("the key's value is not cleared before the request is made")
	}
}
