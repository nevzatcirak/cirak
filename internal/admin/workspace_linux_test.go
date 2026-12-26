//go:build linux

package admin

import (
	"context"
	"os"
	"testing"
	"time"
)

type slowClearer struct{ d time.Duration }

func (s slowClearer) ClearCache(ctx context.Context, _ string) error {
	select {
	case <-time.After(s.d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// WS-CLEAN-2: a clear can take longer than a guard release (the provider's cleaner has up to WorkspaceClearTimeout). Over the real socket its connection has that bound, not the
// server's HandleTimeout: a clear that outlasts HandleTimeout is still answered.
func TestAClearOverTheSocketHasItsOwnBoundNotTheReleasesOne(t *testing.T) {
	h := start(t, os.Geteuid(), &stubReleaser{})
	h.srv.HandleTimeout = 150 * time.Millisecond
	h.srv.Workspaces = slowClearer{d: 400 * time.Millisecond}
	resp, err := Call(context.Background(), h.socket, Request{Op: OpWorkspaceCacheClear, WorkspaceID: wsOK, Ticket: "T-2"})
	if err != nil {
		t.Fatalf("the clear over the socket: %v", err)
	}
	if resp.Outcome != "cleared" {
		t.Fatalf("answer %+v", resp)
	}
}
