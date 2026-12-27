package wslife

import (
	"context"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// TOOLCHAIN-3 (task #2050, ADR-038 A11 slice 2 (b)): a view says Preparing when the provider says its installer runs, and only then.

type preparingCtl struct {
	ctl
	on map[workspace.ID]bool
}

func (c preparingCtl) Preparing(id workspace.ID) bool { return c.on[id] }

func TestAViewSaysPreparingOnlyWhileTheProvidersInstallerRuns(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusRunning, time.Hour)
	for _, on := range []bool{true, false} {
		c := preparingCtl{ctl{w}, map[workspace.ID]bool{wsA: on}}
		v, err := NewViews(ViewDeps{Records: recs{w}, Controls: c, Evidence: evid{w}}).View(context.Background(), wsA)
		if err != nil || v.Preparing != on {
			t.Errorf("provider says %v: view %+v err %v", on, v, err)
		}
	}
	// a provider that has no such question (the plain controls): never preparing, no panic
	if v, err := NewViews(ViewDeps{Records: recs{w}, Controls: ctl{w}, Evidence: evid{w}}).View(context.Background(), wsA); err != nil || v.Preparing {
		t.Errorf("%+v %v", v, err)
	}
}
