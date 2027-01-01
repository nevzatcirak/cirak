package claudecode

import (
	"strings"
	"testing"
)

// MODEL-PER-AGENT-2: the short readable form is made by a rule; a shape the rule does not know is "", never a guess.
func TestTheShortModelNameIsMadeByARule(t *testing.T) {
	for in, want := range map[string]string{
		"claude-opus-5-6-20261101":   "Opus 5.6",
		"claude-sonnet-4-5":          "Sonnet 4.5",
		"claude-3-5-haiku-20241022":  "Haiku 3.5",
		"claude-opus-4-1[1m]":        "Opus 4.1",
		"claude-fable-5-2":           "Fable 5.2", // a family no list ever named
		"claude-opus":                "Opus",
		"opus":                       "Opus",
		"claude-sonnet-4-5-20250929": "Sonnet 4.5",
		// unknown shapes are absent
		"":                     "",
		"claude-5-6":           "",
		"gpt-4o-mini":          "",
		"claude-opus-5-6-beta": "", // a second word
		"claude-opus-5-1234":   "",
		"claude-opus-1-2-3-4":  "",
		"claude-opus_5":        "",
		"claude--opus":         "",
		"claude-opus[1m":       "",
	} {
		if got := ShortModelName(in); got != want {
			t.Errorf("ShortModelName(%q) = %q, want %q", in, got, want)
		}
	}
	if ShortModelName(strings.Repeat("a", 81)) != "" || RanModel(strings.Repeat("a", 81)) != "" || RanModel("a b") != "" || RanModel("claude-opus-4-1") != "claude-opus-4-1" {
		t.Error("bounds or shape of RanModel")
	}
}

// the model of the stream (init's text is LIVE-1's bounded one; the runner keeps only a model id shape of it, RanModel): init's "model" and an assistant message's "message.model"; odd or absent is ""
func TestTheDecoderReadsTheModelOfInitAndOfAnAssistantMessage(t *testing.T) {
	init := DecodeLine([]byte(`{"type":"system","subtype":"init","session_id":"s","model":"claude-opus-5-6-20261101","tools":[]}`))
	if init.Init == nil || init.Init.Model != "claude-opus-5-6-20261101" {
		t.Fatalf("init: %+v", init.Init)
	}
	a := DecodeLine([]byte(`{"type":"assistant","session_id":"s","message":{"model":"claude-sonnet-4-5","content":[{"type":"text","text":"hi"}]}}`))
	if a.Model != "claude-sonnet-4-5" {
		t.Fatalf("assistant: %q", a.Model)
	}
	for _, line := range []string{
		`{"type":"system","subtype":"init","session_id":"s","model":7}`,
		`{"type":"system","subtype":"init","session_id":"s"}`,
	} {
		if e := DecodeLine([]byte(line)); e.Init == nil || e.Init.Model != "" {
			t.Errorf("%s: %+v", line, e.Init)
		}
	}
	for _, line := range []string{
		`{"type":"assistant","session_id":"s","message":{"model":"<script>","content":[]}}`,
		`{"type":"assistant","session_id":"s","message":{"content":[]}}`,
		`{"type":"assistant","session_id":"s","message":"text"}`,
	} {
		if e := DecodeLine([]byte(line)); e.Model != "" {
			t.Errorf("%s: %q", line, e.Model)
		}
	}
}
