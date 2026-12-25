// Package security implements the single local principal's explicit session ACL.
package security

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nevzatcirak/cirak/internal/bounded"
)

// Admission names the rule that admitted a session (ADR-029 A1, the closed audit field admitted_by).
const (
	AdmittedByACL  = "acl"  // the operator listed the session ID (and its directory is under a root)
	AdmittedByRoot = "root" // no list is configured: the session's live directory is under a root
)

type Policy struct {
	rootInfo []os.FileInfo
	Roots    []string
	// Sessions is the operator's explicit session list. It is empty exactly when rootAdmission is set.
	Sessions map[string]bool
	// rootAdmission is ADR-029 A1: no explicit list, so a session is admitted by its LIVE directory alone,
	// decided per call (directoryAllowed); nothing is stored. It is set only by NewRootAdmitting, never by
	// an empty or missing list passed to New.
	rootAdmission bool
	// claudeRoot is the single-user rule for claudecode: IDs (ADR-021 A1 section 3, slice S3); see EnableClaudeRootAdmission.
	claudeRoot bool
}

func addRoots(policy *Policy, rs []string) error {
	for _, root := range rs {
		if !filepath.IsAbs(root) {
			return errors.New("allowed roots must be absolute")
		}
		v, e := filepath.EvalSymlinks(root)
		if e != nil {
			return e
		}
		info, e := os.Stat(v)
		if e != nil {
			return e
		}
		if !info.IsDir() {
			return errors.New("allowed root must be a directory")
		}
		policy.rootInfo = append(policy.rootInfo, info)
		policy.Roots = append(policy.Roots, v)
	}
	return nil
}

// New is the explicit-list policy: a session is usable only if the operator listed its ID AND its live directory
// lies under a root. An empty list is an error, never a wider policy.
func New(roots_, sessions []string) (*Policy, error) {
	p := &Policy{Sessions: map[string]bool{}}
	if e := addRoots(p, roots_); e != nil {
		return nil, e
	}
	for _, id := range sessions {
		if id != "" {
			p.Sessions[id] = true
		}
	}
	if len(p.Roots) == 0 || len(p.Sessions) == 0 {
		return nil, errors.New("explicit allowed roots and session IDs required")
	}
	return p, nil
}

// NewRootAdmitting is the policy of ADR-029 A1 for a configuration with NO acl.sessions: a session is admitted
// when its live directory resolves to its own canonical path under an approved root whose identity is still the
// one at startup. The caller chooses it only when the list is absent (never when it is present and empty).
func NewRootAdmitting(roots_ []string) (*Policy, error) {
	p := &Policy{Sessions: map[string]bool{}, rootAdmission: true}
	if e := addRoots(p, roots_); e != nil {
		return nil, e
	}
	if len(p.Roots) == 0 {
		return nil, errors.New("explicit allowed roots required")
	}
	return p, nil
}

// EnableClaudeRootAdmission switches on the third admission rule of ADR-021 A1 (slice S3): a canonical claudecode: session
// ID is admitted by root, its project directory (found by the names-only resolution, per call) being checked like any
// other directory against the roots. It is set at start, only in harness.claude.mode single_user, and never touches the
// OpenCode rules or the explicit list, which still admits first.
func (p *Policy) EnableClaudeRootAdmission() {
	if p != nil {
		p.claudeRoot = true
	}
}

// ClaudeRootAdmission reports whether the third rule is on.
func (p *Policy) ClaudeRootAdmission() bool { return p != nil && p.claudeRoot }

// RootAdmission reports whether this policy admits by root (no explicit session list).
func (p *Policy) RootAdmission() bool { return p != nil && p.rootAdmission }

// claudePrefix marks a Claude Code session ID. Root admission covers OpenCode sessions only: a Claude Code
// session stays admitted by the operator list alone (ADR-021 section 6).
const claudePrefix = "claudecode:"

// canonicalClaudeID reports whether id is exactly claudecode:<lower-case 8-4-4-4-12 uuid>.
func canonicalClaudeID(id string) bool {
	rest, ok := strings.CutPrefix(id, claudePrefix)
	if !ok || len(rest) != 36 {
		return false
	}
	for i := 0; i < 36; i++ {
		c := rest[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
				return false
			}
		}
	}
	return true
}

