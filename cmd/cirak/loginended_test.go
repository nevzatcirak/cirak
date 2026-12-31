package main

import (
	"context"
	"os"
	"strings"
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

// Both runners of the Claude harness, the host's and the single_user one, are given the one record (a source pin: the single_user config needs a whole host to build).
func TestBothClaudeRunnersAreGivenTheBridgesRecordOfEndedLogins(t *testing.T) {
	b, err := os.ReadFile("claude.go")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), "cfg.Runner.LoginEnds = bridgeLogins"); n != 2 {
		t.Errorf("claude.go gives the record to %d runner configs, want 2", n)
	}
}

// The dashboard is given the same record (a source pin: the dashboard's options are built with the whole process).
func TestTheDashboardIsGivenTheBridgesRecordOfEndedLogins(t *testing.T) {
	b, err := os.ReadFile("dashboard.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "Logins: endedLogins{bridgeLogins}") {
		t.Error("dashboard.go does not give the dashboard the Bridge's record of ended logins")
	}
}
