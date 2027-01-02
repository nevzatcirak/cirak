package mcp

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/lifecycle"
)

// OC-CREATE (#3166): one root OpenCode cannot enter (a templated root, which runs Claude Code in a workspace) must not refuse every OpenCode create. The count asks the roots OpenCode is used for, and the
// target root; a root that is asked and cannot be counted still refuses (fail closed), with the kind of thing that failed, no path, and the log naming the root.

func failDirectory(e *createEnv, dir string) {
	e.setListHook(func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Query().Get("directory") == dir {
			w.WriteHeader(500)
			return true
		}
		return false
	})
}

func TestARootOpenCodeIsNotUsedForDoesNotRefuseTheCreateAndIsNeverAsked(t *testing.T) {
	e := newCreateEnv(t, func(c *lifecycle.Config) { c.Roots[1].Template = "claude-only" })
	failDirectory(e, e.rootB) // OpenCode's own user cannot enter it
	out, err := e.create(args{Root: e.rootA, IdempotencyKey: "key-occreate-0001"})
	if err != nil || e.count("POST") != 1 {
		t.Fatalf("the create: %v (%d POSTs), out %+v", err, e.count("POST"), out)
	}
	for _, r := range e.requests() {
		if r.directory == e.rootB {
			t.Errorf("OpenCode was asked about a root it is not used for: %+v", r)
		}
	}
}

func TestARootOpenCodeIsUsedForStillRefusesWhenItCannotBeCountedAndSaysWhichKind(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)
	e := newCreateEnv(t, nil) // both roots are host roots: OpenCode is used at both
	failDirectory(e, e.rootB)
	_, err := e.create(args{Root: e.rootA, IdempotencyKey: "key-occreate-0002"})
	if codeOf(err) != "SESSION_LIMIT" || !strings.Contains(err.Error(), "cap state unknown") || !strings.Contains(err.Error(), "another root where sessions are made") || !strings.Contains(err.Error(), "the native server refused to list them") {
		t.Fatalf("the refusal: %v", err)
	}
	if strings.Contains(err.Error(), e.rootA) || strings.Contains(err.Error(), e.rootB) {
		t.Errorf("a path in the refusal: %v", err)
	}
	if !strings.Contains(logs.String(), "the OpenCode session count failed for root "+e.rootB+": the native server answered 500") {
		t.Errorf("the log does not name the root and the class:\n%s", logs.String())
	}
	if strings.Contains(logs.String(), "key-occreate") {
		t.Errorf("the log holds the idempotency key:\n%s", logs.String())
	}
	if e.count("POST") != 0 {
		t.Fatal("a native write after an incomplete count")
	}
}

func TestTheTargetRootThatCannotBeCountedRefusesAndSaysSo(t *testing.T) {
	e := newCreateEnv(t, func(c *lifecycle.Config) { c.Roots[1].Template = "claude-only" })
	failDirectory(e, e.rootA) // the target itself: asked whatever else is skipped
	_, err := e.create(args{Root: e.rootA, IdempotencyKey: "key-occreate-0003"})
	if codeOf(err) != "SESSION_LIMIT" || !strings.Contains(err.Error(), "the root of this session") || !strings.Contains(err.Error(), "cap state unknown") {
		t.Fatalf("the refusal: %v", err)
	}
	if e.count("POST") != 0 {
		t.Fatal("a native write")
	}
}

func TestEveryKindOfFailureIsNamedInPlainWordsWithNoPath(t *testing.T) {
	for class, words := range map[string]string{
		"too many sessions to count":                       "there are too many to count",
		"the native server answered 502":                   "the native server refused to list them",
		"timed out":                                        "the count timed out",
		"the directory is not the one recorded at startup": "the directory is not the one recorded at startup",
		"the listing could not be read":                    "the list could not be read",
	} {
		if got := countFailWords(class); got != words {
			t.Errorf("%q: %q, want %q", class, got, words)
		}
	}
}

