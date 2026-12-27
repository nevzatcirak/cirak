// Package wsbind is ADR-022 A1 WP1 (task #1810, D114, D117): the binding of a workspace to a project the Bridge has cloned. A binding is the workspace record itself (workspace.Binding):
// the project's registry name, the registry's remote when it was bound, and the identity of the project directory then. This package decides whether a binding is still admitted, and
// resolves a project name to what a new binding records. It starts nothing and writes nothing.
//
// A project is never a path from a request: the root of a bound workspace is always <projects.clone_root>/<name> with a name that passes projects.ValidName and is in the registry.
package wsbind

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// The closed reasons of a refusal. They are told to a client and written to the audit line as they are: never a path, a URL or a daemon's text.
const (
	ReasonName        = "project_name"           // not a valid project name
	ReasonUnknown     = "project_unknown"        // not in the registry
	ReasonState       = "project_state"          // not cloned (cloning, clone_failed, registered, paused)
	ReasonRemote      = "project_remote"         // its remote is not allowed by projects.remote_allow
	ReasonRemoteMoved = "project_remote_changed" // the registry names another remote than the binding recorded
	ReasonCloneRoot   = "project_clone_root"     // projects.clone_root is not the safe directory it must be
	ReasonRootUnsafe  = "project_root_unsafe"    // the project directory is missing, a link, not a directory or not the service user's
	ReasonRootChanged = "root_replaced"          // the project directory is another directory than the one bound (deleted and cloned again, or replaced)
	ReasonRoot        = "project_root"           // the record's root is not <clone_root>/<project>
	ReasonRecord      = "project_not_live"       // the workspace record is deleted or failed
	ReasonUnavailable = "project_unavailable"    // the registry or the records could not be read
)

// ErrNotBound means no workspace record is bound at the root asked about.
var ErrNotBound = errors.New("wsbind: no workspace is bound at this root")

// Refusal is a closed refusal of the binding rules.
type Refusal struct{ Reason string }

func (e *Refusal) Error() string { return "project binding refused: " + e.Reason }

func refuse(reason string) error { return &Refusal{Reason: reason} }

// ReasonOf is the closed word of an error of this package, or ReasonUnavailable for any other error (the text of another error is never told).
func ReasonOf(err error) string {
	var r *Refusal
	if errors.As(err, &r) {
		return r.Reason
	}
	return ReasonUnavailable
}

// Registry is the projects registry as the binding reads it (projects.Registry).
type Registry interface {
	Get(name string) (projects.Entry, bool)
}

// Records is the workspace registry as the binding reads it (workspace.Registry).
type Records interface {
	List(ctx context.Context) ([]workspace.Record, error)
}

// Identity returns the device and inode of <cloneRoot>/<name> after checking that the clone root and the project directory are the safe real directories they must be. A test replaces it.
type Identity func(cloneRoot, name string) (dev, ino uint64, err error)

// Binder decides the binding rules over the projects registry, the workspace records and the file system.
type Binder struct {
	cloneRoot   string
	remoteAllow []string
	reg         Registry
	recs        Records
	identity    Identity
}

// New builds a Binder. cloneRoot is projects.clone_root (absolute, clean) and remoteAllow is projects.remote_allow; identity nil means the real file system (identity_unix.go).
func New(cloneRoot string, remoteAllow []string, reg Registry, recs Records, identity Identity) *Binder {
	if identity == nil {
		identity = fsIdentity
	}
	return &Binder{cloneRoot: cloneRoot, remoteAllow: append([]string(nil), remoteAllow...), reg: reg, recs: recs, identity: identity}
}

// RootOf is the root of the workspace of a project: always <clone_root>/<name>, never a path from a request. The name must be valid.
func (b *Binder) RootOf(name string) (string, error) {
	if projects.ValidName(name) != nil {
		return "", refuse(ReasonName)
	}
	return filepath.Join(b.cloneRoot, name), nil
}

// NameOf is the project name of a root that is directly under projects.clone_root, or false.
func (b *Binder) NameOf(root string) (string, bool) {
	if root == "" || filepath.Clean(root) != root || filepath.Dir(root) != b.cloneRoot {
		return "", false
	}
	name := filepath.Base(root)
	if projects.ValidName(name) != nil {
		return "", false
	}
	return name, true
}

// Candidate is what a new binding records.
type Candidate struct {
	Root    string
	Binding workspace.Binding
}

// Resolve checks a project name against the rules of a binding and returns what to record: a valid name, in the registry, cloned, whose remote still passes projects.remote_allow, whose
// directory is the safe real directory directly under the clone root. Every refusal is closed.
func (b *Binder) Resolve(name string) (Candidate, error) {
	root, err := b.RootOf(name)
	if err != nil {
		return Candidate{}, err
	}
	if b.reg == nil {
		return Candidate{}, refuse(ReasonUnavailable)
	}
	e, ok := b.reg.Get(name)
	if !ok {
		return Candidate{}, refuse(ReasonUnknown)
	}
	if e.State != projects.StateCloned && e.State != projects.StateSessionReady {
		return Candidate{}, refuse(ReasonState)
	}
	rem, err := projects.ParseRemote(e.Remote, b.remoteAllow)
	if err != nil {
		return Candidate{}, refuse(ReasonRemote)
	}
	dev, ino, err := b.identity(b.cloneRoot, name)
	if err != nil {
		var r *Refusal
		if errors.As(err, &r) {
			return Candidate{}, err
		}
		return Candidate{}, refuse(ReasonRootUnsafe)
	}
	return Candidate{Root: root, Binding: workspace.Binding{Project: name, Remote: rem.String(), Dev: dev, Ino: ino}}, nil
}

