package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ADR-036 S1: the delete mode registers delete_session only with the overlay's write role, never under read-only, and records
// delete_enabled_at once at startup.

func deleteEnv(t *testing.T, overlayDir string) func(string) string {
	t.Helper()
	work := realDir(t)
	root := filepath.Join(work, "root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(work, "lifecycle.json")
	body := `{"roots":[{"path":"` + root + `","modes":["archive","delete"]}]}`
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

func TestLifecycleDeleteModeRegistersDeleteSession(t *testing.T) {
	dir := newOverlayDir(t)
	w, err := openLifecycle(deleteEnv(t, dir), os.Geteuid(), false)
	if err != nil || w == nil {
		t.Fatalf("delete mode: %v %v", w, err)
	}
	t.Cleanup(w.Close)
	sameTools(t, listTools(t, w, false), lifecycleTool("list_catalog", "create_session", "archive_session", "unarchive_session", "close_session", "delete_session"), "delete mode")
	data, err := os.ReadFile(filepath.Join(dir, "deleted.json"))
	if err != nil || !strings.Contains(string(data), `"enabled":{"`) {
		t.Fatalf("delete_enabled_at not recorded at startup: %s %v", data, err)
	}
	if s := w.summary(false); !strings.Contains(s, "delete_session") || strings.Contains(s, "refuses") {
		t.Fatalf("summary: %q", s)
	}
}

func TestLifecycleDeleteModeReadOnlyHasNoDeleteSession(t *testing.T) {
	w, err := openLifecycle(deleteEnv(t, newOverlayDir(t)), os.Geteuid(), true)
	if err != nil || w == nil {
		t.Fatalf("read-only: %v %v", w, err)
	}
	t.Cleanup(w.Close)
	if w.remove != nil {
		t.Fatal("read-only built delete_session")
	}
	sameTools(t, listTools(t, w, true), lifecycleTool("list_catalog"), "read-only")
}

func TestLifecycleDeleteModeNeedsTheOverlay(t *testing.T) {
	if _, err := openLifecycle(deleteEnv(t, ""), os.Geteuid(), false); err == nil || !strings.Contains(err.Error(), "CIRAK_OVERLAY_DIR") {
		t.Fatalf("delete mode without the overlay: %v", err)
	}
}

func TestLifecycleUnusableDeletedJSONRefusesDeleteAndSaysSo(t *testing.T) {
	dir := newOverlayDir(t)
	if err := os.WriteFile(filepath.Join(dir, "deleted.json"), []byte(`{"version":9}`), 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := openLifecycle(deleteEnv(t, dir), os.Geteuid(), false)
	if err != nil || w == nil {
		t.Fatalf("an unusable deleted.json must not stop the archive tools: %v", err)
	}
	t.Cleanup(w.Close)
	if s := w.summary(false); !strings.Contains(s, "delete_session refuses every call") {
		t.Fatalf("summary does not say delete is refused: %q", s)
	}
}
