package dashboard

import (
	"regexp"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// CLEAN-UP-REQUEST (task #2780): Home lists a request from Chat to clean something up as a thing that needs a person's yes, with Remove and No. Everything here is text through html/template; a
// request that is not of the closed shapes is left out. The facts (what goes, what stays, what stands against it) are read by the source when the page opens, never kept from the day of the request.

// CleanupAsk is one request to clean up as the Bridge tells it, with the facts read afresh.
type CleanupAsk struct {
	Request, Kind, Target, Caller string
	Reason                        string // the asker's text: shown as text, never as markup
	Goes, Stays, Against          []string
	State                         string // pending, ...: only a pending one waits
	Expires                       string // RFC 3339
}

var (
	cleanupRequestShape = regexp.MustCompile(`^[0-9a-f]{32}$`)
	cleanupTargetShape  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}(/[A-Za-z0-9][A-Za-z0-9._-]{0,63})?$`)
	cleanupCallerShape  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`)
)

const (
	maxCleanupLines = 8   // lines of each list a card shows
	maxCleanupLine  = 160 // bytes of one line
)

func okCleanup(a CleanupAsk) bool {
	if !cleanupRequestShape.MatchString(a.Request) || !cleanupTargetShape.MatchString(a.Target) || !cleanupCallerShape.MatchString(a.Caller) {
		return false
	}
	switch a.Kind {
	case "agent", "workspace", "project":
	default:
		return false
	}
	_, err := time.Parse(time.RFC3339, a.Expires)
	return err == nil
}

func cleanupWaits(a CleanupAsk, now time.Time) bool {
	if a.State != "pending" || !okCleanup(a) {
		return false
	}
	t, _ := time.Parse(time.RFC3339, a.Expires)
	return now.Before(t)
}

func cleanupLines(in []string) []string {
	out := []string{}
	for _, s := range in {
		if len(out) == maxCleanupLines {
			break
		}
		if s = capText(cleanJobTitle(s), maxCleanupLine); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// homeCleanup is what a request to clean up adds to a need.
type homeCleanup struct {
	Kind, Request, By, Reason, Ends string
	Goes, Stays, Against            []string
}

// homeCleanups are the requests that wait for a yes, as the things Home asks about: who asked, why (as text), what goes, what stays, what stands against it, and Remove and No.
func homeCleanups(l i18n.Lang, m ProjectPagesModel, now time.Time) (out []homeNeed, total int) {
	for _, a := range m.Cleanups {
		if !cleanupWaits(a, now) {
			continue
		}
		total++
		if len(out) >= maxHomeNeeds {
			continue
		}
		ends, _ := time.Parse(time.RFC3339, a.Expires)
		c := &homeCleanup{Kind: a.Kind, Request: a.Request, By: a.Caller, Reason: capText(cleanJobTitle(a.Reason), 200), Ends: ends.UTC().Format("2006-01-02 15:04") + " UTC",
			Goes: cleanupLines(a.Goes), Stays: cleanupLines(a.Stays), Against: cleanupLines(a.Against)}
		out = append(out, homeNeed{Title: l.T("home.cleanup."+a.Kind, a.Target), Letter: "!", Cleanup: c})
	}
	return out, total
}
