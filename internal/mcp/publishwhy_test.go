package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// PUBLISH-WHY-EARLY (task #2775): every word that stops publishing, before any publish_branch, from the publisher's own gate; list_projects never contacts GitHub for it.

type whySrc struct {
	reasons []PublishReason
	unsure  bool
	notOK   bool
	asked   []bool // cacheOnly of each question
	project []string
}

func (w *whySrc) Publish(context.Context, PublishRequest) (PublishResult, error) {
	return PublishResult{}, nil
}

func (w *whySrc) PublishWhys(_ context.Context, project string, cacheOnly bool) ([]PublishReason, bool, bool) {
	w.asked, w.project = append(w.asked, cacheOnly), append(w.project, project)
	return w.reasons, w.unsure, !w.notOK
}

type plainPublisher struct{}

func (plainPublisher) Publish(context.Context, PublishRequest) (PublishResult, error) {
	return PublishResult{}, nil
}

func TestListProjectsSaysCanPublishAndEveryWordWithoutContactingGitHub(t *testing.T) {
	reg := fakeLister{entries: []projects.Entry{{Name: "api", Remote: "acme/api"}}}
	src := &whySrc{reasons: []PublishReason{
		{Word: "publish_no_credential", Sentence: "publishing is not set up yet", Page: "/settings/publishing"},
		{Word: "publish_project_off", Sentence: "publishing is switched off for this project", Page: "/projects/api"},
	}}
	s := &Server{Projects: &ProjectsConfig{Registry: reg, Max: 5, Publisher: src}}
	got := s.listProjects(context.Background()).Projects[0]
	if got.CanPublish == nil || *got.CanPublish || len(got.PublishWhy) != 2 || got.PublishWhy[0].Word != "publish_no_credential" || got.PublishWhy[1].Page != "/projects/api" {
		t.Fatalf("with words: %+v", got)
	}
	if len(src.asked) != 1 || !src.asked[0] || src.project[0] != "api" {
		t.Errorf("list_projects asked %v for %v: it must ask from the cache only (it contacts no network)", src.asked, src.project)
	}
	src.reasons = nil
	if got := s.listProjects(context.Background()).Projects[0]; got.CanPublish == nil || !*got.CanPublish || len(got.PublishWhy) != 0 {
		t.Errorf("no word holds: %+v", got)
	}
	src.unsure = true
	if got := s.listProjects(context.Background()).Projects[0]; got.CanPublish != nil || len(got.PublishWhy) != 0 {
		t.Errorf("unsure (the visibility is not known): can_publish must be absent, not guessed: %+v", got)
	}
	src.unsure, src.notOK = false, true
	if got := s.listProjects(context.Background()).Projects[0]; got.CanPublish != nil {
		t.Errorf("the source cannot say: %+v", got)
	}
	s.Projects.Publisher = plainPublisher{}
	if got := s.listProjects(context.Background()).Projects[0]; got.CanPublish != nil || got.PublishWhy != nil {
		t.Errorf("a publisher that says no reasons: %+v", got)
	}
	s.Projects.Publisher = nil
	if got := s.listProjects(context.Background()).Projects[0]; got.CanPublish != nil {
		t.Errorf("no publisher: %+v", got)
	}
}

func TestAWorkspaceViewTellsOnlyReasonsOfTheClosedWordsOneLineAndAKnownPage(t *testing.T) {
	good := PublishReason{Word: "publish_off", Sentence: "publishing a branch is not turned on", Page: "/settings/publishing"}
	in := []PublishReason{
		good,
		{Word: "publish_off", Sentence: "twice", Page: ""}, // the same word once
		{Word: "publish_busy", Sentence: "not a word of the person's gate"},
		{Word: "publish_project_off", Sentence: "two\nlines"},
		{Word: "publish_public_repository", Sentence: strings.Repeat("x", maxPublishSentence+1)},
		{Word: "publish_credential_exposed", Sentence: "fine", Page: "https://evil.example/x"},
		{Word: "publish_no_credential", Sentence: "tab\tin it"},
	}
	w := workspaceInfoOf("ws_x", WorkspaceView{State: "running", Seeded: true, PublishWhys: EncodePublishReasons(in)})
	if len(w.PublishWhy) != 2 || w.PublishWhy[0] != good || w.PublishWhy[1].Word != "publish_credential_exposed" || w.PublishWhy[1].Page != "" {
		t.Fatalf("%+v", w.PublishWhy)
	}
	if w := workspaceInfoOf("ws_x", WorkspaceView{State: "running", Seeded: true}); w.PublishWhy != nil {
		t.Errorf("none given: %+v", w.PublishWhy)
	}
	// the word no_github_login is gone: a seeded workspace is told nothing of a login
	if w := workspaceInfoOf("ws_x", WorkspaceView{State: "running", Seeded: true, Reason: "no_github_login"}); w.Reason != "" {
		t.Errorf("reason %q", w.Reason)
	}
}

// FIX-2877-2 (my P3 of #2878): the page of a project is kept for every name the registry accepts (a digit first, a dot, an underscore) and dropped for what it does not.
func TestAProjectsPageIsKeptForEveryNameTheRegistryAccepts(t *testing.T) {
	for _, n := range []string{"api", "2fa-site", "my_app", "a.b", "x"} {
		got := cleanPublishReasons([]PublishReason{{Word: "publish_project_off", Sentence: "s", Page: "/projects/" + n}})
		if len(got) != 1 || got[0].Page != "/projects/"+n {
			t.Errorf("%s: %+v", n, got)
		}
	}
	for _, n := range []string{"", "../x", "A", "-x", "a/b", "a b", ".x"} {
		got := cleanPublishReasons([]PublishReason{{Word: "publish_project_off", Sentence: "s", Page: "/projects/" + n}})
		if len(got) != 1 || got[0].Page != "" {
			t.Errorf("%q: %+v", n, got)
		}
	}
}
