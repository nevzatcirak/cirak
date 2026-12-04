package dashboard

import (
	"context"
	"time"
)

// ADR-033 section 2 / S1: the Projects page (S6) reads the registry through a SEPARATE read-only interface that the dashboard takes IN ADDITION to Source.
// Source's method set (the ADR-023 T11 proof that the dashboard cannot mutate) is unchanged; ProjectsSource's own method set is pinned by a test and
// carries no write method.

// ProjectRow is one project as the dashboard may show it: the registry entry only, no path, no URL and no credential reference.
type ProjectRow struct {
	Name              string
	Remote            string
	Harnesses         []string
	TrustInstructions bool
	State             string
	CreatedAt         time.Time
}

// ProjectsSource is the read-only registry reader of the dashboard.
type ProjectsSource interface {
	Projects(ctx context.Context) ([]ProjectRow, error)
}
