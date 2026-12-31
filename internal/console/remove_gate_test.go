package console

import (
	"encoding/json"
	"strings"
	"testing"
)

// PROJECT-REMOVE: the gate's template for a project's removal: the body is exactly `{}`, the upstream path is built from the validated name, and the answer is rebuilt from closed fields.

func TestARemovalReachesTheProjectsSocketWithTheBodyOfNothingAndItsOwnAuditWord(t *testing.T) {
	rig := newWriteGate(t, true)
	rig.proj.body = `{"project":"shyntr","removed":true,"archive":"20261230T120000Z","clone_kept":"clone_kept_failed","path":"/etc/shadow","token":"TOK-CANARY"}`
	w := serve(rig.g, wreq("/projects/shyntr/remove", `{}`))
	if w.Code != 200 || rig.proj.count() != 1 || rig.dash.count() != 0 {
		t.Fatalf("%d (projects %d, dashboard %d)", w.Code, rig.proj.count(), rig.dash.count())
	}
	if got := rig.proj.calls[0]; got.URL.Path != "/projects/shyntr/remove" || got.Method != "POST" || got.Header.Get("X-Cirak-Operator") != testUser || rig.proj.bodies[0] != "{}" {
		t.Errorf("the upstream request: %s %s %q body %q", got.Method, got.URL.Path, got.Header.Get("X-Cirak-Operator"), rig.proj.bodies[0])
	}
	if got := w.Body.String(); got != `{"archive":"20261230T120000Z","clone_kept":"clone_kept_failed","removed":true}` {
		t.Errorf("the answer: %q", got)
	}
	if len(rig.audit) != 1 || rig.audit[0].Action != "remove" || rig.audit[0].Outcome != "accepted" || rig.audit[0].Project != "shyntr" || rig.audit[0].Event != "project_remove" {
		t.Errorf("audit %+v", rig.audit)
	}
	rig = newWriteGate(t, true)
	rig.proj.body = `{"removed":true,"clone_kept":"/etc/shadow","archive":"../../etc/shadow"}`
	if w := serve(rig.g, wreq("/projects/shyntr/remove", `{}`)); w.Body.String() != `{"removed":true}` {
		t.Errorf("an unknown word for the clone, a stamp outside its shape: %q", w.Body.String())
	}
	rig = newWriteGate(t, true)
	rig.proj.body = `{"removed":true,"clone_kept":"clone_kept_unsaved"}`
	if w := serve(rig.g, wreq("/projects/shyntr/remove", `{}`)); w.Body.String() != `{"removed":true}` {
		t.Errorf("a word of the old plan: %q", w.Body.String())
	}
}

func TestTheRefusalOfARemovalKeepsItsClosedWordsAndOnlyNamesOfAClosedShape(t *testing.T) {
	rig := newWriteGate(t, true)
	many := make([]string, 30)
	for i := range many {
		many[i] = `"ws"`
	}
	rig.proj.status = 409
	rig.proj.body = `{"error_code":"CONFLICT","reason":"workspaces_exist","detail":"SECRET","names":["ws-a","bad name","../x",` + strings.Join(many, ",") + `]}`
	w := serve(rig.g, wreq("/projects/shyntr/remove", `{}`))
	var out struct {
		Code, Reason string
		Names        []string
		Detail       any
	}
	if w.Code != 409 || strings.Contains(w.Body.String(), "SECRET") || strings.Contains(w.Body.String(), "bad name") || strings.Contains(w.Body.String(), "../x") {
		t.Fatalf("%d %q", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Names) != 20 || out.Names[0] != "ws-a" {
		t.Errorf("names: %v", out.Names)
	}
	if len(rig.audit) != 1 || rig.audit[0].Outcome != "refused" || rig.audit[0].Reason != "workspaces_exist" || rig.audit[0].Code != "CONFLICT" {
		t.Errorf("audit %+v", rig.audit)
	}
	rig = newWriteGate(t, true)
	rig.proj.status, rig.proj.body = 404, `{"error_code":"NOT_FOUND","reason":"project_unknown","names":["x"]}`
	if w := serve(rig.g, wreq("/projects/shyntr/remove", `{}`)); strings.Contains(w.Body.String(), "names") || !strings.Contains(w.Body.String(), "project_unknown") {
		t.Errorf("another refusal: %q", w.Body.String())
	}
}

func TestARemovalBodyThatIsNotExactlyNothingIsRefusedAtTheGate(t *testing.T) {
	for _, body := range []string{`{"force":true}`, `[]`, ``, `{} {}`, `{"a":1}`, `null`} {
		rig := newWriteGate(t, true)
		w := serve(rig.g, wreq("/projects/shyntr/remove", body))
		if w.Code != 400 || rig.proj.count() != 0 {
			t.Errorf("%q: %d (projects %d)", body, w.Code, rig.proj.count())
		}
	}
	for _, target := range []string{"/projects/..%2fx/remove", "/projects/Bad%20Name/remove", "/projects/shyntr/remove/", "/projects/shyntr/remove?x=1", "/projects//remove"} {
		rig := newWriteGate(t, true)
		w := serve(rig.g, wreq(target, `{}`))
		if w.Code == 200 || rig.proj.count() != 0 {
			t.Errorf("%s: %d (projects %d)", target, w.Code, rig.proj.count())
		}
	}
}
