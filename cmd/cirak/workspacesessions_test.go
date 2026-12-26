package main

import (
	"context"
	"errors"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/overlay"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// WS-DELETE (task #1973): wslife.Sessions over the Claude sessions of one workspace and the overlay. A workspace's sessions are the ones whose directory lies in its work directory;
// the removal archives them (the label of ADR-022), counts what is not archived, and never touches a session of another workspace or of a host root.

const wsSessState = "/var/lib/cirak/ws-state"

type sessStore struct {
	archived map[string]bool
	archErr  error
	calls    []string
}

func (s *sessStore) Archive(_ context.Context, id, principal string) (overlay.Entry, bool, error) {
	s.calls = append(s.calls, "archive "+id+" "+principal)
	if s.archErr != nil {
		return overlay.Entry{}, false, s.archErr
	}
	was := s.archived[id]
	s.archived[id] = true
	return overlay.Entry{}, !was, nil
}
func (s *sessStore) Unarchive(_ context.Context, id string) (bool, error) {
	s.calls = append(s.calls, "unarchive "+id)
	was := s.archived[id]
	delete(s.archived, id)
	return was, nil
}
func (s *sessStore) Archived(_ context.Context, id string) (bool, error) { return s.archived[id], nil }

func sessionsRig(list []claudecode.Session, listErr error) (workspaceSessions, *sessStore) {
	return sessionsRigWith(list, nil, listErr)
}

func sessionsRigWith(list []claudecode.Session, problems map[string]string, listErr error) (workspaceSessions, *sessStore) {
	st := &sessStore{archived: map[string]bool{}}
	return workspaceSessions{state: wsSessState, list: func(context.Context) ([]claudecode.Session, map[string]string, error) { return list, problems, listErr }, store: st, principal: "operator"}, st
}

const (
	sA = "claudecode:11111111-1111-4111-8111-111111111111"
	sB = "claudecode:22222222-2222-4222-8222-222222222222"
	sC = "claudecode:33333333-3333-4333-8333-333333333333"
	sD = "claudecode:44444444-4444-4444-8444-444444444444"
)

func TestTheSessionsOfAWorkspaceAreArchivedCountedAndOnlyThose(t *testing.T) {
	id := workspace.ID("ws_aaaaaaaaaaaaaaaaaaaaaaaaaa")
	other := workspace.ID("ws_bbbbbbbbbbbbbbbbbbbbbbbbbb")
	ss, st := sessionsRig([]claudecode.Session{
		{ID: sA, Root: wsSessState + "/" + string(id) + "/work"},
		{ID: sB, Root: wsSessState + "/" + string(id) + "/work/proj/sub"},
		{ID: sC, Root: wsSessState + "/" + string(other) + "/work"}, // another workspace
		{ID: sD, Root: "/srv/work/host-root"},                       // a host root
	}, nil)
	ctx := context.Background()
	if n, err := ss.NotArchived(ctx, id); err != nil || n != 2 {
		t.Fatalf("not archived: %d %v", n, err)
	}
	n, err := ss.ArchiveAll(ctx, id)
	if err != nil || n != 2 {
		t.Fatalf("archive all: %d %v", n, err)
	}
	if !st.archived[sA] || !st.archived[sB] || st.archived[sC] || st.archived[sD] {
		t.Fatalf("archived: %v", st.archived)
	}
	if n, err := ss.NotArchived(ctx, id); err != nil || n != 0 {
		t.Fatalf("after: %d %v", n, err)
	}
	// a second pass changes nothing and still succeeds
	if n, err := ss.ArchiveAll(ctx, id); err != nil || n != 0 {
		t.Fatalf("again: %d %v", n, err)
	}
	if err := ss.UnarchiveAll(ctx, id); err != nil || st.archived[sA] || st.archived[sB] {
		t.Fatalf("unarchive all: %v %v", err, st.archived)
	}
	for _, c := range st.calls {
		if c == "archive "+sC+" operator" || c == "archive "+sD+" operator" {
			t.Errorf("a session of another workspace or a host root was touched: %q", c)
		}
	}
}

func TestSessionsThatCannotBeListedOrArchivedFailClosed(t *testing.T) {
	id := workspace.ID("ws_aaaaaaaaaaaaaaaaaaaaaaaaaa")
	ss, _ := sessionsRig(nil, errors.New("boom: /home/x/.claude"))
	if _, err := ss.NotArchived(context.Background(), id); err == nil {
		t.Error("an unreadable listing counted as zero")
	}
	if _, err := ss.ArchiveAll(context.Background(), id); err == nil {
		t.Error("an unreadable listing archived nothing and said so")
	}
	ss, st := sessionsRig([]claudecode.Session{{ID: sA, Root: wsSessState + "/" + string(id) + "/work"}}, nil)
	st.archErr = errors.New("overlay down")
	if _, err := ss.ArchiveAll(context.Background(), id); err == nil {
		t.Error("a failed archive was swallowed")
	}
	if n, err := ss.NotArchived(context.Background(), id); err != nil || n != 1 {
		t.Errorf("after a failed archive: %d %v", n, err)
	}
	// a path that only looks like a prefix is not the workspace's
	ss, _ = sessionsRig([]claudecode.Session{{ID: sA, Root: wsSessState + "/" + string(id) + "/workX"}, {ID: sB, Root: wsSessState + "/" + string(id)}}, nil)
	if n, err := ss.NotArchived(context.Background(), id); err != nil || n != 0 {
		t.Errorf("a lookalike directory counted: %d %v", n, err)
	}
}

// review #1983 P2-2: a listing that left THIS workspace out (its own listing failed, a duplicate dropped its copy, its entry is malformed) is not "no sessions": it is an error, in every
// call, so the removal never goes on as if its sessions were archived. Another workspace's problem is not this one's.
func TestAListingThatLeftTheWorkspaceOutIsAnErrorNotNone(t *testing.T) {
	id := workspace.ID("ws_aaaaaaaaaaaaaaaaaaaaaaaaaa")
	other := workspace.ID("ws_bbbbbbbbbbbbbbbbbbbbbbbbbb")
	sess := []claudecode.Session{{ID: sA, Root: wsSessState + "/" + string(id) + "/work"}}
	for _, reason := range []string{"unreadable", "duplicate", "budget", "malformed"} {
		ss, st := sessionsRigWith(sess, map[string]string{string(id): reason}, nil)
		ctx := context.Background()
		if _, err := ss.NotArchived(ctx, id); err == nil {
			t.Errorf("%s: NotArchived passed over a workspace the listing left out", reason)
		}
		if _, err := ss.ArchiveAll(ctx, id); err == nil {
			t.Errorf("%s: ArchiveAll passed over it", reason)
		}
		if err := ss.UnarchiveAll(ctx, id); err == nil {
			t.Errorf("%s: UnarchiveAll passed over it", reason)
		}
		if len(st.calls) != 0 {
			t.Errorf("%s: the overlay was touched: %v", reason, st.calls)
		}
	}
	ss, _ := sessionsRigWith(sess, map[string]string{string(other): "unreadable"}, nil)
	if n, err := ss.NotArchived(context.Background(), id); err != nil || n != 1 {
		t.Errorf("another workspace's problem stopped this one: %d %v", n, err)
	}
}
