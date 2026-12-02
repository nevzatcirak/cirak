package claudecode

import "context"

type admittedKey struct{}

// WithAdmitted returns a context that carries the chain a root admission resolved in the SAME call, so the runner does not
// resolve the session a second time (ADR-021 A1 section 3.3 item 9: one budget per call). It is not remembered anywhere: the
// value dies with the context, and the runner still rechecks the whole chain before exec.
func WithAdmitted(ctx context.Context, a *Admitted) context.Context {
	if a == nil {
		return ctx
	}
	return context.WithValue(ctx, admittedKey{}, a)
}

// AdmittedFrom returns the chain carried by WithAdmitted, or nil.
func AdmittedFrom(ctx context.Context) *Admitted {
	a, _ := ctx.Value(admittedKey{}).(*Admitted)
	return a
}
