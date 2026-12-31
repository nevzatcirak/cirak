package wslife

import (
	"context"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ROOM (D222, task #2759): the starts of the last hour against workspace_start_per_hour, read without taking one.
func TestStartsInTheHourAreReadWithoutTakingOne(t *testing.T) {
	w := newWorld(t, Config{WorkspaceStartPerHour: 2})
	ctx := context.Background()
	if used, max := w.m.StartsInHour(); used != 0 || max != 2 {
		t.Fatalf("%d of %d", used, max)
	}
	w.add(wsA, workspace.StatusStopped, time.Hour)
	if err := w.m.StartNow(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ { // asking does not count
		if used, _ := w.m.StartsInHour(); used != 1 {
			t.Fatalf("after one start: %d", used)
		}
	}
	w.add(wsA, workspace.StatusStopped, time.Hour)
	if err := w.m.StartNow(ctx, wsA); err != nil {
		t.Fatalf("the second start was taken by the asking: %v", err)
	}
	if used, _ := w.m.StartsInHour(); used != 2 {
		t.Errorf("after two: %d", used)
	}
	w.now = w.now.Add(61 * time.Minute)
	if used, _ := w.m.StartsInHour(); used != 0 {
		t.Errorf("after the hour: %d", used)
	}
}
