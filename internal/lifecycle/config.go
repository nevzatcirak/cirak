// Package lifecycle holds the operator-configured lifecycle root allowlist of
// ADR-022 (section 3.1). Slice S1 is the parser and the startup validation only:
// no tool, no native call, and nothing here is wired into startup yet.
//
// The configuration is a trust statement by the operator: because opening a
// directory in OpenCode executes its plugins, a root asserts that everything an
// instance will load under it is trusted. It is therefore read once, from a file
// the service user owns with mode 0600, and every refusal is fail closed.
package lifecycle

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// EnvConfig names the environment variable holding the config file path.
const EnvConfig = "CIRAK_LIFECYCLE_CONFIG"

// Modes a root may grant (ADR-022 3.1).
const (
	ModeCreate  = "create"
	ModeArchive = "archive"
	// ModeOnboard (ADR-033 section 6, slice S2): the projects service may run ONE git clone directly under the root, and nothing else. It authorizes no
	// session directory (the Authorizer refuses it) and no other mutation.
	ModeOnboard = "onboard"
	// ModePublish (ADR-022 A3, PUB-1): the Bridge may publish the branch of an agent of a project cloned under this root to the project's own GitHub repository. It authorizes no session directory and
	// no other mutation; with publish.enabled it is the operator's second word (the first is the key, the third the token file).
	ModePublish = "publish"
	// ModeDelete (ADR-036 S1, D65): a session whose canonical directory passes Authorize(dir, ModeDelete) may be permanently deleted
	// natively by delete_session, behind every guard of ADR-036 section 4. It is separate from archive: archive never implies delete.
	ModeDelete = "delete"
)

// Defaults (ADR-022 section 8, accepted as proposed by D16 Q3).
const (
	DefaultCreatePerHour  = 10
	DefaultArchivePerHour = 10
	DefaultMaxSessions    = 20
	// BoundRootMaxDepth is the subdirectory depth of the root of a workspace bound to a cloned project (ADR-022 A1 WP1): a project is one repository, so a session may start in it or
	// two levels below it.
	BoundRootMaxDepth      = 2
	DefaultMaxTotalSession = 50
	// ADR-036 guards 5 and 8 (D65 Q1, Q5): the archive-first window and the hourly cap in SESSIONS removed.
	DefaultDeletePerHour          = 20
	MaxDeletePerHour              = 200
	DefaultDeleteMinArchivedHours = 24
	MaxDeleteMinArchivedHours     = 720
)

// maxConfigBytes bounds the file read; a lifecycle config is a handful of roots.
const maxConfigBytes = 64 << 10

// maxRoots bounds the number of configured roots.
const maxRoots = 64

// Refusal reasons: a closed set, so callers and tests can tell refusals apart.
const (
	ReasonConfigPath      = "config_path"     // not an absolute, clean path
	ReasonConfigMissing   = "config_missing"  // the file cannot be inspected or opened
	ReasonConfigType      = "config_type"     // not a regular file (symlink, directory, ...)
	ReasonConfigOwner     = "config_owner"    // not owned by the service user
	ReasonConfigMode      = "config_mode"     // mode is not exactly 0600
	ReasonConfigSize      = "config_size"     // larger than the bound
	ReasonConfigChanged   = "config_changed"  // the opened file is not the inspected one
	ReasonSyntax          = "syntax"          // not exactly one JSON object of the known shape
	ReasonNoRootPath      = "root_path_empty" // a root without a path
	ReasonRootNotAbsolute = "root_not_absolute"
	ReasonRootNotCanon    = "root_not_canonical" // not clean, or a symlink alias exists in the path
	ReasonRootIsSlash     = "root_is_slash"
	ReasonRootMissing     = "root_missing"
	ReasonRootNotDir      = "root_not_directory"
	ReasonRootOwner       = "root_owner" // owned by neither the service user nor root
	ReasonRootOverlap     = "root_overlap"
	ReasonModes           = "modes" // empty, unknown or duplicate mode
	ReasonLimit           = "limit" // a cap that is not a positive integer
	ReasonTooManyRoots    = "too_many_roots"
)

// Error is a startup refusal. Reason is one of the Reason constants.
type Error struct {
	Reason string
	Path   string
	Detail string
}

