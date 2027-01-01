package main

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/archives"
)

// ARCHIVE-DELETE (task #2723, D214): the workspaces socket's one archive route.

func TestTheWorkspacesSocketDeletesOneArchiveByItsIdAndAuditsIt(t *testing.T) {
	const id = "0123456789ab"
	rig := newWspRig(t, "")
	var got []string
	rig.svc.deleteArchive = func(x string) error { got = append(got, x); return nil }
	w := rig.post("/archived/"+id+"/delete", `{"confirm":"`+id+`"}`)
	if w.Code != 200 || w.Body.String() != `{}` || len(got) != 1 || got[0] != id {
		t.Fatalf("%d %s %v", w.Code, w.Body.String(), got)
	}
	if len(rig.audit) != 1 || rig.audit[0].Action != "archive_delete" || rig.audit[0].Archive != id || rig.audit[0].Outcome != "accepted" || rig.audit[0].Operator != "nevzatcirak" || rig.audit[0].Workspace != "" {
		t.Errorf("audit %+v", rig.audit)
	}
	for name, c := range map[string]struct{ path, body string }{
		"no confirmation": {"/archived/" + id + "/delete", `{}`},
		"another id":      {"/archived/" + id + "/delete", `{"confirm":"ba9876543210"}`},
		"an extra field":  {"/archived/" + id + "/delete", `{"confirm":"` + id + `","x":1}`},
		"a bad id":        {"/archived/0123456789AB/delete", `{"confirm":"0123456789AB"}`},
		"a long id":       {"/archived/0123456789abc/delete", `{"confirm":"0123456789abc"}`},
		"a short id":      {"/archived/0123456789a/delete", `{"confirm":"0123456789a"}`},
		"another verb":    {"/archived/" + id + "/remove", `{"confirm":"` + id + `"}`},
		"a query":         {"/archived/" + id + "/delete?x=1", `{"confirm":"` + id + `"}`},
	} {
		got = nil
		if w := rig.post(c.path, c.body); w.Code == 200 || len(got) != 0 {
			t.Errorf("%s: %d %v", name, w.Code, got)
		}
	}
	if w := rig.post("/archived/"+id+"/delete", `{"confirm":"`+id+`"}`, func(r *http.Request) { r.Header.Del("X-Cirak-Operator") }); w.Code != 403 {
		t.Errorf("no operator: %d", w.Code)
	}
	rig2 := newWspRig(t, "same_user")
	rig2.svc.deleteArchive = func(string) error { t.Error("deleted under the same-user gate"); return nil }
	if w := rig2.post("/archived/"+id+"/delete", `{"confirm":"`+id+`"}`); w.Code != 403 {
		t.Errorf("same-user: %d", w.Code)
	}
}

func TestTheArchiveDeleteAnswersAreClosedWords(t *testing.T) {
	const id = "0123456789ab"
	for err, want := range map[error][2]string{archives.ErrDeleteUnknown: {"404", "archive_unknown"}, archives.ErrDeleteBusy: {"409", "archive_busy"}, archives.ErrDeleteUnverified: {"409", "archive_unverified"}, errors.New("rm /secret/x: denied"): {"500", "archive_storage"}} {
		rig := newWspRig(t, "")
		e := err
		rig.svc.deleteArchive = func(string) error { return e }
		w := rig.post("/archived/"+id+"/delete", `{"confirm":"`+id+`"}`)
		if !strings.HasPrefix(strings.TrimSpace(w.Result().Status), want[0]) || !strings.Contains(w.Body.String(), want[1]) || strings.Contains(w.Body.String(), "secret") {
			t.Errorf("%v: %s %s", err, w.Result().Status, w.Body.String())
		}
		if len(rig.audit) != 1 || rig.audit[0].Outcome != "refused" || rig.audit[0].Reason != want[1] {
			t.Errorf("%v: audit %+v", err, rig.audit)
		}
	}
	rig := newWspRig(t, "")
	if w := rig.post("/archived/"+id+"/delete", `{"confirm":"`+id+`"}`); w.Code != 403 || !strings.Contains(w.Body.String(), "archive_delete_off") {
		t.Errorf("no deleter: %d %s", w.Code, w.Body.String())
	}
}

func TestTheWorkspacesSocketSetsTheDeleteByItselfChoiceAndNothingElse(t *testing.T) {
	rig := newWspRig(t, "")
	var got []int
	rig.svc.setKeepDays = func(d, _ int) error { got = append(got, d); return nil }
	for _, d := range []string{"0", "90", "365"} {
		if w := rig.post("/archived/policy", `{"keep_days":`+d+`}`); w.Code != 200 {
			t.Fatalf("%s: %d %s", d, w.Code, w.Body.String())
		}
	}
	if len(got) != 3 || got[0] != 0 || got[1] != 90 || got[2] != 365 {
		t.Errorf("set %v", got)
	}
	if len(rig.audit) != 3 || rig.audit[1].Action != "archive_policy" || rig.audit[1].Reason != "keep_90" || rig.audit[1].Outcome != "accepted" {
		t.Errorf("audit %+v", rig.audit)
	}
	got = nil
	for name, b := range map[string]string{"30": `{"keep_days":30}`, "empty": `{}`, "a field": `{"keep_days":90,"x":1}`, "a text": `{"keep_days":"90"}`} {
		if w := rig.post("/archived/policy", b); w.Code != 400 || len(got) != 0 {
			t.Errorf("%s: %d %v", name, w.Code, got)
		}
	}
	if w := rig.post("/archived/policy?x=1", `{"keep_days":90}`); w.Code == 200 {
		t.Error("a query was accepted")
	}
	rig.svc.setKeepDays = func(int, int) error { return errors.New("write /secret: denied") }
	if w := rig.post("/archived/policy", `{"keep_days":90}`); w.Code != 500 || strings.Contains(w.Body.String(), "secret") || !strings.Contains(w.Body.String(), "archive_storage") {
		t.Errorf("a write error: %d %s", w.Code, w.Body.String())
	}
	rig.svc.setKeepDays = nil
	if w := rig.post("/archived/policy", `{"keep_days":90}`); w.Code != 403 {
		t.Errorf("no setter: %d", w.Code)
	}
}

// ARCHIVES-ALL (#3051): the socket hands the kinds to the setter, and a body without them means agents alone.
func TestTheWorkspacesSocketPassesTheKindsOfTheChoiceOnAndRefusesOthers(t *testing.T) {
	rig := newWspRig(t, "")
	var got [][2]int
	rig.svc.setKeepDays = func(d, a int) error { got = append(got, [2]int{d, a}); return nil }
	for body, want := range map[string][2]int{`{"keep_days":90}`: {90, 0}, `{"keep_days":90,"also":0}`: {90, 0}, `{"keep_days":365,"also":1}`: {365, 1}, `{"keep_days":90,"also":3}`: {90, 3}} {
		got = nil
		if w := rig.post("/archived/policy", body); w.Code != 200 || len(got) != 1 || got[0] != want {
			t.Errorf("%s: %d %v", body, w.Code, got)
		}
	}
	got = nil
	for _, body := range []string{`{"keep_days":90,"also":4}`, `{"keep_days":90,"also":-1}`, `{"keep_days":90,"also":"1"}`, `{"keep_days":90,"also":null,"x":1}`} {
		if w := rig.post("/archived/policy", body); w.Code != 400 || len(got) != 0 {
			t.Errorf("%s: %d %v", body, w.Code, got)
		}
	}
}
