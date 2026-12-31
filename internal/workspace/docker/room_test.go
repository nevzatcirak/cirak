package docker

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/reasontext"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ROOM (D222, task #2759): the room of one more workspace is said before a session is opened, with the bounds Create and Start refuse with; asking makes no record, no daemon call
// and no reservation.

func roomErr(t *testing.T, err error, reason string) *reasontext.Detail {
	t.Helper()
	var we *workspace.Error
	if !errors.As(err, &we) || we.Reason != reason {
		t.Fatalf("want %s, got %v", reason, err)
	}
	return we.Detail
}

func TestRoomCreateIsTheCreatesOwnCountFreeDiskAndDiskSum(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, func(c *Config) {
		c.CheckRoot = func(context.Context, string) error { return nil }
		c.MaxWorkspaces, c.HostDiskGiB = 2, 100
	})
	r.fs.fstype, r.fs.options, r.fs.free = "ext4", []string{"rw"}, 500<<30
	if err := r.p.RoomCreate(ctx, "go-worker", workspace.Limits{}); err != nil {
		t.Fatalf("an empty server: %v", err)
	}
	twoWorkspaces(t, r)
	before := len(r.d.Requests())
	d := roomErr(t, r.p.RoomCreate(ctx, "go-worker", workspace.Limits{}), workspace.ReasonQuota)
	if d == nil || d.Quota != reasontext.QuotaCount || d.Count != 2 || d.Max != 2 {
		t.Errorf("count detail %+v", d)
	}
	if n := len(r.d.Requests()); n != before || len(r.st.recs) != 2 {
		t.Errorf("asking for room called the daemon (%d to %d) or made a record (%d)", before, n, len(r.st.recs))
	}
	rec := r.st.recs[wsB] // a tombstone takes no slot, as in Create
	rec.Status = workspace.StatusDeleted
	r.st.recs[wsB] = rec
	if err := r.p.RoomCreate(ctx, "go-worker", workspace.Limits{}); err != nil {
		t.Fatalf("after a delete: %v", err)
	}
	r.fs.free = 30 << 30 // the template's 20 GiB disk needs 40 GiB free at create
	d = roomErr(t, r.p.RoomCreate(ctx, "go-worker", workspace.Limits{}), workspace.ReasonQuota)
	if d == nil || d.Quota != reasontext.QuotaFree || d.FreeGiB != 30 || d.NeedGiB != 40 || d.ForStart {
		t.Errorf("free detail %+v", d)
	}
	if err := r.p.RoomCreate(ctx, "go-worker", workspace.Limits{DiskGiB: 5}); err != nil { // the project's own smaller disk: 10 GiB free is the floor
		t.Errorf("a project's 5 GiB disk with 30 GiB free: %v", err)
	}
	r.fs.free = 500 << 30
	r.p.cfg.HostDiskGiB = 30 // 20 GiB in use (wsA), 20 more is over 30
	d = roomErr(t, r.p.RoomCreate(ctx, "go-worker", workspace.Limits{}), workspace.ReasonDiskFull)
	if d == nil || d.Used != 20 || d.Own != 20 || d.Bound != 30 {
		t.Errorf("disk sum detail %+v", d)
	}
	if err := r.p.RoomCreate(ctx, "nope", workspace.Limits{}); err == nil {
		t.Error("an unknown template has room")
	}
}

func TestRoomCreateAndRoomStartAskTheMemoryBoundWithoutReserving(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, func(c *Config) {
		c.CheckRoot = func(context.Context, string) error { return nil }
		c.HostMemoryMiB = 6000 // one 4096 MiB workspace fits, two do not
	})
	r.fs.fstype, r.fs.options, r.fs.free = "ext4", []string{"rw"}, 500<<30
	twoWorkspaces(t, r)
	if err := r.p.RoomStart(ctx, wsA); err != nil {
		t.Fatalf("nothing runs: %v", err)
	}
	if len(r.p.memResv) != 0 {
		t.Fatal("RoomStart reserved memory")
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	r.fs.free = 1 << 30 // below a start's 2 GiB: a running workspace needs no start
	if err := r.p.RoomStart(ctx, wsA); err != nil {
		t.Errorf("a running workspace has room: %v", err)
	}
	r.fs.free = 500 << 30
	d := roomErr(t, r.p.RoomStart(ctx, wsB), workspace.ReasonHostFull)
	if d == nil || d.Used != 4096 || d.Own != 4096 || d.Bound != 6000 || len(d.Names) != 1 {
		t.Errorf("start detail %+v", d)
	}
	roomErr(t, r.p.RoomCreate(ctx, "go-worker", workspace.Limits{}), workspace.ReasonHostFull)
	if err := r.p.RoomCreate(ctx, "go-worker", workspace.Limits{MemoryMiB: 1024}); err != nil {
		t.Errorf("a project's 1 GiB beside 4 GiB under 6000 MiB: %v", err)
	}
	r.fs.free = 1 << 30 // a start needs 2 GiB free
	d = roomErr(t, r.p.RoomStart(ctx, wsB), workspace.ReasonQuota)
	if d == nil || d.Quota != reasontext.QuotaFree || !d.ForStart {
		t.Errorf("start free detail %+v", d)
	}
	if err := r.p.RoomStart(ctx, workspace.ID("ws_"+"zzzzzzzzzzzzzzzzzzzzzzzzzz")); err == nil {
		t.Error("an unknown workspace has room to start")
	}
}

func TestTheCensusListsTheSleepingWorkspacesLongestFirst(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, func(c *Config) { c.MaxWorkspaces = 24 })
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if r.st.recs == nil {
		r.st.recs = map[workspace.ID]workspace.Record{}
	}
	put := func(id workspace.ID, st workspace.Status, at time.Time, b workspace.Binding) {
		r.st.recs[id] = workspace.Record{ID: id, Template: "go-worker", Root: "/srv/work/x", Status: st, UpdatedAt: at, Binding: b}
	}
	put("ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", workspace.StatusRunning, t0, workspace.Binding{Project: "api"})
	put("ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", workspace.StatusStopped, t0.Add(48*time.Hour), workspace.Binding{Project: "api", Workspace: "b"})
	put("ws_cccccccccccccccccccccccccc", workspace.StatusStopped, t0.Add(time.Hour), workspace.Binding{})
	put("ws_dddddddddddddddddddddddddd", workspace.StatusDeleted, t0, workspace.Binding{Project: "old"})
	c, err := r.p.Census(ctx)
	if err != nil || c.Live != 3 || c.Max != 24 || len(c.Workspaces) != 3 {
		t.Fatalf("%+v %v", c, err)
	}
	w := c.Workspaces
	if w[0].ID != "ws_cccccccccccccccccccccccccc" || w[0].Project != "" || w[0].Name != "" || !w[0].UpdatedAt.Equal(t0.Add(time.Hour)) || w[0].DiskGiB != 20 {
		t.Errorf("first, the one asleep longest and of no project: %+v", w[0])
	}
	if w[1].ID != "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb" || w[1].Project != "api" || w[1].Name != "b" {
		t.Errorf("second: %+v", w[1])
	}
	if w[2].ID != "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa" || w[2].Status != workspace.StatusRunning || w[2].Name != "main" {
		t.Errorf("a running one comes after the sleeping ones: %+v", w[2])
	}
}
