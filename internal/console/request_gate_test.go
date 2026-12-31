package console

import (
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/access"
	"github.com/nevzatcirak/cirak/internal/projects"
)

// CLEAN-UP-REQUEST (#2780): the gate's six templates for the person's yes or no.

const reqTestID = "0123456789abcdef0123456789abcdef"

func TestADecisionReachesOnlyTheProjectsSocketWithTheBodyOfNothingAndAClosedAnswer(t *testing.T) {
	for _, kind := range []string{"agent", "workspace", "project"} {
		for _, act := range []string{"yes", "no"} {
			rig := newWriteGate(t, true)
			rig.proj.body = `{"state":"done","word":"workspaces_exist","path":"/etc/shadow","token":"TOK-CANARY"}`
			w := serve(rig.g, wreq("/requests/"+kind+"/"+reqTestID+"/"+act, `{}`))
			if w.Code != 200 || rig.proj.count() != 1 || rig.dash.count() != 0 {
				t.Fatalf("%s %s: %d (projects %d, dashboard %d)", kind, act, w.Code, rig.proj.count(), rig.dash.count())
			}
			if got := rig.proj.calls[0]; got.URL.Path != "/requests/"+kind+"/"+reqTestID+"/"+act || got.Method != "POST" || got.Header.Get("X-Cirak-Operator") != testUser || rig.proj.bodies[0] != "{}" {
				t.Errorf("the upstream request: %s %s %q body %q", got.Method, got.URL.Path, got.Header.Get("X-Cirak-Operator"), rig.proj.bodies[0])
			}
			if got := w.Body.String(); got != `{"state":"done","word":"workspaces_exist"}` {
				t.Errorf("the answer: %q", got)
			}
			if len(rig.audit) != 1 || rig.audit[0].Action != "cleanup_"+act || rig.audit[0].Outcome != "accepted" || rig.audit[0].Project != "" || rig.audit[0].Event != "cleanup_decide" ||
				strings.Contains(rig.audit[0].Route+rig.audit[0].Action, reqTestID) {
				t.Errorf("audit %+v", rig.audit)
			}
		}
	}
}

func TestARefusalOfADecisionKeepsOnlyItsClosedWords(t *testing.T) {
	rig := newWriteGate(t, true)
	rig.proj.status, rig.proj.body = 409, `{"error_code":"CONFLICT","reason":"cleanup_not_pending","detail":"SECRET","state":"done"}`
	w := serve(rig.g, wreq("/requests/project/"+reqTestID+"/yes", `{}`))
	if w.Code != 409 || w.Body.String() != `{"error_code":"CONFLICT","reason":"cleanup_not_pending"}` {
		t.Errorf("%d %q", w.Code, w.Body.String())
	}
	if len(rig.audit) != 1 || rig.audit[0].Outcome != "refused" || rig.audit[0].Reason != "cleanup_not_pending" || rig.audit[0].Code != "CONFLICT" {
		t.Errorf("audit %+v", rig.audit)
	}
	rig = newWriteGate(t, true)
	rig.proj.body = `{"state":"Not A Word <b>","word":"../x"}`
	if w := serve(rig.g, wreq("/requests/project/"+reqTestID+"/yes", `{}`)); w.Body.String() != `{}` {
		t.Errorf("words outside the closed shape: %q", w.Body.String())
	}
}

func TestADecisionThatIsNotExactlyTheEmptyObjectOnARealPathIsRefusedAtTheGate(t *testing.T) {
	for _, body := range []string{`{"force":true}`, `[]`, ``, `{} {}`, `null`, `{"confirm":"x"}`} {
		rig := newWriteGate(t, true)
		if w := serve(rig.g, wreq("/requests/project/"+reqTestID+"/yes", body)); w.Code != 400 || rig.proj.count() != 0 {
			t.Errorf("%q: %d (projects %d)", body, w.Code, rig.proj.count())
		}
	}
	for _, target := range []string{"/requests/project/xyz/yes", "/requests/project/" + strings.ToUpper(reqTestID) + "/yes", "/requests/disk/" + reqTestID + "/yes",
		"/requests/project/" + reqTestID + "/approve", "/requests/project/" + reqTestID + "/yes/", "/requests/project/" + reqTestID + "/yes?x=1", "/requests//" + reqTestID + "/yes",
		"/requests/project/..%2f" + reqTestID + "/yes", "/requests/" + reqTestID + "/yes"} {
		rig := newWriteGate(t, true)
		if w := serve(rig.g, wreq(target, `{}`)); w.Code == 200 || rig.proj.count() != 0 {
			t.Errorf("%s: %d (projects %d)", target, w.Code, rig.proj.count())
		}
	}
}

func TestTheClassOfTheYesIsThatOfTheRemovalItself(t *testing.T) {
	for kind, removal := range map[string]string{"agent": "/workspaces/{id}/agents/{agent}/archive", "workspace": "/workspaces/{id}/remove", "project": "/projects/{name}/remove"} {
		for _, act := range []string{"yes", "no"} {
			got, ok := access.WriteRows["/requests/"+kind+"/{id}/"+act]
			if !ok || got != access.WriteRows[removal] {
				t.Errorf("%s %s: %q, the removal's row is %q", kind, act, got, access.WriteRows[removal])
			}
		}
	}
	// and every template of the write surface has a row: a template with none does not exist for anybody
	for _, tm := range WriteTemplates() {
		if _, ok := access.WriteRows[tm]; !ok && !access.OpenRoutes[tm] {
			t.Errorf("%s has no row", tm)
		}
	}
}

// The six request templates of the projects package are the last six of the gate's write templates and each is on the pinned list (ONE-LIST: the list is one place).
func TestTheRequestTemplatesOfTheProjectsPackageAreWriteTemplatesOfTheGateAndPinned(t *testing.T) {
	got := map[string]bool{}
	for _, w := range WriteTemplates() {
		got[w] = true
	}
	pinned := map[string]bool{}
	for _, w := range pinnedWrites {
		pinned[w] = true
	}
	if len(projects.RequestTemplates()) != 6 {
		t.Fatalf("%v", projects.RequestTemplates())
	}
	for _, tm := range projects.RequestTemplates() {
		if !got[tm] || !pinned[tm] {
			t.Errorf("%s: gate %v, pinned %v", tm, got[tm], pinned[tm])
		}
	}
}
