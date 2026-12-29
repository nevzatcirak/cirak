package dashboard

import (
	"os"
	"strings"
	"testing"
	"time"
)

const askID = "0123456789abcdef0123456789abcdef"

func askAt(state, title string) ProjectMergeAsk {
	return ProjectMergeAsk{Project: "api", Request: askID, Workspace: "main", Agent: "a1", Title: title, Head: "0123456789abcdef", Org: "acme", Repo: "api", State: state,
		At: v2Now.Add(-time.Minute).Format(time.RFC3339), Expires: v2Now.Add(29 * time.Minute).Format(time.RFC3339), PR: 7, Files: 3}
}

func TestHomeShowsAPendingMergeRequestWithItsButtonsAndTheTitleAsText(t *testing.T) {
	m := pubModel()
	m.Merges = []ProjectMergeAsk{askAt("pending", `Fix <script>alert(1)</script> "x"`)}
	b := s4Home(t, &fakeSource{}, &m, Options{})
	for _, want := range []string{`data-merge="merge"`, `data-merge="decline"`, `data-project="api"`, `data-request="` + askID + `"`, "Fix &lt;script&gt;alert(1)&lt;/script&gt;",
		`href="https://github.com/acme/api/pull/7/files"`, "See 3 files", `<script src="/dashboard-merge.js">`, "One thing needs your yes",
		"Commit <code>0123456</code>"} { // FIX-2498 (task #2507, P3-3): the commit the click will merge
		if !strings.Contains(b, want) {
			t.Errorf("Home lacks %q", want)
		}
	}
	if strings.Contains(b, "<script>alert") {
		t.Error("the title was not escaped")
	}
}

func TestHomeDrawsNothingForRequestsThatAreNotWaiting(t *testing.T) {
	m := pubModel()
	exp := askAt("pending", "late")
	exp.Expires = v2Now.Add(-time.Second).Format(time.RFC3339)
	bad := askAt("pending", "bad")
	bad.Request = "zz"
	m.Merges = []ProjectMergeAsk{askAt("merged", "done"), askAt("declined", "no"), askAt("expired", "old"), exp, bad}
	b := s4Home(t, &fakeSource{}, &m, Options{})
	if strings.Contains(b, "data-merge") || strings.Contains(b, "dashboard-merge.js") {
		t.Error("Home draws a request that does not wait")
	}
	if b2 := s4Home(t, &fakeSource{}, &ProjectPagesModel{}, Options{}); strings.Contains(b2, "dashboard-merge.js") {
		t.Error("the script loads with no request")
	}
}

func TestTheProjectPageHasTheMergeSettingAndLastRequests(t *testing.T) {
	asks := []ProjectMergeAsk{askAt("pending", "Add x"), askAt("merged", "Old one")}
	asks[1].Request = strings.Repeat("a", 32)
	m := withRow(pubModel(), "api", &ProjectPublish{On: true, Merge: "ask", MergeMethod: "rebase", Asks: asks})
	w, b := getProjects(t, m, "/projects/api")
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	for _, want := range []string{`id="pub-merge-form"`, `value="ask" checked`, `<option value="rebase" selected>`, "Merging pull requests from Chat", "Ask me each time", "Your press authorises the merge and skips none",
		"What a tricked Chat could do", "take your account out", `data-merge="merge"`, "Merged", "Old one", `<script src="/dashboard-merge.js">`} {
		if !strings.Contains(b, want) && !strings.Contains(b, strings.ToUpper(want[:1])+want[1:]) {
			t.Errorf("the project page lacks %q", want)
		}
	}
	if strings.Count(b, `data-merge="merge"`) != 1 {
		t.Error("a request that is decided has a button")
	}
}

func TestTheProjectPageHasNoMergeSettingWhereProjectPublishingIsOffOrFormOff(t *testing.T) {
	m := withRow(pubModel(), "api", &ProjectPublish{On: false})
	if _, b := getProjects(t, m, "/projects/api"); strings.Contains(b, "pub-merge") || strings.Contains(b, "dashboard-merge.js") {
		t.Error("the setting shows while the project's publishing is off")
	}
	m = withRow(pubModel(), "api", &ProjectPublish{On: true})
	m.FormOn = false
	if _, b := getProjects(t, m, "/projects/api"); strings.Contains(b, "pub-merge-form") || strings.Contains(b, "dashboard-merge.js") {
		t.Error("the form shows with the write surface off")
	}
}

func TestTheMergeScriptPostsOnlyTheTwoShapesAndWritesTextContent(t *testing.T) {
	js := readAsset(t, scriptMerge)
	for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "eval(", "localStorage", "http://", "https://"} {
		if strings.Contains(js, bad) {
			t.Errorf("dashboard-merge.js contains %q", bad)
		}
	}
	for _, want := range []string{"X-Cirak-Console-Action", "/publish/merge", "{ request: q, action: a }", "textContent"} {
		if !strings.Contains(js, want) {
			t.Errorf("dashboard-merge.js lacks %q", want)
		}
	}
}

func readAsset(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("assets/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// FIX-2498 (task #2507): the card shows the first 7 characters of the commit, and a request whose outcome is not known sends the person to GitHub.
func TestTheProjectPageShowsTheCommitAndAnUnknownOutcome(t *testing.T) {
	asks := []ProjectMergeAsk{askAt("pending", "Add x"), askAt("unknown", "Stopped one")}
	asks[1].Request = strings.Repeat("a", 32)
	asks[1].Word = "merge_unknown"
	asks[0].Head = "fedcba9876543210fedcba9876543210fedcba98" // the request id of askAt holds 0123456789abcdef: another head shows what the card prints
	m := withRow(pubModel(), "api", &ProjectPublish{On: true, Merge: "ask", MergeMethod: "squash", Asks: asks})
	_, b := getProjects(t, m, "/projects/api")
	for _, want := range []string{"Commit <code>fedcba9</code>", "Not known whether it was merged: look at the pull request on GitHub"} {
		if !strings.Contains(b, want) {
			t.Errorf("the project page lacks %q", want)
		}
	}
	if strings.Contains(b, "fedcba98") {
		t.Error("more than 7 characters of the commit are shown")
	}
	bad := askAt("pending", "x")
	bad.Head = "0123456<b>"
	if okAsk(bad) {
		t.Error("a head that is not hex is shown")
	}
}
