package dashboard

import (
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// ADR-037 S1 and S2: the session page's "Open in VS Code" link of an OpenCode or a Claude Code session carries `harness` and `session` (Options.SessionLink),
// and the builder is handed only what the listed session says.

type sessionLinkCalls struct {
	mu    sync.Mutex
	calls []string
}

func (c *sessionLinkCalls) link(admitted []string, root, harness, id string) (string, bool) {
	c.mu.Lock()
	c.calls = append(c.calls, root+"|"+harness+"|"+id)
	c.mu.Unlock()
	for _, r := range admitted {
		if r == root && harness == "opencode" && strings.HasPrefix(id, "opencode:ses_") && !strings.ContainsAny(id, "-;$ ") {
			return "https://code.example.test/?folder=" + root + "&harness=" + harness + "&session=" + id, true
		}
		if r == root && harness == "claudecode" && strings.HasPrefix(id, "claudecode:") && !strings.ContainsAny(id, ";$ ") {
			return "https://code.example.test/?folder=" + root + "&harness=" + harness + "&session=" + id, true
		}
	}
	return "", false
}

func sessionLinkPage(t *testing.T, opts Options, target string) string {
	t.Helper()
	opts.Now = func() time.Time { return v2Now }
	rec := httptest.NewRecorder()
	NewHandlerOptions(s5Source(), nil, opts).ServeHTTP(rec, httptest.NewRequest("GET", target, nil))
	return rec.Body.String()
}

func TestSessionLinkOfAnOpenCodeSessionCarriesHarnessAndSession(t *testing.T) {
	var plain s5Calls
	var sess sessionLinkCalls
	body := sessionLinkPage(t, Options{CodeLink: plain.link, SessionLink: sess.link}, "/session/opencode/"+s5OC+"/details")
	m := s5LinkRe.FindStringSubmatch(body)
	want := "https://code.example.test/?folder=/srv/proj&amp;harness=opencode&amp;session=opencode:" + s5OC
	if m == nil || m[1] != want {
		t.Fatalf("link %v, want %s", m, want)
	}
	if len(sess.calls) != 1 || sess.calls[0] != "/srv/proj|opencode|opencode:"+s5OC {
		t.Fatalf("the builder was handed %v: only the listed session's own root, harness and qualified id", sess.calls)
	}
}

func TestSessionLinkOfAClaudeSessionCarriesHarnessAndSessionAndIsUnsetWithoutTheBuilder(t *testing.T) {
	var plain s5Calls
	var sess sessionLinkCalls
	body := sessionLinkPage(t, Options{CodeLink: plain.link, SessionLink: sess.link}, "/session/claudecode/"+s5Claude)
	want := "https://code.example.test/?folder=/srv/claude-proj&amp;harness=claudecode&amp;session=claudecode:" + s5Claude
	if m := s5LinkRe.FindStringSubmatch(body); m == nil || m[1] != want {
		t.Fatalf("a Claude session link %v, want %s", m, want)
	}
	if len(sess.calls) != 1 || sess.calls[0] != "/srv/claude-proj|claudecode|claudecode:"+s5Claude {
		t.Fatalf("the builder was handed %v: only the listed session's own root, harness and qualified id", sess.calls)
	}
	// without SessionLink both harnesses keep the folder-only link
	var plain2 s5Calls
	for target, folder := range map[string]string{"/session/opencode/" + s5OC + "/details": "/srv/proj", "/session/claudecode/" + s5Claude: "/srv/claude-proj"} {
		body = sessionLinkPage(t, Options{CodeLink: plain2.link}, target)
		if m := s5LinkRe.FindStringSubmatch(body); m == nil || m[1] != "https://code.example.test/?folder="+folder {
			t.Fatalf("without SessionLink %s must stay folder-only: %v", target, m)
		}
	}
	// a Claude session that is not listed gets no link and never reaches the builder
	var sess2 sessionLinkCalls
	body = sessionLinkPage(t, Options{CodeLink: plain.link, SessionLink: sess2.link}, "/session/claudecode/00000000-0000-4000-8000-000000000000")
	if s5LinkRe.MatchString(body) || len(sess2.calls) != 0 {
		t.Fatalf("an unlisted Claude session: link %v, builder %v", s5LinkRe.MatchString(body), sess2.calls)
	}
}

// A builder that refuses an ID (an unusual one) leaves the plain folder link; an unlisted session gets no link at all.
func TestSessionLinkFallsBackToTheFolderLinkAndNeverLinksAnUnlistedSession(t *testing.T) {
	var plain s5Calls
	var sess sessionLinkCalls
	body := sessionLinkPage(t, Options{CodeLink: plain.link, SessionLink: sess.link}, "/session/opencode/ses_odd-id"+"/details")
	if m := s5LinkRe.FindStringSubmatch(body); m == nil || m[1] != "https://code.example.test/?folder=/srv/odd" {
		t.Fatalf("a refused session id must fall back to the folder link: %v", m)
	}
	body = sessionLinkPage(t, Options{CodeLink: plain.link, SessionLink: sess.link}, "/session/opencode/ses_unlisted"+"/details")
	if s5LinkRe.MatchString(body) {
		t.Fatalf("an unlisted session got a link:\n%s", body)
	}
}
