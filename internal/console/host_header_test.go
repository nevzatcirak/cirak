package console

import (
	"net/http"
	"testing"
)

// RC29-EYES (#2813) item 1: behind the proxy the dashboard saw the gate's stand-in authority ("dashboard.invalid") and the account page printed it. The gate, which has checked the Host against
// console.hosts, now sends the one name it accepted as X-Cirak-Host; nothing a client sends under that name reaches the dashboard.
func TestTheGateSendsTheDashboardTheHostItAcceptedAndNothingTheClientSent(t *testing.T) {
	for name, opts := range map[string][]func(*http.Request){
		"plain":                    nil,
		"a client's own header":    {with("X-Cirak-Host", "evil.example.com")},
		"the same, on Connection":  {with("X-Cirak-Host", "evil.example.com"), with("Connection", "X-Cirak-Host")},
		"forwarded host is no use": {with("X-Forwarded-Host", "evil.example.com")},
	} {
		g, up, _ := newGate(t)
		if w := serve(g, req("GET", "/health", opts...)); w.Code != 200 {
			t.Fatalf("%s: status %d", name, w.Code)
		}
		got := up.last(t)
		if v := got.Header.Values("X-Cirak-Host"); len(v) != 1 || v[0] != testHost {
			t.Errorf("%s: X-Cirak-Host = %v, want exactly %q", name, v, testHost)
		}
		if got.Host != "dashboard.invalid" {
			t.Errorf("%s: the dashboard's own Host changed: %q", name, got.Host)
		}
	}
}
