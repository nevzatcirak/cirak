package console

import "testing"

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