// Admission reports which rule would admit the session ID before the directory check: AdmittedByACL when it is
// listed, AdmittedByRoot when no list is configured (and the ID is an OpenCode one), "" otherwise. It never
// looks at the directory: the caller still has to pass AllowsContext.
func (p *Policy) Admission(id string) string {
	switch {
	case p == nil || id == "":
		return ""
	case p.Sessions[id]:
		return AdmittedByACL
	case p.rootAdmission && !strings.HasPrefix(id, claudePrefix):
		return AdmittedByRoot
	case p.claudeRoot && canonicalClaudeID(id):
		return AdmittedByRoot
	}
	return ""
}

// UnderRoot reports whether directory is an absolute, clean path that lies lexically under an approved root. It
// is a cheap prefilter for discovery (a native listing can name thousands of sessions elsewhere on the host): it
// can only EXCLUDE, never admit. Admission is still the per-call directoryAllowed check of AllowsContext.
func (p *Policy) UnderRoot(directory string) bool {
	if p == nil || !filepath.IsAbs(directory) || filepath.Clean(directory) != directory {
		return false
	}
	for _, root := range p.Roots {
		if rel, e := filepath.Rel(root, directory); e == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// Admits is Admission(id) != "": the session gate that precedes the directory check.
func (p *Policy) Admits(id string) bool { return p.Admission(id) != "" }

// Allows reports whether session id may use directory. It performs blocking
// filesystem calls synchronously; request paths use AllowsContext instead.
func (p *Policy) Allows(id, directory string) bool {
	if !p.Admits(id) || !filepath.IsAbs(directory) {
		return false
	}
	return p.directoryAllowed(directory)
}

// ErrCheckUnavailable means the workspace check could not complete in time
// (for example storage on a hung NFS/FUSE mount). The directory must then be
// treated as not allowed; the outcome is unknown, not a denial.
var ErrCheckUnavailable = errors.New("workspace authorization check unavailable")

// allowKey shares one in-flight filesystem check per policy and directory. The
// session part of the decision is a map lookup done before the check.
type allowKey struct {
	policy    *Policy
	directory string
}

// allowChecks bounds the filesystem half of AllowsContext across the process:
// at most 16 checks still running, each bounded by 2 s for every caller's wait
// (H4-A F-3). Results are not cached beyond one in-flight check.
var allowChecks = bounded.NewGroup[allowKey, bool](16, 2*time.Second)

// AllowsContext is Allows for request paths. A check that does not complete
// before ctx ends, within 2 s, or because 16 checks are already stuck returns
// (false, ErrCheckUnavailable): never allowed by default. Concurrent callers for
// the same policy and directory share one check.
func (p *Policy) AllowsContext(ctx context.Context, id, directory string) (bool, error) {
	if p == nil || !p.Admits(id) {
		return false, nil
	}
	return p.DirectoryAllowed(ctx, directory)
}

// AllowsWorkspace is AllowsContext for a Claude session in a Docker workspace (WIRE-1e-2, D101 item 1 = DQ-12 of #1587). Its directory is
// `<state_dir>/<id>/work[/<rel>]`, under no allowed root; the caller has translated it to the REGISTERED workspace's lifecycle root and the relative
// path below the work directory, and the decision is the root's own: the session is admitted and the root is allowed exactly as AllowsContext
// allows it (its own canonical path, under an approved root that is still the directory of startup), and rel is empty (the root itself) or a clean
// relative path that stays below it. rel is not looked up on the host: it exists in the workspace, not below the root's host directory; the
// workspace's own tree is checked by the runner's path checks and the discovery's chain. Nothing is allowed that the root's ACL does not allow.
func (p *Policy) AllowsWorkspace(ctx context.Context, id, root, rel string) (bool, error) {
	if !cleanRelative(rel) {
		return false, nil
	}
	return p.AllowsContext(ctx, id, root)
}

// AllowsBoundWorkspace is AllowsWorkspace for the workspace of a cloned project (ADR-022 A1 WP1): its root is <projects.clone_root>/<name>, under no approved root, so the Policy's
// directory check cannot decide it. The session gate (Admits) and the clean relative path stay the Policy's; the decision about the root is the caller's admit, which the binding
// layer answers from the registry, the remote and the directory identity at this call.
func (p *Policy) AllowsBoundWorkspace(ctx context.Context, id, root, rel string, admit func(ctx context.Context, root string) bool) bool {
	if p == nil || admit == nil || !p.Admits(id) || !cleanRelative(rel) {
		return false
	}
	return admit(ctx, root)
}

// cleanRelative accepts "" or a clean relative path that does not leave its base: no leading "/", no "." or ".." component, no NUL.
func cleanRelative(rel string) bool {
	if rel == "" {
		return true
	}
	if filepath.IsAbs(rel) || filepath.Clean(rel) != rel || strings.ContainsRune(rel, 0) {
		return false
	}
	for _, c := range strings.Split(rel, string(filepath.Separator)) {
		if c == "." || c == ".." || c == "" {
			return false
		}
	}
	return true
}

// DirectoryAllowed is the directory half of AllowsContext: the directory is its own canonical path, lies under
// an approved root that is still the same directory as at startup, and the check is bounded like AllowsContext.
// It is for the paths a discovery call is about to bootstrap natively before any session is listed (R4-DISC,
// review #866 P3-2/#867 P3-1); the per-session check remains AllowsContext.
func (p *Policy) DirectoryAllowed(ctx context.Context, directory string) (bool, error) {
	if p == nil || !filepath.IsAbs(directory) {
		return false, nil
	}
	ok, e := allowChecks.Do(ctx, allowKey{p, directory}, func(context.Context) bool { return p.directoryAllowed(directory) })
	if e != nil {
		return false, fmt.Errorf("%w: %w", ErrCheckUnavailable, e)
	}
	return ok, nil
}

// directoryAllowed is the filesystem half of the decision: the directory is its
// own canonical path and lies under an approved root that is still the same
// directory as at startup.
func (p *Policy) directoryAllowed(directory string) bool {
	fsHook(directory)
	real, e := filepath.EvalSymlinks(directory)
	if e != nil || filepath.Clean(directory) != directory || real != directory {
		return false
	}
	for i, root := range p.Roots {
		rel, e := filepath.Rel(root, real)
		if e == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			fsHook(root)
			info, e := os.Stat(root)
			return e == nil && i < len(p.rootInfo) && os.SameFile(info, p.rootInfo[i])
		}
	}
	return false
}

// testFSHook, when set by tests, runs before each filesystem call of the
// workspace check so a test can simulate a call that blocks. Nil in production.
var testFSHook atomic.Pointer[func(path string)]

func fsHook(path string) {
	if hook := testFSHook.Load(); hook != nil {
		(*hook)(path)
	}
}

// SetFSHookForTesting installs fn as the workspace-check filesystem hook and
// returns a function that removes it. For tests only.
func SetFSHookForTesting(fn func(path string)) (restore func()) {
	testFSHook.Store(&fn)
	return func() { testFSHook.Store(nil) }
}

// AllowsInFlightForTesting reports how many workspace checks are still running.
func AllowsInFlightForTesting() int { return allowChecks.InFlight() }

// OpenStorage returns a confined handle only for an existing session's approved
// workspace storage. It is not a new read grant or a prompt authorization API.
func (p *Policy) OpenStorage(id, path string) (*os.Root, string, error) {
	if !p.Admits(id) || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, "", errors.New("storage not authorized")
	}
	for i, base := range p.Roots {
		rel, e := filepath.Rel(base, path)
		if e != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		root, e := os.OpenRoot(base)
		if e != nil {
			return nil, "", errors.New("storage unavailable")
		}
		st, e := root.Stat(".")
		if e != nil || i >= len(p.rootInfo) || !os.SameFile(st, p.rootInfo[i]) {
			root.Close()
			return nil, "", errors.New("storage root replaced")
		}
		// Reject observed symlinks. os.Root also enforces confinement if a component
		// changes between this check and a subsequent open.
		part := "."
		for _, component := range strings.Split(rel, string(filepath.Separator)) {
			part = filepath.Join(part, component)
			info, e := root.Lstat(part)
			if e != nil {
				root.Close()
				return nil, "", e
			}
			if info.Mode()&os.ModeSymlink != 0 {
				root.Close()
				return nil, "", errors.New("storage symlink rejected")
			}
		}
		return root, rel, nil
	}
	return nil, "", errors.New("storage outside approved roots")
}
