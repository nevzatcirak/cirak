package workspace

import (
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/owner"
)

// ADR-042 M0 (task #2192): a format 2 template may name its owner; absent is the fixed owner, naming the fixed owner loads, and a template that names a second owner refuses the
// whole file with owners_not_supported, at start and by `cirak config check` (both load the file through ParseTemplates). Format 1's key list is unchanged: any `owner` there is an
// unknown key, refused as well.
func TestATemplateThatNamesASecondOwnerRefusesTheFile(t *testing.T) {
	v1 := func(extra string) string {
		return tpl(strings.Replace(goodTpl, `"harnesses"`, extra+`"harnesses"`, 1))
	}
	v2 := func(extra string) string {
		return strings.Replace(tplWithLimits(baseLimits), `"harnesses"`, extra+`"harnesses"`, 1)
	}
	for _, extra := range []string{`"owner":"default",`, `"owner":"alice",`} {
		if _, err := ParseTemplates([]byte(v1(extra))); err == nil || !strings.Contains(err.Error(), "unknown key") {
			t.Errorf("format 1 %s: %v", extra, err)
		}
	}
	for i, mk := range []func(string) string{v1, v2} {
		for _, extra := range []string{"", `"owner":"default",`} {
			if i == 0 && extra != "" {
				continue
			}
			ts, err := ParseTemplates([]byte(mk(extra)))
			if err != nil {
				t.Fatalf("%s: %v", mk(extra), err)
			}
			for _, n := range ts.Names() {
				if g, _ := ts.Lookup(n); g.Owner != owner.Fixed {
					t.Fatalf("%s: owner %q", n, g.Owner)
				}
			}
		}
		if i == 0 {
			continue
		}
		for _, extra := range []string{`"owner":"alice",`, `"owner":"",`, `"owner":1,`, `"owner":null,`} {
			_, err := ParseTemplates([]byte(mk(extra)))
			if err == nil {
				t.Errorf("%s: loaded", extra)
				continue
			}
			if extra == `"owner":"alice",` && !strings.Contains(err.Error(), owner.Reason) {
				t.Errorf("%s: %v", extra, err)
			}
		}
	}
}
