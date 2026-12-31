package main

import (
	"context"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// LOGIN-ENDED (#2951): the one record of the Claude logins that ended, shared by the runner that learns it and the pages that say it.
var bridgeLogins = claudecode.NewLoginEnds()

// endedLogins is the dashboard's read of bridgeLogins (dashboard.LoginsSource).
type endedLogins struct{ l *claudecode.LoginEnds }

func (e endedLogins) EndedLogins(context.Context) []string {
	var out []string
	for _, x := range e.l.Ended() {
		out = append(out, x.Login)
	}
	return out
}
