package acceptance

import (
	"context"
	"errors"
)

// SURunner starts the caller's own claude directly (no wrapper, no sudo) with the scrubbed single-user environment. Every
// argv is checked by Check before the process starts; a refused argv never runs.
type SURunner struct {
	Command string
	Env     []string
	Check   func(args []string) error
}

// Run implements Runner.
func (r SURunner) Run(ctx context.Context, inv Invocation) (Result, error) {
	res := Result{ExitCode: -1, InitAt: -1, ResultAt: -1, ExitAt: -1}
	if r.Command == "" || r.Check == nil {
		return res, errors.New("acceptance: the single-user runner is not configured")
	}
	if err := r.Check(inv.Args); err != nil {
		return res, err
	}
	return runProcess(ctx, r.Command, inv, append([]string(nil), r.Env...))
}
