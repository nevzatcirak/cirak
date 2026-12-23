package main

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"path/filepath"
	"strings"
	"sync"
	"time"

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
	// timeout bounds the provider calls of one ensure, whatever the caller's context is (a Docker call that hangs must not hold a root's lock for ever).
	timeout time.Duration
	// locks: one per templated root, made at construction (the root set is fixed). The provider's create is idempotent by ID, but two concurrent first creates of the
	// SAME root must not race inside it; another root's ensure does not wait for this one (review #1539 P3-1).
	locks map[string]*sync.Mutex
}

const ensureTimeout = 2 * time.Minute

func newWorkspaceEnsurer(p workspaceCreator, bridgeID, stateDir string, roots map[string]string) *workspaceEnsurer {
	cp := make(map[string]string, len(roots))
	for k, v := range roots {
		cp[k] = v
	}
	locks := make(map[string]*sync.Mutex, len(cp))
	for k := range cp {
		locks[k] = &sync.Mutex{}
	}
	return &workspaceEnsurer{p: p, bridge: bridgeID, state: stateDir, roots: cp, timeout: ensureTimeout, locks: locks}
}

var idEnc = base32.StdEncoding.WithPadding(base32.NoPadding)

// workspaceIDFor is the ID of the one workspace of a root under a Bridge identity: 16 bytes of a digest in the provider's own ID alphabet.
func workspaceIDFor(bridgeID, root string) workspace.ID {
	sum := sha256.Sum256([]byte("cirak-workspace-v1\x00" + bridgeID + "\x00" + root))
	return workspace.ID("ws_" + strings.ToLower(idEnc.EncodeToString(sum[:16])))
}

var errEnsureRefused = &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec}

// The subdirectory's depth against the root's max_depth is NOT checked here: create_session checks it first (internal/mcp/create.go), and the call from create_session to this
// ensurer (WIRE-1e) must keep that order or pass MaxDepth (review #1539 P3-3).
//
// WorkDir makes sure the root's workspace exists and runs, and returns the host path of the session directory in it, with the workspace ID. The workspace is found in the
// provider's own list first (a lost answer never makes a second one) and created only when it is not there; a stopped one is started.
func (e *workspaceEnsurer) WorkDir(ctx context.Context, root, subdir string) (string, workspace.ID, error) {
	tpl, ok := e.roots[root]
	if !ok || !filepath.IsAbs(root) || filepath.Clean(root) != root || !cleanSubdir(subdir) {
		return "", "", errEnsureRefused
	}
	id := workspaceIDFor(e.bridge, root)
	l := e.locks[root]
	l.Lock()
	defer l.Unlock()
	ctx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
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
	if have != nil && (have.Root != root || have.Template != tpl) {
		// the fixed ID names this root's workspace; another root or template under it is not this workspace's: fail closed, never started or used (review #1539 P3-2)
		return "", "", &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonSpecConflict}
	}
	if have == nil {
		w, err := e.p.Create(ctx, workspace.Spec{ID: id, Root: root, Template: tpl})
		if err != nil {
			return "", "", withReasonWords(err)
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