// the catalog and the session list do not take a root OpenCode is not used for as the reason a listing is partial
func TestARootOpenCodeIsNotUsedForIsNotTheReasonAListingIsPartial(t *testing.T) {
	s, u := partialEnv(t)
	u.setFailProject("global") // the root's own scoped listing fails: partial, as TestARootThatCouldNotBeListedIsPartialToo says
	v, err := s.call(context.Background(), "list_sessions", args{})
	if err != nil {
		t.Fatal(err)
	}
	wantUnavailable(t, v.(Sessions).Unavailable, Unavailable{PartOpenCodeSessions, WhyPartial})
	s.OpenCodeRoot = func(string) bool { return false } // every root of this server is one OpenCode is not used for
	v, err = s.call(context.Background(), "list_sessions", args{})
	if err != nil {
		t.Fatal(err)
	}
	wantUnavailable(t, v.(Sessions).Unavailable)
	v, err = s.call(context.Background(), "list_catalog", args{})
	if err != nil {
		t.Fatal(err)
	}
	wantUnavailable(t, v.(Catalog).Unavailable)
	s.OpenCodeRoot = func(string) bool { return true } // and where OpenCode is used, the failure is still told
	v, err = s.call(context.Background(), "list_catalog", args{})
	if err != nil {
		t.Fatal(err)
	}
	wantUnavailable(t, v.(Catalog).Unavailable, Unavailable{PartOpenCodeSessions, WhyPartial})
}

// OC-CREATE-2 (#3219): the three kinds of root of one server side by side. A root whose modes do not hold create (the projects root: onboard and publish, no template, a folder OpenCode's own user may
// not enter) takes no session, so it is not asked for another root's create; a root where a session may be made and that cannot be listed still refuses, and the refusal names that kind, not a path.
func threeKinds(t *testing.T) (*createEnv, string) {
	t.Helper()
	projects := t.TempDir()
	e := newCreateEnv(t, func(c *lifecycle.Config) {
		c.Roots[1].Template = "claude-only"                                                                                      // a root of workspaces (a template)
		c.Roots = append(c.Roots, lifecycle.Root{Path: projects, Modes: []string{lifecycle.ModeOnboard, lifecycle.ModePublish}}) // the projects root
	})
	return e, projects
}

func TestTheProjectsRootThatTakesNoSessionIsNeverAskedAndDoesNotRefuseTheCreate(t *testing.T) {
	e, projects := threeKinds(t)
	failDirectory(e, projects) // OpenCode's own user may not enter it: the native server refuses to list it
	out, err := e.create(args{Root: e.rootA, IdempotencyKey: "key-occreate-0004"})
	if err != nil || e.count("POST") != 1 {
		t.Fatalf("the create: %v (%d POSTs), out %+v", err, e.count("POST"), out)
	}
	for _, r := range e.requests() {
		if r.directory == projects || r.directory == e.rootB {
			t.Errorf("OpenCode was asked about a root that takes no OpenCode session: %+v", r)
		}
	}
}

func TestARootWhereASessionMayBeMadeThatCannotBeListedStillRefusesAndSaysWhichKind(t *testing.T) {
	e, _ := threeKinds(t)
	failDirectory(e, e.rootA) // the host root of this server: a session may be made there
	_, err := e.create(args{Root: e.rootA, IdempotencyKey: "key-occreate-0005"})
	if codeOf(err) != "SESSION_LIMIT" || !strings.Contains(err.Error(), "the root of this session") {
		t.Fatalf("the refusal: %v", err)
	}
	e2 := newCreateEnv(t, func(c *lifecycle.Config) {
		c.Roots = append(c.Roots, lifecycle.Root{Path: t.TempDir(), Modes: []string{lifecycle.ModeCreate}, MaxSessions: 3})
	})
	failDirectory(e2, e2.cc.cfg.Roots[2].Path)
	_, err = e2.create(args{Root: e2.rootA, IdempotencyKey: "key-occreate-0006"})
	if codeOf(err) != "SESSION_LIMIT" || !strings.Contains(err.Error(), "another root where sessions are made") || strings.Contains(err.Error(), e2.cc.cfg.Roots[2].Path) {
		t.Fatalf("the refusal names the kind of root, without a path: %v", err)
	}
}
