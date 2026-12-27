package docker

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/nevzatcirak/cirak/internal/reasontext"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

func detailOf(t *testing.T, err error) *reasontext.Detail {
	t.Helper()
	var e *workspace.Error
	if !errors.As(err, &e) || e.Detail == nil {
		t.Fatalf("%v carries no detail", err)
	}
	return e.Detail
}

// LIVE-1 (task #2120): a refusal for the host's memory says how much the running workspaces' limits take, this one's, the bound, and which workspaces run, by label (a project's as
// <project>/<workspace>, any other by its ID); a start in flight counts and is named too.
func TestAHostFullRefusalCarriesTheNumbersAndTheRunningWorkspaces(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, func(c *Config) {
		c.CheckRoot = func(context.Context, string) error { return nil }
		c.HostMemoryMiB = 6000
	})
	b := spec
	b.ID, b.Root = wsB, "/srv/work/other"
	for _, s := range []workspace.Spec{spec, b} {
		if _, err := r.p.Create(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	rec := r.st.recs[wsA]
	rec.Binding = workspace.Binding{Project: "cirak", Workspace: "b"}
	r.st.recs[wsA] = rec
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	err := r.p.Start(ctx, wsB)
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonHostFull)
	if d := detailOf(t, err); !reflect.DeepEqual(*d, reasontext.Detail{Used: 4096, Own: 4096, Bound: 6000, Names: []string{"cirak/b"}}) {
		t.Errorf("detail %+v", *d)
	}
	// a start in flight (its reservation, its record not yet running) is counted and named
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	r.p.memMu.Lock()
	r.p.memResv = map[workspace.ID]memReservation{wsA: {mib: 3000, n: 1}}
	r.p.memMu.Unlock()
	err = r.p.Start(ctx, wsB)
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonHostFull)
	if d := detailOf(t, err); d.Used != 3000 || d.Own != 4096 || !reflect.DeepEqual(d.Names, []string{"cirak/b"}) {
		t.Errorf("a start in flight: %+v", *d)
	}
}

// The disk sum, the workspace cap and the free-space watermark carry their numbers too.
func TestTheDiskAndQuotaRefusalsCarryTheirNumbers(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, func(c *Config) { c.HostDiskGiB = 40; c.MaxWorkspaces = 8 })
	r.fs.fstype, r.fs.options, r.fs.free = "ext4", []string{"rw"}, 500<<30
	s2 := spec
	s2.ID = wsB
	for _, s := range []workspace.Spec{spec, s2} {
		if _, err := r.p.Create(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	s3 := spec
	s3.ID = "ws_cccccccccccccccccccccccccc"
	s3.Limits = workspace.Limits{DiskGiB: 5}
	_, err := r.p.Create(ctx, s3)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonDiskFull)
	if d := detailOf(t, err); d.Used != 40 || d.Own != 5 || d.Bound != 40 || !reflect.DeepEqual(d.Names, []string{string(wsA), string(wsB)}) {
		t.Errorf("disk: %+v", *d)
	}

	c := newRig(t, func(c *Config) { c.MaxWorkspaces = 1 })
	if _, err := c.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	_, err = c.p.Create(ctx, workspace.Spec{ID: wsB, Root: "/srv/work/proj", Template: "go-worker"})
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonQuota)
	if d := detailOf(t, err); !reflect.DeepEqual(*d, reasontext.Detail{Quota: reasontext.QuotaCount, Count: 1, Max: 1}) {
		t.Errorf("count: %+v", *d)
	}

	w := newRig(t, nil)
	w.fs.fstype, w.fs.options, w.fs.free = "ext4", []string{"rw"}, 30<<30+512<<20 // 30.5 GiB free; the 20 GiB template needs 40
	_, err = w.p.Create(ctx, spec)
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonQuota)
	if d := detailOf(t, err); !reflect.DeepEqual(*d, reasontext.Detail{Quota: reasontext.QuotaFree, FreeGiB: 30, NeedGiB: 40}) {
		t.Errorf("free: %+v", *d)
	}
}

// A start of a Claude run the provider refuses before any exec carries the refusal's numbers to the runner (runner.StartRefusalDetail), for its sentence.
func TestARefusalBeforeExecCarriesItsNumbersToTheRunner(t *testing.T) {
	d := &reasontext.Detail{Used: 1, Own: 2, Bound: 2}
	r := refusedBeforeExec(&workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonHostFull, Detail: d})
	got, ok := r.(interface{ StartRefusedDetail() *reasontext.Detail })
	if !ok || got.StartRefusedDetail() != d {
		t.Errorf("%#v", r)
	}
}
