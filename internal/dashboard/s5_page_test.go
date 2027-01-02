package dashboard

import (
	"errors"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// ADR-031 slice S5: the session page's "Open in VS Code" link and its terminal commands. They come only from a session the
// Source LISTS, the link only from that session's own root, and the command lines only from an ID that passes its strict
// pattern (never from a title or a path).

const (
	s5OC     = "ses_a1B2c3"
	s5Claude = "4e59c1bd-4333-4a71-875d-cba9301bd4a9"
)

type s5Calls struct {
	mu    sync.Mutex
	roots [][]string
	root  []string
}

// s5Link is a stand-in for console.CodeLink.Build: it records what the handler passes and refuses a root outside the list.
func (c *s5Calls) link(admitted []string, root string) (string, bool) {
	c.mu.Lock()
	c.roots = append(c.roots, admitted)
	c.root = append(c.root, root)
	c.mu.Unlock()
	for _, r := range admitted {
		if r == root {
			return "https://code.example.test/?folder=" + root, true
		}
	}
	return "", false
}

func s5Source() *fakeSource {
	rows := []Session{
		{Harness: "opencode", ID: s5OC, Title: "x; rm -rf / $(id) <b>t</b>", Root: "/srv/proj", State: "idle", LastActivity: t0},
		{Harness: "claudecode", ID: s5Claude, Title: "claude one", Root: "/srv/claude-proj", State: "idle", LastActivity: t0},
		{Harness: "opencode", ID: "ses_odd-id", Title: "odd", Root: "/srv/odd", State: "idle", LastActivity: t0},
		{Harness: "claudecode", ID: "4E59C1BD-4333-4A71-875D-CBA9301BD4A9", Title: "upper", Root: "/srv/upper", State: "idle", LastActivity: t0},
	}
	f := &fakeSource{rows: rows, details: map[string]SessionDetail{}}
	for _, r := range rows {
		f.details[r.Harness+"/"+r.ID] = SessionDetail{Session: r}
	}
	// a session the detail route can answer but the list does NOT contain, whose root equals a listed one
	f.details["opencode/ses_unlisted"] = SessionDetail{Session: Session{Harness: "opencode", ID: "ses_unlisted", Title: "hidden", Root: "/srv/proj", State: "idle", LastActivity: t0}}
	return f
}

func s5Page(t *testing.T, src Source, link func([]string, string) (string, bool), target string) (int, string) {
	t.Helper()
	h := NewHandlerOptions(src, nil, Options{Now: func() time.Time { return v2Now }, CodeLink: link})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", target, nil))
	return rec.Code, rec.Body.String()
}

var s5LinkRe = regexp.MustCompile(`<a class="btn btn--primary nowrap" href="([^"]*)"[^>]*>Open the project folder in VS Code</a>`)

func TestS5TheLinkIsOnlyForAListedSessionsOwnRoot(t *testing.T) {
	var calls s5Calls
	code, body := s5Page(t, s5Source(), calls.link, "/session/opencode/"+s5OC+"/details")
	m := s5LinkRe.FindStringSubmatch(body)
	if code != 200 || m == nil || m[1] != "https://code.example.test/?folder=/srv/proj" {
		t.Fatalf("listed session: %d link %v", code, m)
	}
	if len(calls.root) != 1 || calls.root[0] != "/srv/proj" || strings.Join(calls.roots[0], ",") != "/srv/proj,/srv/claude-proj,/srv/odd,/srv/upper" {
		t.Fatalf("the builder got root %v from %v", calls.root, calls.roots)
	}
	// a session the detail route answers but the list does not contain: no link and no command, although its root is admitted
	calls = s5Calls{}
	code, body = s5Page(t, s5Source(), calls.link, "/session/opencode/ses_unlisted"+"/details")
	if code != 200 || s5LinkRe.MatchString(body) || strings.Contains(body, "Terminal commands") || len(calls.root) != 0 {
		t.Fatalf("an unlisted session got a link or commands: %d calls %v", code, calls.root)
	}
	// a list that cannot be read: the page is served without the extras
	failing := s5Source()
	failing.rowsErr = errors.New("native down")
	calls = s5Calls{}
	code, body = s5Page(t, failing, calls.link, "/session/opencode/"+s5OC+"/details")
	if code != 200 || s5LinkRe.MatchString(body) || strings.Contains(body, "Terminal commands") {
		t.Fatalf("a failing list: %d", code)
	}
	// not configured: nothing
	code, body = s5Page(t, s5Source(), nil, "/session/opencode/"+s5OC+"/details")
	if code != 200 || strings.Contains(body, "VS Code") || strings.Contains(body, "Terminal commands") {
		t.Fatalf("an unconfigured link: %d", code)
	}
	// a link the builder refuses is not shown
	code, body = s5Page(t, s5Source(), func([]string, string) (string, bool) { return "", false }, "/session/opencode/"+s5OC+"/details")
	if code != 200 || s5LinkRe.MatchString(body) {
		t.Fatalf("a refused link was shown: %d", code)
	}
}

// no part of the request reaches the link: a folder or root in the query, a forged Host or X-Forwarded-* header change nothing.
func TestS5NothingFromTheRequestReachesTheLink(t *testing.T) {
	var calls s5Calls
	h := NewHandlerOptions(s5Source(), nil, Options{Now: func() time.Time { return v2Now }, CodeLink: calls.link})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/session/opencode/"+s5OC+"/details?folder=/etc&root=/etc&path=/etc&archived=1", nil)
	req.Host = "evil.example"
	req.Header.Set("X-Forwarded-Host", "evil.example")
	req.Header.Set("X-Cirak-Operator", "/etc")
	h.ServeHTTP(rec, req)
	m := s5LinkRe.FindStringSubmatch(rec.Body.String())
	if rec.Code != 200 || m == nil || m[1] != "https://code.example.test/?folder=/srv/proj" || strings.Contains(rec.Body.String(), "evil.example") {
		t.Fatalf("%d %v", rec.Code, m)
	}
	if len(calls.root) != 1 || calls.root[0] != "/srv/proj" {
		t.Fatalf("the builder was handed %v", calls.root)
	}
}

func TestS5TerminalCommandsComeOnlyFromAStrictID(t *testing.T) {
	var calls s5Calls
	_, oc := s5Page(t, s5Source(), calls.link, "/session/opencode/"+s5OC+"/details")
	if !strings.Contains(oc, "<code>opencode attach &lt;harness.opencode.url&gt; --session "+s5OC+"</code>") || !strings.Contains(oc, "UNVERIFIED") {
		t.Errorf("the OpenCode line or its UNVERIFIED label is missing")
	}
	if strings.Contains(oc, "claude --resume") {
		t.Errorf("a Claude command on an OpenCode session")
	}
	_, cl := s5Page(t, s5Source(), calls.link, "/session/claudecode/"+s5Claude)
	line := "<code>claude --resume " + s5Claude + "</code>"
	i := strings.Index(cl, line)
	if i < 0 {
		t.Fatalf("the Claude command is missing")
	}
	// the D14 Q1 sentence sits in the same list item as the command
	end := strings.Index(cl[i:], "</li>")
	if end < 0 || !strings.Contains(cl[i:i+end], "do not resume") && !strings.Contains(cl[i:i+end], "Do not resume") {
		t.Errorf("the do-not-resume-concurrently sentence is not next to the command")
	}
	if strings.Contains(cl, "opencode attach") {
		t.Errorf("an OpenCode command on a Claude session")
	}
	// IDs that match the route pattern but not the strict one: no command line at all
	for _, target := range []string{"/session/opencode/ses_odd-id/details", "/session/claudecode/4E59C1BD-4333-4A71-875D-CBA9301BD4A9"} {
		code, body := s5Page(t, s5Source(), calls.link, target)
		if code != 200 || strings.Contains(body, "claude --resume") || strings.Contains(body, "opencode attach") {
			t.Errorf("%s: a command was built from an ID outside the strict pattern (%d)", target, code)
		}
	}
	// a title or a path never reaches a command line
	if strings.Contains(oc, "rm -rf") && strings.Contains(oc, "<code>opencode attach &lt;harness.opencode.url&gt; --session x") {
		t.Errorf("a title reached a command line")
	}
	for _, m := range regexp.MustCompile(`<li><code>([^<]*)</code>`).FindAllStringSubmatch(oc+cl, -1) {
		if strings.Contains(m[1], "rm -rf") || strings.Contains(m[1], "/srv/") || strings.Contains(m[1], "claude-proj") {
			t.Errorf("a command line carries a title or a path: %q", m[1])
		}
	}
}
