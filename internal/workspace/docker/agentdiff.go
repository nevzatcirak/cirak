package docker

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// AGENT-DIFF (task #2752, D219 (4)): the list of what an agent changed, for Chat to read before anything is published. It is the read of lines.go by its rules (fixed argv, by exec, inside the
// workspace's own container as its user, the overrides of linesGitConfig and the closed environment of linesGitEnv; nothing on the host; a workspace that is not running is never started)
// and the file's patch is AgentLines'. What the copy says is untrusted text: the names are checked here, and anything that cannot be named back to the reader is counted, never listed.

// The bounds of the list.
const (
	DiffMaxFiles = 200      // files listed; the rest are counted
	diffListMax  = 64 << 10 // bytes of git's answer kept (numstat, status)
)

// DiffFile is one file of the agent's change against where its work began.
type DiffFile struct {
	Path       string // a path linesPathOK accepts: it can be given back to read the file's patch
	Added      int    // lines added, valid when LinesKnown
	Removed    int
	LinesKnown bool // false for a file git does not track yet (its lines are not counted here)
	New        bool // not in where the work began
	Binary     bool
	Committed  bool // false: the working copy holds a change that is not committed, or CommittedUnknown
	// CommittedUnknown (FIX-2814 P3-2): git's status answer was cut at the bound, so its entry for this file may be the one that was cut: nothing is said of it (Committed is false then).
	CommittedUnknown bool
}

// DiffList is the answer of AgentDiffList. Word is "" when Files holds the list.
type DiffList struct {
	Word    string
	Base    string
	Files   []DiffFile
	Cut     bool // git's answer was cut at the bound, or more than DiffMaxFiles files: the list is not whole
	Left    int  // files not listed because of the cap or a name that cannot be given back
	Unknown int  // files listed without their line counts (untracked)
}

type diffStat struct {
	added, removed int
	binary         bool
}

// ParseNumstat reads `git diff-index --numstat -z --no-renames`: "added TAB removed TAB path NUL" (binary files have "-" for both counts). over says the answer was cut at the bound: the
// last, possibly half, entry is dropped.
func ParseNumstat(out []byte, over bool) (paths []string, stats map[string]diffStat) {
	if over {
		if i := strings.LastIndexByte(string(out), 0); i >= 0 {
			out = out[:i+1]
		} else {
			out = nil
		}
	}
	stats = map[string]diffStat{}
	for _, e := range strings.Split(string(out), "\x00") {
		parts := strings.SplitN(e, "\t", 3)
		if len(parts) != 3 || parts[2] == "" {
			continue
		}
		st := diffStat{}
		if parts[0] == "-" && parts[1] == "-" {
			st.binary = true
		} else {
			a, e1 := strconv.Atoi(parts[0])
			r, e2 := strconv.Atoi(parts[1])
			if e1 != nil || e2 != nil || a < 0 || r < 0 {
				continue
			}
			st.added, st.removed = a, r
		}
		if _, dup := stats[parts[2]]; !dup {
			paths = append(paths, parts[2])
		}
		stats[parts[2]] = st
	}
	return paths, stats
}

// statusEntry is one line of `git status --porcelain=v1 -z`: the files whose working copy differs from HEAD (not committed), and the new ones.
type statusEntry struct{ untracked, added bool }

// ParseDiffStatus reads `git status --porcelain=v1 -z --untracked-files=all --no-renames`: "XY path" entries ended by NUL. over drops the last entry.
func ParseDiffStatus(out []byte, over bool) (paths []string, set map[string]statusEntry) {
	if over {
		if i := strings.LastIndexByte(string(out), 0); i >= 0 {
			out = out[:i+1]
		} else {
			out = nil
		}
	}
	set = map[string]statusEntry{}
	for _, e := range strings.Split(string(out), "\x00") {
		if len(e) < 4 || e[2] != ' ' {
			continue
		}
		xy, path := e[:2], e[3:]
		if _, dup := set[path]; !dup {
			paths = append(paths, path)
		}
		set[path] = statusEntry{untracked: xy == "??", added: strings.Contains(xy, "A")}
	}
	return paths, set
}

