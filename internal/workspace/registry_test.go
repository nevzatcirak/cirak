package workspace

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// ADR-038 section 6.4 (W1): a state file that is unreadable or corrupt refuses every workspace operation (fail closed) and leaves host roots unaffected.

type memState struct {
	recs  map[ID]Record
	err   error
	calls int
}

func (m *memState) Records(context.Context) ([]Record, error) {
	m.calls++
	if m.err != nil {
		return nil, m.err
	}
	out := make([]Record, 0, len(m.recs))
	for _, r := range m.recs {
		out = append(out, r)
	}
	return out, nil
}
func (m *memState) Put(_ context.Context, r Record) error {
	m.calls++
	if m.err != nil {
		return m.err
	}
	if m.recs == nil {
		m.recs = map[ID]Record{}
	}
	m.recs[r.ID] = r
	return nil
}
func (m *memState) Remove(_ context.Context, id ID) error {
	m.calls++
	if m.err != nil {
		return m.err
	}
	delete(m.recs, id)
	return nil
}

func rec(id ID) Record {
	t0 := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	return Record{ID: id, Template: "go-worker", Root: "/srv/work/proj", Worker: "w1", Status: StatusRunning, CreatedAt: t0, UpdatedAt: t0}
}

func TestACorruptStateRefusesEveryWorkspaceOperationButNotHostRoots(t *testing.T) {
	ctx := context.Background()
	st := &memState{err: errors.New("workspaces.json is invalid: SECRETDETAIL")}
	r := NewRegistry(st)
	// a host root (no template) never touches the state file
	if err := r.ForRoot(ctx, ""); err != nil {
		t.Fatalf("a host root: %v", err)
	}
	if st.calls != 0 {
		t.Fatalf("a host root read the state file %d times", st.calls)
	}
	// every operation that depends on the file refuses, with a closed reason and never the file's own text
	checks := map[string]func() error{
		"for root": func() error { return r.ForRoot(ctx, "go-worker") },
		"list":     func() error { _, err := r.List(ctx); return err },
		"get":      func() error { _, err := r.Get(ctx, goodID); return err },
		"put":      func() error { return r.Put(ctx, rec(goodID)) },
		"remove":   func() error { return r.Remove(ctx, goodID) },
	}
	for name, f := range checks {
		err := f()
		wantError(t, err, CodeUpstream, ReasonUnavailable)
		if strings.Contains(err.Error(), "SECRETDETAIL") {
			t.Errorf("%s: the file's text leaked: %v", name, err)
		}
	}
}

func TestAHealthyStateServesTheOperations(t *testing.T) {
	ctx := context.Background()
	st := &memState{}
	r := NewRegistry(st)
	if err := r.ForRoot(ctx, "go-worker"); err != nil {
		t.Fatal(err)
	}
	if err := r.Put(ctx, rec(goodID)); err != nil {
		t.Fatal(err)
	}
	got, err := r.Get(ctx, goodID)
	if err != nil || got.ID != goodID || got.Template != "go-worker" {
		t.Fatalf("get %+v %v", got, err)
	}
	if _, err := r.Get(ctx, "ws_cccccccccccccccccccccccccc"); err == nil {
		t.Fatal("a record that does not exist was found")
	}
	l, err := r.List(ctx)
	if err != nil || len(l) != 1 {
		t.Fatalf("list %+v %v", l, err)
	}
	if err := r.Remove(ctx, goodID); err != nil {
		t.Fatal(err)
	}
	if l, _ := r.List(ctx); len(l) != 0 {
		t.Fatalf("after remove %+v", l)
	}
}

// A record is validated before it is stored (the closed status set, the ID, the template name).
func TestAWorkspaceRecordIsValidatedBeforeItIsStored(t *testing.T) {
	st := &memState{}
	r := NewRegistry(st)
	for name, mod := range map[string]func(*Record){
		"id":        func(x *Record) { x.ID = "ws_x" },
		"template":  func(x *Record) { x.Template = "" },
		"template2": func(x *Record) { x.Template = "Go Worker" },
		"root":      func(x *Record) { x.Root = "rel" },
		"status":    func(x *Record) { x.Status = "flying" },
		"unknown":   func(x *Record) { x.Status = StatusUnknown },
		"time":      func(x *Record) { x.CreatedAt = time.Time{} },
	} {
		x := rec(goodID)
		mod(&x)
		if err := r.Put(context.Background(), x); err == nil {
			t.Errorf("%s: a bad record was stored", name)
		}
	}
	if st.calls != 0 {
		t.Fatalf("a bad record reached the store %d times", st.calls)
	}
}

func TestTheRegistryStopsOnAnEndedContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	st := &memState{}
	r := NewRegistry(st)
	if err := r.ForRoot(ctx, "go-worker"); !errors.Is(err, context.Canceled) {
		t.Fatalf("for root: %v", err)
	}
	if _, err := r.List(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("list: %v", err)
	}
	if st.calls != 0 {
		t.Fatal("the store was called")
	}
}
