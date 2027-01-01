package console

import "testing"

// ARCHIVE-DELETE (task #2723, D214): POST /archived/{id}/delete is proxied to the workspaces socket only, with the canonical body {"confirm":"<the archive's id>"}, and audited.
func TestTheArchivedDeleteTemplateReachesOnlyTheWorkspacesSocketAndIsAudited(t *testing.T) {
	rig := newWsGate(t, true)
	const id = "0123456789ab"
	p := "/archived/" + id + "/delete"
	if w := serve(rig.g, wreq(p, ` { "confirm" : "`+id+`" } `)); w.Code != 200 {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	if rig.others() != 0 || rig.wsp.count() != 1 || rig.wsp.calls[0].URL.Path != p || rig.wsp.bodies[0] != `{"confirm":"`+id+`"}` {
		t.Fatalf("calls: other %d workspaces %d bodies %v", rig.others(), rig.wsp.count(), rig.wsp.bodies)
	}
	if len(rig.audit) != 1 || rig.audit[0].Event != "archive_delete" || rig.audit[0].Route != "/archived/{id}/delete" || rig.audit[0].Action != "archive_delete" || rig.audit[0].Outcome != "accepted" || rig.audit[0].Operator != testUser {
		t.Errorf("audit %+v", rig.audit)
	}
	for name, c := range map[string]struct{ path, body string }{
		"no confirmation": {p, `{}`},
		"another id":      {p, `{"confirm":"ba9876543210"}`},
		"a field":         {p, `{"confirm":"` + id + `","x":1}`},
		"a short id":      {"/archived/0123456789a/delete", `{"confirm":"0123456789a"}`},
		"a capital id":    {"/archived/0123456789AB/delete", `{"confirm":"0123456789AB"}`},
		"a workspace id":  {"/archived/" + wsGateA + "/delete", `{"confirm":"` + wsGateA + `"}`},
		"a sub-path":      {p + "/x", `{"confirm":"` + id + `"}`},
		"another verb":    {"/archived/" + id + "/download", `{"confirm":"` + id + `"}`},
		"no verb":         {"/archived/" + id, `{"confirm":"` + id + `"}`},
		"a query":         {p + "?x=1", `{"confirm":"` + id + `"}`},
	} {
		rig := newWsGate(t, true)
		if w := serve(rig.g, wreq(c.path, c.body)); w.Code == 200 || rig.wsp.count() != 0 || rig.others() != 0 {
			t.Errorf("%s: %d, socket calls %d", name, w.Code, rig.wsp.count())
		}
	}
	if w := serve(newWsGate(t, false).g, wreq(p, `{"confirm":"`+id+`"}`)); w.Code == 200 {
		t.Error("without the workspaces socket the delete answered 200")
	}
}

func TestTheArchivedPolicyTemplateTakesOnlyTheThreeChoices(t *testing.T) {
	rig := newWsGate(t, true)
	if w := serve(rig.g, wreq("/archived/policy", ` { "keep_days" : 90 } `)); w.Code != 200 || rig.wsp.count() != 1 || rig.wsp.calls[0].URL.Path != "/archived/policy" || rig.wsp.bodies[0] != `{"keep_days":90}` || rig.others() != 0 {
		t.Fatalf("%d %v", w.Code, rig.wsp.bodies)
	}
	if len(rig.audit) != 1 || rig.audit[0].Event != "archive_policy" || rig.audit[0].Action != "archive_policy" || rig.audit[0].Route != "/archived/policy" {
		t.Errorf("audit %+v", rig.audit)
	}
	for _, days := range []string{"0", "365"} {
		r := newWsGate(t, true)
		if w := serve(r.g, wreq("/archived/policy", `{"keep_days":`+days+`}`)); w.Code != 200 || r.wsp.bodies[0] != `{"keep_days":`+days+`}` {
			t.Errorf("%s: %d", days, w.Code)
		}
	}
	for name, body := range map[string]string{"empty": `{}`, "30 days": `{"keep_days":30}`, "negative": `{"keep_days":-1}`, "a text": `{"keep_days":"90"}`, "a field": `{"keep_days":90,"x":1}`, "two": `{"keep_days":90}{}`, "a float": `{"keep_days":90.5}`, "null": `{"keep_days":null}`} {
		r := newWsGate(t, true)
		if w := serve(r.g, wreq("/archived/policy", body)); w.Code == 200 || r.wsp.count() != 0 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
}

// ARCHIVES-ALL (#3051): "also" names the kinds besides agents that "Delete by itself" covers (1 workspaces, 2 projects): 0 to 3, nothing else.
func TestTheArchivedPolicyTemplateTakesTheKindsAsZeroToThreeAndNothingElse(t *testing.T) {
	for also, want := range map[string]string{"0": `{"keep_days":90}`, "1": `{"keep_days":90,"also":1}`, "2": `{"keep_days":90,"also":2}`, "3": `{"keep_days":90,"also":3}`} {
		r := newWsGate(t, true)
		if w := serve(r.g, wreq("/archived/policy", `{"keep_days":90,"also":`+also+`}`)); w.Code != 200 || r.wsp.count() != 1 || r.wsp.bodies[0] != want {
			t.Errorf("also %s: %d %v", also, w.Code, r.wsp.bodies)
		}
	}
	for name, body := range map[string]string{"4": `{"keep_days":90,"also":4}`, "negative": `{"keep_days":90,"also":-1}`, "a text": `{"keep_days":90,"also":"1"}`, "a float": `{"keep_days":90,"also":1.5}`, "a list": `{"keep_days":90,"also":[1]}`, "a field": `{"keep_days":90,"also":1,"x":1}`} {
		r := newWsGate(t, true)
		if w := serve(r.g, wreq("/archived/policy", body)); w.Code == 200 || r.wsp.count() != 0 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
}
