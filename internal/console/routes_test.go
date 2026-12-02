package console

import (
	"sort"
	"testing"

	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// TestGateRoutesAreTheDashboardRouteTable keeps the allowlist generated from the dashboard route table: a route added to
// the dashboard without a decision here fails this test instead of silently being reachable or unreachable.
func TestGateRoutesAreTheDashboardRouteTable(t *testing.T) {
	var wantExact, wantPrefix []string
	for _, r := range dashboard.Routes(dashboard.NullSource{}) {
		readOnly := true
		for _, m := range r.Methods {
			if m != "GET" && m != "HEAD" {
				readOnly = false
			}
		}
		if !readOnly {
			continue
		}
		if r.Prefix {
			wantPrefix = append(wantPrefix, r.Path)
		} else {
			wantExact = append(wantExact, r.Path)
		}
	}
	exact, prefixes := routeTemplates()
	sort.Strings(wantExact)
	sort.Strings(wantPrefix)
	sort.Strings(exact)
	sort.Strings(prefixes)
	if len(exact) == 0 || len(prefixes) == 0 {
		t.Fatalf("the gate has no routes: exact=%v prefixes=%v", exact, prefixes)
	}
	if !equal(exact, wantExact) {
		t.Errorf("exact routes\n gate:      %v\n dashboard: %v", exact, wantExact)
	}
	if !equal(prefixes, wantPrefix) {
		t.Errorf("prefix routes\n gate:      %v\n dashboard: %v", prefixes, wantPrefix)
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
