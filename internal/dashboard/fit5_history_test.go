package dashboard

import (
	"testing"
)

// CONSOLE-FIT-5 (C-History): the workspace under the agent's name, the job's words on the bars on a desktop, "Another day" behind a quiet link, the sentences not
// underlined, and "by the UTC day" said only to a reader whose zone is not UTC.

func TestFit5TheWorkspaceOfARootIsNeverGuessed(t *testing.T) {
	id1, id2 := "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb"
	l := agentPlaceList{{id1, "/work/kindi", "one"}, {id2, "/work/kindi", "two"}, {id2, "/work/hopper", "two"}, {id1, "work/rel", "rel"}}
	for root, want := range map[string]string{
		"/srv/" + id2 + "/work/kindi": "two", // the ID says which
		"/srv/" + id1 + "/work/kindi": "one", // the ID says which, though another entry came first
		"/work/kindi":                 "",    // two workspaces could have it
		"/work/hopper":                "two", // one could
		"/x/work/hopper":              "two", // one could
		"/work/xhopper":               "",    // not the directory, only its end
		"/x/work/rel":                 "",    // a directory that is not absolute is never matched
		"work/hopper":                 "",    // a root that is not absolute
		"/a/../work/hopper":           "",    // nor one that is not clean
		"/work/hopper/":               "",    // nor this
		"/work/popper":                "",    // nobody's
	} {
		if got := l.of(root); got != want {
			t.Errorf("%s: %q, want %q", root, got, want)
		}
	}
	if (agentPlaceList{{id1, "/work/a", "x"}, {id2, "/work/a", "x"}}).of("/work/a") != "x" {
		t.Error("two entries of the same workspace name are one answer")
	}
	if (histWho{project: "p"}).where() != "p" || (histWho{project: "p", workspace: "w"}).where() != "w" {
		t.Error("where: the workspace first, else the project")
	}
}
