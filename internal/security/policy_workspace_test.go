package security

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// WIRE-1e-2 (task #1621, D101 item 1 = DQ-12 of #1587): a Claude session in a Docker workspace runs in `<state_dir>/<id>/work[/<rel>]`, which is under no allowed root. The
// caller translates it to the registered workspace's lifecycle root and the relative path, and the Policy decides on that: exactly what the root's own ACL allows, never more.

func TestAWorkspaceDirectoryIsAllowedExactlyWhenItsRootIs(t *testing.T) {
	p, root, outside := rootPolicy(t)
	ctx := context.Background()
	const id = "ses_ws"
	for _, c := range []struct {
		name, root, rel string
		want            bool
	}{
		{"the root itself", root, "", true},
		{"a relative path below the root (it need not exist on the host)", root, "proj/sub", true},
		{"a root that is not allowed", outside, "", false},
		{"a root that is not allowed, with a path", outside, "proj", false},
		{"a traversal", root, "../" + filepath.Base(outside), false},
		{"a traversal inside", root, "proj/../proj", false},
		{"an absolute path", root, "/etc", false},
		{"dot", root, ".", false},
		{"dot dot", root, "..", false},
		{"an unclean path", root, "proj//sub", false},
		{"a trailing slash", root, "proj/", false},
		{"a NUL", root, "pr\x00oj", false},
		{"a relative root", "srv", "", false},
	} {
		ok, err := p.AllowsWorkspace(ctx, id, c.root, c.rel)
		if err != nil || ok != c.want {
			t.Errorf("%s: AllowsWorkspace = %v, %v, want %v", c.name, ok, err, c.want)
		}
	}
	// the session id is the Policy's as for every other check
	if ok, _ := p.AllowsWorkspace(ctx, "", root, ""); ok {
		t.Error("an empty session id was allowed")
	}
}

func TestAWorkspaceRootThatMovedIsRefused(t *testing.T) {
	p, root, outside := rootPolicy(t)
	ctx := context.Background()
	if ok, err := p.AllowsWorkspace(ctx, "ses_ws", root, "x"); err != nil || !ok {
		t.Fatalf("before the move: %v %v", ok, err)
	}
	// the root is swapped for a link to another directory: the same root check as AllowsContext refuses it
	if err := os.Rename(root, root+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, root); err != nil {
		t.Fatal(err)
	}
	if ok, err := p.AllowsWorkspace(ctx, "ses_ws", root, "x"); err != nil || ok {
		t.Fatalf("after the move: %v %v", ok, err)
	}
}
