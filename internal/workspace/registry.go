package workspace

import (
	"context"
	"errors"
	"regexp"
	"sync"
	"time"
)

// ADR-038 section 6.4 (W1): the registry is the provider-neutral face of workspaces.json. A state file that is unreadable or corrupt refuses every
// workspace operation (fail closed, with a closed reason and never the file's text) and leaves host roots unaffected: a host root never reads it.

// Binding is ADR-022 A1's binding of a workspace to a cloned project (WP1, task #1810): the project's name, the registry's `remote` when it was bound and the identity of the project
// directory then. The zero value means none: the workspace is the one of a configured templated root.
type Binding struct {
	Project string // the registry name; the root is always <projects.clone_root>/<Project>
	Remote  string // "<org>/<repo>" as the registry held it when the project was bound
	Dev     uint64 // st_dev and st_ino of the project directory when it was bound
	Ino     uint64
	// Workspace is the workspace's name in its project (ADR-022 A2 3.1, SPLIT-1): empty is `main`, which every earlier record is; a project's several workspaces share Project, Remote and
	// the directory's identity, and differ here. The name is part of the binding's identity: a record found under a fixed id must carry the name asked for.
	Workspace string
}

// MainWorkspace is the name of a project's first workspace (ADR-022 A2 3.1): the one an empty Binding.Workspace means.
const MainWorkspace = "main"

// Name is the workspace's name in its project: Workspace, or `main` when it is empty.
func (b Binding) Name() string {
	if b.Workspace == "" {
		return MainWorkspace
	}
	return b.Workspace
}

// Bound reports whether the workspace is bound to a project.
func (b Binding) Bound() bool { return b.Project != "" }

// Record is one stored workspace.
type Record struct {
	ID        ID
	Template  string
	Root      string
	Worker    string
	Status    Status
	CreatedAt time.Time
	UpdatedAt time.Time
	Receipt   string
	// ADR-038 A2 HP2: the profile the workspace was rendered from, its version then, and the names of the files bound into it under /run/secrets (never a value). Empty/zero: no profile was rendered.
	Profile        string
	ProfileVersion int
	ProfileFiles   []string
	// ADR-022 A1 WP1: the binding to a cloned project; the zero value for the workspace of a configured templated root.
	Binding Binding
	// Limits are the limits the workspace's container was made with (LIMITS-1, ADR-022 A2 section 5.1): the values applied, not the project's wish. The zero value is a workspace made
	// before them, whose container carries its template's.
	Limits Limits
	// Chosen is what Chat chose for the workspace when it was made (RESOURCES-BY-JOB, task #2781): each field at most the project's ceiling, 0 not chosen. The zero value is no choice:
	// the project's values count, as before.
	Chosen Choice
	// Owner is the workspace's owner as the record states it (ADR-044 P2): empty is the fixed owner.
	Owner string
}

// ErrNoRecord is a RecordUpdater's answer for an ID it does not hold.
var ErrNoRecord = errors.New("no such workspace record")

// StateStore is the persistent store of records; internal/overlay's Store is the production one (wired by the first provider that creates workspaces).
type StateStore interface {
	Records(ctx context.Context) ([]Record, error)
	Put(ctx context.Context, r Record) error
	Remove(ctx context.Context, id ID) error
}

// RecordUpdater is a StateStore that changes one record under its own write lock, the one its Put and Remove take (FIX-2865): the overlay store's adapter is one.
type RecordUpdater interface {
	UpdateRecord(ctx context.Context, id ID, change func(*Record) error) (Record, error)
}

// Registry fails closed over a StateStore.
type Registry struct {
	st StateStore
	mu sync.Mutex // Update's read and write over a store that is no RecordUpdater, one at a time
}

// NewRegistry wraps a store.
func NewRegistry(st StateStore) *Registry { return &Registry{st: st} }

func unavailable() error { return &Error{Code: CodeUpstream, Reason: ReasonUnavailable} }

