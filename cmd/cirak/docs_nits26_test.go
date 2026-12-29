package main

import (
	"strings"
	"testing"
)

// NITS-26: what the reviews of the night found a person would read wrong or not at all. Each sentence is pinned so that a later edit cannot lose it unseen.
func TestTheNits26DocumentsSayWhatTheReviewsAsked(t *testing.T) {
	for _, c := range []struct {
		file string
		want []string
	}{
		{"docs/internal/CONSOLE.md", []string{"six write templates", "`login_<action>`", "**not salted**", "spent when the link **starts**", "console restart drops it", "console's **login host**", "puts the provider back to `draft` for everybody"}},
		{"docs/adr/ADR-031-A4-login-through-a-generic-oidc-provider.md", []string{"**five templates** on the socket", "`/login/unlink/{id}`", "`login_confirm`, `login_unlink`"}},
		{"docs/deploy/OAUTH.md", []string{"**Run it as the service user.**", "can exit 0 for a store the Bridge would refuse to start with", "**168 hours** from now, or `limits.token_max_lifetime` when that is smaller", "rotate again before then"}},
		{"docs/adr/ADR-038-A6-workspace-pages-in-the-console.md", []string{"`dashboard-signin.js` (8 KiB, ADR-031 A4, LOGIN-L2b-page)", "none in the sum"}},
	} {
		n := readRepoFile(t, c.file)
		for _, w := range c.want {
			if !strings.Contains(n, w) {
				t.Errorf("%s does not say %q", c.file, w)
			}
		}
	}
	if strings.Contains(readRepoFile(t, "docs/adr/ADR-031-A4-login-through-a-generic-oidc-provider.md"), "**four templates** on the socket") {
		t.Error("the ADR still says four templates")
	}
}
