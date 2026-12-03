package console

import (
	"net/url"
	"strings"
	"testing"
)

// ADR-031 slice S5: the deep link is built only from an admitted root, percent-encoded, with the host of the configured
// console.code_url, which must be https and in console.code_hosts.

const testCodeURL = "https://code.example.test/"

func testLink(t *testing.T) CodeLink {
	t.Helper()
	c, err := ParseCodeLink(testCodeURL, []string{"code.example.test"})
	if err != nil || !c.Enabled() {
		t.Fatalf("the valid link config was refused or disabled: %v", err)
	}
	return c
}

var admitted = []string{"/srv/proj", "/srv/other project", "/srv/a#b?c&d+e%f=g", "/srv/é/日本語", `/srv/q"uote'`, "/"}

func TestDeepLinkRefusesWhatIsNotAnAdmittedCleanRoot(t *testing.T) {
	c := testLink(t)
	bad := map[string]string{
		"not admitted":                    "/srv/elsewhere",
		"an admitted root's case variant": "/SRV/proj",
		"an admitted root's prefix":       "/srv/pro",
		"an admitted root's child":        "/srv/proj/sub",
		"a trailing slash variant":        "/srv/proj/",
		"empty":                           "",
		"relative":                        "srv/proj",
	}
	for name, root := range bad {
		if u, ok := c.Build(admitted, root); ok || u != "" {
			t.Errorf("%s (%q): built %q", name, root, u)
		}
	}
	// an admitted list that itself holds an unsafe root never makes it linkable: the root must be clean, whatever the list says
	unsafe := []string{"/srv/../etc", "/srv/a/../b", "/srv/./x", "/srv//x", "/srv/x/", "/srv/a\x00b", "/srv/a\nb", "/srv/a\tb", "/srv/a\x1fb", "/srv/a\x7fb", "/srv/\xff", "relative/x", "/srv/..", "/.."}
	for _, root := range unsafe {
		if u, ok := c.Build(append([]string{root}, admitted...), root); ok || u != "" {
			t.Errorf("unsafe admitted root %q built %q", root, u)
		}
	}
	if u, ok := c.Build(nil, "/srv/proj"); ok || u != "" {
		t.Errorf("no admitted roots built %q", u)
	}
	// a disabled link builds nothing
	var off CodeLink
	if u, ok := off.Build(admitted, "/srv/proj"); ok || off.Enabled() || u != "" {
		t.Errorf("a disabled link built %q", u)
	}
}

func TestDeepLinkRoundTripsWithPercentEncoding(t *testing.T) {
	c := testLink(t)
	for _, root := range admitted {
		got, ok := c.Build(admitted, root)
		if !ok {
			t.Errorf("%q refused", root)
			continue
		}
		u, err := url.Parse(got)
		if err != nil || u.Scheme != "https" || u.Host != "code.example.test" || u.Path != "/" || u.Fragment != "" || u.User != nil {
			t.Errorf("%q: %q parses to %+v (%v)", root, got, u, err)
			continue
		}
		q, err := url.ParseQuery(u.RawQuery)
		if err != nil || len(q) != 1 || len(q["folder"]) != 1 || q.Get("folder") != root {
			t.Errorf("%q: the folder value is %v (%v) in %q", root, q, err, got)
		}
		// nothing that could end or split the query survives encoding
		rest := strings.TrimPrefix(got, "https://code.example.test/?folder=")
		for _, raw := range []string{"#", "?", "&", " ", "+", `"`, "'", "<", ">", "\\"} {
			if strings.Contains(rest, raw) {
				t.Errorf("%q: the encoded value %q keeps a raw %q", root, rest, raw)
			}
		}
	}
	if got, _ := c.Build(admitted, "/srv/other project"); got != "https://code.example.test/?folder=/srv/other%20project" {
		t.Errorf("a space is encoded as %%20 and a slash is kept: %q", got)
	}
}

func TestCodeLinkConfigIsHTTPSAndInTheHostList(t *testing.T) {
	hosts := []string{"code.example.test"}
	for name, raw := range map[string]string{
		"http":                "http://code.example.test/",
		"no scheme":           "code.example.test",
		"a host outside list": "https://other.example.test/",
		"upper-case host":     "https://CODE.example.test/",
		"trailing dot":        "https://code.example.test./",
		"a port":              "https://code.example.test:8443/",
		"userinfo":            "https://u:p@code.example.test/",
		"a path":              "https://code.example.test/app",
		"a query":             "https://code.example.test/?folder=/etc",
		"a fragment":          "https://code.example.test/#x",
		"an ip literal":       "https://127.0.0.1/",
		"a space":             "https://code.example.test/ ",
		"a wildcard host":     "https://*.example.test/",
		"javascript":          "javascript:alert(1)",
	} {
		if _, err := ParseCodeLink(raw, hosts); err == nil {
			t.Errorf("%s (%q) accepted", name, raw)
		}
	}
	for _, h := range [][]string{{"CODE.example.test"}, {"code.example.test."}, {"*.example.test"}, {"code.example.test:443"}, {"a/b"}, {""}} {
		if _, err := ParseCodeLink(testCodeURL, h); err == nil {
			t.Errorf("code_hosts %q accepted", h)
		}
	}
	// both or neither
	if _, err := ParseCodeLink(testCodeURL, nil); err == nil {
		t.Error("a code_url without code_hosts accepted")
	}
	if _, err := ParseCodeLink("", hosts); err == nil {
		t.Error("code_hosts without a code_url accepted")
	}
	if c, err := ParseCodeLink("", nil); err != nil || c.Enabled() {
		t.Errorf("an unset link must be disabled without error: %v %v", c, err)
	}
	if c, err := ParseCodeLink("https://code.example.test", hosts); err != nil || !c.Enabled() {
		t.Errorf("a URL without a trailing slash is the same host: %v", err)
	}
}

func TestCodeLinkFromEnv(t *testing.T) {
	env := map[string]string{EnvCodeURL: testCodeURL, EnvCodeHosts: " Code.Example.Test , other.example.test"}
	c, err := CodeLinkFromEnv(func(k string) string { return env[k] })
	if err != nil || !c.Enabled() {
		t.Fatalf("%v", err)
	}
	if _, err := CodeLinkFromEnv(func(k string) string {
		return map[string]string{EnvCodeURL: "http://x.test/", EnvCodeHosts: "x.test"}[k]
	}); err == nil {
		t.Fatal("an http code_url was accepted from the environment")
	}
	if c, err := CodeLinkFromEnv(func(string) string { return "" }); err != nil || c.Enabled() {
		t.Fatalf("unset: %v %v", c, err)
	}
}
