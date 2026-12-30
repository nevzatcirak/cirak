package projects

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func ckHarness(t *testing.T, ck CloneKeyAdmin) *consoleHarness {
	t.Helper()
	cfg, _ := testConfig(t)
	ch := &consoleHarness{t: t, reg: open(t, cfg, true), onb: &fakeOnboarder{}}
	ch.h = NewConsoleHandlerWithKeys(ch.reg, ch.onb, func(a ConsoleAudit) { ch.audit = append(ch.audit, a) }, nil, nil, nil, ck)
	return ch
}

func TestTheCloneKeyRouteReachesTheStoreOnceAndTheAuditNamesNoValue(t *testing.T) {
	f := &fakePub{}
	ch := ckHarness(t, f)
	for _, c := range []struct{ body, call, outcome string }{
		{`{"action":"set","value":"` + ckTok + `","expires":"2027-02-01"}`, "token:" + ckTok + ":2027-02-01:nevzatcirak", "key_set"},
		{`{"action":"clear"}`, "clear:nevzatcirak", "key_cleared"},
	} {
		f.calls, ch.audit = nil, nil
		w, out := ch.do(creq{target: "/clone-key", body: c.body})
		if w.Code != 200 || len(f.calls) != 1 || f.calls[0] != c.call || len(out) != 1 {
			t.Fatalf("%s: %d %v %v", c.body, w.Code, f.calls, out)
		}
		if len(ch.audit) != 1 || ch.audit[0].Event != "clone_key" || ch.audit[0].Outcome != c.outcome || ch.audit[0].Operator != "nevzatcirak" {
			t.Fatalf("audit %+v", ch.audit)
		}
		if strings.Contains(fmt.Sprintf("%+v %v %s", ch.audit, out, w.Body.String()), "github_pat") {
			t.Errorf("the value is in an answer or an audit line")
		}
	}
}

func TestTheCloneKeyRouteRefusesWhatTheStoreWouldRefuseAndEveryMalformedRequestWithoutTouchingIt(t *testing.T) {
	f := &fakePub{}
	ch := ckHarness(t, f)
	tok := `"value":"` + ckTok + `"`
	for name, c := range map[string]creq{
		"GET":           {method: "GET", target: "/clone-key"},
		"a query":       {target: "/clone-key?x=1", body: `{"action":"clear"}`},
		"text":          {target: "/clone-key", ctype: "text/plain", body: `{"action":"clear"}`},
		"an unknown":    {target: "/clone-key", body: `{"action":"replace"}`},
		"clear + value": {target: "/clone-key", body: `{"action":"clear",` + tok + `}`},
		"no expiry":     {target: "/clone-key", body: `{"action":"set",` + tok + `}`},
		"a bad date":    {target: "/clone-key", body: `{"action":"set",` + tok + `,"expires":"1 Feb"}`},
		"a space":       {target: "/clone-key", body: `{"action":"set","value":"a b","expires":"2027-02-01"}`},
		"twice":         {target: "/clone-key", body: `{"action":"set","action":"clear"}`},
		"no operator":   {target: "/clone-key", body: `{"action":"clear"}`, noOperator: true},
		"a trailing /":  {target: "/clone-key/", body: `{"action":"clear"}`},
	} {
		if w, _ := ch.do(c); w.Code == 200 {
			t.Errorf("%s: accepted", name)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("the store was reached: %v", f.calls)
	}
	f.err = refusal(CloneKeySameAsPublish)
	if w, out := ch.do(creq{target: "/clone-key", body: `{"action":"set",` + tok + `,"expires":"2027-02-01"}`}); w.Code != 400 || out["reason"] != CloneKeySameAsPublish {
		t.Errorf("the store's word: %d %v", w.Code, out)
	}
	if w, out := ckHarness(t, nil).do(creq{target: "/clone-key", body: `{"action":"clear"}`}); w.Code != 403 || out["reason"] != "clone_key_disabled" {
		t.Errorf("no store: %d %v", w.Code, out)
	}
}

// The clone reads the key's helper at every call and says "key refused" only when a helper was given.
func TestAKeySetAfterTheStartIsUsedByTheNextCloneAndNoneMeansAnonymous(t *testing.T) {
	h := newHarness(t)
	h.cfg.CredentialHelper = ""
	helper := ""
	h.cfg.KeyHelper = func() string { return helper }
	h.run.fn = func(_ context.Context, spec RunSpec) (RunResult, error) {
		_ = os.MkdirAll(destOf(spec), 0o755)
		_ = os.WriteFile(filepath.Join(destOf(spec), "f"), []byte("x"), 0o644)
		return RunResult{ExitCode: 128, Kind: GitKindLogin}, nil
	}
	_, err := h.onboard("a", "shyntr/a", "key-ck-0001")
	if reason(err) != "no_read_key" || strings.Contains(strings.Join(h.run.last().Argv, " "), "helper=!") {
		t.Fatalf("no key: %v %v", err, h.run.last().Argv)
	}
	helper = "!/b clone-credential --dir /d --orgs shyntr" // the console set a key; no restart
	_, err = h.onboard("b", "shyntr/b", "key-ck-0002")
	if reason(err) != "key_refused" || !strings.Contains(strings.Join(h.run.last().Argv, " "), "credential.https://github.com/shyntr.helper="+helper) {
		t.Fatalf("a key: %v %v", err, h.run.last().Argv)
	}
}

// The refresh of a clone reads the same key at every fetch (CLONE-KEY).
func TestAFetchUsesTheConsolesKeyToo(t *testing.T) {
	g := newRefreshRig(t)
	g.h.cfg.CredentialHelper = ""
	g.h.cfg.KeyHelper = func() string { return "!/b clone-credential --dir /d --orgs shyntr" }
	if _, err := g.r.Refresh(context.Background(), "shyntr", g.rem); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(g.run.last().Argv, " "), "credential.https://github.com/shyntr.helper=!/b clone-credential") {
		t.Errorf("the fetch's argv: %v", g.run.last().Argv)
	}
}
