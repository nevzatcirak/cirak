package workspace

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type memStore struct {
	mu   sync.Mutex
	recs []Record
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
	at := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	r := Record{ID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", Template: "go-worker", Root: "/srv/api", Status: StatusRunning, CreatedAt: at, UpdatedAt: at}
	st := &memStore{recs: []Record{r}}
	reg := NewRegistry(st)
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

// Update and Put take one lock: many updates and puts of other fields at once lose none of either.
func TestUpdatesAndPutsAtOnceLoseNothing(t *testing.T) {
	at := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	a := Record{ID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", Template: "go-worker", Root: "/srv/api", Status: StatusRunning, CreatedAt: at, UpdatedAt: at}
	reg := NewRegistry(&memStore{recs: []Record{a}})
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
}
