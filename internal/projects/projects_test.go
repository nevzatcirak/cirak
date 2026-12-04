package projects

import (
	"strings"
	"testing"
)

// ADR-033 S1 (D55): the validation table of section 3. Every negative case fails closed; the clone URL is built, never taken.

var allow = []string{"shyntr"}

func TestParseRemoteAcceptsTheDocumentedForms(t *testing.T) {
	for in, want := range map[string]string{
		"shyntr/shyntr":                      "shyntr/shyntr",
		"github.com/shyntr/shyntr":           "shyntr/shyntr",
		"shyntr/shyntr.git":                  "shyntr/shyntr",
		"github.com/shyntr/shyntr.git":       "shyntr/shyntr",
		"shyntr/Support_Repo-2.v1":           "shyntr/Support_Repo-2.v1",
		"shyntr/.github":                     "shyntr/.github",
		"shyntr/" + strings.Repeat("a", 100): "shyntr/" + strings.Repeat("a", 100),
	} {
		r, err := ParseRemote(in, allow)
		if err != nil {
			t.Errorf("%q refused: %v", in, err)
			continue
		}
		if r.String() != want {
			t.Errorf("%q parsed as %q, want %q", in, r.String(), want)
		}
	}
}

func TestParseRemoteRefusesEverythingElse(t *testing.T) {
	for name, in := range map[string]string{
		"file scheme":                 "file:///etc/passwd",
		"ssh scheme":                  "ssh://git@github.com/shyntr/x",
		"ext transport":               "ext::sh -c id",
		"scp-like":                    "git@github.com:shyntr/x.git",
		"https url":                   "https://github.com/shyntr/x",
		"credentials in the url":      "https://user:token@github.com/shyntr/x.git",
		"credentials as a prefix":     "user:token@shyntr/x",
		"at sign in the repo":         "shyntr/x@y",
		"another host":                "gitlab.com/shyntr/x",
		"another host as the org":     "evil.com/shyntr/x",
		"an organisation not listed":  "other/x",
		"upper-case org":              "Shyntr/x",
		"upper-case host prefix":      "GitHub.com/shyntr/x",
		"trailing-dot host":           "github.com./shyntr/x",
		"the prefix twice":            "github.com/github.com/shyntr/x",
		"a port":                      "shyntr/x:22",
		"a port on the host":          "github.com:443/shyntr/x",
		"a query":                     "shyntr/x?a=b",
		"a fragment":                  "shyntr/x#f",
		"a percent escape":            "shyntr/x%2e",
		"a backslash":                 "shyntr\\x",
		"a space":                     "shyntr/x y",
		"a newline":                   "shyntr/x\n",
		"a NUL":                       "shyntr/x\x00",
		"a tab":                       "shyntr/x\t",
		"dot dot repo":                "shyntr/..",
		"dot repo":                    "shyntr/.",
		"empty repo":                  "shyntr/",
		"empty org":                   "/x",
		"no slash":                    "shyntr",
		"empty":                       "",
		"a second slash":              "shyntr/x/y",
		"a double slash":              "shyntr//x",
		"too long":                    "shyntr/" + strings.Repeat("a", MaxRemoteInput),
		"a repo over 100":             "shyntr/" + strings.Repeat("a", 101),
		"an org over 39":              strings.Repeat("a", 40) + "/x",
		"an org with a leading dash":  "-shyntr/x",
		"an org with a trailing dash": "shyntr-/x",
		"unicode":                     "shyntr/é",
		"a dot dot inside":            "shyntr/a/../b",
		"a leading space":             " shyntr/x",
	} {
		if r, err := ParseRemote(in, allow); err == nil {
			t.Errorf("%s: %q accepted as %q", name, in, r.String())
		}
	}
	if _, err := ParseRemote("shyntr/x", nil); err == nil {
		t.Error("an empty allowlist accepted an organisation")
	}
}

// the URL is built from the validated parts, never from the input
func TestRemoteURLIsBuiltFromTheValidatedParts(t *testing.T) {
	for _, in := range []string{"shyntr/shyntr", "github.com/shyntr/shyntr", "shyntr/shyntr.git", "github.com/shyntr/shyntr.git"} {
		r, err := ParseRemote(in, allow)
		if err != nil {
			t.Fatal(err)
		}
		if got := r.URL(); got != "https://github.com/shyntr/shyntr.git" {
			t.Errorf("%q built %q", in, got)
		}
	}
	r, _ := ParseRemote("github.com/shyntr/a.b_c-d.git", allow)
	if r.URL() != "https://github.com/shyntr/a.b_c-d.git" || strings.Count(r.URL(), "/") != 4 || strings.ContainsAny(r.URL(), "@?#%\\ ") {
		t.Errorf("url = %q", r.URL())
	}
}

