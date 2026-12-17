package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/mcp"
)

// ADR-036 S3: the Bridge runs the auto-archive pass only when auto_archive_idle_days is set, only in the process that holds
// the overlay's write role, never on a read-only ingress; the timer stops with the wiring.

func autoArchiveEnv(t *testing.T, overlayDir, extra string) func(string) string {
	t.Helper()
	work := realDir(t)
	root := filepath.Join(work, "root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(work, "lifecycle.json")
	body := `{"roots":[{"path":"` + root + `","modes":["archive"]}]` + extra + `}`
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return func(k string) string {
		switch k {
		case "CIRAK_LIFECYCLE_CONFIG":
			return cfgPath
		case "CIRAK_OVERLAY_DIR":
			return overlayDir
		}
		return ""
	}
}

// countPasses replaces the pass with a counter for the test's lifetime and makes the timer fast.
func countPasses(t *testing.T) *atomic.Int64 {
	t.Helper()
	var n atomic.Int64
	oldPass, oldEvery, oldFirst := autoArchivePass, autoArchiveEvery, autoArchiveFirst
	autoArchivePass = func(*mcp.Server, context.Context, time.Time) { n.Add(1) }
	autoArchiveEvery, autoArchiveFirst = 5*time.Millisecond, time.Millisecond
	t.Cleanup(func() { autoArchivePass, autoArchiveEvery, autoArchiveFirst = oldPass, oldEvery, oldFirst })
	return &n
}

func waitPasses(t *testing.T, n *atomic.Int64, atLeast int64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for n.Load() < atLeast {
		if time.Now().After(deadline) {
			t.Fatalf("%d passes, want at least %d", n.Load(), atLeast)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestLifecycleAutoArchiveRunsOnlyWhenConfigured(t *testing.T) {
	n := countPasses(t)
	w, err := openLifecycle(autoArchiveEnv(t, newOverlayDir(t), ""), os.Geteuid(), false)
	if err != nil || w == nil {
		t.Fatalf("archive mode: %v %v", w, err)
	}
	t.Cleanup(w.Close)
	runs := execution.New(nil)
	t.Cleanup(runs.Close)
	w.apply(&mcp.Server{}, runs)
	time.Sleep(50 * time.Millisecond)
	if n.Load() != 0 || w.autoStop != nil {
		t.Fatalf("an unconfigured auto-archive ran %d passes", n.Load())
	}
	if strings.Contains(w.summary(false), "auto_archive") {
		t.Fatalf("summary: %q", w.summary(false))
	}
}

func TestLifecycleAutoArchiveRunsAndStopsWithTheWiring(t *testing.T) {
	n := countPasses(t)
	w, err := openLifecycle(autoArchiveEnv(t, newOverlayDir(t), `,"auto_archive_idle_days":14`), os.Geteuid(), false)
	if err != nil || w == nil {
		t.Fatalf("auto-archive: %v %v", w, err)
	}
	runs := execution.New(nil)
	t.Cleanup(runs.Close)
	w.apply(&mcp.Server{}, runs)
	waitPasses(t, n, 3)
	if s := w.summary(false); !strings.Contains(s, "auto_archive_idle_days=14") || strings.Contains(s, "delete") {
		t.Fatalf("summary: %q", s)
	}
	w.Close()
	stopped := n.Load()
	time.Sleep(50 * time.Millisecond)
	if n.Load() != stopped {
		t.Fatalf("the timer ran after Close: %d -> %d", stopped, n.Load())
	}
}

func TestLifecycleAutoArchiveNeverRunsOnAReadOnlyIngress(t *testing.T) {
	n := countPasses(t)
	w, err := openLifecycle(autoArchiveEnv(t, newOverlayDir(t), `,"auto_archive_idle_days":14`), os.Geteuid(), true)
	if err != nil || w == nil {
		t.Fatalf("read-only: %v %v", w, err)
	}
	t.Cleanup(w.Close)
	runs := execution.New(nil)
	t.Cleanup(runs.Close)
	w.apply(&mcp.Server{}, runs)
	time.Sleep(50 * time.Millisecond)
	if n.Load() != 0 || w.autoStop != nil {
		t.Fatalf("a read-only ingress ran %d passes", n.Load())
	}
}

func TestLifecycleAutoArchiveNeedsTheOverlay(t *testing.T) {
	if _, err := openLifecycle(autoArchiveEnv(t, "", `,"auto_archive_idle_days":14`), os.Geteuid(), false); err == nil || !strings.Contains(err.Error(), "CIRAK_OVERLAY_DIR") {
		t.Fatalf("auto-archive without the overlay: %v", err)
	}
}
