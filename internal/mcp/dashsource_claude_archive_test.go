package mcp

import (
	"context"
	"errors"
	"testing"

	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// ADR-025 A1 (D77): an archived Claude session is hidden from the dashboard by default and shown, flagged "archived", with the filter, exactly
// as an archived OpenCode session (D17 Q7); its detail follows the same rule; an overlay that cannot answer fails the list, never a guess.

func claudeDash(t *testing.T, ov ArchiveOverlay) dashboard.Source {
	t.Helper()
	s, _ := newDashServer(t, []string{claudeGlobal}, nil)
	fc := newFakeClaude()
	fc.sess = append(fc.sess, fc.sess[0])
	fc.sess[1].ID = claudeOther
	s.Claude = fc
	p := *s.Policy
	p.Sessions = map[string]bool{claudeGlobal: true, claudeOther: true}
	s.Policy = &p
	return s.DashboardSource(ov)
}

func claudeRows(t *testing.T, src dashboard.Source, ctx context.Context) map[string]dashboard.Session {
	t.Helper()
	rows, err := src.Sessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]dashboard.Session{}
	for _, r := range rows {
		if r.Harness == "claudecode" {
			out[r.ID] = r
		}
	}
	return out
}

func TestDashboardHidesAnArchivedClaudeSession(t *testing.T) {
	other := claudeOther[len("claudecode:"):]
	src := claudeDash(t, archiveFake{archived: map[string]bool{claudeGlobal: true}})
	ctx := context.Background()
	rows := claudeRows(t, src, ctx)
	if _, listed := rows[claudeUUID]; listed {
		t.Fatalf("an archived Claude session is listed by default: %+v", rows)
	}
	if r, ok := rows[other]; !ok || r.Archived {
		t.Fatalf("the other Claude session: %+v", rows)
	}
	rows = claudeRows(t, src, dashboard.WithArchived(ctx))
	if r, ok := rows[claudeUUID]; !ok || !r.Archived || rows[other].Archived {
		t.Fatalf("with the filter: %+v", rows)
	}
	if _, err := src.SessionDetail(ctx, "claudecode", claudeUUID); !errors.Is(err, dashboard.ErrNotFound) {
		t.Fatalf("archived Claude detail without the filter: %v", err)
	}
	d, err := src.SessionDetail(dashboard.WithArchived(ctx), "claudecode", claudeUUID)
	if err != nil || !d.Archived {
		t.Fatalf("archived Claude detail with the filter: %+v %v", d.Session, err)
	}
	if d, err := src.SessionDetail(ctx, "claudecode", other); err != nil || d.Archived {
		t.Fatalf("a Claude session that is not archived: %+v %v", d.Session, err)
	}
}

func TestDashboardClaudeRowsFailClosedOnAnUnknownOverlay(t *testing.T) {
	src := claudeDash(t, archiveFake{err: errors.New("overlay unavailable")})
	if _, err := src.Sessions(context.Background()); err == nil {
		t.Fatal("the list was returned without the overlay's answer")
	}
	if _, err := src.SessionDetail(context.Background(), "claudecode", claudeUUID); err == nil || errors.Is(err, dashboard.ErrNotFound) {
		t.Fatalf("the detail without the overlay's answer: %v", err)
	}
}
