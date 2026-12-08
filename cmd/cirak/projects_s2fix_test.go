package main

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// R970-FIX-1: the production wiring of the detached clone. The start removes a private git home a killed Bridge left; the server gets the audit line of a
// clone's end; closing the wiring stops a running clone and records it before the registry closes.
func TestProjectsWiringCleansStaleHomesAuditsTheEndAndStopsTheCloneOnClose(t *testing.T) {
	f := newOnboardFixture(t, true)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	stale := filepath.Join(f.reg, "git-home-stale")
	if err := os.Mkdir(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	w, err := openProjects(fn(f.env), false, false)
	if err != nil || w == nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := os.Lstat(stale); !os.IsNotExist(err) {
		t.Errorf("the stale private home stayed: %v", err)
	}
	serverWith(t, w, false)
	if _, err := w.onboard.Onboard(context.Background(), projects.OnboardInput{Name: "shyntr", Remote: "shyntr/shyntr", IdempotencyKey: "key-wiring-0001"}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { w.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("closing the wiring did not stop the clone")
	}
	if e, _ := w.reg.Get("shyntr"); e.State != projects.StateCloneFailed {
		t.Errorf("state after Close: %q", e.State)
	}
	if got := logs.String(); !strings.Contains(got, "event=project_onboard_result") || !strings.Contains(got, "reason=clone_lost") {
		t.Errorf("no audit line of the clone's end:\n%s", got)
	}
}
