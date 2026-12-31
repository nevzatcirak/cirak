package claudecode

import "context"

type jobLimitsKey struct{}

// JobLimits are the limits a caller names for ONE job (RUN-LIMITS, #2773): at most this many turns and minutes; zero is "the session's own". The MCP layer has already checked them
// against the session's limits; the runner only ever lowers a run's limits with them.
type JobLimits struct{ MaxTurns, MaxMinutes int }

// WithJobLimits carries the limits of one job to the executor with the call's context.
func WithJobLimits(ctx context.Context, j JobLimits) context.Context {
	if j == (JobLimits{}) {
		return ctx
	}
	return context.WithValue(ctx, jobLimitsKey{}, j)
}

// JobLimitsFrom returns the limits carried by WithJobLimits, or the zero value.
func JobLimitsFrom(ctx context.Context) JobLimits {
	j, _ := ctx.Value(jobLimitsKey{}).(JobLimits)
	return j
}
