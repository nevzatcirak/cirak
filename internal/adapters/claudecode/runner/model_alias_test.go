package runner

import "testing"

// MODEL-PER-AGENT (D225): without harness.claude.models Claude Code's own aliases may be named, and `default` is what runs when nothing is said; a list that is set stays the rule.
func TestWithNoListTheFourAliasesMayBeNamedAndDefaultIsTheConfiguredModel(t *testing.T) {
	for _, c := range []struct {
		name, configured, asked, want string
		code                          string
	}{
		{"alias opus", "", "opus", "opus", ""},
		{"alias sonnet", "claude-sonnet-5-5", "sonnet", "sonnet", ""},
		{"alias haiku", "", "haiku", "haiku", ""},
		{"default, none configured: the CLI's own", "", "default", "", ""},
		{"default, a model configured: that one", "claude-sonnet-5-5", "default", "claude-sonnet-5-5", ""},
		{"the configured model by its name", "claude-sonnet-5-5", "claude-sonnet-5-5", "claude-sonnet-5-5", ""},
		{"nothing said, a model configured", "claude-sonnet-5-5", "", "claude-sonnet-5-5", ""},
		{"nothing said, none configured", "", "", "", ""},
		{"an alias outside the four", "", "best", "", "MODEL_NOT_ALLOWED"},
		{"a long-context form", "", "sonnet[1m]", "", "MODEL_NOT_ALLOWED"},
		{"a full name that is not the configured one", "claude-sonnet-5-5", "claude-opus-4-1", "", "MODEL_NOT_ALLOWED"},
		{"an invalid name", "", "bad model", "", "MODEL_NOT_ALLOWED"},
	} {
		e := &Executor{cfg: Config{Model: c.configured}}
		got, err := e.effectiveModel(c.asked)
		if errCode(err) != c.code || got != c.want {
			t.Errorf("%s: %q, %v (want %q, %q)", c.name, got, err, c.want, c.code)
		}
	}
}

func TestAListThatIsSetStaysTheRuleAndTheAliasesAreNotAddedToIt(t *testing.T) {
	e := &Executor{cfg: Config{AllowedModels: []string{"claude-sonnet-5-5", "opus"}, Model: "claude-sonnet-5-5"}}
	for asked, want := range map[string]string{"opus": "opus", "claude-sonnet-5-5": "claude-sonnet-5-5", "": "claude-sonnet-5-5"} {
		if got, err := e.effectiveModel(asked); err != nil || got != want {
			t.Errorf("%q: %q %v", asked, got, err)
		}
	}
	for _, asked := range []string{"haiku", "sonnet", "default"} { // aliases, but not in the list
		if _, err := e.effectiveModel(asked); errCode(err) != "MODEL_NOT_ALLOWED" {
			t.Errorf("%q: %v", asked, err)
		}
	}
}