func (e *Error) Error() string {
	s := "lifecycle config refused: " + e.Reason
	if e.Path != "" {
		s += " (" + e.Path + ")"
	}
	if e.Detail != "" {
		s += ": " + e.Detail
	}
	return s
}

func refuse(reason, path, detail string) error {
	return &Error{Reason: reason, Path: path, Detail: detail}
}

// Root is one validated lifecycle root.
type Root struct {
	Path        string
	Modes       []string
	MaxSessions int
	// MaxDepth is how far below the root creation is allowed; absent means 0
	// (only the root directory itself).
	MaxDepth int
	// ExistingTools is the per-root operator flag for ADR-022 O2 (D16 Q7). It is
	// parsed and recorded only: it grants nothing until the ADR-012 amendment
	// (slice S9) is accepted and implemented.
	ExistingTools bool
	// Template is ADR-038 section 6.6's `template`: the name of a workspace template of workspace.templates_file. Empty is a host root. Only the
	// name's shape is checked here; that the provider is not host and that the template exists is the cross-check of internal/workspace.
	Template string
	// Bound is true only for the root of a workspace that is bound to a cloned project (ADR-022 A1 WP1): it is made by the binding layer at call time, never read from the
	// configuration file, and it is not one of Config.Roots. Its path is <projects.clone_root>/<project>.
	Bound bool
}

// OpenCodeUsed says whether OpenCode is used at the directory path (the root itself or below it) (OC-CREATE, #3166; OC-CREATE-2, #3219): false for a configured root with a template, which runs Claude
// Code in a workspace (a session of OpenCode there is refused), and for a path whose most specific configured root does not hold the create mode (the projects root: onboard and publish only, a folder
// OpenCode's own user may not enter): no OpenCode session is made there, so none is counted for another root. Every other path, a host root or one that is no configured root, is a place OpenCode may be
// used: the answer is never "no" by guessing. Its callers are the count of create_session (internal/mcp/create.go) and discovery and the catalog (Server.OpenCodeRoot): none of them asks OpenCode about
// such a root any more, and none reports it as the reason a listing is partial.
func (c *Config) OpenCodeUsed(path string) bool {
	if c == nil {
		return true
	}
	var best *Root
	for i := range c.Roots {
		r := &c.Roots[i]
		if path != r.Path && !strings.HasPrefix(path, r.Path+string(filepath.Separator)) { // neither the root nor a directory below it
			continue
		}
		if r.Template != "" {
			return false
		}
		if best == nil || len(r.Path) > len(best.Path) {
			best = r
		}
	}
	return best == nil || best.Allows(ModeCreate)
}

// Allows reports whether the root grants mode.
func (r Root) Allows(mode string) bool {
	for _, m := range r.Modes {
		if m == mode {
			return true
		}
	}
	return false
}

// Config is the validated lifecycle configuration.
type Config struct {
	Roots            []Root
	CreatePerHour    int
	ArchivePerHour   int
	MaxTotalSessions int
	// DeletePerHour counts sessions removed (the tree size), not calls (ADR-036 guard 8).
	DeletePerHour int
	// DeleteMinArchivedHours is the archive-first window (guard 5). 0 only together with DeleteUnsafeNoArchiveWait.
	DeleteMinArchivedHours    int
	DeleteUnsafeNoArchiveWait bool
	// AutoArchiveIdleDays is ADR-036 S3 (section 7, D65 Q4): the Bridge archives (never deletes) a top-level session
	// idle this many days, through archive_session's own path. 0 is off, the default; the key is opt-in.
	AutoArchiveIdleDays int
	// ADR-038 section 6.6 (W1): the workspace lifecycle keys, parsed and bounded here; W5 and W6 consume them.
	IdleStopMinutes        int   // 10 to 1440, default 60
	DormantAfterDays       int   // 1 to 365; 0 is off (the default)
	DeleteAfterDays        int   // 7 to 365; 0 is off (the default)
	MaxWorkspaces          int   // 1 to 64, default 24 (running plus stopped; D222)
	WorkspaceCreatePerHour int   // 1 to 100, default 5
	WorkspaceStartPerHour  int   // 1 to 100, default 20
	ArtifactMaxBytes       int64 // 1 MiB to 50 GiB, default 2 GiB
}

