package opencode

import (
	"encoding/json"
	"os"
	"testing"
)

// ADR-023 A2 S5: the assistant message's declared info.cost and info.tokens, read leniently from the same bytes as the message.

func TestMessageUsageFromTheFixture(t *testing.T) {
	b, err := os.ReadFile("testdata/messages_parts_1_19_4.json")
	if err != nil {
		t.Fatal(err)
	}
	var msgs []Message
	if err := json.Unmarshal(b, &msgs); err != nil {
		t.Fatal(err)
	}
	var seenAssistant bool
	for _, m := range msgs {
		u, ok := m.Usage()
		if m.Info.Role == "user" && ok {
			t.Errorf("a user message carries no usage")
		}
		if m.Info.Role != "assistant" {
			continue
		}
		seenAssistant = true
		if !ok || u.Input == nil || *u.Input != 1 || u.Output == nil || *u.Output != 2 || u.Reasoning == nil || *u.Reasoning != 0 {
			t.Errorf("usage = %+v ok=%v, want input 1, output 2, reasoning 0", u, ok)
		}
		if u.Cost == nil || *u.Cost != 0 {
			t.Errorf("a declared cost of 0 must be kept as 0, got %v", u.Cost)
		}
	}
	if !seenAssistant {
		t.Fatal("the fixture has no assistant message")
	}
}

func TestMessageUsageIsLenient(t *testing.T) {
	for name, tc := range map[string]struct {
		body    string
		wantOK  bool
		wantIn  *int64
		wantCst *float64
	}{
		"absent":         {`{"info":{"role":"assistant","id":"m"},"parts":[]}`, false, nil, nil},
		"string cost":    {`{"info":{"role":"assistant","id":"m","cost":"free"},"parts":[]}`, false, nil, nil},
		"object tokens":  {`{"info":{"role":"assistant","id":"m","tokens":"many"},"parts":[]}`, false, nil, nil},
		"negative":       {`{"info":{"role":"assistant","id":"m","cost":-1,"tokens":{"input":-5}},"parts":[]}`, false, nil, nil},
		"huge":           {`{"info":{"role":"assistant","id":"m","cost":1e300,"tokens":{"input":1e300}},"parts":[]}`, false, nil, nil},
		"partial tokens": {`{"info":{"role":"assistant","id":"m","tokens":{"input":7}},"parts":[]}`, true, ptr64(7), nil},
		"user message":   {`{"info":{"role":"user","id":"m","cost":3,"tokens":{"input":7}},"parts":[]}`, false, nil, nil},
	} {
		var m Message
		if err := json.Unmarshal([]byte(tc.body), &m); err != nil {
			t.Errorf("%s: a odd usage shape must never fail the message read: %v", name, err)
			continue
		}
		u, ok := m.Usage()
		if ok != tc.wantOK {
			t.Errorf("%s: ok = %v, want %v (%+v)", name, ok, tc.wantOK, u)
		}
		if (u.Input == nil) != (tc.wantIn == nil) || (u.Input != nil && *u.Input != *tc.wantIn) {
			t.Errorf("%s: input = %v, want %v", name, u.Input, tc.wantIn)
		}
		if u.Output != nil || u.Reasoning != nil {
			t.Errorf("%s: an undeclared part was zero-filled: %+v", name, u)
		}
	}
}

func TestMessageJSONIsUnchangedByUsage(t *testing.T) {
	// the usage fields are unexported: marshaling a message adds no cost or tokens key (the MCP tool contract is byte-identical)
	var m Message
	if err := json.Unmarshal([]byte(`{"info":{"role":"assistant","id":"m","cost":1,"tokens":{"input":2}},"parts":[]}`), &m); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(m)
	if s := string(b); containsAny(s, `"cost"`, `"tokens"`, `"usage"`) {
		t.Errorf("the marshaled message leaks usage: %s", s)
	}
}

func ptr64(v int64) *int64 { return &v }

func containsAny(s string, subs ...string) bool {
	for _, x := range subs {
		for i := 0; i+len(x) <= len(s); i++ {
			if s[i:i+len(x)] == x {
				return true
			}
		}
	}
	return false
}
