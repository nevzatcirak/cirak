// Package workstate is the answer to "is an agent's work committed, and is it on GitHub?" (WORK-STATE, task #2725, D215): what the agent's own copy says (files not committed, commits since
// the work began, the branch), what the publication record says of the commit that was published, and the plain sentences of both. It holds no git and no network call: the docker provider reads
// the copy inside the workspace's container (lines.go's rules) and gives the bytes of git's answers to the Parse functions here; the console puts the Model on the agent's page and the project's.
//
// Everything a person's page may show of the agent's text (a file name, a commit title, a branch) is cleaned and cut here (Clean), never later and never trusted: the names and titles are what
// the agent's repository says, and the agent is not the Bridge.
package workstate

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The bounds of what is kept and shown.
const (
	MaxNames    = 5    // file names shown
	MaxTitles   = 3    // commit titles shown
	MaxNameRune = 80   // a file name, a branch
	MaxTitle    = 80   // a commit title
	MaxCount    = 9999 // a count above it is "many"
	MaxAgents   = 16   // agents kept in a record
)

// Repo says what the folder is.
const (
	RepoOK     = "ok"     // the folder is a repository of its own
	RepoNone   = "none"   // no repository there
	RepoNested = "nested" // git found a repository, but it is not the folder's own (the folder lies inside one, or holds repositories of its own)
	RepoNoGit  = "nogit"  // the workspace's image has no git
)

// Published says how the agent's HEAD stands against the commit the Bridge published (the publication record, never a network call).
const (
	PubUnknown = ""        // not known: no record was asked, or the copy cannot say
	PubNever   = "never"   // the Bridge never published this agent's work
	PubSame    = "same"    // HEAD is the published commit
	PubAhead   = "ahead"   // HEAD is Ahead commits after the published one
	PubDiverge = "diverge" // the published commit is not in the copy's history (the work was rewritten)
)

// Files are the files not committed: tracked changes and new files that git does not ignore.
type Files struct {
	Known bool     `json:"known"`
	Count int      `json:"count"`           // the number of files; MaxCount at most
	Many  bool     `json:"many"`            // there are more than MaxCount
	Cut   bool     `json:"cut"`             // the answer was cut at its bound: the number is not known, only that there are many
	Names []string `json:"names,omitempty"` // the first MaxNames, cleaned
}

// Commits are the commits since the work began (the merge-base with the repository's own origin/HEAD).
type Commits struct {
	Known  bool     `json:"known"`
	Count  int      `json:"count"`
	Many   bool     `json:"many"`
	Titles []string `json:"titles,omitempty"` // the newest MaxTitles, cleaned
}

// Work is what one agent's copy says.
type Work struct {
	Repo     string
	Branch   string // cleaned; "" when detached or unknown
	Detached bool
	NoCommit bool   // the repository has no commit yet
	Rebase   bool   // a rebase is in progress: the counts are not the work's
	NoBase   bool   // where the work began cannot be found: no commits are counted
	Head     string // 40 hex digits of HEAD; "" when there is no commit
	Files    Files
	Commits  Commits
	Pub      string
	Ahead    int // the commits after the published one, with Pub == PubAhead
}

// Clean makes an agent's text one that a page may show: valid UTF-8 (anything else is ""), control, format and direction characters and runs of white space made one space, at most max
// characters (runes), cut with "…".
func Clean(s string, max int) string {
	if !utf8.ValidString(s) || max <= 0 {
		return ""
	}
	out := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) || r == 0xFFFD {
			return ' '
		}
		return r
	}, s)), " ")
	if r := []rune(out); len(r) > max {
		out = strings.TrimSpace(string(r[:max])) + "…"
	}
	return out
}

// ParseStatus reads `git status --porcelain=v1 -z --untracked-files=all --no-renames`: "XY path" entries ended by NUL. over says the output was cut at the bound: Cut, the count is only what was read.
func ParseStatus(out []byte, over bool) Files {
	f := Files{Known: true}
	if over {
		out = out[:lastNUL(out)]
		f.Cut = true
	}
	for _, e := range strings.Split(string(out), "\x00") {
		if len(e) < 4 || e[2] != ' ' {
			continue
		}
		if f.Count >= MaxCount {
			f.Many = true
			break
		}
		f.Count++
		if len(f.Names) < MaxNames {
			if n := Clean(e[3:], MaxNameRune); n != "" {
				f.Names = append(f.Names, n)
			} else {
				f.Names = append(f.Names, "?")
			}
		}
	}
	return f
}

func lastNUL(b []byte) int {
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] == 0 {
			return i
		}
	}
	return 0
}

// ParseTitles reads `git log -z --format=%s`: the newest first, NUL ended.
func ParseTitles(out []byte) []string {
	var t []string
	for _, e := range strings.Split(string(out), "\x00") {
		if e == "" {
			continue
		}
		if len(t) >= MaxTitles {
			break
		}
		c := Clean(e, MaxTitle)
		if c == "" {
			c = "?"
		}
		t = append(t, c)
	}
	return t
}

// ParseCount reads one decimal count of `git rev-list --count`.
func ParseCount(out []byte) (n int, many, ok bool) {
	s := strings.TrimSpace(string(out))
	if s == "" || len(s) > 9 {
		return 0, false, false
	}
	v, err := strconv.Atoi(s)
	if err != nil || v < 0 {
		return 0, false, false
	}
	if v > MaxCount {
		return MaxCount, true, true
	}
	return v, false, true
}

