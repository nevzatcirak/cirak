package main

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"path/filepath"
	"strings"
	"sync"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// WIRE-1b (task #1528, D95 item 1): a session of a templated root lives in `<state_dir>/<id>/work[/<subdir>]`; there is one workspace per templated root, made lazily by the
// first create_session. The ID is a function of the Bridge's identity and the root, so a retry after a lost answer, a second Bridge process and a concurrent first create all
// name the same workspace: nothing here can make a second one. This type is the Bridge's half; the MCP create path calls it (see the report on #1528 for what is open).

type workspaceCreator interface {
	Create(ctx context.Context, spec workspace.Spec) (workspace.Workspace, error)
	Start(ctx context.Context, id workspace.ID) error
	List(ctx context.Context) ([]workspace.Workspace, error)
}

type workspaceEnsurer struct {
	p      workspaceCreator
	bridge string
	state  string
	roots  map[string]string // templated lifecycle root path -> template name
	mu     sync.Mutex        // one ensure at a time: the provider's create is idempotent by ID, but two concurrent first creates must not race inside it
}

func newWorkspaceEnsurer(p workspaceCreator, bridgeID, stateDir string, roots map[string]string) *workspaceEnsurer {
	cp := make(map[string]string, len(roots))
	for k, v := range roots {
		cp[k] = v
	}
	return &workspaceEnsurer{p: p, bridge: bridgeID, state: stateDir, roots: cp}
}

var idEnc = base32.StdEncoding.WithPadding(base32.NoPadding)

// workspaceIDFor is the ID of the one workspace of a root under a Bridge identity: 16 bytes of a digest in the provider's own ID alphabet.
func workspaceIDFor(bridgeID, root string) workspace.ID {
	sum := sha256.Sum256([]byte("cirak-workspace-v1\x00" + bridgeID + "\x00" + root))
	return workspace.ID("ws_" + strings.ToLower(idEnc.EncodeToString(sum[:16])))
}

var errEnsureRefused = &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec}

// WorkDir makes sure the root's workspace exists and runs, and returns the host path of the session directory in it, with the workspace ID. The workspace is found in the
// provider's own list first (a lost answer never makes a second one) and created only when it is not there; a stopped one is started.
func (e *workspaceEnsurer) WorkDir(ctx context.Context, root, subdir string) (string, workspace.ID, error) {
	tpl, ok := e.roots[root]
	if !ok || !filepath.IsAbs(root) || filepath.Clean(root) != root || !cleanSubdir(subdir) {
		return "", "", errEnsureRefused
	}
	id := workspaceIDFor(e.bridge, root)
	e.mu.Lock()
	defer e.mu.Unlock()
	list, err := e.p.List(ctx)
	if err != nil {
		return "", "", err
	}
	var have *workspace.Workspace
	for i := range list {
		if list[i].ID == id {
			have = &list[i]
		}
	}
	if have == nil {
		w, err := e.p.Create(ctx, workspace.Spec{ID: id, Root: root, Template: tpl})
		if err != nil {
			return "", "", err
		}
		have = &w
	}
	if have.Status != workspace.StatusRunning {
		if err := e.p.Start(ctx, id); err != nil {
			return "", "", err
		}
	}
	dir := filepath.Join(e.state, string(id), "work")
	if subdir != "" {
		dir += "/" + subdir
	}
	return dir, id, nil
}

// cleanSubdir accepts the empty string or a relative, clean path without a control character (the same shape create_session's subdirectory has).
func cleanSubdir(s string) bool {
	if s == "" {
		return true
	}
	if filepath.IsAbs(s) || filepath.Clean(s) != s || s == "." || s == ".." || strings.HasPrefix(s, "../") || strings.ContainsAny(s, "\x00\n\r") {
		return false
	}
	return true
}
