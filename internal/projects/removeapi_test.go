package projects

import (
	"context"
	"strings"
	"testing"
)

type fakeRemover struct {
	calls []string
	res   RemoveResult
	err   *Error
}

func (f *fakeRemover) Remove(_ context.Context, name string) (RemoveResult, *Error) {
	f.calls = append(f.calls, name)
	return f.res, f.err
}

func removeHarness(t *testing.T, rm ProjectRemover) *consoleHarness {
	ch := newConsoleHarness(t, true)
	ch.h = WithRemover(NewConsoleHandler(ch.reg, ch.onb, func(a ConsoleAudit) { ch.audit = append(ch.audit, a) }), rm)
	return ch
}

func TestTheRemoveRouteRemovesAndSaysWhatStayedAndAuditsWithoutAValue(t *testing.T) {
	for kept, want := range map[string]string{"": "", CloneKeptFailed: CloneKeptFailed, "something else": CloneKeptFailed, "clone_kept_unsaved": CloneKeptFailed} {
		rm := &fakeRemover{res: RemoveResult{CloneKept: kept, Archive: "20261230T120000Z"}}
		ch := removeHarness(t, rm)
		rec, body := ch.do(creq{target: "/projects/shyntr/remove", body: `{}`})
		if rec.Code != 200 || body["removed"] != true || body["project"] != "shyntr" || body["clone_kept"] != want || body["archive"] != "20261230T120000Z" || len(rm.calls) != 1 || rm.calls[0] != "shyntr" {
			t.Fatalf("%q: %d %v %v", kept, rec.Code, body, rm.calls)
		}
		a := ch.audit[len(ch.audit)-1]
		if a.Event != "project_remove" || a.Outcome != "removed" || a.Project != "shyntr" || a.Route != "/projects/{name}/remove" || a.Operator != "nevzatcirak" || a.Reason != want {
			t.Fatalf("audit %+v", a)
		}
	}
}

func TestARefusalToRemoveCarriesTheClosedWordsAndOnlyNamesOfAClosedShape(t *testing.T) {
	rm := &fakeRemover{res: RemoveResult{Names: []string{"ws-a", "bad name", "../x", "agent_1", strings.Repeat("a", 65)}}, err: fail("CONFLICT", ReasonWorkspacesExist, "SECRET-TEXT /etc/shadow")}
	ch := removeHarness(t, rm)
	rec, body := ch.do(creq{target: "/projects/shyntr/remove", body: `{}`})
	names, _ := body["names"].([]any)
	if rec.Code != 409 || body["reason"] != "workspaces_exist" || body["error_code"] != "CONFLICT" || len(names) != 2 || names[0] != "ws-a" || names[1] != "agent_1" {
		t.Fatalf("%d %v", rec.Code, body)
	}
	if strings.Contains(rec.Body.String(), "SECRET") || strings.Contains(rec.Body.String(), "shadow") {
		t.Error("the service's text reached the browser")
	}
	if a := ch.audit[len(ch.audit)-1]; a.Outcome != "refused" || a.Reason != "workspaces_exist" || a.Code != "CONFLICT" {
		t.Errorf("audit %+v", a)
	}
	for code, c := range map[string]struct {
		err    *Error
		status int
		reason string
	}{"unknown": {fail("NOT_FOUND", ReasonProjectUnknown, "x"), 404, "project_unknown"}, "busy": {fail("CONFLICT", ReasonProjectBusy, "x"), 409, "project_busy"}, "store": {fail("INTERNAL", "store", "x"), 500, "store"}} {
		ch := removeHarness(t, &fakeRemover{err: c.err})
		rec, body := ch.do(creq{target: "/projects/shyntr/remove", body: `{}`})
		if rec.Code != c.status || body["reason"] != c.reason || body["names"] != nil {
			t.Errorf("%s: %d %v", code, rec.Code, body)
		}
	}
	empty := removeHarness(t, &fakeRemover{res: RemoveResult{}, err: fail("CONFLICT", ReasonWorkspacesExist, "x")})
	if _, body := empty.do(creq{target: "/projects/shyntr/remove", body: `{}`}); body["names"] == nil {
		t.Error("the names are absent, not an empty list")
	}
}

