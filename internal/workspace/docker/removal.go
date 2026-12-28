package docker

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// FIX-2063 (ADR-038 A14 section 7c, review #2065 P2): from before the export until the end of a removal the workspace is MARKED as being removed, in the provider, so that its own Start (which
// the ensurer and the manager both call) and Create refuse it with workspace_busy; a container started between the export and the delete is found by its StartedAt and nothing is deleted.
// The mark is in memory (a Bridge that stops has no removal running) and has a file `removing` in the workspace's state directory, so that the next start of the Bridge finds an unfinished
// removal, gives the workspace back (the file is removed, nothing is deleted) and says so (RemovalNote). A removal that had already recorded the workspace dormant leaves it dormant.

const removingFile = "removing"

type removalState struct {
	mu        sync.Mutex
	marks     map[workspace.ID]time.Time // the removals that are running, with the time each began
	starts    map[workspace.ID]int       // the starts that are inside the provider's Start, per workspace
	givenBack map[workspace.ID]bool      // removals an earlier Bridge left unfinished, given back at this start
	archives  map[workspace.ID]bool      // FIX-2270: the archives of one agent that are running: the workspace stays stopped until each ends
}

func busyRemoving() error { return refuse(workspace.ReasonBusy) }

// enterStart is the door of Provider.Start: a workspace being removed is refused, any other counts as a start in progress until leave.
func (p *Provider) enterStart(id workspace.ID) (leave func(), err error) {
	p.rm.mu.Lock()
	defer p.rm.mu.Unlock()
	if _, on := p.rm.marks[id]; on {
		return nil, busyRemoving()
	}
	if false && p.rm.archives[id] { // RED stub
		return nil, refuse(workspace.ReasonAgentArchiving) // FIX-2270: an agent of the workspace is being archived, which needs it stopped
	}
	if p.rm.starts == nil {
		p.rm.starts = map[workspace.ID]int{}
	}
	p.rm.starts[id]++
	return func() {
		p.rm.mu.Lock()
		defer p.rm.mu.Unlock()
		if p.rm.starts[id]--; p.rm.starts[id] <= 0 {
			delete(p.rm.starts, id)
		}
	}, nil
}

// Removing says whether a removal of the workspace is running now.
func (p *Provider) Removing(id workspace.ID) bool {
	p.rm.mu.Lock()
	defer p.rm.mu.Unlock()
	_, on := p.rm.marks[id]
	return on
}

// BeginRemoval marks the workspace as being removed and waits for the starts that were already inside Start to end (the caller then stops the workspace under its lock, which also
// ends whatever such a start made). It returns the function that takes the mark away; the removal's caller runs it when the removal ends, whatever it ends with.
func (p *Provider) BeginRemoval(ctx context.Context, id workspace.ID) (func(), error) {
	if !workspace.ValidID(string(id)) {
		return nil, &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec}
	}
	p.rm.mu.Lock()
	if _, on := p.rm.marks[id]; on {
		p.rm.mu.Unlock()
		return nil, busyRemoving()
	}
	if p.rm.marks == nil {
		p.rm.marks = map[workspace.ID]time.Time{}
	}
	p.rm.marks[id] = time.Now()
	delete(p.rm.givenBack, id)
	p.rm.mu.Unlock()
	end := func() {
		p.rm.mu.Lock()
		delete(p.rm.marks, id)
		p.rm.mu.Unlock()
		_ = p.cfg.FS.RemoveAll(p.removingPath(id)) // best effort: after a delete the directory is gone with it
	}
	if err := p.writeRemoving(id); err != nil {
		end()
		return nil, err
	}
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	for {
		p.rm.mu.Lock()
		n := p.rm.starts[id]
		p.rm.mu.Unlock()
		if n == 0 {
			return end, nil
		}
		select {
		case <-ctx.Done():
			end()
			return nil, busyRemoving()
		case <-t.C:
		}
	}
}

func (p *Provider) removingPath(id workspace.ID) string {
	return filepath.Join(p.cfg.StateDir, string(id), removingFile)
}

// writeRemoving leaves the file that tells the next Bridge a removal was running. A workspace whose directory is not there (nothing was made) has no file: there is nothing to give back.
func (p *Provider) writeRemoving(id workspace.ID) error {
	dir := filepath.Join(p.cfg.StateDir, string(id))
	i, err := p.cfg.FS.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
	case i.Mode&fs.ModeSymlink != 0 || !i.Mode.IsDir() || i.UID != p.cfg.BridgeUID:
		return refuseOwnership()
	}
	if err := p.cfg.FS.CreateFile(p.removingPath(id), 0o600); err != nil && !errors.Is(err, fs.ErrExist) {
		return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
	}
	return nil
}

// RecoverRemovals is run once at the start of the Bridge, before anything starts a workspace: a workspace that has the file `removing` had a removal that did not end (the Bridge stopped
// in it). It is given back: the file is removed and nothing else is touched, so the workspace is what the last finished step left (stopped, or dormant with its export). One line per
// workspace says so, and the workspace's page says it too (RemovalNote). It returns the workspaces it gave back.
func (p *Provider) RecoverRemovals(ctx context.Context, ids []workspace.ID) []workspace.ID {
	var back []workspace.ID
	for _, id := range ids {
		if !workspace.ValidID(string(id)) {
			continue
		}
		i, err := p.cfg.FS.Lstat(p.removingPath(id))
		if err != nil || !i.Mode.IsRegular() {
			continue
		}
		if err := p.cfg.FS.RemoveAll(p.removingPath(id)); err != nil {
			continue // it stays, and the next start tries again; the workspace is not marked (a removal is only marked while it runs)
		}
		p.rm.mu.Lock()
		if p.rm.givenBack == nil {
			p.rm.givenBack = map[workspace.ID]bool{}
		}
		p.rm.givenBack[id] = true
		p.rm.mu.Unlock()
		slog.Info("workspace removal given back", "event", "workspace_removal_given_back", "workspace", string(id), "outcome", "given_back", "reason", "bridge_restarted")
		back = append(back, id)
	}
	return back
}

// RemovalNote is the sentence the workspace's page shows about a removal: one that is running, or one an earlier Bridge left and this one gave back. "" otherwise.
func (p *Provider) RemovalNote(id workspace.ID) string {
	p.rm.mu.Lock()
	defer p.rm.mu.Unlock()
	if _, on := p.rm.marks[id]; on {
		return "This workspace is being removed now: its work tree is exported first. It cannot be started until that ends."
	}
	if p.rm.givenBack[id] {
		return "An earlier removal of this workspace did not finish (the Bridge stopped in it). It was given back: nothing was deleted, and the workspace is as the last finished step left it. You may remove it again."
	}
	return ""
}

// startedSince says whether any container of the workspace was started after the removal began. It reads the daemon's own StartedAt, never the Bridge's record.
func (p *Provider) startedSince(ctx context.Context, id workspace.ID, names []string) (bool, error) {
	p.rm.mu.Lock()
	t0, on := p.rm.marks[id]
	p.rm.mu.Unlock()
	if !on {
		return false, nil
	}
	for _, n := range names {
		c, err := p.eng.InspectContainer(ctx, n)
		switch {
		case err != nil && status(err) == http.StatusNotFound:
			continue
		case err != nil:
			return false, fail(err)
		}
		s := strings.TrimSpace(c.State.StartedAt)
		if s == "" {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return true, nil // a time that cannot be read is not proof that nothing started: nothing is deleted
		}
		if at.After(t0) {
			return true, nil
		}
	}
	return false, nil
}
