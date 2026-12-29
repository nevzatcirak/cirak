package execution

import (
	"context"

	"github.com/nevzatcirak/cirak/internal/owner"
)

type ownerKey struct{}

// WithOwner puts the owner a new execution will carry into the context of the call that submits it (ADR-044 P1). The Chat server sets it once per call, from the person.
func WithOwner(ctx context.Context, person string) context.Context {
	return context.WithValue(ctx, ownerKey{}, person)
}

// ownerFrom is what an execution stores for the owner in ctx: nothing for the fixed owner (a record of today is byte-identical to one of before), the person otherwise.
func ownerFrom(ctx context.Context) string {
	p, _ := ctx.Value(ownerKey{}).(string)
	return owner.Stored(owner.Read(p))
}

// OwnerOf is the owner of an execution record (the fixed owner for one that stores none), and false for an id that is not held.
func (m *Manager) OwnerOf(id string) (string, bool) {
	x, err := m.find(id)
	if err != nil {
		return "", false
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	return owner.Read(x.view.owner), true
}

// SetOwner records the owner of an execution as a record stores it ("" is the fixed owner). It is a method, the field unexported, so that no schema and no JSON of a tool carries it.
func (e *Execution) SetOwner(o string) { e.owner = owner.Stored(owner.Read(o)) }

// OwnerStored is what the record stores for its owner: "" for the fixed owner.
func (e Execution) OwnerStored() string { return e.owner }
