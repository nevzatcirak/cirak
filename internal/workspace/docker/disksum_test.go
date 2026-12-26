package docker

import (
	"context"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// SPLIT-1 (task #2047, ADR-022 A2 section 5.4): the disk_gib of every workspace that is not deleted, with the new one's, may not pass workspace.host_disk_gib at create. A workspace of a
// project's further name counts like any other; a tombstone does not; under an xfs project quota nothing is summed; without a bound nothing is checked.

func TestACreateOverTheHostsDiskSumIsRefusedAndAtTheSumIsAllowed(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, func(c *Config) { c.HostDiskGiB = 40; c.MaxWorkspaces = 8 }) // the template's disk is 20 GiB: two fit, a third does not
	r.fs.fstype, r.fs.options, r.fs.free = "ext4", []string{"rw"}, 500<<30
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	s2 := spec
	s2.ID = wsB
	if _, err := r.p.Create(ctx, s2); err != nil {
		t.Fatalf("40 of 40 GiB: %v", err)
	}
	s3 := spec
	s3.ID = "ws_cccccccccccccccccccccccccc"
	_, err := r.p.Create(ctx, s3)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonDiskFull)
	if _, ok := r.st.recs[s3.ID]; ok {
		t.Fatal("a refused create left a record")
	}
	// a smaller one does not fit either: 1 GiB over is over
	s3.Limits = workspace.Limits{DiskGiB: 1}
	_, err = r.p.Create(ctx, s3)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonDiskFull)
	// a tombstone takes no disk
	rec := r.st.recs[wsB]
	rec.Status = workspace.StatusDeleted
	r.st.recs[wsB] = rec
	if _, err := r.p.Create(ctx, s3); err != nil {
		t.Fatalf("after a delete: %v", err)
	}
}

func TestUnderAProjectQuotaOrWithoutABoundNoDiskSumIsCounted(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, func(c *Config) { c.HostDiskGiB = 1 })
	r.fs.fstype, r.fs.options = "xfs", []string{"rw", "prjquota"}
	if !r.p.DiskQuota() {
		t.Fatal("an xfs prjquota mount is not a quota")
	}
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatalf("under a quota: %v", err)
	}
	r2 := newRig(t, nil)
	r2.fs.fstype, r2.fs.options, r2.fs.free = "ext4", []string{"rw"}, 500<<30
	if r2.p.DiskQuota() {
		t.Fatal("ext4 is a quota")
	}
	if _, err := r2.p.Create(ctx, spec); err != nil {
		t.Fatalf("no bound: %v", err)
	}
}
