package main

import (
	"context"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// LOGIN-ENDED (#2951): the one record of the logins that ended is the runner's and the dashboard's.
func TestTheDashboardReadsTheLoginsTheRunnerRecords(t *testing.T) {
	l := claudecode.NewLoginEnds()
	l.Mark(claudecode.LoginContainer, time.Unix(20, 0))
	l.Mark(claudecode.LoginHost, time.Unix(10, 0))
	got := endedLogins{l}.EndedLogins(context.Background())
	if len(got) != 2 || got[0] != "host" || got[1] != "container" {
		t.Errorf("the ended logins, oldest first: %v", got)
	}
	if bridgeLogins == nil {
		t.Fatal("there is no record")
	}
	if got := (endedLogins{nil}).EndedLogins(context.Background()); len(got) != 0 {
		t.Errorf("a nil record said %v", got)
	}
}
