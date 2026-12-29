package dashboard

import (
	"strings"
	"testing"
)

// ADR-038 A2 HP2: the profile page shows which workspaces use the profile, the version each was rendered with, and a stale marker when the profile is newer.

func pfWithWorkspaces() ProfilesModel {
	m := pfModel()
	m.Profiles[0].Workspaces = []ProfileWorkspaceRow{
		{ID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", Version: 4},
		{ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Version: 2},
	}
	return m
}

func TestTheProfilePageListsItsWorkspacesWithTheVersionInUseAndTheStaleMark(t *testing.T) {
	rec := pfGet(t, &fakeProfiles{model: pfWithWorkspaces()}, "/profiles/default")
	body := rec.Body.String()
	if rec.Code != 200 {
		t.Fatalf("%d", rec.Code)
	}
	for _, want := range []string{
		`<h2>Workspaces</h2>`,
		`<li class="prow" data-workspace="ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"><span class="prow-top"><code class="sname">ws_aaaaaaaaaaaaaaaaaaaaaaaaaa</code><span class="sval">current</span></span>`, "version in use 4, profile is at 4",
		`<li class="prow" data-workspace="ws_bbbbbbbbbbbbbbbbbbbbbbbbbb"><span class="prow-top"><code class="sname">ws_bbbbbbbbbbbbbbbbbbbbbbbbbb</code><span class="sval"><span class="chip chip--warn">stale: restart to apply</span></span></span>`, "version in use 2, profile is at 4",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q\n%s", want, body)
		}
	}
	if strings.Contains(body, `data-workspace="ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"><span class="prow-top"><code class="sname">ws_aaaaaaaaaaaaaaaaaaaaaaaaaa</code><span class="sval">current</span></span><span class="prow-sub label">version in use 4, profile is at 4</span><span class="prow-act"`) {
		t.Error("the workspace rows carry a control")
	}
}

func TestAProfileWithNoWorkspaceSaysSoAndAnotherProfilesWorkspacesAreNotShown(t *testing.T) {
	rec := pfGet(t, &fakeProfiles{model: pfWithWorkspaces()}, "/profiles/work")
	body := rec.Body.String()
	if !strings.Contains(body, "No workspace uses this profile.") || strings.Contains(body, "ws_aaaa") {
		t.Errorf("work page:\n%s", body)
	}
}

func TestAWorkspaceRowIsBoundedAndAMalformedIDIsNotShown(t *testing.T) {
	m := pfWithWorkspaces()
	m.Profiles[0].Workspaces = append(m.Profiles[0].Workspaces, ProfileWorkspaceRow{ID: `<script>alert(1)</script>`, Version: 1})
	for i := 0; i < 200; i++ {
		m.Profiles[0].Workspaces = append(m.Profiles[0].Workspaces, ProfileWorkspaceRow{ID: "ws_cccccccccccccccccccccccccc", Version: 1})
	}
	body := pfGet(t, &fakeProfiles{model: m}, "/profiles/default").Body.String()
	if strings.Contains(body, "<script>alert") || strings.Contains(body, "alert(1)") {
		t.Error("a malformed ID reached the page")
	}
	if n := strings.Count(body, "data-workspace="); n > maxProfileWorkspaces {
		t.Errorf("%d rows", n)
	}
}
