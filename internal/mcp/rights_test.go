package mcp

import (
	"context"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
	"github.com/nevzatcirak/cirak/internal/security"
)

// WS-WRITE (task #1858, D119): get_session says which rights a workspace session has, and so do the audit lines of create_session and send_prompt. A session that is not a workspace's
// says nothing. The word is the adapter's, never the client's.

type rightsClaude struct {
	*fakeCreator
	rights map[string]string
}

func (r rightsClaude) SessionRights(dir string) string { return r.rights[dir] }

func TestGetSessionAndTheAuditLinesStateTheRightsOfAWorkspaceSession(t *testing.T) {
	buf := captureLog(t)
	e, f := newClaudeCreateEnv(t, func(c *lifecycle.Config) { c.CreatePerHour = 5 })
	e.s.Claude = rightsClaude{f, map[string]string{"/srv/proj": "work"}}
	pol, err := security.New([]string{t.TempDir()}, []string{"ses_none"})
	if err != nil {
		t.Fatal(err)
	}
	pol.Sessions[claudeGlobal] = true
	e.s.Policy = pol
	v, err := e.s.call(context.Background(), "get_session", args{SessionID: claudeGlobal})
	if err != nil {
		t.Fatal(err)
	}
	if got := v.(Session).Rights; got != "work" {
		t.Fatalf("get_session rights %q", got)
	}
	// a session of a directory with no rights word says nothing (a host session), and so does an adapter that cannot say
	e.s.Claude = rightsClaude{f, map[string]string{}}
	if v, err = e.s.call(context.Background(), "get_session", args{SessionID: claudeGlobal}); err != nil || v.(Session).Rights != "" {
		t.Fatalf("a host session: %+v %v", v, err)
	}
	e.s.Claude = f
	if v, err = e.s.call(context.Background(), "get_session", args{SessionID: claudeGlobal}); err != nil || v.(Session).Rights != "" {
		t.Fatalf("an adapter with no rights: %+v %v", v, err)
	}
	// a word that is not one of the two is never told to a client, whatever the adapter says
	for _, w := range []string{"root", "WORK", "work ", "write", "ro"} {
		e.s.Claude = rightsClaude{f, map[string]string{"/srv/proj": w}}
		if v, err = e.s.call(context.Background(), "get_session", args{SessionID: claudeGlobal}); err != nil || v.(Session).Rights != "" {
			t.Fatalf("%q told: %+v %v", w, v, err)
		}
		if rightsWord(w) != "" {
			t.Fatalf("rightsWord(%q)", w)
		}
	}
	if rightsWord("read") != "read" || rightsWord("work") != "work" || rightsWord("") != "" {
		t.Fatal("rightsWord of the two words and the empty one")
	}
	// the list does not ask (one provider call per session would be a cost nobody asked for)
	e.s.Claude = rightsClaude{f, map[string]string{"/srv/proj": "work"}}
	for _, x := range e.s.claudeViews(context.Background()) {
		if x.Rights != "" {
			t.Fatalf("the listing carries rights: %+v", x)
		}
	}
	e.s.Policy = nil
	// create_session: the adapter's rights word reaches the output and the audit line
	f.res = claudecode.CreateResult{SessionID: "claudecode:" + createdUUID, Started: true, Outcome: "completed", Admitted: true, Rights: "work"}
	f.err = nil
	out, err := e.s.call(context.Background(), "create_session", args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-rights-1"})
	if err != nil {
		t.Fatal(err)
	}
	if got := out.(CreateOutput).Rights; got != "work" {
		t.Fatalf("create output rights %q", got)
	}
	seen := 0
	line := oneLine(t, buf, &seen)
	if line["rights"] != "work" {
		t.Fatalf("the create audit line has no rights: %v", line)
	}
}