func TestTheRemoveRouteIsClosedLikeTheOthers(t *testing.T) {
	plain := newConsoleHarness(t, true)
	if rec, body := plain.do(creq{target: "/projects/shyntr/remove", body: `{}`}); rec.Code != 403 || body["reason"] != "remove_disabled" {
		t.Fatalf("no remover: %d %v", rec.Code, body)
	}
	var nilRemover *Remover
	if rec, body := removeHarness(t, nilRemover).do(creq{target: "/projects/shyntr/remove", body: `{}`}); rec.Code != 403 || body["reason"] != "remove_disabled" {
		t.Fatalf("a typed nil remover: %d %v", rec.Code, body)
	}
	rm := &fakeRemover{}
	ch := removeHarness(t, rm)
	for name, c := range map[string]struct {
		r    creq
		code int
	}{
		"get":            {creq{method: "GET", target: "/projects/shyntr/remove"}, 405},
		"a query":        {creq{target: "/projects/shyntr/remove?x=1", body: `{}`}, 400},
		"no operator":    {creq{target: "/projects/shyntr/remove", body: `{}`, noOperator: true}, 403},
		"another type":   {creq{target: "/projects/shyntr/remove", body: `{}`, ctype: "text/plain"}, 415},
		"a field":        {creq{target: "/projects/shyntr/remove", body: `{"force":true}`}, 400},
		"not an object":  {creq{target: "/projects/shyntr/remove", body: `[]`}, 400},
		"no body":        {creq{target: "/projects/shyntr/remove", body: ``}, 400},
		"a bad name":     {creq{target: "/projects/..%2fx/remove", body: `{}`}, 404},
		"a trailing dir": {creq{target: "/projects/shyntr/remove/x", body: `{}`}, 404},
		"too big":        {creq{target: "/projects/shyntr/remove", body: `{"a":"` + strings.Repeat("x", 5000) + `"}`}, 413},
	} {
		if rec, _ := ch.do(c.r); rec.Code != c.code {
			t.Errorf("%s: %d, want %d", name, rec.Code, c.code)
		}
	}
	if len(rm.calls) != 0 {
		t.Errorf("a refused request reached the remover: %v", rm.calls)
	}
	if h := WithRemover(NewConsoleHandler(ch.reg, ch.onb, nil), rm); h == nil {
		t.Error("nil handler")
	}
}

func TestTheHandlerCapsTheNamesItAnswersWithWhateverTheRemoverGave(t *testing.T) {
	many := make([]string, 60)
	for i := range many {
		many[i] = "ws"
	}
	ch := removeHarness(t, &fakeRemover{res: RemoveResult{Names: many}, err: fail("CONFLICT", ReasonWorkspacesExist, "x")})
	_, body := ch.do(creq{target: "/projects/shyntr/remove", body: `{}`})
	if names, _ := body["names"].([]any); len(names) != maxRemoveNames {
		t.Errorf("%d names", len(names))
	}
}

func TestAnArchiveStampOutsideItsShapeIsNotPassedOn(t *testing.T) {
	for _, st := range []string{"../../etc", "2026-12-30", "20261230T120000Z\n", "<b>"} {
		ch := removeHarness(t, &fakeRemover{res: RemoveResult{Archive: st}})
		if _, body := ch.do(creq{target: "/projects/shyntr/remove", body: `{}`}); body["archive"] != "" {
			t.Errorf("%q: %v", st, body["archive"])
		}
	}
}

func TestTheRemoveRouteNamesTheNestedRepositoriesInAClosedShape(t *testing.T) {
	rm := &fakeRemover{res: RemoveResult{Nested: []string{"vendor/lib", "a b/c", "x\ny", "<script>", strings.Repeat("a", 300)}}, err: fail("CONFLICT", ReasonNestedRepository, "x")}
	ch := removeHarness(t, rm)
	rec, body := ch.do(creq{target: "/projects/shyntr/remove", body: `{}`})
	paths, _ := body["paths"].([]any)
	if rec.Code != 409 || body["reason"] != "nested_repository" || len(paths) != 2 || paths[0] != "vendor/lib" || paths[1] != "a b/c" {
		t.Fatalf("%d %v", rec.Code, body)
	}
}

// FIX-2877-2: the answer says a key of the project's own was removed with it (a bool, nothing of the key).
func TestTheRemoveRouteSaysWhenAKeyOfTheProjectsOwnWentWithIt(t *testing.T) {
	for _, had := range []bool{false, true} {
		rm := &fakeRemover{res: RemoveResult{KeyRemoved: had}}
		ch := removeHarness(t, rm)
		rec, body := ch.do(creq{target: "/projects/shyntr/remove", body: `{}`})
		if rec.Code != 200 || body["key_removed"] != had {
			t.Fatalf("%v: %d %v", had, rec.Code, body)
		}
	}
}

// FIX-2877-2: registering a project under a name that is new asks the remover's ForgetOwnKey first (a key an earlier project of that name left) and the answer says it did.
type keyForgettingRemover struct {
	fakeRemover
	asked []string
	had   bool
}

func (k *keyForgettingRemover) ForgetOwnKey(name string) bool {
	k.asked = append(k.asked, name)
	return k.had
}

func TestRegisteringANewProjectForgetsAKeyAnEarlierOneLeftAndSaysSo(t *testing.T) {
	rm := &keyForgettingRemover{had: true}
	ch := removeHarness(t, rm)
	rec, body := ch.do(creq{target: "/projects", body: regBody})
	if rec.Code != 200 || body["key_forgotten"] != true || len(rm.asked) != 1 || rm.asked[0] != "shyntr" {
		t.Fatalf("%d %v %v", rec.Code, body, rm.asked)
	}
	// a name that exists is refused before anything is asked
	rec, _ = ch.do(creq{target: "/projects", body: strings.Replace(regBody, "key-0000-0001", "key-0000-0002", 1)})
	if rec.Code != 409 || len(rm.asked) != 1 {
		t.Fatalf("%d %v", rec.Code, rm.asked)
	}
}
