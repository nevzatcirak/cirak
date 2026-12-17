package docker

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

// ADR-038 6.1 (W5): "an attached human" is any exec instance in the workspace's container that the runner did not start. The provider lists the container's exec instances
// (container inspect) and compares them with the runner's own.

var _ wslife.Humans = (*Provider)(nil)

func execID(n int) string { return fmt.Sprintf("%064x", n+1) }

func (d *fakeDaemon) plantExec(container string, n int, running bool) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	id := execID(n)
	d.execs[id] = &fakeExec{Container: container, Running: running, Started: true}
	return id
}

func startedRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestNoExecInstancesMeansNobodyIsAttached(t *testing.T) {
	r := startedRig(t)
	n, ok, err := r.p.Attached(context.Background(), wsA)
	if n != 0 || !ok || err != nil {
		t.Fatalf("%d %v %v", n, ok, err)
	}
}

func TestAnExecTheRunnerDidNotStartThatRunsIsAnAttachedHuman(t *testing.T) {
	r := startedRig(t)
	name := "cirak-ws-" + string(wsA)
	r.d.plantExec(name, 1, true)
	if n, ok, err := r.p.Attached(context.Background(), wsA); n != 1 || !ok || err != nil {
		t.Fatalf("one human: %d %v %v", n, ok, err)
	}
	r.d.plantExec(name, 2, true)
	if n, _, _ := r.p.Attached(context.Background(), wsA); n != 2 {
		t.Fatalf("two humans: %d", n)
	}
	// a foreign exec that already finished attaches nobody
	r2 := startedRig(t)
	r2.d.plantExec("cirak-ws-"+string(wsA), 3, false)
	if n, ok, err := r2.p.Attached(context.Background(), wsA); n != 0 || !ok || err != nil {
		t.Fatalf("a finished foreign exec: %d %v %v", n, ok, err)
	}
	// an exec that cannot be inspected is assumed to be a human
	r3 := startedRig(t)
	r3.d.mu.Lock()
	r3.d.execs[execID(9)] = nil // listed by the container, unknown to the exec inspect: the fake answers 404
	r3.d.mu.Unlock()
	if n, _, _ := r3.p.Attached(context.Background(), wsA); n != 1 {
		t.Fatalf("an uninspectable exec: %d", n)
	}
}

func TestTheRunnersOwnExecIsNotAHumanWhileItRunsAndIsForgottenAfterIt(t *testing.T) {
	r := newExecRig(t, nil)
	ctx := context.Background()
	if n, ok, err := r.p.Attached(ctx, wsA); n != 0 || !ok || err != nil {
		t.Fatalf("before: %d %v %v", n, ok, err)
	}
	sp, err := r.p.ClaudeSpawner(wsA)
	if err != nil {
		t.Fatal(err)
	}
	r.d.claudeMode = "sleep"
	c, err := sp.Start(r.spec())
	if err != nil {
		t.Fatal(err)
	}
	// the exec is listed and running, and it is the runner's own
	if n, ok, err := r.p.Attached(ctx, wsA); n != 0 || !ok || err != nil {
		t.Fatalf("while the runner's own exec runs: %d %v %v", n, ok, err)
	}
	// a human attaches while it runs: only that one counts
	r.d.plantExec("cirak-ws-"+string(wsA), 7, true)
	if n, _, _ := r.p.Attached(ctx, wsA); n != 1 {
		t.Fatalf("a human beside the runner: %d", n)
	}
	_ = c.CloseStdin()
	_ = c.Signal(2)
	done := make(chan struct{})
	go func() { c.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the child did not end")
	}
	r.p.ownMu.Lock()
	left := len(r.p.own)
	r.p.ownMu.Unlock()
	if left != 0 {
		t.Fatalf("the runner's own exec ids were not forgotten: %d", left)
	}
}

func TestAnExecThatDidNotStartIsForgottenToo(t *testing.T) {
	r := newExecRig(t, nil)
	r.d.failExecStart = true
	sp, err := r.p.ClaudeSpawner(wsA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sp.Start(r.spec()); err == nil {
		t.Fatal("the start went through")
	}
	r.p.ownMu.Lock()
	left := len(r.p.own)
	r.p.ownMu.Unlock()
	if left != 0 {
		t.Fatalf("a failed start left %d own exec ids", left)
	}
}

func TestTheListingIsUnreliableWhenTheDaemonDoesNotListExecsAndEmptyWhenTheContainerIsDown(t *testing.T) {
	r := startedRig(t)
	r.d.noExecIDs = true
	if _, ok, err := r.p.Attached(context.Background(), wsA); ok || err != nil {
		t.Fatalf("a daemon that cannot list: reliable=%v err=%v", ok, err)
	}
	r.d.noExecIDs = false
	if err := r.p.Stop(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	before := len(r.d.requests())
	if n, ok, err := r.p.Attached(context.Background(), wsA); n != 0 || !ok || err != nil {
		t.Fatalf("a stopped container: %d %v %v", n, ok, err)
	}
	_ = before
}

func TestTooManyExecInstancesAreNeverInspectedOneByOneAndStillBlock(t *testing.T) {
	r := startedRig(t)
	for i := 0; i < 80; i++ {
		r.d.plantExec("cirak-ws-"+string(wsA), 100+i, false)
	}
	n, ok, err := r.p.Attached(context.Background(), wsA)
	if n == 0 || !ok || err != nil {
		t.Fatalf("%d %v %v: a pile of exec instances must block", n, ok, err)
	}
	inspects := r.d.count("GET", "/exec/")
	if inspects > 65 {
		t.Fatalf("%d exec inspects for 80 instances", inspects)
	}
}

func TestAttachedRefusesWhatItCannotAnswer(t *testing.T) {
	r := startedRig(t)
	_, _, err := r.p.Attached(context.Background(), wsB)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonUnknown)
	_, _, err = r.p.Attached(context.Background(), "ws_x")
	wantErr(t, err, workspace.CodeInvalid, workspace.ReasonInvalidSpec)
	r.d.failAll = true
	_, _, err = r.p.Attached(context.Background(), wsA)
	if err == nil || strings.Contains(err.Error(), "DAEMONSECRET") {
		t.Fatalf("err %v", err)
	}
	var we *workspace.Error
	if !errors.As(err, &we) {
		t.Fatalf("not a closed error: %v", err)
	}
}
