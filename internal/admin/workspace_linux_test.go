//go:build linux

package admin

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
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
	// the server is built with its bounds and its clearer before it serves (a field written while Serve runs is a race)
	path := filepath.Join(privateDir(t), "admin.sock")
	ln, err := Listen(path, os.Geteuid())
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{Runs: &stubReleaser{}, UID: os.Geteuid(), Logger: slog.New(slog.NewJSONHandler(&syncBuffer{}, nil)), ReadTimeout: time.Second,
		HandleTimeout: 150 * time.Millisecond, Workspaces: slowClearer{d: 400 * time.Millisecond}}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	t.Cleanup(func() {
		srv.Close()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	resp, err := Call(context.Background(), path, Request{Op: OpWorkspaceCacheClear, WorkspaceID: wsOK, Ticket: "T-2"})
	if err != nil {
		t.Fatalf("the clear over the socket: %v", err)
	}
	if resp.Outcome != "cleared" {
		t.Fatalf("answer %+v", resp)
	}
}
