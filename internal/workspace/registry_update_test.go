package workspace

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type memStore struct {
	mu      sync.Mutex
	recs    []Record
	updates int // UpdateRecord calls
}

func (m *memStore) Records(context.Context) ([]Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Record(nil), m.recs...), nil
}

func (m *memStore) Put(_ context.Context, r Record) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.recs {
		if m.recs[i].ID == r.ID {
			m.recs[i] = r
			return nil
		}
	}
	m.recs = append(m.recs, r)
	return nil
}

// UpdateRecord makes memStore a RecordUpdater: the change under the lock its Put takes.
func (m *memStore) UpdateRecord(_ context.Context, id ID, change func(*Record) error) (Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.updates++
	for i := range m.recs {
		if m.recs[i].ID == id {
			x := m.recs[i]
			if err := change(&x); err != nil {
				return Record{}, err
			}
			m.recs[i] = x
			return x, nil
		}
	}
	return Record{}, ErrNoRecord
}

// plainStore is a store that is no RecordUpdater: Update reads and writes it itself.
type plainStore struct{ m *memStore }

func (p plainStore) Records(ctx context.Context) ([]Record, error) { return p.m.Records(ctx) }
func (p plainStore) Put(ctx context.Context, r Record) error       { return p.m.Put(ctx, r) }
func (p plainStore) Remove(ctx context.Context, id ID) error       { return p.m.Remove(ctx, id) }

func (m *memStore) Remove(_ context.Context, id ID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.recs {
		if m.recs[i].ID == id {
			m.recs = append(m.recs[:i], m.recs[i+1:]...)
			return nil
		}
	}
	return nil
}

// FIX-2865 (D's P2-3 in #2880): Update changes one record as the store has it at that moment, under the registry's lock with every Put and Remove: a change made by another writer
// before it is kept, a removed record is not written back, and a refusal of the function or an invalid result writes nothing.
func TestUpdateChangesTheRecordAsTheStoreHasIt(t *testing.T) {
	for name, wrap := range map[string]func(*memStore) StateStore{"updater": func(m *memStore) StateStore { return m }, "plain": func(m *memStore) StateStore { return plainStore{m} }} {
		t.Run(name, func(t *testing.T) { updateCase(t, wrap) })
	}
}

func updateCase(t *testing.T, wrap func(*memStore) StateStore) {
	at := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	r := Record{ID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", Template: "go-worker", Root: "/srv/api", Status: StatusRunning, CreatedAt: at, UpdatedAt: at}
	st := &memStore{recs: []Record{r}}
	reg := NewRegistry(wrap(st))
	ctx := context.Background()
	stopped := r
	stopped.Status = StatusStopped
	if err := reg.Put(ctx, stopped); err != nil { // another writer, after the caller read the running record
		t.Fatal(err)
	}
	got, err := reg.Update(ctx, r.ID, func(x *Record) error { x.Chosen = Choice{CPUs: 2}; return nil })
	if err != nil || got.Status != StatusStopped || got.Chosen != (Choice{CPUs: 2}) || st.recs[0].Status != StatusStopped || st.recs[0].Chosen != got.Chosen {
		t.Fatalf("%+v %v; stored %+v", got, err, st.recs)
	}
	no := errors.New("no")
	if _, err := reg.Update(ctx, r.ID, func(x *Record) error { x.Chosen = Choice{CPUs: 3}; return no }); err != no || st.recs[0].Chosen != (Choice{CPUs: 2}) {
		t.Errorf("a refusal of the function: %v %+v", err, st.recs[0])
	}
	if _, err := reg.Update(ctx, r.ID, func(x *Record) error { x.Status = "nonsense"; return nil }); err == nil || st.recs[0].Status != StatusStopped {
		t.Errorf("an invalid result: %v %+v", err, st.recs[0])
	}
	if err := reg.Remove(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	var we *Error
	if _, err := reg.Update(ctx, r.ID, func(x *Record) error { x.Chosen = Choice{}; return nil }); !errors.As(err, &we) || we.Reason != ReasonUnknown || len(st.recs) != 0 {
		t.Errorf("a removed record: %v %+v", err, st.recs)
	}
}

// Many updates at once lose none, over a store that changes a record itself and over one that does not.
func TestUpdatesAtOnceLoseNothing(t *testing.T) {
	for name, wrap := range map[string]func(*memStore) StateStore{"updater": func(m *memStore) StateStore { return m }, "plain": func(m *memStore) StateStore { return plainStore{m} }} {
		t.Run(name, func(t *testing.T) { concurrentCase(t, wrap) })
	}
}

func concurrentCase(t *testing.T, wrap func(*memStore) StateStore) {
	at := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	a := Record{ID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", Template: "go-worker", Root: "/srv/api", Status: StatusRunning, CreatedAt: at, UpdatedAt: at}
	m := &memStore{recs: []Record{a}}
	reg := NewRegistry(wrap(m))
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 1; i <= 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := reg.Update(ctx, a.ID, func(x *Record) error { x.Chosen.CPUs++; return nil }); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if got, _ := reg.Get(ctx, a.ID); got.Chosen.CPUs != 8 {
		t.Errorf("updates lost: %+v", got.Chosen)
	}
	if _, plain := wrap(m).(plainStore); !plain && m.updates != 8 { // a store that changes a record itself is asked to, under its own lock
		t.Errorf("the store's own update was not used: %d", m.updates)
	}
}
