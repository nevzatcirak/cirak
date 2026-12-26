package main

import (
	"context"
	"errors"
	"strings"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/overlay"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// workspaceSessions is wslife.Sessions (ADR-038 6.2, WS-DELETE, ADR-038 A13): the Claude sessions of one workspace as ADR-022 sees them. A workspace's sessions are those the Harness
// lists with a directory inside `<state_dir>/<id>/work`; nothing else is touched. Archiving is the overlay's label (the same ArchiveStore the archive tools write), never a deletion.
// An unreadable listing is an error, never "no sessions": a removal must not go on because nothing could be seen.
type workspaceSessions struct {
	state     string
	list      func(context.Context) ([]claudecode.Session, error)
	store     sessionOverlay
	principal string
}

// sessionOverlay is the part of the overlay store the removal uses.
type sessionOverlay interface {
	Archive(ctx context.Context, id, principal string) (overlay.Entry, bool, error)
	Unarchive(ctx context.Context, id string) (bool, error)
	Archived(ctx context.Context, id string) (bool, error)
}

var errSessionsUnknown = errors.New("workspace sessions cannot be read")

func (s workspaceSessions) mine(ctx context.Context, id workspace.ID) ([]string, error) {
	if s.list == nil || s.store == nil {
		return nil, errSessionsUnknown
	}
	all, err := s.list(ctx)
	if err != nil {
		return nil, errSessionsUnknown
	}
	dir := s.state + "/" + string(id) + "/work"
	var out []string
	for _, x := range all {
		if x.Root == dir || strings.HasPrefix(x.Root, dir+"/") {
			out = append(out, x.ID)
		}
	}
	return out, nil
}

// ArchiveAll labels every session of the workspace archived; it returns how many it changed.
func (s workspaceSessions) ArchiveAll(ctx context.Context, id workspace.ID) (int, error) {
	ids, err := s.mine(ctx, id)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, sid := range ids {
		_, changed, err := s.store.Archive(ctx, sid, s.principal)
		if err != nil {
			return n, errSessionsUnknown
		}
		if changed {
			n++
		}
	}
	return n, nil
}

// UnarchiveAll takes the label off every session of the workspace.
func (s workspaceSessions) UnarchiveAll(ctx context.Context, id workspace.ID) error {
	ids, err := s.mine(ctx, id)
	if err != nil {
		return err
	}
	for _, sid := range ids {
		if _, err := s.store.Unarchive(ctx, sid); err != nil {
			return errSessionsUnknown
		}
	}
	return nil
}

// NotArchived counts the sessions of the workspace that are not archived.
func (s workspaceSessions) NotArchived(ctx context.Context, id workspace.ID) (int, error) {
	ids, err := s.mine(ctx, id)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, sid := range ids {
		a, err := s.store.Archived(ctx, sid)
		if err != nil {
			return 0, errSessionsUnknown
		}
		if !a {
			n++
		}
	}
	return n, nil
}
