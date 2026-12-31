package projects

import (
	"context"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/cleanup"
)

type fakeDecider struct {
	calls []string
	res   cleanup.Result
	err   *cleanup.Error
}

func (f *fakeDecider) Decide(_ context.Context, kind, id string, yes bool, op string) (cleanup.Result, *cleanup.Error) {
	f.calls = append(f.calls, kind+"|"+id+"|"+op)
	if yes {
		f.calls[len(f.calls)-1] += "|yes"
	}
	return f.res, f.err
}

const reqID = "0123456789abcdef0123456789abcdef"

func requestHarness(t *testing.T, d RequestDecider) *consoleHarness {
	ch := newConsoleHarness(t, true)
	ch.h = WithRequests(NewConsoleHandler(ch.reg, ch.onb, func(a ConsoleAudit) { ch.audit = append(ch.audit, a) }), d)
	return ch
}

func TestTheYesAndTheNoOfARequestReachTheServiceWithTheKindOfThePath(t *testing.T) {
	f := &fakeDecider{res: cleanup.Result{Record: cleanup.Record{State: "done"}}}
	ch := requestHarness(t, f)
	for _, kind := range []string{"agent", "workspace", "project"} {
		for _, act := range []string{"yes", "no"} {
			w, out := ch.do(creq{target: "/requests/" + kind + "/" + reqID + "/" + act, body: `{}`})
			if w.Code != 200 || out["state"] != "done" {
				t.Fatalf("%s %s: %d %v", kind, act, w.Code, out)
			}
		}
	}
	if len(f.calls) != 6 || f.calls[0] != "agent|"+reqID+"|nevzatcirak|yes" || f.calls[1] != "agent|"+reqID+"|nevzatcirak" || f.calls[4] != "project|"+reqID+"|nevzatcirak|yes" {
		t.Errorf("%v", f.calls)
	}
	for _, a := range ch.audit {
		if a.Event != "cleanup_decide" || a.Project != "" || strings.Contains(a.Route+a.Reason+a.Outcome, reqID) {
			t.Errorf("the line: %+v", a)
		}
	}
}

func TestADecisionNeedsTheEmptyObjectAnOperatorAndAServiceAndTheRightShape(t *testing.T) {
	f := &fakeDecider{res: cleanup.Result{Record: cleanup.Record{State: "declined"}}}
	ch := requestHarness(t, f)
	good := "/requests/project/" + reqID + "/yes"
	for name, c := range map[string]creq{
		"a body":            {target: good, body: `{"x":1}`},
		"no operator":       {target: good, body: `{}`, noOperator: true},
		"a query":           {target: good + "?a=1", body: `{}`},
		"GET":               {target: good, method: "GET", body: ``},
		"a bad id":          {target: "/requests/project/xyz/yes", body: `{}`},
		"an upper-case id":  {target: "/requests/project/" + strings.ToUpper(reqID) + "/yes", body: `{}`},
		"another kind":      {target: "/requests/disk/" + reqID + "/yes", body: `{}`},
		"another verb":      {target: "/requests/project/" + reqID + "/approve", body: `{}`},
		"a longer path":     {target: good + "/x", body: `{}`},
		"a text/plain body": {target: good, body: `{}`, ctype: "text/plain"},
	} {
		if w, _ := ch.do(c); w.Code < 400 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("the service was reached by %v", f.calls)
	}
	off := requestHarness(t, nil)
	if w, out := off.do(creq{target: good, body: `{}`}); w.Code != 403 || out["reason"] != "cleanup_disabled" {
		t.Errorf("no service: %d %v", w.Code, out)
	}
	var typedNil *cleanup.Service
	if w, out := requestHarness(t, typedNil).do(creq{target: good, body: `{}`}); w.Code != 403 || out["reason"] != "cleanup_disabled" {
		t.Errorf("a typed nil: %d %v", w.Code, out)
	}
}

func TestARefusalOfTheServiceKeepsItsClosedWordAndStatus(t *testing.T) {
	f := &fakeDecider{err: &cleanup.Error{Code: cleanup.CodeConflict, Reason: cleanup.ReasonNotPending}}
	ch := requestHarness(t, f)
	w, out := ch.do(creq{target: "/requests/workspace/" + reqID + "/yes", body: `{}`})
	if w.Code != 409 || out["error_code"] != "CONFLICT" || out["reason"] != "cleanup_not_pending" {
		t.Errorf("%d %v", w.Code, out)
	}
	f.err = &cleanup.Error{Code: "SOMETHING", Reason: "Not A Word"}
	w, out = ch.do(creq{target: "/requests/workspace/" + reqID + "/yes", body: `{}`})
	if w.Code != 500 || out["error_code"] != "INTERNAL" || out["reason"] != nil && out["reason"] != "" {
		t.Errorf("an open code: %d %v", w.Code, out)
	}
}
