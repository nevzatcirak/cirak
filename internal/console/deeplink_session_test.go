package console

import (
	"net/url"
	"strings"
	"testing"
)

// ADR-037 slice S1: the deep link of an OpenCode session also carries `harness` and `session` (the harness-qualified ID the console renders), and nothing
// else: no secret, no path other than the admitted folder, no command. The extension validates both against the console list; this builder is the
// one place that decides what may travel.

const okSession = "opencode:ses_0123456789abcdefABCDEF"

func TestSessionLinkCarriesFolderHarnessAndSessionOnly(t *testing.T) {
	c := testLink(t)
	got, ok := c.BuildSession(admitted, "/srv/proj", "opencode", okSession)
	if !ok {
		t.Fatal("a valid OpenCode session was refused")
	}
	want := "https://code.example.test/?folder=/srv/proj&harness=opencode&session=opencode%3Ases_0123456789abcdefABCDEF"
	if got != want {
		t.Fatalf("link = %s\nwant   %s", got, want)
	}
	u, err := url.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if len(q) != 3 || q.Get("folder") != "/srv/proj" || q.Get("harness") != "opencode" || q.Get("session") != okSession {
		t.Fatalf("the query is %v: exactly folder, harness and session may travel", q)
	}
	for _, bad := range []string{"password", "token", "secret", "cmd", "command", "args", "server", "url"} {
		if strings.Contains(strings.ToLower(got), bad) {
			t.Errorf("the link mentions %q: %s", bad, got)
		}
	}
}

func TestSessionLinkRefusesAForgedOrForeignSession(t *testing.T) {
	c := testLink(t)
	bad := map[string]struct{ root, harness, id string }{
		"wrong prefix":              {"/srv/proj", "opencode", "ses_0123456789"},
		"a claude id for opencode":  {"/srv/proj", "opencode", "claudecode:0b7d6c1e-4f5a-4b8c-9d2e-1a2b3c4d5e6f"},
		"a shell metacharacter":     {"/srv/proj", "opencode", "opencode:ses_abc;rm -rf /"},
		"a substitution":            {"/srv/proj", "opencode", "opencode:ses_$(id)"},
		"a space":                   {"/srv/proj", "opencode", "opencode:ses_a b"},
		"an empty id":               {"/srv/proj", "opencode", "opencode:ses_"},
		"an unbounded id":           {"/srv/proj", "opencode", "opencode:ses_" + strings.Repeat("a", 200)},
		"a newline":                 {"/srv/proj", "opencode", "opencode:ses_abc\n"},
		"an unknown harness":        {"/srv/proj", "evil", okSession},
		"a case variant of harness": {"/srv/proj", "OpenCode", okSession},
		"the claude harness (S2)":   {"/srv/proj", "claudecode", okSession},
		"a root that is not listed": {"/srv/elsewhere", "opencode", okSession},
		"an empty root":             {"", "opencode", okSession},
	}
	for name, tc := range bad {
		if u, ok := c.BuildSession(admitted, tc.root, tc.harness, tc.id); ok || u != "" {
			t.Errorf("%s: built %q", name, u)
		}
	}
	if u, ok := (CodeLink{}).BuildSession(admitted, "/srv/proj", "opencode", okSession); ok || u != "" {
		t.Errorf("a disabled link built %q", u)
	}
}

// A folder with the characters that matter to a shell or a query keeps the folder parameter intact (the encoding of ADR-031 S5 is reused).
func TestSessionLinkKeepsTheFolderEncodingOfADR031(t *testing.T) {
	c := testLink(t)
	got, ok := c.BuildSession(admitted, "/srv/a#b?c&d+e%f=g", "opencode", okSession)
	if !ok {
		t.Fatal("refused")
	}
	u, err := url.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	if u.Query().Get("folder") != "/srv/a#b?c&d+e%f=g" || u.Query().Get("session") != okSession || u.Fragment != "" {
		t.Fatalf("the query was split or altered: %s", got)
	}
}