// MaxAutoArchiveIdleDays bounds auto_archive_idle_days (one year; ADR-036 section 7 names no bound, DESIGN-QUESTION
// of task #1132).
const MaxAutoArchiveIdleDays = 365

// AutoArchiveEnabled reports whether the idle auto-archive timer is configured.
func (c *Config) AutoArchiveEnabled() bool { return c != nil && c.AutoArchiveIdleDays > 0 }

// DeleteEnabled reports whether any root grants the delete mode.
func (c *Config) DeleteEnabled() bool {
	if c == nil {
		return false
	}
	for _, r := range c.Roots {
		if r.Allows(ModeDelete) {
			return true
		}
	}
	return false
}

// Enabled reports whether any lifecycle root is configured. A nil or empty
// configuration registers no lifecycle tool (default off, ADR-022 3.1).
func (c *Config) Enabled() bool { return c != nil && len(c.Roots) > 0 }

// validator carries the service identity and the ownership probe, so tests can
// exercise the owner refusals regardless of the user running them.
type validator struct {
	uid   uint32
	owner func(fs.FileInfo) (uint32, bool)
	// afterLstat is a test seam: it runs between the inspection of the config
	// file and the opening of it, so a test can swap the file there. Nil in
	// production.
	afterLstat func(path string)
}

// FromEnv loads the configuration named by CIRAK_LIFECYCLE_CONFIG. An unset or
// empty variable disables lifecycle and returns (nil, nil). uid is the service
// user (os.Geteuid()).
func FromEnv(getenv func(string) string, uid int) (*Config, error) {
	path := getenv(EnvConfig)
	if path == "" {
		return nil, nil
	}
	return Load(path, uid)
}

// Load reads and validates the config file at path. It never rewrites it.
func Load(path string, uid int) (*Config, error) {
	return validator{uid: uint32(uid), owner: ownerOf}.load(path)
}

// Parse validates raw config bytes (the file checks do not apply).
func Parse(data []byte, uid int) (*Config, error) {
	return validator{uid: uint32(uid), owner: ownerOf}.parse(data)
}

