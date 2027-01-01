package mcp

import (
	"strings"
	"testing"
)

// RUN-ANSWERS (#3019): create_session answered `title: ""` whatever the caller gave. Nothing on this Bridge keeps a session's or an agent's title (the agent's record is HOME-WORDS' / #2884's), so the answer says what
// became of it instead of being silent: it chose a new agent's name (and says it is kept nowhere), or it was lost because the agent was named, or because there is no new agent to name. No title given: no word.
func TestTheAnswerSaysWhatBecameOfTheTitleItWasGiven(t *testing.T) {
	e, _, pw, _ := projEnv(t, "")
	h := &craftWS{agentWS: &agentWS{projWS: pw}}
	e.cc.SetWorkspaces(h)
	for _, c := range []struct {
		name string
		a    args
		want []string // words the note holds
		none bool
	}{
		{"a title chose the name", args{Project: "api", Title: "Fix the login bug", IdempotencyKey: "key-title-0001"}, []string{"chose the name", "hopper", "not kept"}, false},
		{"an agent named: the title is lost", args{Project: "api", Agent: "docs", Title: "Fix the login bug", IdempotencyKey: "key-title-0002"}, []string{"not kept", "the agent was named"}, false},
		{"no title: no word", args{Project: "api", Agent: "docs", IdempotencyKey: "key-title-0003"}, nil, true},
		{"no title, no agent: no word", args{Project: "api", IdempotencyKey: "key-title-0004"}, nil, true},
	} {
		out, err := e.create(c.a)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if out.Title != "" {
			t.Errorf("%s: title %q is said kept, and nothing keeps it", c.name, out.Title)
		}
		if c.none {
			if out.TitleNote != "" {
				t.Errorf("%s: a note without a title: %q", c.name, out.TitleNote)
			}
			continue
		}
		for _, w := range c.want {
			if !strings.Contains(out.TitleNote, w) {
				t.Errorf("%s: note %q lacks %q", c.name, out.TitleNote, w)
			}
		}
		if strings.Contains(out.TitleNote, "Fix the login bug") {
			t.Errorf("%s: the note repeats the title's text: %q", c.name, out.TitleNote)
		}
	}
}