// ForRoot is the gate of a lifecycle root: a host root (no template) passes without reading the state file; a templated root needs the file readable.
func (r *Registry) ForRoot(ctx context.Context, template string) error {
	if template == "" {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := r.st.Records(ctx); err != nil {
		return unavailable()
	}
	return nil
}

// List returns every record.
func (r *Registry) List(ctx context.Context) ([]Record, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	recs, err := r.st.Records(ctx)
	if err != nil {
		return nil, unavailable()
	}
	return recs, nil
}

// Get returns one record.
func (r *Registry) Get(ctx context.Context, id ID) (Record, error) {
	recs, err := r.List(ctx)
	if err != nil {
		return Record{}, err
	}
	for _, x := range recs {
		if x.ID == id {
			return x, nil
		}
	}
	return Record{}, &Error{Code: CodeForbidden, Reason: ReasonUnknown}
}

var recordTemplate = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

func validRecord(x Record) bool {
	switch x.Status {
	case StatusCreating, StatusRunning, StatusStopped, StatusDormant, StatusDeleted, StatusFailed:
	default:
		return false
	}
	return ValidID(string(x.ID)) && recordTemplate.MatchString(x.Template) && cleanAbs(x.Root) && !x.CreatedAt.IsZero() && !x.UpdatedAt.Before(x.CreatedAt) && validLimits(x.Limits)
}

// validLimits accepts no limits, or all four fields from 1 to the bound in code.
func validLimits(l Limits) bool {
	if l.IsZero() {
		return true
	}
	return l.MemoryMiB >= 1 && l.MemoryMiB <= maxMemoryMiB && l.CPUs >= 1 && l.CPUs <= maxCPUs && l.PIDs >= 1 && l.PIDs <= maxPIDs && l.DiskGiB >= 1 && l.DiskGiB <= maxDiskGiB
}

// Put validates and stores a record.
func (r *Registry) Put(ctx context.Context, x Record) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validRecord(x) {
		return &Error{Code: CodeInvalid, Reason: ReasonInvalidSpec}
	}
	if err := r.st.Put(ctx, x); err != nil {
		return unavailable()
	}
	return nil
}

// Update changes one record as the store has it now (FIX-2865, D's P2-3 in #2880): it reads the record, lets change alter it and stores the result, under the store's own write lock
// when the store is a RecordUpdater (the production one), so a field another writer set before is kept and a record removed before is not written back (ReasonUnknown). An error of
// change, or an invalid result, writes nothing. Over another store the read and the write are one step only against other Updates.
func (r *Registry) Update(ctx context.Context, id ID, change func(*Record) error) (Record, error) {
	if err := ctx.Err(); err != nil {
		return Record{}, err
	}
	if u, ok := r.st.(RecordUpdater); ok {
		var refused error
		x, err := u.UpdateRecord(ctx, id, func(x *Record) error {
			if err := change(x); err != nil {
				refused = err
				return err
			}
			if x.ID != id || !validRecord(*x) {
				refused = &Error{Code: CodeInvalid, Reason: ReasonInvalidSpec}
				return refused
			}
			return nil
		})
		switch {
		case refused != nil:
			return Record{}, refused
		case errors.Is(err, ErrNoRecord):
			return Record{}, &Error{Code: CodeForbidden, Reason: ReasonUnknown}
		case err != nil:
			return Record{}, unavailable()
		}
		return x, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	recs, err := r.st.Records(ctx)
	if err != nil {
		return Record{}, unavailable()
	}
	for _, x := range recs {
		if x.ID != id {
			continue
		}
		if err := change(&x); err != nil {
			return Record{}, err
		}
		if x.ID != id || !validRecord(x) {
			return Record{}, &Error{Code: CodeInvalid, Reason: ReasonInvalidSpec}
		}
		if err := r.st.Put(ctx, x); err != nil {
			return Record{}, unavailable()
		}
		return x, nil
	}
	return Record{}, &Error{Code: CodeForbidden, Reason: ReasonUnknown}
}

// Remove deletes a record.
func (r *Registry) Remove(ctx context.Context, id ID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !ValidID(string(id)) {
		return &Error{Code: CodeInvalid, Reason: ReasonInvalidSpec}
	}
	if err := r.st.Remove(ctx, id); err != nil {
		return unavailable()
	}
	return nil
}
