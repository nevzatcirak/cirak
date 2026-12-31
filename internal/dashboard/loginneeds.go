package dashboard

import (
	"context"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// LOGIN-ENDED (#2951): Home says, once for each Claude login that ended and not once for each agent that used it, that something waits for the person.

// LoginsSource lists the Claude logins that ended and have not been seen to work since, as closed words ("host", "worker", "container"), oldest first. It carries no write method.
type LoginsSource interface {
	EndedLogins(ctx context.Context) []string
}

// loginWords are the logins Home knows how to say; any other word of a source is not shown.
var loginWords = map[string]bool{"host": true, "worker": true, "container": true}

// loginNeeds are the needs for the logins that ended, one for each, in the page's language.
func (d *dash) loginNeeds(ctx context.Context, l i18n.Lang) []homeNeed {
	if d.logins == nil {
		return nil
	}
	var out []homeNeed
	seen := map[string]bool{}
	for _, w := range d.logins.EndedLogins(ctx) {
		if !loginWords[w] || seen[w] {
			continue
		}
		seen[w] = true
		out = append(out, homeNeed{Letter: "!", Title: l.T("home.need.login." + w), Sub: l.T("home.need.login.sub." + w)})
	}
	return out
}
