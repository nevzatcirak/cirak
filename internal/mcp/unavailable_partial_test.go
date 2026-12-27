package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/security"
)

// FIX-2185 (task #2202, the P2 of #2191 part 1): a project whose scoped listing failed and was skipped is a short list. The answer says so with the closed word `partial`, in both tools,
// so that a list with no `unavailable` entry is a list that was read whole.

func partialEnv(t *testing.T) (*Server, *projectUpstream) {
	t.Helper()
	s, u, root, _, _ := newProjectServer(t)
	lr, err := security.NewLifecycleRoots([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	s.Catalog = &CatalogConfig{Roots: lr}
	return s, u
}

func TestAProjectThatCouldNotBeListedIsToldInBothToolsAsPartial(t *testing.T) {
	s, u := partialEnv(t)
	u.setFailProject("git")
	want := Unavailable{PartOpenCodeSessions, WhyPartial}

	v, err := s.call(context.Background(), "list_sessions", args{})
	if err != nil {
		t.Fatalf("list_sessions: %v", err)
	}
	ls := v.(Sessions)
	if len(ls.Sessions) != 1 || ls.Sessions[0].NativeID != "ses_hello" {
		t.Fatalf("the healthy project's sessions: %+v", ls.Sessions)
	}
	wantUnavailable(t, ls.Unavailable, want)
	b, _ := json.Marshal(ls)
	if !strings.Contains(string(b), `"unavailable":[{"part":"opencode_sessions","reason":"partial"}]`) {
		t.Fatalf("on the wire: %s", b)
	}

	v, err = s.call(context.Background(), "list_catalog", args{})
	if err != nil {
		t.Fatalf("list_catalog: %v", err)
	}
	wantUnavailable(t, v.(Catalog).Unavailable, want)
}

func TestAWholeListingIsNotToldAsPartial(t *testing.T) {
	s, _ := partialEnv(t)
	v, err := s.call(context.Background(), "list_sessions", args{})
	if err != nil {
		t.Fatal(err)
	}
	wantUnavailable(t, v.(Sessions).Unavailable)
	v, err = s.call(context.Background(), "list_catalog", args{})
	if err != nil {
		t.Fatal(err)
	}
	wantUnavailable(t, v.(Catalog).Unavailable)
}

func TestARootThatCouldNotBeListedIsPartialToo(t *testing.T) {
	s, u := partialEnv(t)
	u.setFailProject("global") // the root's own scoped listing resolves to the global project and fails
	v, err := s.call(context.Background(), "list_sessions", args{})
	if err != nil {
		t.Fatal(err)
	}
	wantUnavailable(t, v.(Sessions).Unavailable, Unavailable{PartOpenCodeSessions, WhyPartial})
}

func TestAPolicySkipIsNotAFailedListing(t *testing.T) {
	// a project whose worktree is a link under the root to a place outside it: the policy leaves it out before any listing is asked, and that is not told as partial
	s, u, root, outside, _ := newProjectServer(t)
	lr, err := security.NewLifecycleRoots([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	s.Catalog = &CatalogConfig{Roots: lr}
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	u.projects = append(u.projects, opencode.Project{ID: "lnk", Worktree: link})
	v, err := s.call(context.Background(), "list_sessions", args{})
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range v.(Sessions).Sessions {
		if x.NativeID == "ses_out" {
			t.Fatalf("the project outside the roots is listed")
		}
	}
	wantUnavailable(t, v.(Sessions).Unavailable)
	for _, d := range u.lists {
		if strings.HasPrefix(d, link) {
			t.Fatalf("the policy skip was listed anyway: %s", d)
		}
	}
}
