package mcp

import (
	"context"

	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
)

// ADR-022 A1 WP4: archive_session and unarchive_session for a Claude session that runs in a workspace. Its directory is `<state_dir>/<id>/work[/<subdir>]`, which lies under no configured
// root, so lifecycle.Authorize answers "no root" for it and nothing could be archived. The mechanism is the one create_session uses (create_claude.go): the workspace source maps the
// directory back to the templated or bound root whose workspace it is (RootOf, which answers for nothing else); the call then admits the ROOT: for a configured templated root its entry
// and CheckRoot, for a root bound to a cloned project the binding layer at this call (the record, the registry, the remote, the directory identity), and the archive mode in both. Authorize is
// never called on a workspace path, and `<state_dir>/<id>/work` is never made a configured root. The re-check before the write is this admission again. This path runs no git and
// reads no file of the workspace: the overlay is a label of the Bridge.

// SetWorkspaces installs the workspace source (the same WorkspaceSessions create_session has), before the tool is served. nil (never set) keeps every workspace session refused.
func (c *ArchiveConfig) SetWorkspaces(w WorkspaceSessions) {
	if c != nil {
		c.ws = w
	}
}

// SetBindings installs the project bindings (the same Bindings create_session has), before the tool is served. nil keeps the sessions of a bound root refused.
func (c *ArchiveConfig) SetBindings(b Bindings) {
	if c != nil {
		c.bind = b
	}
}

// archiveAdmission is the admission of one call: Recheck asks it again, from the records of that moment.
type archiveAdmission struct {
	recheck func(ctx context.Context) error
}

// workspaceRoot says whether dir is a session directory of a workspace and, if so, which root it belongs to. ok false: not a workspace path (the ordinary Authorize applies, and answers "no
// root" for a directory under none).
func (c *ArchiveConfig) workspaceRoot(dir string) (string, bool) {
	if c.ws == nil {
		return "", false
	}
	return c.ws.RootOf(dir)
}

// admitWorkspaceRoot admits the root of a workspace for the archive mode, from the configuration and the records of this moment.
func (c *ArchiveConfig) admitWorkspaceRoot(ctx context.Context, tool, rootPath string) (int, error) {
	idx := -1
	var root *lifecycle.Root
	for i := range c.cfg.Roots {
		if c.cfg.Roots[i].Path == rootPath && c.cfg.Roots[i].Template != "" {
			root, idx = &c.cfg.Roots[i], i
		}
	}
	if root == nil && c.bind != nil {
		br, found, reason := c.bind.Bound(ctx, rootPath)
		switch {
		case found && reason != "":
			return -1, execution.Fail("FORBIDDEN", "the project of this root is not admitted for a workspace: "+reason)
		case found && br.Bound && br.Path == rootPath && br.Template != "":
			root = &br
		}
	}
	if root == nil {
		return -1, execution.Fail("FORBIDDEN", "the session's workspace root is not a configured lifecycle root")
	}
	if !root.Allows(lifecycle.ModeArchive) {
		return idx, execution.Fail("FORBIDDEN", "the session is not authorized for "+tool+" (the root does not allow archive)")
	}
	if !root.Bound { // a root bound to a cloned project was admitted by the binding layer just above; CheckRoot is the configured roots'
		if err := c.auth.CheckRoot(ctx, root.Path); err != nil {
			return idx, archiveAuthRefusal(tool, err)
		}
	}
	return idx, nil
}

// admitArchive admits the session's directory for the archive mode: a workspace path through its root (above), any other path through Authorize as before. The returned admission re-checks
// at the moment of the write.
func (c *ArchiveConfig) admitArchive(ctx context.Context, tool, dir string, ev *archiveEvidence) (*archiveAdmission, error) {
	if rootPath, ok := c.workspaceRoot(dir); ok {
		idx, err := c.admitWorkspaceRoot(ctx, tool, rootPath)
		ev.rootIdx = idx
		if err != nil {
			return nil, err
		}
		return &archiveAdmission{recheck: func(ctx context.Context) error {
			again, ok := c.workspaceRoot(dir)
			if !ok || again != rootPath {
				return execution.Fail("SESSION_BUSY", "the session's workspace changed during the call; nothing changed")
			}
			_, err := c.admitWorkspaceRoot(ctx, tool, rootPath)
			return err
		}}, nil
	}
	grant, err := c.auth.Authorize(ctx, dir, lifecycle.ModeArchive)
	if err != nil {
		ev.rootIdx = c.rootIndex(dir)
		return nil, archiveAuthRefusal(tool, err)
	}
	ev.rootIdx = c.rootIndex(grant.Root)
	return &archiveAdmission{recheck: func(ctx context.Context) error {
		if err := grant.Recheck(ctx); err != nil {
			return archiveAuthRefusal(tool, err)
		}
		return nil
	}}, nil
}
