package opencode

import (
	"encoding/json"
	"strings"
	"testing"
)

// OPENCODE-LIVE (#3089): the model an assistant message names is read leniently into an unexported field, so that no published schema changes and a strange value never fails a history read.
func TestTheModelOfAnAssistantMessageIsReadLeniently(t *testing.T) {
	for in, want := range map[string]string{
		`{"info":{"role":"assistant","modelID":"gpt-5"}}`:                            "gpt-5",
		`{"info":{"role":"assistant","modelID":5}}`:                                  "",
		`{"info":{"role":"assistant","modelID":{"a":1}}}`:                            "",
		`{"info":{"role":"assistant"}}`:                                              "",
		`{"info":{"role":"user","modelID":"gpt-5"}}`:                                 "",
		`{"info":{"role":"assistant","modelID":"` + strings.Repeat("a", 600) + `"}}`: "",
		`{"info":{"role":"assistant","modelID":"x","cost":"bad","tokens":3}}`:        "x",
	} {
		var m Message
		if err := json.Unmarshal([]byte(in), &m); err != nil {
			t.Fatalf("%.60s: %v", in, err)
		}
		if m.Model() != want {
			t.Errorf("%.60s: model %q, want %q", in, m.Model(), want)
		}
	}
	b, _ := json.Marshal(Message{})
	if strings.Contains(string(b), "model") {
		t.Errorf("the model is in the marshaled message: %s", b)
	}
}
