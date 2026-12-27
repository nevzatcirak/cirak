package publish

import (
	"net/http"
	"testing"
)

type markRT struct{ seen *http.Request }

func (m *markRT) RoundTrip(r *http.Request) (*http.Response, error) {
	m.seen = r
	return nil, http.ErrNotSupported
}

// WALK-25: NewGitHubOver changes the way to GitHub, never the address, and keeps the client's rules: no redirect is followed.
func TestNewGitHubOverUsesTheGivenTransportAndStillFollowsNoRedirect(t *testing.T) {
	rt := &markRT{}
	g := NewGitHubOver(rt)
	if g.hc.Transport != rt {
		t.Fatalf("the transport is %T, not the one given", g.hc.Transport)
	}
	if g.hc.CheckRedirect == nil || g.hc.CheckRedirect(nil, nil) != http.ErrUseLastResponse {
		t.Error("the client follows a redirect")
	}
	if g.timeout != ghCallTimeout {
		t.Errorf("the timeout is %v, want %v", g.timeout, ghCallTimeout)
	}
	if apiBase != "https://api.github.com" {
		t.Errorf("the address is %q", apiBase)
	}
}
