package projects

import (
	"strings"
	"testing"
)

// PROJECT-KEY (#2717): POST /projects/{name}/publish/key on the projects socket. The key's value reaches the store once and is in no answer and no audit line.

type fakeKeyPub struct {
	fakePub
	keys []string
}

func (f *fakeKeyPub) SetKeyChoice(name string, own bool, op string) error {
	f.keys = append(f.keys, "choice:"+name+":"+boolS(own)+":"+op)
	return f.err
}
func (f *fakeKeyPub) SetProjectKey(name, remote, token, expires, op string) error {
	f.keys = append(f.keys, "set:"+name+":"+remote+":"+token+":"+expires+":"+op)
	return f.err
}
func (f *fakeKeyPub) ClearProjectKey(name, op string) error {
	f.keys = append(f.keys, "clear:"+name+":"+op)
	return f.err
}

func TestAProjectKeyBodyIsOneOfFourStrictShapes(t *testing.T) {
	for _, c := range []struct{ body, reason string }{
		{`{"action":"own"}`, ""}, {`{"action":"common"}`, ""}, {`{"action":"clear"}`, ""}, {tokBody, ""},
		{`{"action":"own","value":"x"}`, "body"}, {`{"action":"clear","expires":"2027-02-01"}`, "body"}, {`{"action":"both"}`, "action"}, {`{}`, "action"},
		{`{"action":"set"}`, "value"}, {`{"action":"set","value":"short","expires":"2027-02-01"}`, "value"}, {`{"action":"set","value":"` + tokVal + `"}`, "expires"},
		{`{"action":"set","value":"` + tokVal + `","expires":"tomorrow"}`, "expires"}, {`{"action":"own","x":1}`, "body"}, {`{"action":"own"} {}`, "body"},
	} {
		if _, reason := DecodePublishKey([]byte(c.body)); reason != c.reason {
			t.Errorf("%s: %q, want %q", c.body, reason, c.reason)
		}
	}
}

func TestTheProjectKeyRouteRefusesEveryMalformedRequestWithoutTouchingTheStore(t *testing.T) {
	r := struct{ target, body string }{"/projects/shyntr/publish/key", tokBody}
	for _, c := range []struct {
		name string
		c    creq
		want int
	}{
		{"GET", creq{method: "GET", target: r.target}, 405},
		{"PUT", creq{method: "PUT", target: r.target, body: r.body}, 405},
		{"a query", creq{target: r.target + "?a=1", body: r.body}, 400},
		{"no operator", creq{target: r.target, body: r.body, noOperator: true}, 403},
		{"a bad operator", creq{target: r.target, body: r.body, operator: "no body"}, 403},
		{"text/plain", creq{target: r.target, body: r.body, ctype: "text/plain"}, 415},
		{"too big", creq{target: r.target, body: `{"x":"` + strings.Repeat("a", 5000) + `"}`}, 413},
		{"an unknown field", creq{target: r.target, body: strings.Replace(r.body, "}", `,"z":1}`, 1)}, 400},
	} {
		f := &fakeKeyPub{}
		ch := pubHarness(t, f)
		if w, _ := ch.do(c.c); w.Code != c.want {
			t.Errorf("%s: %d, want %d (%s)", c.name, w.Code, c.want, w.Body.String())
		}
		if len(f.keys) != 0 {
			t.Errorf("%s: the store was called: %v", c.name, f.keys)
		}
	}
}

func TestTheProjectKeyRouteReachesTheStoreForARegisteredProjectAndTheValueIsInNoAnswerAndNoAudit(t *testing.T) {
	f := &fakeKeyPub{}
	ch := pubHarness(t, f)
	for _, c := range []struct{ body, call, outcome string }{
		{`{"action":"own"}`, "choice:shyntr:1:nevzatcirak", "key_own"},
		{`{"action":"common"}`, "choice:shyntr:0:nevzatcirak", "key_common"},
		{tokBody, "set:shyntr:shyntr/shyntr:" + tokVal + ":2027-02-01:nevzatcirak", "key_set"},
		{`{"action":"clear"}`, "clear:shyntr:nevzatcirak", "key_cleared"},
	} {
		f.keys, ch.audit = nil, nil
		w, _ := ch.do(creq{target: "/projects/shyntr/publish/key", body: c.body})
		if w.Code != 200 || len(f.keys) != 1 || f.keys[0] != c.call || strings.Contains(w.Body.String(), tokVal) {
			t.Fatalf("%s: %d %s %v", c.body, w.Code, w.Body.String(), f.keys)
		}
		if len(ch.audit) != 1 || ch.audit[0].Event != "project_publish_key" || ch.audit[0].Outcome != c.outcome || ch.audit[0].Project != "shyntr" || strings.Contains(strings.Join([]string{ch.audit[0].Event, ch.audit[0].Outcome, ch.audit[0].Project, ch.audit[0].Operator}, " "), tokVal) {
			t.Errorf("%s: audit %+v", c.body, ch.audit)
		}
	}
	f.keys = nil
	if w, out := ch.do(creq{target: "/projects/nothere/publish/key", body: `{"action":"own"}`}); w.Code != 404 || out["reason"] != "project_unknown" || len(f.keys) != 0 {
		t.Errorf("an unknown project: %d %s %v", w.Code, w.Body.String(), f.keys)
	}
	f.err = refusal("classic_token")
	if w, out := ch.do(creq{target: "/projects/shyntr/publish/key", body: tokBody}); w.Code != 400 || out["reason"] != "classic_token" || strings.Contains(w.Body.String(), tokVal) {
		t.Errorf("a refusal: %d %s", w.Code, w.Body.String())
	}
	if w, out := pubHarness(t, nil).do(creq{target: "/projects/shyntr/publish/key", body: `{"action":"own"}`}); w.Code != 403 || out["reason"] != "publish_disabled" {
		t.Errorf("no store: %d %s", w.Code, w.Body.String())
	}
	// a PublishAdmin that has no key store answers a closed word
	if w, out := pubHarness(t, &fakePub{}).do(creq{target: "/projects/shyntr/publish/key", body: `{"action":"own"}`}); w.Code != 403 || out["reason"] != "project_key_disabled" {
		t.Errorf("no key store: %d %s", w.Code, w.Body.String())
	}
}