func TestValidNameKeyAndHarnesses(t *testing.T) {
	for _, ok := range []string{"shyntr", "a", "a.b", "a_b-c", "0abc", strings.Repeat("a", 64)} {
		if ValidName(ok) != nil {
			t.Errorf("name %q refused", ok)
		}
	}
	for _, bad := range []string{"", ".", "..", "-a", "_a", ".a", "A", "a/b", "a b", "a\n", "a..b/..", strings.Repeat("a", 65), "é", "a\x00"} {
		if ValidName(bad) == nil {
			t.Errorf("name %q accepted", bad)
		}
	}
	for _, ok := range []string{"key-00000001", strings.Repeat("k", 128), "a.b:c_d-01"} {
		if ValidKey(ok) != nil {
			t.Errorf("key %q refused", ok)
		}
	}
	for _, bad := range []string{"", "short", strings.Repeat("k", 129), "key with space", "key/slash0001", "key\n000001"} {
		if ValidKey(bad) == nil {
			t.Errorf("key %q accepted", bad)
		}
	}
	enabled := map[string]bool{HarnessOpenCode: true, HarnessClaude: false}
	if hs, err := ParseHarnesses([]string{"opencode"}, enabled); err != nil || len(hs) != 1 {
		t.Errorf("opencode: %v %v", hs, err)
	}
	for name, list := range map[string][]string{"disabled": {"claudecode"}, "unknown": {"codex"}, "twice": {"opencode", "opencode"}, "empty name": {""}} {
		if _, err := ParseHarnesses(list, enabled); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if hs, err := ParseHarnesses(nil, enabled); err != nil || len(hs) != 0 {
		t.Errorf("empty list is the caller's to default: %v %v", hs, err)
	}
}

func envOf(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestFromEnvIsAbsentWithoutAnyKeyAndValidatesTheRest(t *testing.T) {
	if c, err := FromEnv(envOf(nil)); c != nil || err != nil {
		t.Fatalf("unset: %v %v", c, err)
	}
	good := map[string]string{EnvRemoteAllow: "Shyntr-ok,acme", EnvCloneRoot: "/srv/p", EnvRegistryDir: "/var/lib/r", EnvCredentialFile: "/etc/cirak/token"}
	if _, err := FromEnv(envOf(good)); err == nil {
		t.Error("an upper-case organisation was accepted")
	}
	good[EnvRemoteAllow] = "shyntr, acme"
	c, err := FromEnv(envOf(good))
	if err != nil || c == nil || strings.Join(c.RemoteAllow, ",") != "acme,shyntr" || c.MaxProjects != DefaultMaxProjects || c.OnboardPerHour != DefaultOnboardPerHour ||
		len(c.DefaultHarnesses) != 1 || c.DefaultHarnesses[0] != HarnessOpenCode || c.CredentialFile != "/etc/cirak/token" {
		t.Fatalf("good config: %+v %v", c, err)
	}
	with := func(k, v string) map[string]string {
		m := map[string]string{}
		for a, b := range good {
			m[a] = b
		}
		m[k] = v
		return m
	}
	for name, m := range map[string]map[string]string{
		"a partial config (only the clone root)": {EnvCloneRoot: "/srv/p"},
		"no clone root":                          with(EnvCloneRoot, ""),
		"no registry dir":                        with(EnvRegistryDir, ""),
		"no allowlist":                           with(EnvRemoteAllow, ""),
		"an organisation given as a URL":         with(EnvRemoteAllow, "https://github.com/shyntr"),
		"an organisation with a slash":           with(EnvRemoteAllow, "shyntr/shyntr"),
		"a duplicated organisation":              with(EnvRemoteAllow, "shyntr,shyntr"),
		"a relative clone root":                  with(EnvCloneRoot, "srv/p"),
		"an unclean clone root":                  with(EnvCloneRoot, "/srv/../p"),
		"a clone root with a newline":            with(EnvCloneRoot, "/srv/p\n"),
		"a relative credential file":             with(EnvCredentialFile, "token"),
		"an unknown default harness":             with(EnvDefaultHarnesses, "codex"),
		"a non-numeric cap":                      with(EnvMaxProjects, "many"),
		"a zero cap":                             with(EnvMaxProjects, "0"),
		"a cap over the bound":                   with(EnvMaxProjects, "501"),
		"an onboarding rate over the bound":      with(EnvOnboardPerHour, "101"),
		"more than 32 organisations":             with(EnvRemoteAllow, strings.TrimSuffix(strings.Repeat("o,", 33), ",")),
	} {
		if m2 := m; true {
			if c, err := FromEnv(envOf(m2)); err == nil {
				t.Errorf("%s accepted: %+v", name, c)
			}
		}
	}
	c, err = FromEnv(envOf(with(EnvDefaultHarnesses, "claudecode, opencode")))
	if err != nil || len(c.DefaultHarnesses) != 2 || c.DefaultHarnesses[0] != HarnessClaude {
		t.Errorf("default harnesses: %+v %v", c, err)
	}
}
