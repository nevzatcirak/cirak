package main

import (
	"testing"

	"github.com/nevzatcirak/cirak/internal/archives"
)

// ARCHIVES-ALL (#3051): the dashboard's reader hands over the kind and the id of each archive and the kinds the choice covers.
func TestTheArchivesReaderHandsOverTheKindOfEachRowAndTheChoiceOfKinds(t *testing.T) {
	r := archivesReader{dir: t.TempDir(), max: 1 << 20}
	if also, err := r.ArchivedAlso(); also != 0 || err != nil {
		t.Errorf("no file: %d %v", also, err)
	}
	row := archivedRowOf(archives.Archive{Kind: archives.KindWorkspace, ID: "aaaaaaaaaaaa", Workspace: "ws_bbcdefghijklmnopqrstuvwxyz"})
	if row.Kind != "workspace" || row.WorkspaceID != "ws_bbcdefghijklmnopqrstuvwxyz" {
		t.Errorf("row %+v", row)
	}
	if row = archivedRowOf(archives.Archive{Kind: archives.KindProject, ID: "bbbbbbbbbbbb", Project: "old-site"}); row.Kind != "project" || row.Project != "old-site" {
		t.Errorf("row %+v", row)
	}
}
