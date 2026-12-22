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
		`<tr data-workspace="ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"><td><code>ws_aaaaaaaaaaaaaaaaaaaaaaaaaa</code></td><td>4</td><td>4</td><td>current</td></tr>`,
		`<tr data-workspace="ws_bbbbbbbbbbbbbbbbbbbbbbbbbb"><td><code>ws_bbbbbbbbbbbbbbbbbbbbbbbbbb</code></td><td>2</td><td>4</td><td><span class="chip chip--warn">stale: restart to apply</span></td></tr>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q\n%s", want, body)
		}
	}
	if strings.Contains(body, `data-workspace="ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"><td><code>ws_aaaaaaaaaaaaaaaaaaaaaaaaaa</code></td><td>4</td><td>4</td><td>current</td><td>`) {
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