func (v validator) load(path string) (*Config, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, refuse(ReasonConfigPath, path, "CIRAK_LIFECYCLE_CONFIG must be a clean absolute path")
	}
	before, err := os.Lstat(path)
	if err != nil {
		return nil, refuse(ReasonConfigMissing, path, "cannot inspect the file")
	}
	if !before.Mode().IsRegular() {
		return nil, refuse(ReasonConfigType, path, "must be a regular file, not a symlink or directory")
	}
	// P3-2 (review #215): the path itself must be canonical, so a symlink in
	// ANY component, an ancestor directory included, is refused, not only a
	// final-component symlink (that one is the config_type refusal above).
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, refuse(ReasonConfigMissing, path, "cannot resolve the file")
	}
	if resolved != path {
		return nil, refuse(ReasonConfigPath, path, "the path must be canonical: no symlink in any component")
	}
	if err := v.checkFile(path, before); err != nil {
		return nil, err
	}
	if v.afterLstat != nil {
		v.afterLstat(path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, refuse(ReasonConfigMissing, path, "cannot open the file")
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(before, opened) {
		return nil, refuse(ReasonConfigChanged, path, "the opened file is not the inspected file")
	}
	if err := v.checkFile(path, opened); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	if err != nil {
		return nil, refuse(ReasonConfigMissing, path, "cannot read the file")
	}
	if len(data) > maxConfigBytes {
		return nil, refuse(ReasonConfigSize, path, fmt.Sprintf("larger than %d bytes", maxConfigBytes))
	}
	return v.parse(data)
}

func (v validator) checkFile(path string, info fs.FileInfo) error {
	if uid, ok := v.owner(info); !ok || uid != v.uid {
		return refuse(ReasonConfigOwner, path, "must be owned by the service user")
	}
	if info.Mode().Perm() != 0o600 || info.Mode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 {
		return refuse(ReasonConfigMode, path, "mode must be exactly 0600")
	}
	return nil
}

// rawConfig is the on-disk shape. Unknown fields are rejected. Pointers
// distinguish an absent cap (default) from an explicit zero (refused).
type rawConfig struct {
	Roots            []rawRoot `json:"roots"`
	CreatePerHour    *int      `json:"create_per_hour"`
	ArchivePerHour   *int      `json:"archive_per_hour"`
	MaxTotalSessions *int      `json:"max_total_sessions"`
	// ADR-036 S1.
	DeletePerHour             *int  `json:"delete_per_hour"`
	DeleteMinArchivedHours    *int  `json:"delete_min_archived_hours"`
	DeleteUnsafeNoArchiveWait *bool `json:"delete_unsafe_no_archive_wait"`
	// ADR-036 S3.
	AutoArchiveIdleDays *int `json:"auto_archive_idle_days"`
	// ADR-038 W1.
	IdleStopMinutes        *int   `json:"idle_stop_minutes"`
	DormantAfterDays       *int   `json:"dormant_after_days"`
	DeleteAfterDays        *int   `json:"delete_after_days"`
	MaxWorkspaces          *int   `json:"max_workspaces"`
	WorkspaceCreatePerHour *int   `json:"workspace_create_per_hour"`
	WorkspaceStartPerHour  *int   `json:"workspace_start_per_hour"`
	ArtifactMaxBytes       *int64 `json:"artifact_max_bytes"`
}

type rawRoot struct {
	Path          *string  `json:"path"`
	Modes         []string `json:"modes"`
	MaxSessions   *int     `json:"max_sessions"`
	MaxDepth      *int     `json:"max_depth"`
	ExistingTools bool     `json:"existing_tools"`
	Template      *string  `json:"template"`
}

func (v validator) parse(data []byte) (*Config, error) {
	// P3-3 (review #215): exact, unique keys. Go's decoder matches field names
	// case-insensitively and keeps the last of a duplicate key; both would let two
	// readers of the same file disagree, so both are refused.
	if err := checkStrictKeys(data); err != nil {
		return nil, refuse(ReasonSyntax, "", err.Error())
	}
	var raw rawConfig
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return nil, refuse(ReasonSyntax, "", "not a JSON object of the expected shape")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, refuse(ReasonSyntax, "", "trailing data after the JSON object")
	}
	cfg := &Config{
		CreatePerHour:    DefaultCreatePerHour,
		ArchivePerHour:   DefaultArchivePerHour,
		MaxTotalSessions: DefaultMaxTotalSession,
		DeletePerHour:    DefaultDeletePerHour,

		DeleteMinArchivedHours: DefaultDeleteMinArchivedHours,
	}
	for _, c := range []struct {
		name string
		in   *int
		out  *int
	}{
		{"create_per_hour", raw.CreatePerHour, &cfg.CreatePerHour},
		{"archive_per_hour", raw.ArchivePerHour, &cfg.ArchivePerHour},
		{"max_total_sessions", raw.MaxTotalSessions, &cfg.MaxTotalSessions},
	} {
		if c.in == nil {
			continue
		}
		if *c.in < 1 {
			return nil, refuse(ReasonLimit, "", c.name+" must be a positive integer")
		}
		*c.out = *c.in
	}
	if err := parseDeleteKeys(raw, cfg); err != nil {
		return nil, err
	}
	if len(raw.Roots) > maxRoots {
		return nil, refuse(ReasonTooManyRoots, "", fmt.Sprintf("at most %d roots", maxRoots))
	}
	for _, r := range raw.Roots {
		root, err := v.root(r)
		if err != nil {
			return nil, err
		}
		cfg.Roots = append(cfg.Roots, root)
	}
	if err := checkOverlap(cfg.Roots); err != nil {
		return nil, err
	}
	if err := parseAutoArchive(raw, cfg); err != nil {
		return nil, err
	}
	if err := parseWorkspaceKeys(raw, cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// The ADR-038 section 6.6 bounds of the workspace lifecycle keys.
const (
	DefaultIdleStopMinutes        = 60
	DefaultMaxWorkspaces          = 24 // ROOM (D222): a sleeping workspace costs disk only, which has its own bounds (host_disk_gib, the free space); the running ones stay bound by memory
	DefaultWorkspaceCreatePerHour = 5
	DefaultWorkspaceStartPerHour  = 20
	DefaultArtifactMaxBytes       = int64(2) << 30
)

// parseWorkspaceKeys is ADR-038 W1: absent keeps the default (and dormant and delete stay off); a present key is a whole number in its range, never
// a clamp. No key is required, and no key is read here by anything: W5 and W6 consume them.
func parseWorkspaceKeys(raw rawConfig, cfg *Config) error {
	cfg.IdleStopMinutes = DefaultIdleStopMinutes
	cfg.MaxWorkspaces = DefaultMaxWorkspaces
	cfg.WorkspaceCreatePerHour = DefaultWorkspaceCreatePerHour
	cfg.WorkspaceStartPerHour = DefaultWorkspaceStartPerHour
	cfg.ArtifactMaxBytes = DefaultArtifactMaxBytes
	for _, c := range []struct {
		name     string
		in       *int
		out      *int
		min, max int
	}{
		{"idle_stop_minutes", raw.IdleStopMinutes, &cfg.IdleStopMinutes, 10, 1440},
		{"dormant_after_days", raw.DormantAfterDays, &cfg.DormantAfterDays, 1, 365},
		{"delete_after_days", raw.DeleteAfterDays, &cfg.DeleteAfterDays, 7, 365},
		{"max_workspaces", raw.MaxWorkspaces, &cfg.MaxWorkspaces, 1, 64},
		{"workspace_create_per_hour", raw.WorkspaceCreatePerHour, &cfg.WorkspaceCreatePerHour, 1, 100},
		{"workspace_start_per_hour", raw.WorkspaceStartPerHour, &cfg.WorkspaceStartPerHour, 1, 100},
	} {
		if c.in == nil {
			continue
		}
		if *c.in < c.min || *c.in > c.max {
			return refuse(ReasonLimit, "", fmt.Sprintf("%s must be %d to %d (omit the key for its default)", c.name, c.min, c.max))
		}
		*c.out = *c.in
	}
	if raw.ArtifactMaxBytes != nil {
		if *raw.ArtifactMaxBytes < 1<<20 || *raw.ArtifactMaxBytes > int64(50)<<30 {
			return refuse(ReasonLimit, "", "artifact_max_bytes must be 1 MiB to 50 GiB (omit the key for its default)")
		}
		cfg.ArtifactMaxBytes = *raw.ArtifactMaxBytes
	}
	return nil
}

var templateNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// parseAutoArchive is ADR-036 S3 (section 7, D65 Q4): auto_archive_idle_days, absent = off, otherwise 1 to
// MaxAutoArchiveIdleDays and only with a root that grants the archive mode (the timer archives through archive_session's
// own authorization; with no such root it could archive nothing, so the setting is an error, not a silent no-op).
// There is no auto-delete key (strict keys refuse one).
func parseAutoArchive(raw rawConfig, cfg *Config) error {
	if raw.AutoArchiveIdleDays == nil {
		return nil
	}
	d := *raw.AutoArchiveIdleDays
	if d < 1 || d > MaxAutoArchiveIdleDays {
		return refuse(ReasonLimit, "", fmt.Sprintf("auto_archive_idle_days must be 1 to %d (omit the key to keep auto-archive off)", MaxAutoArchiveIdleDays))
	}
	archive := false
	for _, r := range cfg.Roots {
		archive = archive || r.Allows(ModeArchive)
	}
	if !archive {
		return refuse(ReasonLimit, "", "auto_archive_idle_days needs a root with the archive mode")
	}
	cfg.AutoArchiveIdleDays = d
	return nil
}

// parseDeleteKeys applies ADR-036 guards 5 and 8: delete_per_hour 1 to 200, delete_min_archived_hours 1 to 720, and 0 only with
// delete_unsafe_no_archive_wait true. Either of the pair alone is a startup error: the window is the strongest control against injection.
func parseDeleteKeys(raw rawConfig, cfg *Config) error {
	if raw.DeletePerHour != nil {
		if *raw.DeletePerHour < 1 || *raw.DeletePerHour > MaxDeletePerHour {
			return refuse(ReasonLimit, "", fmt.Sprintf("delete_per_hour must be 1 to %d", MaxDeletePerHour))
		}
		cfg.DeletePerHour = *raw.DeletePerHour
	}
	unsafe := raw.DeleteUnsafeNoArchiveWait != nil && *raw.DeleteUnsafeNoArchiveWait
	if raw.DeleteMinArchivedHours != nil {
		h := *raw.DeleteMinArchivedHours
		switch {
		case h == 0 && !unsafe:
			return refuse(ReasonLimit, "", "delete_min_archived_hours 0 needs delete_unsafe_no_archive_wait: true")
		case h < 0 || h > MaxDeleteMinArchivedHours:
			return refuse(ReasonLimit, "", fmt.Sprintf("delete_min_archived_hours must be 1 to %d", MaxDeleteMinArchivedHours))
		}
		cfg.DeleteMinArchivedHours = h
	}
	if unsafe && cfg.DeleteMinArchivedHours != 0 {
		return refuse(ReasonLimit, "", "delete_unsafe_no_archive_wait is only valid with delete_min_archived_hours: 0")
	}
	cfg.DeleteUnsafeNoArchiveWait = unsafe
	return nil
}

func (v validator) root(r rawRoot) (Root, error) {
	if r.Path == nil || *r.Path == "" {
		return Root{}, refuse(ReasonNoRootPath, "", "every root needs a path")
	}
	path := *r.Path
	if err := v.checkRootPath(path); err != nil {
		return Root{}, err
	}
	modes, err := checkModes(path, r.Modes)
	if err != nil {
		return Root{}, err
	}
	out := Root{Path: path, Modes: modes, MaxSessions: DefaultMaxSessions, ExistingTools: r.ExistingTools}
	if r.MaxSessions != nil {
		if *r.MaxSessions < 1 {
			return Root{}, refuse(ReasonLimit, path, "max_sessions must be a positive integer")
		}
		out.MaxSessions = *r.MaxSessions
	}
	if r.MaxDepth != nil {
		if *r.MaxDepth < 0 {
			return Root{}, refuse(ReasonLimit, path, "max_depth must not be negative")
		}
		out.MaxDepth = *r.MaxDepth
	}
	if r.Template != nil {
		if !templateNamePattern.MatchString(*r.Template) {
			return Root{}, refuse(ReasonLimit, path, "template must be the name of a workspace template ([a-z][a-z0-9_-]{0,31})")
		}
		out.Template = *r.Template
	}
	return out, nil
}

// checkRootPath applies the startup rules of ADR-022 3.1 to one root: it must
// exist, be canonical (no symlink alias in its own path, the ADR-014 rule), be a
// directory owned by the service user or root, and not be "/".
func (v validator) checkRootPath(path string) error {
	if !filepath.IsAbs(path) {
		return refuse(ReasonRootNotAbsolute, path, "root path must be absolute")
	}
	if filepath.Clean(path) != path {
		return refuse(ReasonRootNotCanon, path, "root path must be clean (no '..', '.', duplicate or trailing slash)")
	}
	if path == string(filepath.Separator) {
		return refuse(ReasonRootIsSlash, path, "'/' cannot be a lifecycle root")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return refuse(ReasonRootMissing, path, "root does not exist or cannot be resolved")
	}
	if resolved != path {
		return refuse(ReasonRootNotCanon, path, "root path contains a symlink alias; configure the canonical path")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return refuse(ReasonRootMissing, path, "root cannot be inspected")
	}
	if !info.IsDir() {
		return refuse(ReasonRootNotDir, path, "root must be a directory")
	}
	if uid, ok := v.owner(info); !ok || (uid != v.uid && uid != 0) {
		return refuse(ReasonRootOwner, path, "root must be owned by the service user or root")
	}
	return nil
}

func checkModes(path string, modes []string) ([]string, error) {
	if len(modes) == 0 {
		return nil, refuse(ReasonModes, path, "a root needs at least one mode (create, archive, onboard, publish, delete)")
	}
	seen := map[string]bool{}
	for _, m := range modes {
		if m != ModeCreate && m != ModeArchive && m != ModeOnboard && m != ModePublish && m != ModeDelete {
			return nil, refuse(ReasonModes, path, "unknown mode")
		}
		if seen[m] {
			return nil, refuse(ReasonModes, path, "duplicate mode")
		}
		seen[m] = true
	}
	return append([]string(nil), modes...), nil
}

// checkOverlap refuses two roots that are equal or where one contains the other.
// Both paths are already canonical, so a component-wise prefix test is exact.
func checkOverlap(roots []Root) error {
	for i := range roots {
		for j := i + 1; j < len(roots); j++ {
			if contains(roots[i].Path, roots[j].Path) || contains(roots[j].Path, roots[i].Path) {
				return refuse(ReasonRootOverlap, roots[j].Path, "overlaps root "+roots[i].Path)
			}
		}
	}
	return nil
}

// contains reports whether child is parent or lies below it, on component
// boundaries (so "/a/b" does not contain "/a/bc").
func contains(parent, child string) bool {
	if parent == child {
		return true
	}
	return strings.HasPrefix(child, strings.TrimSuffix(parent, string(filepath.Separator))+string(filepath.Separator))
}

var (
	topKeys = map[string]string{"roots": "roots", "create_per_hour": "scalar", "archive_per_hour": "scalar", "max_total_sessions": "scalar",
		"delete_per_hour": "scalar", "delete_min_archived_hours": "scalar", "delete_unsafe_no_archive_wait": "scalar", "auto_archive_idle_days": "scalar",
		"idle_stop_minutes": "scalar", "dormant_after_days": "scalar", "delete_after_days": "scalar", "max_workspaces": "scalar", "workspace_create_per_hour": "scalar",
		"workspace_start_per_hour": "scalar", "artifact_max_bytes": "scalar"}
	rootKeys = map[string]string{"path": "scalar", "modes": "scalar", "max_sessions": "scalar", "max_depth": "scalar", "existing_tools": "scalar", "template": "scalar"}
)

// checkStrictKeys walks the JSON tokens and refuses a duplicate key (exact), a
// key whose case differs from the canonical lower-case name, and a key that is
// not known. It does not validate values: the decode that follows does.
func checkStrictKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return errors.New("not a JSON object of the expected shape")
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil // the decode reports the wrong top-level shape
	}
	return scanObject(dec, topKeys)
}

