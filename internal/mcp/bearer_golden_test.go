package mcp

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/security"
)

// ADR-039 S4: `bearer` is today's mode and stays byte for byte as it is. The golden file holds the status, the headers that matter and the body of one answer per kind of request, recorded on the code
// BEFORE S4 (CIRAK_UPDATE_GOLDEN=1 rewrites it; it is not rewritten by a normal run). A change to the bearer path shows here as a diff.
func TestBearerModeAnswersAreTheGoldenFileByteForByte(t *testing.T) {
	f := newAuth(t, security.ModeBearer, staticToken)
	type probe struct{ name, method, path, tok, body string }
	probes := []probe{
		{"no token", "POST", "/mcp", "", "{}"},
		{"wrong token", "POST", "/mcp", "wrong-token-wrong-token-wrong-token-xx", "{}"},
		{"access-token shaped value", "POST", "/mcp", "cat_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "{}"},
		{"right token, not json", "POST", "/mcp", staticToken, "not json"},
		{"right token, GET", "GET", "/mcp", staticToken, ""},
		{"other path", "POST", "/other", staticToken, "{}"},
		{"query", "POST", "/mcp?x=1", staticToken, "{}"},
		{"authorize", "GET", "/authorize", "", ""},
		{"token", "POST", "/token", "", ""},
		{"metadata", "GET", "/.well-known/oauth-protected-resource", "", ""},
	}
	var b strings.Builder
	for _, p := range probes {
		code, h, body := f.do(t, p.method, p.path, p.tok, p.body)
		fmt.Fprintf(&b, "## %s\nstatus: %d\nWWW-Authenticate: %q\nCache-Control: %q\nX-Content-Type-Options: %q\nbody: %q\n\n", p.name, code, h.Get("WWW-Authenticate"), h.Get("Cache-Control"), h.Get("X-Content-Type-Options"), body)
	}
	empty := newAuth(t, security.ModeBearer, "")
	code, _, body := empty.do(t, "POST", "/mcp", staticToken, "{}")
	fmt.Fprintf(&b, "## no static token configured\nstatus: %d\nbody: %q\n", code, body)
	const golden = "testdata/bearer_mode.golden"
	if os.Getenv("CIRAK_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(golden, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != b.String() {
		t.Errorf("the bearer mode's answers changed.\nwant:\n%s\ngot:\n%s", want, b.String())
	}
}
