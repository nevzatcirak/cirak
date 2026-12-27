package docker

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// FIX-2063 (ADR-038 A14 section 7c, review #2065 P2): a workspace being removed is marked where its start is made, a start already inside is waited for, a container started after the
// removal began is never deleted, and an unfinished removal is given back at the next start of the Bridge.

func startsSent(d *delRig) int {
	n := 0
	for _, q := range d.d.Requests() {
		if q.Method == "POST" && strings.HasSuffix(q.Path, "/start") {
			n++
		}
	}
	return n
}

// stateRemoved says whether the workspace's own directory was removed (the marker file the removal itself leaves and takes away does not count).
func stateRemoved(d *delRig) bool {
	for _, p := range d.fs.removed {
		if p == state+"/"+string(wsA) {
			return true
		}
	}
	return false
}

func isBusy(err error) bool {
	var we *workspace.Error
	return errors.As(err, &we) && we.Code == workspace.CodeForbidden && we.Reason == workspace.ReasonBusy
}

func TestAWorkspaceBeingRemovedIsNeitherStartedNorCreated(t *testing.T) {
	d := newDelRig(t, true, 0)
	ctx := context.Background()
	rec := d.st.recs[wsA]
	rec.Status = workspace.StatusStopped
	d.st.recs[wsA] = rec
	before := startsSent(d)
	end, err := d.p.BeginRemoval(ctx, wsA)
	if err != nil {
		t.Fatal(err)
	}
	if !d.p.Removing(wsA) || !strings.Contains(d.p.RemovalNote(wsA), "being removed") {
		t.Error("the mark is not seen")
	}
	if err := d.p.Start(ctx, wsA); !isBusy(err) {
		t.Errorf("Start during a removal: %v", err)
	}
	if _, err := d.p.Create(ctx, spec); !isBusy(err) {
		t.Errorf("Create during a removal: %v", err)
	}
	if startsSent(d) != before {
		t.Error("the daemon was asked to start something")
	}
	// another workspace is not touched by the mark
	if d.p.Removing(wsB) {
		t.Error("another workspace is marked")
	}
	end()
	if d.p.Removing(wsA) || d.p.RemovalNote(wsA) != "" {
		t.Error("the mark outlives the removal")
	}
	if err := d.p.Start(ctx, wsA); err != nil {
		t.Errorf("Start after the removal ended: %v", err)
	}
}

func TestARemovalCannotBeBeganTwiceOfOneWorkspace(t *testing.T) {
	d := newDelRig(t, true, 0)
	end, err := d.p.BeginRemoval(context.Background(), wsA)
	if err != nil {
		t.Fatal(err)
	}
	defer end()
	if _, err := d.p.BeginRemoval(context.Background(), wsA); !isBusy(err) {
		t.Errorf("a second removal: %v", err)
	}
	if _, err := d.p.BeginRemoval(context.Background(), "ws_../x"); err == nil {
		t.Error("an ID of another shape was marked")
	}
}

func TestARemovalWaitsForAStartThatIsAlreadyInsideStart(t *testing.T) {
	d := newDelRig(t, true, 0)
	leave, err := d.p.enterStart(wsA) // a start that passed the door before the mark
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan error, 1)
	go func() {
		end, err := d.p.BeginRemoval(context.Background(), wsA)
		if err == nil {
			end()
		}
		got <- err
	}()
	select {
	case <-got:
		t.Fatal("the removal began while a start was inside")
	case <-time.After(150 * time.Millisecond):
	}
	// and a new start is refused already while it waits
	if _, err := d.p.enterStart(wsA); !isBusy(err) {
		t.Errorf("a start during the wait: %v", err)
	}
	leave()
	select {
	case err := <-got:
		if err != nil {
			t.Errorf("BeginRemoval: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the removal did not begin after the start ended")
	}
	// a start that never ends: the removal gives up when its context does, and no mark is left
	leave2, _ := d.p.enterStart(wsA)
	defer leave2()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := d.p.BeginRemoval(ctx, wsA); !isBusy(err) || d.p.Removing(wsA) {
		t.Errorf("a wait that timed out: %v, marked %v", err, d.p.Removing(wsA))
	}
}