func scanObject(dec *json.Decoder, allowed map[string]string) error {
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return errors.New("malformed JSON")
		}
		key, ok := tok.(string)
		if !ok {
			return errors.New("malformed JSON")
		}
		kind, known := allowed[key]
		if !known {
			if _, folded := allowed[strings.ToLower(key)]; folded {
				return errors.New("key differs from its canonical lower-case name only by case")
			}
			return errors.New("unknown key")
		}
		if seen[key] {
			return errors.New("duplicate key")
		}
		seen[key] = true
		if kind == "roots" {
			if err := scanRoots(dec); err != nil {
				return err
			}
			continue
		}
		if err := skipValue(dec); err != nil {
			return err
		}
	}
	if _, err := dec.Token(); err != nil { // the closing brace
		return errors.New("malformed JSON")
	}
	return nil
}

func scanRoots(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return errors.New("malformed JSON")
	}
	d, isDelim := tok.(json.Delim)
	if !isDelim || d != '[' {
		if isDelim { // an object or other container where an array belongs: skip it, the decode refuses it
			return skipOpen(dec, d)
		}
		return nil
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return errors.New("malformed JSON")
		}
		if d, ok := tok.(json.Delim); ok {
			if d == '{' {
				if err := scanObject(dec, rootKeys); err != nil {
					return err
				}
				continue
			}
			if err := skipOpen(dec, d); err != nil {
				return err
			}
		}
	}
	if _, err := dec.Token(); err != nil {
		return errors.New("malformed JSON")
	}
	return nil
}

// skipValue consumes one JSON value.
func skipValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return errors.New("malformed JSON")
	}
	if d, ok := tok.(json.Delim); ok {
		return skipOpen(dec, d)
	}
	return nil
}

// skipOpen consumes the rest of a container whose opening delimiter was read.
func skipOpen(dec *json.Decoder, open json.Delim) error {
	if open != '{' && open != '[' {
		return nil
	}
	depth := 1
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return errors.New("malformed JSON")
		}
		if d, ok := tok.(json.Delim); ok {
			if d == '{' || d == '[' {
				depth++
			} else {
				depth--
			}
		}
	}
	return nil
}
