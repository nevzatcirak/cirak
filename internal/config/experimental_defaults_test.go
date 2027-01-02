package config

import (
	"strings"
	"testing"
)

// EXPERIMENTAL (#3150, D257): nothing experimental is on by default. The schema table (Keys) is the one source of the defaults: the loader fills a missing key from it (D's #3158 P3-4 asked for a
// walk of the loader; the schema is the one source, so a second walk would read the same table again). The test walks the schema's defaults: every key of the experimental ways is empty or off, and the keys that choose a
// way name the main one.
func TestNothingExperimentalIsOnByDefault(t *testing.T) {
	chooses := map[string]string{
		"workspace.provider": "host", // kubernetes and the others are chosen by a person
		"auth.mode":          "bearer",
		"console.login":      "proxy",
		"server.role":        "main",
	}
	seen := map[string]bool{}
	for _, k := range Keys {
		if want, ok := chooses[k.Path]; ok {
			seen[k.Path] = true
			if k.Default != want {
				t.Errorf("%s defaults to %q, want %q", k.Path, k.Default, want)
			}
			continue
		}
		for _, p := range []string{"machines.", "workspace.kubernetes.", "console.code_", "workspace.code_server"} {
			if strings.HasPrefix(k.Path, p) {
				seen[p] = true
				if k.Default != "" && k.Default != "0" {
					t.Errorf("%s is an experimental key and defaults to %q, want empty or off", k.Path, k.Default)
				}
			}
		}
	}
	for _, w := range []string{"workspace.provider", "auth.mode", "console.login", "server.role", "machines.", "workspace.kubernetes.", "console.code_", "workspace.code_server"} {
		if !seen[w] {
			t.Errorf("the walk saw nothing of %q: it would pass for nothing", w)
		}
	}
}
