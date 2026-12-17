package claudecode

import (
	"errors"
	"io/fs"
	"path"
)

// ADR-036 S2 (D75 item 3, D77): the removal of one Claude Code session's local data, per the documented paths (ADR-036 C1, C7), under the
// configuration directory of the admitted chain (the fd-relative implementation is claudewire.RemoveSession, outside this pure core):
//
//	projects/<name>/<uuid>.jsonl   the transcript (removed last)
//	projects/<name>/<uuid>/        subagents, tool results, MCP tasks
//	file-history/<uuid>/
//	uploads/<uuid>/
//	dev-mods/<uuid>/
//
// Every path is reached fd-relative from "/" with O_NOFOLLOW, and each component of the admitted chain must still have the device and
// inode admission recorded (ADR-021 A1 Recheck). A symlink, a wrong type or another device as a component of a target refuses the whole
// removal before anything is unlinked. Inside a session directory, an entry that is not a directory (a symlink included) is unlinked,
// never followed; a directory is opened O_NOFOLLOW and emptied first. Nothing outside these five targets is touched: not session-env/,
// shell-snapshots/, history.jsonl, the temp-directory scratchpad (ADR-036 C3, C8, C9), and never anything outside the configuration directory.

// ErrUnsafeComponent: a target or one of its parents is a symlink, has the wrong type or sits on another device; nothing was removed.
var ErrUnsafeComponent = errors.New("claudecode: a component of the session's data is not a real directory or file of the store")

// ErrRemovalBound: a session directory holds more entries, or deeper, than the removal walks; nothing was removed.
var ErrRemovalBound = errors.New("claudecode: the session's data is larger than the removal bound")

// ErrRemovalUnsupported: this platform has no fd-relative removal.
var ErrRemovalUnsupported = errors.New("claudecode: session removal is not supported on this platform")

// Removal bounds: entries walked in all the session directories, and their depth.
const (
	RemoveMaxEntries = 20000
	RemoveMaxDepth   = 32
)

// SessionDirs are the per-session directories below the configuration directory, besides projects/<name>/<uuid>/.
var SessionDirs = []string{"file-history", "uploads", "dev-mods"}

// NotRemoved names what a session removal leaves in place (ADR-036 C3, C7 to C9): listed in the tool result.
var NotRemoved = []string{"session-env", "shell-snapshots", "history.jsonl_lines", "temp_scratchpad", "single_session_hand_delete_unverified"}

// Removal is what one RemoveSession did. Removed are the targets (paths relative to the configuration directory) that existed and are
// now absent; Present counts the targets still present (or unreadable) after the attempt; zero with no error is a proved removal.
type Removal struct {
	ConfigRoot string
	Removed    []string
	Present    int
}

// ChainLink is one component of the admitted chain, read-only: its path, its type bits (fs.ModeDir, fs.ModeSymlink or 0 for a regular
// file) and its device and inode at admission.
type ChainLink struct {
	Path     string
	Kind     fs.FileMode
	Dev, Ino uint64
}

// Chain is a copy of the admitted chain, from "/" down to the project directory and the transcript (ADR-021 A1 section 3.3 item 8). The
// session removal (claudewire) walks it fd-relative.
func (a Admitted) Chain() []ChainLink {
	out := make([]ChainLink, 0, len(a.chain))
	for _, l := range a.chain {
		out = append(out, ChainLink(l))
	}
	return out
}

// ConfigRoot is the configuration directory of the admitted transcript: <root>/projects/<name>/<uuid>.jsonl.
func (a Admitted) ConfigRoot() (string, bool) {
	nameDir := path.Dir(a.Transcript)
	projects := path.Dir(nameDir)
	if !ValidUUID(a.UUID) || a.Name == "" || path.Base(a.Transcript) != a.UUID+".jsonl" || path.Base(nameDir) != a.Name || path.Base(projects) != "projects" {
		return "", false
	}
	root := path.Dir(projects)
	if !path.IsAbs(root) || path.Clean(root) != root || root == "/" {
		return "", false
	}
	return root, true
}
