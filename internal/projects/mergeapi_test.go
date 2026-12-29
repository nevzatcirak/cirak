package projects

import (
	"context"
	"strings"
	"testing"
)

// MRG-2 (ADR-022 A4): the setting of merging from Chat rides the project's publishing route; the person's decision is the new template /projects/{name}/publish/merge.

const mergeReqID = "0123456789abcdef0123456789abcdef"

type fakeMergePub struct {
	fakePub
	decision MergeDecision
}

func (f *fakeMergePub) SetMerge(name, level, method, remote, op string) error {
	f.calls = append(f.calls, "merge:"+name+":"+level+":"+method+":"+remote+":"+op)
	return f.err
}

func (f *fakeMergePub) Decide(_ context.Context, name, request, action, op, remote string) MergeDecision {
	f.calls = append(f.calls, "decide:"+name+":"+request+":"+action+":"+op+":"+remote)
	return f.decision
}

func TestTheMergeSettingRidesTheProjectSwitchAndNothingElseDoes(t *testing.T) {
	for _, c := range []struct{ body, reason string }{
		{`{"on":true}`, ""}, {`{"on":true,"merge":"ask"}`, ""}, {`{"on":true,"merge":"ask","method":"rebase"}`, ""}, {`{"on":true,"merge":"off"}`, ""}, {`{"on":true,"merge":"allow"}`, ""},
		{`{"on":true,"merge":"always"}`, "merge"}, {`{"on":true,"merge":1}`, "body"}, {`{"on":true,"merge":"ask","method":"fast"}`, "method"}, {`{"on":true,"merge":"ask","method":1}`, "body"},
		{`{"on":true,"method":"squash"}`, "method"}, {`{"on":true,"merge":"off","method":"squash"}`, "method"},
		{`{"on":false,"merge":"ask"}`, "body"}, {`{"on":false,"merge":"off"}`, ""}, {`{"on":false,"merge":"ask","method":"squash"}`, "body"}, {`{"on":true,"merge":"ask","x":1}`, "body"},
	} {
		if _, reason := DecodePublishProject([]byte(c.body)); reason != c.reason {
			t.Errorf("%s: %q, want %q", c.body, reason, c.reason)
		}
	}
}

func TestTheDecisionBodyIsTheIdAndOneOfTwoWords(t *testing.T) {
	for _, c := range []struct{ body, reason string }{
		{`{"request":"` + mergeReqID + `","action":"merge"}`, ""}, {`{"request":"` + mergeReqID + `","action":"decline"}`, ""},
		{`{"request":"` + mergeReqID + `","action":"approve"}`, "action"}, {`{"request":"` + mergeReqID + `","action":""}`, "action"}, {`{"request":"` + mergeReqID + `"}`, "body"},
		{`{"action":"merge"}`, "body"}, {`{"request":"abc","action":"merge"}`, "request"}, {`{"request":"` + strings.ToUpper(mergeReqID) + `","action":"merge"}`, "request"},
		{`{"request":"` + mergeReqID + `","action":"merge","x":1}`, "body"}, {`{"request":7,"action":"merge"}`, "request"}, {`[]`, "body"}, {``, "body"},
	} {
		if _, reason := DecodePublishMerge([]byte(c.body)); reason != c.reason {
			t.Errorf("%s: %q, want %q", c.body, reason, c.reason)
		}
	}
}

func TestTheClickReachesTheStoreWithTheProjectsRemoteAndTheOperatorAndIsAudited(t *testing.T) {
	for _, c := range []struct {
		d       MergeDecision
		outcome string
	}{{MergeDecision{Merged: true}, "merged"}, {MergeDecision{Declined: true}, "declined"}} {
		f := &fakeMergePub{decision: c.d}
		ch := pubHarness(t, f)
		w, out := ch.do(creq{target: "/projects/shyntr/publish/merge", body: `{"request":"` + mergeReqID + `","action":"merge"}`})
		if w.Code != 200 || len(f.calls) != 1 || out["project"] != "shyntr" {
			t.Fatalf("%d %s %v", w.Code, w.Body.String(), f.calls)
		}
		if !strings.HasPrefix(f.calls[0], "decide:shyntr:"+mergeReqID+":merge:nevzatcirak:") || strings.HasSuffix(f.calls[0], ":") {
			t.Errorf("what the store got: %q", f.calls[0])
		}
		if len(ch.audit) != 1 || ch.audit[0].Event != "project_publish_merge" || ch.audit[0].Outcome != c.outcome || ch.audit[0].Project != "shyntr" {
			t.Errorf("audit %+v", ch.audit)
		}
	}
}

