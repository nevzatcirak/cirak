package dashboard

import (
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// ADR-037 S1: the session page's "Open in VS Code" link of an OpenCode session carries `harness` and `session` (Options.SessionLink); a Claude session
// keeps the folder-only link (S2 is not built), and the builder is handed only what the listed session says.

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
	body := sessionLinkPage(t, Options{CodeLink: plain.link, SessionLink: sess.link}, "/session/opencode/"+s5OC)
	m := s5LinkRe.FindStringSubmatch(body)
	want := "https://code.example.test/?folder=/srv/proj&amp;harness=opencode&amp;session=opencode:" + s5OC
	if m == nil || m[1] != want {
		t.Fatalf("link %v, want %s", m, want)
	}
	if len(sess.calls) != 1 || sess.calls[0] != "/srv/proj|opencode|opencode:"+s5OC {
		t.Fatalf("the builder was handed %v: only the listed session's own root, harness and qualified id", sess.calls)
	}
}

func TestSessionLinkIsNotUsedForAClaudeSessionOrWhenUnset(t *testing.T) {
	var plain s5Calls
	var sess sessionLinkCalls
	body := sessionLinkPage(t, Options{CodeLink: plain.link, SessionLink: sess.link}, "/session/claudecode/"+s5Claude)
	if m := s5LinkRe.FindStringSubmatch(body); m == nil || m[1] != "https://code.example.test/?folder=/srv/claude-proj" {
		t.Fatalf("a Claude session link changed: %v", m)
	}
	if len(sess.calls) != 0 {
		t.Fatalf("the session builder ran for a Claude session: %v", sess.calls)
	}
	var plain2 s5Calls
	body = sessionLinkPage(t, Options{CodeLink: plain2.link}, "/session/opencode/"+s5OC)
	if m := s5LinkRe.FindStringSubmatch(body); m == nil || m[1] != "https://code.example.test/?folder=/srv/proj" {
		t.Fatalf("without SessionLink the OpenCode link must stay folder-only: %v", m)
	}
}

// A builder that refuses an ID (an unusual one) leaves the plain folder link; an unlisted session gets no link at all.
func TestSessionLinkFallsBackToTheFolderLinkAndNeverLinksAnUnlistedSession(t *testing.T) {
	var plain s5Calls
	var sess sessionLinkCalls
	body := sessionLinkPage(t, Options{CodeLink: plain.link, SessionLink: sess.link}, "/session/opencode/ses_odd-id")
	if m := s5LinkRe.FindStringSubmatch(body); m == nil || m[1] != "https://code.example.test/?folder=/srv/odd" {
		t.Fatalf("a refused session id must fall back to the folder link: %v", m)
	}
	body = sessionLinkPage(t, Options{CodeLink: plain.link, SessionLink: sess.link}, "/session/opencode/ses_unlisted")
	if s5LinkRe.MatchString(body) {
		t.Fatalf("an unlisted session got a link:\n%s", body)
	}
}