// ParseBranch reads `git symbolic-ref -q --short HEAD`.
func ParseBranch(out []byte) string { return Clean(strings.TrimSpace(string(out)), MaxNameRune) }

// Number says a count the way a person does, "many" past the bound.
func number(n int, many bool) string {
	if many {
		return "more than " + strconv.Itoa(MaxCount)
	}
	return strconv.Itoa(n)
}

func plural(n int, one, other string) string {
	if n == 1 {
		return one
	}
	return other
}

// FilesSentence is the row "Not committed": a plain sentence, or "Not known".
func (w Work) FilesSentence() string {
	switch {
	case w.Repo == RepoNone:
		return "There is no repository here."
	case w.Repo == RepoNested:
		return "Not known: the folder is not a repository of its own."
	case w.Repo == RepoNoGit:
		return "Not known: this workspace has no git."
	case w.Rebase:
		return "A rebase is in progress; the files are not counted."
	case !w.Files.Known:
		return "Not known"
	case w.Files.Count == 0 && !w.Files.Many && !w.Files.Cut:
		return "Everything is committed."
	}
	many := w.Files.Many || w.Files.Cut
	var s string
	switch {
	case w.Files.Cut: // the answer was cut: no number is known, so none is said (FIX-2809 P2-3)
		s = "many files are not committed"
	case w.Files.Many:
		s = number(w.Files.Count, true) + " files are not committed"
	default:
		s = number(w.Files.Count, false) + plural(w.Files.Count, " file is", " files are") + " not committed"
	}
	if len(w.Files.Names) > 0 {
		s += ": " + strings.Join(w.Files.Names, ", ")
		if more := w.Files.Count - len(w.Files.Names); more > 0 && !many {
			s += " and " + strconv.Itoa(more) + " more"
		} else if many {
			s += " and more"
		}
	}
	return s + "."
}

// CommitsSentence is the row "Commits": since the work began.
func (w Work) CommitsSentence() string {
	switch {
	case w.Repo == RepoNone:
		return "There is no repository here."
	case w.Repo == RepoNested:
		return "Not known: the folder is not a repository of its own."
	case w.Repo == RepoNoGit:
		return "Not known: this workspace has no git."
	case w.NoCommit:
		return "No commit yet."
	case w.Rebase:
		return "A rebase is in progress; the commits are not counted."
	case w.Detached && !w.Commits.Known:
		return "Not known: the work is not on a branch."
	case w.NoBase || !w.Commits.Known:
		return "Not known: where the work began cannot be found."
	case w.Commits.Count == 0 && !w.Commits.Many:
		return "No commit since the work began."
	}
	s := number(w.Commits.Count, w.Commits.Many) + plural(w.Commits.Count, " commit", " commits") + " since the work began"
	if w.Commits.Many {
		s = number(w.Commits.Count, true) + " commits since the work began"
	}
	if len(w.Commits.Titles) > 0 {
		q := make([]string, len(w.Commits.Titles))
		for i, t := range w.Commits.Titles {
			q[i] = "“" + t + "”"
		}
		s += ": " + strings.Join(q, ", ")
	}
	return s + "."
}

// BranchSentence is the row "Branch".
func (w Work) BranchSentence() string {
	switch {
	case w.Repo != RepoOK:
		return "Not known"
	case w.Detached:
		return "No branch: the work is on a commit of its own."
	case w.Branch == "":
		return "Not known"
	}
	return w.Branch
}

// GitHubSentence is the row "On GitHub", from the publication record alone.
func (w Work) GitHubSentence() string {
	switch w.Pub {
	case PubNever:
		return "Not on GitHub: this work was never published."
	case PubSame:
		if w.Files.Known && w.Files.Count > 0 {
			return "The last commit is on GitHub; the files not committed are not."
		}
		return "Everything committed is on GitHub."
	case PubAhead:
		return number(w.Ahead, false) + plural(w.Ahead, " commit", " commits") + " came after what is on GitHub."
	case PubDiverge:
		return "What is on GitHub is not in this copy's history any more: the work was rewritten."
	}
	return "Not known"
}

// Sleeping is the sentence of the rows of a workspace that is not running and left no record of its own stop.
const Sleeping = "Not known while it sleeps"

// Chat is the sentence for Chat (D215): the next thing to ask of the agent, or "" when there is nothing to ask. project and agent are the names as the page shows them; agent is the display
// name ("Nightingale"). A repository that is not read, or whose rebase is going, asks nothing.
func Chat(project, agent string, w Work) string {
	project, agent = Clean(project, MaxNameRune), Clean(agent, MaxNameRune)
	if project == "" || agent == "" || w.Repo != RepoOK || w.Rebase {
		return ""
	}
	if w.Files.Known && (w.Files.Count > 0 || w.Files.Many || w.Files.Cut) {
		return "In " + project + ", ask " + agent + " to commit its changes."
	}
	if (w.Pub == PubNever && !w.NoCommit && w.Commits.Known && (w.Commits.Count > 0 || w.Commits.Many)) || w.Pub == PubAhead {
		return "In " + project + ", ask " + agent + " to publish " + agent + "'s branch."
	}
	return ""
}