// diffPathOK is a name that can be given back to read the file: linesPathOK's, and printable (no control character of any kind).
func diffPathOK(p string) bool {
	if !linesPathOK(p) {
		return false
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f || r == utf8.RuneError || (r >= 0x80 && r < 0xa0) || r == 0x2028 || r == 0x2029 || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			return false
		}
	}
	return true
}

// MergeDiff joins git's two answers into the list: the files changed against where the work began (numstat) and the files git says are not committed (status). A file that is in the numstat and
// not in the status is committed; one in the status is not (committed or not, whichever part of it). A file only status knows is new and untracked: its lines are not counted.
func MergeDiff(numPaths []string, nums map[string]diffStat, statPaths []string, stat map[string]statusEntry) (files []DiffFile, left int) {
	seen := map[string]bool{}
	add := func(f DiffFile) {
		if seen[f.Path] {
			return
		}
		seen[f.Path] = true
		if !diffPathOK(f.Path) {
			left++
			return
		}
		files = append(files, f)
	}
	for _, p := range numPaths {
		n, s := nums[p], stat[p]
		add(DiffFile{Path: p, Added: n.added, Removed: n.removed, LinesKnown: !n.binary, Binary: n.binary, New: s.added, Committed: !hasKey(stat, p)})
	}
	for _, p := range statPaths {
		if _, in := nums[p]; in {
			continue
		}
		s := stat[p]
		if !s.untracked && !s.added { // a tracked file that is changed against HEAD but not against where the work began: its change was undone by a commit or equals the base; not a change of the work
			continue
		}
		add(DiffFile{Path: p, New: true, Committed: false})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, left
}

func hasKey(m map[string]statusEntry, k string) bool { _, ok := m[k]; return ok }

// AgentDiffList reads the list of the changes of the agent's copy in dir (/work or /work/<agent>) against where its work began. It never starts the workspace and never returns an error.
func (p *Provider) AgentDiffList(ctx context.Context, id workspace.ID, dir string) DiffList {
	if !toolsDirOK(dir) {
		return DiffList{Word: LinesFailed}
	}
	ctx, base, word := p.linesBase(ctx, id, dir)
	if word != "" {
		return DiffList{Word: word}
	}
	nout, code, nover, err := p.linesRun(ctx, id, dir, linesArgv("diff-index", "--numstat", "-z", "--no-ext-diff", "--no-textconv", "--no-renames", "--submodule=short", base), diffListMax)
	if err != nil || (code != 0 && !nover) {
		return DiffList{Word: LinesFailed, Base: base}
	}
	sout, code, sover, err := p.linesRun(ctx, id, dir, linesArgv("status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames", "--ignore-submodules=dirty"), diffListMax)
	if err != nil || (code != 0 && !sover) {
		return DiffList{Word: LinesFailed, Base: base}
	}
	np, nums := ParseNumstat(nout, nover)
	sp, stat := ParseDiffStatus(sout, sover)
	files, left := MergeDiff(np, nums, sp, stat)
	if sover { // the status answer is not whole: a file it does not name may be one whose entry was cut, so "committed" is not told for any
		for i := range files {
			if files[i].Committed {
				files[i].Committed, files[i].CommittedUnknown = false, true
			}
		}
	}
	res := DiffList{Base: base, Cut: nover || sover}
	if len(files) > DiffMaxFiles {
		left += len(files) - DiffMaxFiles
		files = files[:DiffMaxFiles]
		res.Cut = true
	}
	res.Files, res.Left = files, left
	for _, f := range files {
		if !f.LinesKnown && !f.Binary {
			res.Unknown++
		}
	}
	return res
}
