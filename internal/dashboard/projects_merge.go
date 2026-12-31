package dashboard

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// MRG-2 (task #2476, ADR-022 A4 sections 2, 3 and 5): the console's side of merging from Chat at level "ask". The Home page lists a request that waits as a thing that needs a person's yes, with
// Merge and Decline; the page of a project has the setting (off, or ask me each time) and the last requests. Everything here is text through html/template, the link to the files is built from
// the repository's own name, and a request that is not of the closed shapes is left out.

// ProjectMergeAsk is one request to merge as the Bridge tells it.
type ProjectMergeAsk struct {
	Project, Request, Workspace, Agent string
	Title, Head, Org, Repo             string
	State, Word, By                    string // State: pending, deciding, merged, declined, expired, failed or unknown; Word: the closed word of a failed one
	At, Expires                        string // RFC 3339
	PR, Files                          int
}

var (
	askRequestShape = regexp.MustCompile(`^[0-9a-f]{32}$`)
	askOrgShape     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,38}$`)
	askRepoShape    = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	askWordShape    = regexp.MustCompile(`^merge_[a-z_]{1,32}$`)
)

const (
	maxMergeAsks    = 10 // the requests a project's card lists
	maxMergeSeen    = 8  // the requests Home asks about
	mergeSettingTxt = "Merging pull requests from Chat. Off: Chat cannot merge. Ask me each time: when Chat wants to merge, Cirak shows you the request here and you press Merge or Decline."
	mergeBeforeTxt  = "Before every merge Cirak checks that the pull request is one it opened for this project; that the commit is the one it pushed and the one Chat named; that every check GitHub requires that Cirak can read has passed, and nothing it can read is failing or still running; that it is not a draft; that it changes nothing under .github/ and no CODEOWNERS file; that it goes into the default branch only; and that GitHub itself says it can be merged. If Cirak cannot find out any of this, it does not merge. Your press authorises the merge and skips none of these: they run again."
	mergeStolenTxt  = "What a tricked Chat could do with this on: ask. Nothing is merged without your press. What your press does: puts the agent's code on your default branch, where it runs in your repository's workflows with the repository's secrets, and it is what your next release builds. Read it first."
	mergeCannotTxt  = "What Cirak cannot see: whether your own account may skip the repository's rules. The token is yours: if your account can bypass the ruleset, a merge that the rules would stop for another person might go through. Take your account out of the ruleset's exceptions for the default branch, or leave this off."
)

func okAsk(a ProjectMergeAsk) bool {
	if !projectName(a.Project) || !askRequestShape.MatchString(a.Request) || !agentNameOK(a.Agent) || !agentNameOK(a.Workspace) || a.PR <= 0 || a.PR > 1<<31 || a.Files < 0 {
		return false
	}
	if !askOrgShape.MatchString(a.Org) || !askRepoShape.MatchString(a.Repo) || a.Repo == "." || a.Repo == ".." || len(a.Head) < 7 || len(a.Head) > 64 || len(capHex(a.Head)) < 7 {
		return false
	}
	if _, err := time.Parse(time.RFC3339, a.Expires); err != nil {
		return false
	}
	return true
}

// seeHref is the link to the files of the pull request, built from the repository's name and its number, never taken from GitHub.
func seeHref(a ProjectMergeAsk) string {
	return "https://github.com/" + a.Org + "/" + a.Repo + "/pull/" + strconv.Itoa(a.PR) + "/files"
}

func filesText(l i18n.Lang, n int) string {
	if n == 0 {
		return l.T("merge.files.none")
	}
	return l.N("count.file", clampInt(n, 0, 1<<20))
}

// filesIn is the count inside a sentence ("changes 3 files in cirak"): "no files" for none, never a capital.
func filesIn(l i18n.Lang, n int) string {
	if n == 0 {
		return l.T("merge.files.noneIn")
	}
	return filesText(l, n)
}

// askTitle is the pull request's title for a card: text, one line, cut.
func askTitle(l i18n.Lang, a ProjectMergeAsk) string {
	t := cleanJobTitle(a.Title)
	if t == "" {
		t = l.T("merge.title", a.PR)
	}
	return capText(t, 120)
}

type mergeAskView struct {
	Project, Request, Title, Sub, FilesText, SeeHref string
	Commit                                           string // the first 7 characters of the commit the click merges (FIX-2498, review #2499 P3-3)
	Face, Letter                                     string
	State, When, WhenISO                             string
	Pending                                          bool
	// Short and Checks (CONSOLE-FIT-7): the card says Short ("All checks passed. The pull request changes 3 files in cirak.") and nothing more; Checks (the long sentence) and the commit stand in a closed "What Cirak checks".
	Short, Checks string
	Shown         string    // CONSOLE-FIT-10: set by the open file of the Changes tab when its lines are of the commit the click merges
	Files         int       // the pull request's changed files (CONSOLE-FIT-3: the count of an agent's Changes tab when its session's model counted none)
	Lang          i18n.Lang // LANG-2b: the language of "What Cirak checks" and Decline; "" (English) on the Publishing card
}

// askView is a request in English: the Publishing card's (LANG-2a converts it).
func askView(a ProjectMergeAsk, now time.Time) mergeAskView { return askViewIn(i18n.EN, a, now) }

// askViewIn is a request in the page's language (LANG-2b): Home's merge row and an agent's Changes tab.
func askViewIn(l i18n.Lang, a ProjectMergeAsk, now time.Time) mergeAskView {
	v := mergeAskView{Project: a.Project, Request: a.Request, Title: askTitle(l, a), FilesText: filesText(l, a.Files), Lang: l, SeeHref: seeHref(a), Pending: a.State == "pending", Files: clampInt(a.Files, 0, 1<<20)}
	if c := capHex(a.Head); len(c) >= 7 {
		v.Commit = c[:7]
	}
	v.Face, v.Letter = agentFace(a.Agent)
	if t, err := time.Parse(time.RFC3339, a.At); err == nil {
		v.WhenISO, v.When = t.UTC().Format(time.RFC3339), t.UTC().Format("2006-01-02 15:04")+" UTC"
	}
	switch a.State {
	case "pending":
		v.State = l.T("merge.state.pending")
		v.Short = l.T("merge.short", filesIn(l, a.Files), capText(a.Repo, 64))
		v.Checks = l.T("merge.checks")
		v.Sub = l.T("merge.sub", filesIn(l, a.Files), capText(a.Repo, 64))
	case "deciding":
		v.State = l.T("merge.state.deciding")
	case "merged":
		v.State = l.T("merge.state.merged")
	case "declined":
		v.State = l.T("merge.state.declined")
	case "expired":
		v.State = l.T("merge.state.expired")
	case "unknown":
		v.State = l.T("merge.state.unknown")
	case "failed":
		v.State = l.T("merge.state.failed")
		if askWordShape.MatchString(a.Word) {
			v.State += ": " + strings.ReplaceAll(strings.TrimPrefix(a.Word, "merge_"), "_", " ")
		}
	default:
		v.State = ""
	}
	return v
}

type pubMergeView struct {
	Setting, Before, Stolen, Cannot string
	Level, Method                   string // "off" or "ask"; the method of ask
	Ask                             bool
	Pending, Done                   []mergeAskView
	FormOn, PublicOK                bool
	ProjectName                     string
}

func pubMergeViewOf(project string, p *ProjectPublish, formOn bool, now time.Time) *pubMergeView {
	if p == nil || !p.On {
		return nil
	}
	v := &pubMergeView{Setting: mergeSettingTxt, Before: mergeBeforeTxt, Stolen: mergeStolenTxt, Cannot: mergeCannotTxt, Level: "off", Method: "squash", FormOn: formOn}
	if p.Merge == "ask" {
		v.Level, v.Ask = "ask", true
		if p.MergeMethod == "merge" || p.MergeMethod == "rebase" {
			v.Method = p.MergeMethod
		}
	}
	n := 0
	for _, a := range p.Asks {
		a.Project = project // the page's own project: a request of another is never listed here
		if n == maxMergeAsks || !okAsk(a) {
			continue
		}
		n++
		if a.State == "pending" {
			v.Pending = append(v.Pending, askView(a, now))
		} else if askView(a, now).State != "" {
			v.Done = append(v.Done, askView(a, now))
		}
	}
	return v
}

// askWaits says a request waits for a person's yes now: pending, of the closed shapes, and not expired. Home and an agent's Changes tab (CONSOLE-FIT-3) both ask it, so a request
// is offered by the same rules wherever its buttons stand.
func askWaits(a ProjectMergeAsk, now time.Time) bool {
	if a.State != "pending" || !okAsk(a) {
		return false
	}
	exp, err := time.Parse(time.RFC3339, a.Expires)
	return err == nil && now.Before(exp)
}

// agentAsk is the newest request that waits for the agent's yes in this project and workspace, nil when none: what its Changes tab offers.
func agentAsk(l i18n.Lang, m ProjectPagesModel, project, ws, agent string, now time.Time) *mergeAskView {
	var best *ProjectMergeAsk
	for i := range m.Merges {
		a := m.Merges[i]
		if a.Project != project || a.Workspace != ws || a.Agent != agent || !askWaits(a, now) {
			continue
		}
		if best == nil || a.At > best.At {
			best = &m.Merges[i]
		}
	}
	if best == nil {
		return nil
	}
	v := askViewIn(l, *best, now)
	return &v
}

// homeMerges are the requests that wait for a yes, as the things Home asks about: the agent's face, the pull request's title, what Cirak checked, and Merge, Decline and the link to the files.
func homeMerges(l i18n.Lang, m ProjectPagesModel, now time.Time) (out []homeNeed, total int) {
	for _, a := range m.Merges {
		if !askWaits(a, now) {
			continue
		}
		total++
		if len(out) >= maxHomeNeeds {
			continue
		}
		v := askViewIn(l, a, now)
		n := homeNeed{Title: v.Title, Sub: v.Sub, Merge: &homeMerge{Project: a.Project, Request: a.Request, SeeHref: v.SeeHref, FilesText: v.FilesText, Commit: v.Commit, Checks: v.Checks, Lang: l}}
		n.Sub = v.Short
		n.FaceSrc, n.Letter = v.Face, v.Letter
		if n.FaceSrc == "" && n.Letter == "" {
			n.Letter = "!"
		}
		out = append(out, n)
	}
	return out, total
}
