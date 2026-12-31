package console

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/access"
)

// ARCHIVE-DOWNLOAD (#2723): the gate forwards the list, the page of one archive and its download, the id in its closed shape and nothing else.
func TestTheGateForwardsTheArchivedPagesInTheirClosedShape(t *testing.T) {
	for p, want := range map[string]string{
		"/archived/0123456789ab": tmplArchived, "/archived/0123456789ab/download": tmplArchivedDownload,
		"/archived/": "", "/archived/0123456789a": "", "/archived/0123456789abc": "", "/archived/0123456789AB": "", "/archived/0123456789ab/": "", "/archived/0123456789ab/download/": "",
		"/archived/0123456789ab/delete": "", "/archived/../etc": "", "/archived/0123456789ab/..": "", "/archived/ws_abcdefghijklmnopqrstuvwxyz": "", "/archived/012345678%2fab": "",
	} {
		got := ""
		if rest, ok := cutPrefixIn(p, archivedPrefix); ok {
			_, got, _, _ = matchArchivedPath(rest)
		}
		if got != want {
			t.Errorf("%s: template %q, want %q", p, got, want)
		}
	}
	if !exactSet["/archived"] {
		t.Error("/archived is not forwarded")
	}
}

// deadlineWriter is a response writer that records the write deadline a handler asks for (the gate's ResponseController reaches it through SetWriteDeadline).
type deadlineWriter struct {
	*httptest.ResponseRecorder
	deadlines []time.Time
}

func (d *deadlineWriter) SetWriteDeadline(t time.Time) error {
	d.deadlines = append(d.deadlines, t)
	return nil
}

func TestTheDownloadGetsALongWriteDeadlineAndNoOtherPageDoes(t *testing.T) {
	for p, long := range map[string]bool{"/archived/0123456789ab/download": true, "/archived/0123456789ab": false, "/archived": false, "/health": false} {
		g, _, _ := newGate(t)
		w := &deadlineWriter{ResponseRecorder: httptest.NewRecorder()}
		g.ServeHTTP(w, req("GET", p))
		if long {
			if len(w.deadlines) != 1 || w.deadlines[0].Sub(time.Now()) < 10*time.Minute {
				t.Errorf("%s: deadlines %v", p, w.deadlines)
			}
		} else if len(w.deadlines) != 0 {
			t.Errorf("%s: a page got a write deadline: %v", p, w.deadlines)
		}
	}
}

func TestTheAccessRowsOfTheArchivedPagesAreOwnerOnlyForTheDownload(t *testing.T) {
	want := map[string]access.Row{"/archived": access.RowSeeState, "/archived/{id}": access.RowSeeState, "/archived/{id}/download": access.RowSeeSecrets}
	for tm, row := range want {
		if access.RouteRows[tm] != row {
			t.Errorf("%s: row %v, want %v", tm, access.RouteRows[tm], row)
		}
	}
}
