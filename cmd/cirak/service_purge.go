package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nevzatcirak/cirak/internal/config"
)

// ADR-029 S3 `uninstall --purge` containment (review #652 P2-1). Nothing here
// removes a path merely because the effective config names it: the config and
// token must look like files `cirak init` wrote, the overlay and lock
// directories must be the ones `init` creates under the user's XDG state/config
// root, and the lock directory is left alone while it holds lock files
// (ADR-010: a lock file is never unlinked).

type purgeTarget struct {
	path      string
	kind      string // unit, config, token, overlay or lock
	dir       bool   // remove an (empty) directory with os.Remove
	recursive bool   // the Cirak overlay: os.RemoveAll after the containment check
}

func (s *service) xdgBase(configDir bool) string {
	base := s.d.getenv("XDG_CONFIG_HOME")
	if !configDir {
		base = s.d.getenv("XDG_STATE_HOME")
	}
	if base != "" {
		return base
	}
	h, err := s.d.home()
	if err != nil || h == "" {
		return ""
	}
	if configDir {
		return filepath.Join(h, ".config")
	}
	return filepath.Join(h, ".local", "state")
}

// purgeSafePath refuses the filesystem root, the home directory itself, any
// ancestor of home, and any path with a symlink component.
func (s *service) purgeSafePath(p string) bool {
	if p == "" {
		return false
	}
	clean := filepath.Clean(p)
	if clean == string(filepath.Separator) {
		return false
	}
	real, err := filepath.EvalSymlinks(clean)
	if err != nil || real != clean {
		return false
	}
	info, err := os.Lstat(clean)
	if err != nil || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	h, err := s.d.home()
	if err != nil || h == "" {
		return false
	}
	home := filepath.Clean(h)
	if clean == home {
		return false
	}
	if rel, err := filepath.Rel(clean, home); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false // clean is an ancestor of home (or home itself)
	}
	return true
}

// cirakConfigShape recognises the JSON `cirak init` writes (strict parser, the
// keys every init config has) and requires the private mode init uses.
func cirakConfigShape(p string) bool {
	info, err := os.Lstat(p)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return false
	}
	data, err := os.ReadFile(p)
	if err != nil || len(data) > 1<<20 {
		return false
	}
	f, err := config.Parse(data)
	if err != nil {
		return false
	}
	return f.Has("harness.opencode.url") && f.Has("acl.roots")
}

// cirakTokenShape recognises the 0600 token file init writes: one base64url
// token with an optional trailing newline.
func cirakTokenShape(p string) bool {
	info, err := os.Lstat(p)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return false
	}
	data, err := os.ReadFile(p)
	if err != nil || len(data) > 4096 {
		return false
	}
	token := strings.TrimSuffix(string(data), "\n")
	if token == "" || strings.ContainsAny(token, "\r\n \t") || len(token) < 32 || len(token) > 512 {
		return false
	}
	for _, r := range token {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// safePurgeDir requires the exact basename init uses and a location below one
// of the user's XDG roots, never the root itself.
func (s *service) safePurgeDir(p, name string, bases ...string) bool {
	if !s.purgeSafePath(p) {
		return false
	}
	info, err := os.Lstat(p)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	clean := filepath.Clean(p)
	if filepath.Base(clean) != name || filepath.Base(filepath.Dir(clean)) != "cirak" {
		return false
	}
	for _, base := range bases {
		if base == "" {
			continue
		}
		rel, err := filepath.Rel(filepath.Clean(base), clean)
		if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// purgeTargets is the containment decision, made before anything is listed or
// removed; every refused configured path is named with its reason.
func (s *service) purgeTargets() (targets []purgeTarget, notes []string) {
	note := func(p, why string) {
		if p == "" {
			return
		}
		if _, err := os.Lstat(p); err != nil {
			return
		}
		notes = append(notes, "left in place: "+p+" ("+why+")")
	}
	if p := s.cfg.Path; p != "" {
		switch {
		case !s.purgeSafePath(p):
			note(p, "unsafe path (root, home, an ancestor of home, or a symlink)")
		case !cirakConfigShape(p):
			note(p, "not a recognisable cirak config")
		default:
			targets = append(targets, purgeTarget{path: p, kind: "config"})
		}
	}
	if p := s.cfg.TokenFile; p != "" {
		switch {
		case !s.purgeSafePath(p):
			note(p, "unsafe path (root, home, an ancestor of home, or a symlink)")
		case !cirakTokenShape(p):
			note(p, "not a recognisable cirak token file")
		default:
			targets = append(targets, purgeTarget{path: p, kind: "token"})
		}
	}
	if p := s.cfg.OverlayDir; p != "" {
		if !s.safePurgeDir(p, "overlay", s.xdgBase(true), s.xdgBase(false)) {
			note(p, "not the cirak overlay under the XDG state/config root")
		} else {
			targets = append(targets, purgeTarget{path: p, kind: "overlay", dir: true, recursive: true})
		}
	}
	if p := s.cfg.LockDir; p != "" {
		if !s.safePurgeDir(p, "writer-locks", s.xdgBase(false)) {
			note(p, "not the cirak writer-locks directory under the XDG state root")
			return targets, notes
		}
		entries, err := os.ReadDir(p)
		switch {
		case err != nil:
			notes = append(notes, "left in place: "+p+" (the lock directory cannot be read)")
		case len(entries) != 0:
			notes = append(notes, "left in place: "+p+" (writer lock files are never unlinked; ADR-010)")
		default:
			targets = append(targets, purgeTarget{path: p, kind: "lock", dir: true})
		}
	}
	return targets, notes
}

// stillSafe re-runs the containment and shape checks immediately before a
// removal: the typed-yes prompt can take a long time and a same-user process
// may swap a checked path in the meantime (#656 P3-8).
func (s *service) stillSafe(t purgeTarget) bool {
	switch t.kind {
	case "unit":
		data, err := os.ReadFile(t.path)
		return err == nil && hasServiceMarker(data)
	case "config":
		return s.purgeSafePath(t.path) && cirakConfigShape(t.path)
	case "token":
		return s.purgeSafePath(t.path) && cirakTokenShape(t.path)
	case "overlay":
		return s.safePurgeDir(t.path, "overlay", s.xdgBase(true), s.xdgBase(false))
	case "lock":
		if !s.safePurgeDir(t.path, "writer-locks", s.xdgBase(false)) {
			return false
		}
		entries, err := os.ReadDir(t.path)
		return err == nil && len(entries) == 0
	}
	return false
}

func removePurgeTarget(t purgeTarget) error {
	var err error
	switch {
	case t.recursive:
		err = os.RemoveAll(t.path)
	case t.dir:
		err = os.Remove(t.path)
	default:
		err = os.Remove(t.path)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", t.path, err)
	}
	return nil
}
