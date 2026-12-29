package access

import "context"

// Kind is the sort of record a thing is: the records ADR-044 P1 gives an owner.
type Kind string

// The kinds of record that have an owner.
const (
	KindSession   Kind = "session"
	KindExecution Kind = "execution"
	KindWorkspace Kind = "workspace"
	KindMessage   Kind = "message"
	KindProject   Kind = "project" // a project (or its workspace, or a root): the thing a tool that starts, onboards or publishes names
	KindAudit     Kind = "audit"
)

// Owners is the owner of a record by kind and id ("" is the fixed owner: a record that stores none). It is the one lookup every list and every by-id read asks (ADR-044 P1):
// the later slice P2 fills it from the people store; today it answers from the records themselves or the fixed owner.
type Owners func(kind Kind, id string) string

// Fixed is the Owners of a Bridge with one person: everything belongs to the fixed owner.
func Fixed(Kind, string) string { return "" }

type personKey struct{}

// WithPerson puts the person a request is made by into its context. The gate and the Chat server decide the person once; nothing below them reads who the request says it is.
func WithPerson(ctx context.Context, person string) context.Context {
	return context.WithValue(ctx, personKey{}, person)
}

// PersonFrom is the person of a context, and false when none was set: a caller that finds none shows nothing (closed by default).
func PersonFrom(ctx context.Context) (string, bool) {
	p, ok := ctx.Value(personKey{}).(string)
	return p, ok && p != ""
}

// Sees says person may see the record of kind and id on row. It is Visible over Owners; a nil Owners is the fixed owner.
func (o Owners) Sees(person string, kind Kind, id string, row Row) bool {
	own := ""
	if o != nil {
		own = o(kind, id)
	}
	return Visible(person, own, row)
}

// Own says person is the owner of a record that names thingOwner ("" is the fixed owner). It is the strict question (no administrator, no manager): the audit lines of an owner are read
// by that owner only until a task decides how an opening by somebody else is written (ADR-044 section 2, condition 4: no cross-owner read).
func Own(person, thingOwner string) bool {
	if thingOwner == "" {
		thingOwner = fixed
	}
	return person != "" && person == thingOwner
}