// Admit says whether the bound workspace of a record is still admitted, right now: the record is live; its root is <clone_root>/<project>; the registry entry of the project is cloned, its
// remote still allowed and the one the binding recorded; and the project directory is the same directory as when it was bound. A project that fails is inert: refused with a closed word, the
// record stays until its workspace is deleted.
func (b *Binder) Admit(rec workspace.Record) error {
	if !rec.Binding.Bound() {
		return ErrNotBound
	}
	if rec.Status == workspace.StatusDeleted || rec.Status == workspace.StatusFailed {
		return refuse(ReasonRecord)
	}
	root, err := b.RootOf(rec.Binding.Project)
	if err != nil {
		return err
	}
	if rec.Root != root {
		return refuse(ReasonRoot)
	}
	c, err := b.Resolve(rec.Binding.Project)
	if err != nil {
		return err
	}
	if c.Binding.Remote != rec.Binding.Remote {
		return refuse(ReasonRemoteMoved)
	}
	if c.Binding.Dev != rec.Binding.Dev || c.Binding.Ino != rec.Binding.Ino {
		return refuse(ReasonRootChanged)
	}
	return nil
}

// Lookup finds the record bound at root and says whether it is admitted. ErrNotBound: no record is bound at that root (it is a root for another rule to decide). A record that is bound but
// not admitted is returned with the closed refusal, so the caller can tell the person why. A project with several workspaces (ADR-022 A2 slice 2) answers with its `main` when it has one,
// else with its first other name in the records' order: the admission is the project's (its remote and its directory), the same for every name.
func (b *Binder) Lookup(ctx context.Context, root string) (workspace.Record, error) {
	all, err := b.LookupAll(ctx, root)
	if err != nil {
		return workspace.Record{}, err
	}
	for _, r := range all {
		if r.Binding.Workspace == "" {
			return r, b.Admit(r)
		}
	}
	return all[0], b.Admit(all[0])
}

// LookupAll is every live record bound at root, one per workspace name (SPLIT-1), in the records' order, not admitted (the caller asks Admit). ErrNotBound: none.
func (b *Binder) LookupAll(ctx context.Context, root string) ([]workspace.Record, error) {
	if _, ok := b.NameOf(root); !ok {
		return nil, ErrNotBound
	}
	if b.recs == nil {
		return nil, refuse(ReasonUnavailable)
	}
	list, err := b.recs.List(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, refuse(ReasonUnavailable)
	}
	var out []workspace.Record
	for _, r := range list {
		if r.Binding.Bound() && r.Root == root && r.Status != workspace.StatusDeleted { // a deleted workspace is a tombstone: its binding is released (WS-DELETE, task #1973)
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return nil, ErrNotBound
	}
	return out, nil
}

// RecordsBound is the one bound of a read of the workspace records by this package (RootOfID, BoundRoots, BoundIDs): review #1847 P3-W1-1, one constant, not two.
const RecordsBound = 2 * time.Second

// RootOfID is the root of the bound workspace with this ID, from the records, or false. It is for counting sessions under their root (create_session's caps): an inert binding still
// has its root, so its sessions are still counted.
func (b *Binder) RootOfID(id workspace.ID) (string, bool) {
	if b.recs == nil {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), RecordsBound)
	defer cancel()
	list, err := b.recs.List(ctx)
	if err != nil {
		return "", false
	}
	for _, r := range list {
		if r.ID == id && r.Binding.Bound() && r.Status != workspace.StatusDeleted {
			if _, ok := b.NameOf(r.Root); ok {
				return r.Root, true
			}
		}
	}
	return "", false
}

// BoundRoots is the root of every bound workspace that is not deleted, by workspace ID, read once from the records (bounded by ctx). Nothing is admitted by it: it is for counting
// sessions under their root. A read that fails is an error, so a cap that cannot be established fails closed instead of leaving bound sessions uncounted.
func (b *Binder) BoundRoots(ctx context.Context) (map[workspace.ID]string, error) {
	out := map[workspace.ID]string{}
	if b.recs == nil {
		return out, nil
	}
	cctx, cancel := context.WithTimeout(ctx, RecordsBound)
	defer cancel()
	list, err := b.recs.List(cctx)
	if err != nil {
		return nil, refuse(ReasonUnavailable)
	}
	for _, r := range list {
		if r.Binding.Bound() && r.Status != workspace.StatusDeleted {
			if _, ok := b.NameOf(r.Root); ok {
				out[r.ID] = r.Root
			}
		}
	}
	return out, nil
}

// BoundIDs is the ID of every workspace whose record carries a binding and is not deleted, read once (bounded by ctx and RecordsBound). Unlike BoundRoots it does NOT ask whether the
// record's root is still a valid project directory: it is for a refusal (the start guard of a workspace whose seed is not done, ADR-022 A1 D120), where a record that is bound but no
// longer admitted must still be held, never let go. A read that fails is an error: the caller refuses.
func (b *Binder) BoundIDs(ctx context.Context) (map[workspace.ID]bool, error) {
	out := map[workspace.ID]bool{}
	if b.recs == nil {
		return out, nil
	}
	cctx, cancel := context.WithTimeout(ctx, RecordsBound)
	defer cancel()
	list, err := b.recs.List(cctx)
	if err != nil {
		return nil, refuse(ReasonUnavailable)
	}
	for _, r := range list {
		if r.Binding.Bound() && r.Status != workspace.StatusDeleted {
			out[r.ID] = true
		}
	}
	return out, nil
}