func TestAContainerStartedSinceTheRemovalBeganIsNeverDeleted(t *testing.T) {
	for name, tc := range map[string]struct {
		startedAt string
		refused   bool
	}{
		"started after the mark":     {time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano), true},
		"started before the mark":    {time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano), false},
		"a time that cannot be read": {"yesterday", true},
		"never started":              {"", false},
		"the daemon's zero time":     {"0001-01-01T00:00:00Z", false},
	} {
		d := newDelRig(t, true, 0)
		end, err := d.p.BeginRemoval(context.Background(), wsA)
		if err != nil {
			t.Fatal(err)
		}
		d.d.Containers["cirak-ws-"+string(wsA)].StartedAt = tc.startedAt
		before := len(d.deletes())
		err = d.p.Delete(context.Background(), wsA, d.rcpt)
		end()
		if tc.refused {
			if !isBusy(err) || len(d.deletes()) != before || stateRemoved(d) {
				t.Errorf("%s: err %v, deletes %v, removed %v", name, err, d.deletes(), d.fs.removed)
			}
		} else if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// without a mark (the timers' own delete) the check does not apply
	d := newDelRig(t, true, 0)
	d.d.Containers["cirak-ws-"+string(wsA)].StartedAt = time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano)
	if err := d.p.Delete(context.Background(), wsA, d.rcpt); err != nil {
		t.Errorf("a delete with no removal running: %v", err)
	}
}

func TestAnUnfinishedRemovalIsGivenBackAtTheNextStartAndSaysSo(t *testing.T) {
	d := newDelRig(t, true, 0)
	dir := state + "/" + string(wsA)
	d.fs.files[dir] = FileInfo{Mode: 0o700 | 1<<31, UID: d.p.cfg.BridgeUID}
	end, err := d.p.BeginRemoval(context.Background(), wsA)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := d.fs.files[dir+"/removing"]; !ok {
		t.Fatal("the removal left no file for the next Bridge")
	}
	_ = end // the Bridge stops here: end is never run
	// a new Bridge (a new provider over the same files) starts: it gives the workspace back
	d2 := d.p
	d2.rm = removalState{}
	back := d2.RecoverRemovals(context.Background(), []workspace.ID{wsA, wsB})
	if len(back) != 1 || back[0] != wsA {
		t.Fatalf("given back: %v", back)
	}
	if _, ok := d.fs.files[dir+"/removing"]; ok {
		t.Error("the file is still there")
	}
	if n := d2.RemovalNote(wsA); !strings.Contains(n, "did not finish") || !strings.Contains(n, "nothing was deleted") {
		t.Errorf("the note: %q", n)
	}
	if d2.Removing(wsA) {
		t.Error("a given-back workspace is still marked")
	}
	if err := d2.Start(context.Background(), wsA); err != nil && isBusy(err) {
		t.Errorf("a given-back workspace is refused: %v", err)
	}
	if got := d2.RecoverRemovals(context.Background(), []workspace.ID{wsA}); len(got) != 0 {
		t.Errorf("given back twice: %v", got)
	}
	if len(d.deletes()) != 0 {
		t.Errorf("a removal that was given back deleted: %v", d.deletes())
	}
	// a new removal clears the old note
	e2, err := d2.BeginRemoval(context.Background(), wsA)
	if err != nil {
		t.Fatal(err)
	}
	e2()
	if d2.RemovalNote(wsA) != "" {
		t.Error("the old note outlives a new removal")
	}
}

// Only a regular file `removing` is a removal that did not end: a directory or a link of that name is left alone and nothing is said.
func TestARemovingThatIsNotARegularFileIsNotAGivenBackRemoval(t *testing.T) {
	d := newDelRig(t, true, 0)
	path := state + "/" + string(wsA) + "/removing"
	d.fs.files[path] = FileInfo{Mode: 0o700 | os.ModeDir, UID: d.p.cfg.BridgeUID}
	if back := d.p.RecoverRemovals(context.Background(), []workspace.ID{wsA}); len(back) != 0 {
		t.Errorf("a directory was given back: %v", back)
	}
	if _, ok := d.fs.files[path]; !ok {
		t.Error("a directory named removing was removed")
	}
	d.fs.files[path] = FileInfo{Mode: 0o777 | os.ModeSymlink, UID: d.p.cfg.BridgeUID}
	if back := d.p.RecoverRemovals(context.Background(), []workspace.ID{wsA}); len(back) != 0 {
		t.Errorf("a link was given back: %v", back)
	}
}