func TestAWordOfARefusedClickIsTheAnswerAndNeverGitHubsText(t *testing.T) {
	for _, c := range []struct {
		word   string
		status int
	}{{"merge_request_unknown", 404}, {"merge_request_expired", 409}, {"merge_request_done", 409}, {"merge_checks_failed", 409}, {"merge_unknown", 409}} {
		f := &fakeMergePub{decision: MergeDecision{Word: c.word}}
		ch := pubHarness(t, f)
		w, out := ch.do(creq{target: "/projects/shyntr/publish/merge", body: `{"request":"` + mergeReqID + `","action":"merge"}`})
		if w.Code != c.status || out["reason"] != c.word {
			t.Errorf("%s: %d %s", c.word, w.Code, w.Body.String())
		}
		if len(ch.audit) != 1 || ch.audit[0].Outcome == "merged" {
			t.Errorf("%s: audit %+v", c.word, ch.audit)
		}
	}
	f := &fakeMergePub{decision: MergeDecision{Word: "GitHub said: Bad credentials!"}} // a word that is not of the closed shape is never passed on
	ch := pubHarness(t, f)
	if w, _ := ch.do(creq{target: "/projects/shyntr/publish/merge", body: `{"request":"` + mergeReqID + `","action":"merge"}`}); w.Code != 500 || strings.Contains(w.Body.String(), "GitHub") {
		t.Errorf("%d %s", w.Code, w.Body.String())
	}
}

func TestTheClickNamesARegisteredProjectAndNeedsAStoreThatMerges(t *testing.T) {
	f := &fakeMergePub{}
	ch := pubHarness(t, f)
	if w, out := ch.do(creq{target: "/projects/nothere/publish/merge", body: `{"request":"` + mergeReqID + `","action":"merge"}`}); w.Code != 404 || out["reason"] != "project_unknown" || len(f.calls) != 0 {
		t.Errorf("an unknown project: %d %s %v", w.Code, w.Body.String(), f.calls)
	}
	plain := &fakePub{}
	ch = pubHarness(t, plain)
	if w, out := ch.do(creq{target: "/projects/shyntr/publish/merge", body: `{"request":"` + mergeReqID + `","action":"merge"}`}); w.Code != 403 || out["reason"] != "merge_disabled" || len(plain.calls) != 0 {
		t.Errorf("a store that does not merge: %d %s", w.Code, w.Body.String())
	}
	ch = pubHarness(t, nil)
	if w, out := ch.do(creq{target: "/projects/shyntr/publish/merge", body: `{"request":"` + mergeReqID + `","action":"merge"}`}); w.Code != 403 || out["reason"] != "merge_disabled" {
		t.Errorf("no store: %d %s", w.Code, w.Body.String())
	}
}

func TestTheSettingReachesTheStoreAfterTheSwitchWithTheRemoteAndNotWithoutAMergingStore(t *testing.T) {
	f := &fakeMergePub{}
	ch := pubHarness(t, f)
	if w, out := ch.do(creq{target: "/projects/shyntr/publish", body: `{"on":true,"merge":"ask","method":"squash"}`}); w.Code != 200 || out["merge"] != "ask" {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if len(f.calls) != 2 || !strings.HasPrefix(f.calls[0], "project:shyntr:10:") || !strings.HasPrefix(f.calls[1], "merge:shyntr:ask:squash:") || strings.Count(f.calls[1], "/") != 1 {
		t.Errorf("%v", f.calls)
	}
	f.calls = nil
	if w, out := ch.do(creq{target: "/projects/shyntr/publish", body: `{"on":true}`}); w.Code != 200 || out["merge"] != nil || len(f.calls) != 1 {
		t.Errorf("a switch without a merge key touched the setting: %d %s %v", w.Code, w.Body.String(), f.calls)
	}
	f.calls, f.err = nil, refusal("merge_allow_later")
	if w, out := ch.do(creq{target: "/projects/shyntr/publish", body: `{"on":true,"merge":"allow"}`}); w.Code != 400 || out["reason"] != "merge_allow_later" {
		t.Errorf("allow: %d %s", w.Code, w.Body.String())
	}
	plain := &fakePub{}
	ch = pubHarness(t, plain)
	if w, out := ch.do(creq{target: "/projects/shyntr/publish", body: `{"on":true,"merge":"ask"}`}); w.Code != 403 || out["reason"] != "merge_disabled" || len(plain.calls) != 0 {
		t.Errorf("a store that does not merge changed the switch: %d %s %v", w.Code, w.Body.String(), plain.calls)
	}
}

// FIX-2498 (task #2507, P3-5a of review #2499): a body the merge setting refuses changes nothing at all; publishing is not switched first.
func TestARefusedMergeSettingDoesNotSwitchPublishing(t *testing.T) {
	f := &fakeMergePub{}
	ch := pubHarness(t, f)
	if w, out := ch.do(creq{target: "/projects/shyntr/publish", body: `{"on":true,"merge":"allow"}`}); w.Code != 400 || out["reason"] != "merge_allow_later" {
		t.Errorf("allow: %d %s", w.Code, w.Body.String())
	}
	if len(f.calls) != 0 {
		t.Errorf("a refused setting changed the store: %v", f.calls)
	}
	if len(ch.audit) != 1 || ch.audit[0].Outcome == "switched_on" {
		t.Errorf("audit %+v", ch.audit)
	}
}
