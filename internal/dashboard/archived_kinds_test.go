package dashboard

import (
	"net/http"
	"strings"
	"testing"
)

// ARCHIVES-ALL (#3051): the list names all three kinds; a folder that cannot be read is named and offers nothing to send or delete.

func kindsRig() (*fakeArchives, http.Handler) {
	f, _ := archivesRig()
	f.rows = append(f.rows,
		ArchivedRow{ID: "aaaaaaaaaaaa", Kind: "workspace", WorkspaceID: "ws_bbcdefghijklmnopqrstuvwxyz", At: arcT, Bytes: 5 << 10, Files: 2},
		ArchivedRow{ID: "bbbbbbbbbbbb", Kind: "project", Project: "old-site", At: arcT, Bytes: 7 << 10, Files: 3},
		ArchivedRow{ID: "cccccccccccc", Kind: "unreadable", WorkspaceID: "ws_cbcdefghijklmnopqrstuvwxyz", At: arcT})
	return f, NewHandlerOptions(NullSource{}, nil, Options{Archives: f})
}

func TestTheListNamesAWorkspaceAProjectAndAFolderThatCannotBeRead(t *testing.T) {
	_, h := kindsRig()
	b := serveReq(h, newGet("/archived")).Body.String()
	for _, want := range []string{"Workspace removed with its export", "ws_bbcdefghijklmnopqrstuvwxyz", "Project removed with its copy", "old-site", "Folder that cannot be read", "ws_cbcdefghijklmnopqrstuvwxyz",
		"/archived/aaaaaaaaaaaa", "/archived/bbbbbbbbbbbb", "/archived/cccccccccccc", "5 archives,"} {
		if !strings.Contains(b, want) {
			t.Errorf("the list lacks %q", want)
		}
	}
	if strings.Contains(b, "No agent is archived") || strings.Contains(b, "Archived agents") {
		t.Error("the list still speaks of agents alone")
	}
}

func TestThePageOfAWorkspaceAndOfAProjectHasTheDownloadAndTheTypedDelete(t *testing.T) {
	_, h := kindsRig()
	for id, what := range map[string]string{"aaaaaaaaaaaa": "Workspace removed with its export", "bbbbbbbbbbbb": "Project removed with its copy"} {
		b := serveReq(h, newGet("/archived/"+id)).Body.String()
		for _, want := range []string{what, "/archived/" + id + "/download", `id="arc-delete"`, "type its ID, <code>" + id + "</code>", "/" + scriptArchived} {
			if !strings.Contains(b, want) {
				t.Errorf("%s: the page lacks %q", id, want)
			}
		}
		if strings.Contains(b, "Last job") || strings.Contains(b, "Branch") {
			t.Errorf("%s: it shows what only an agent has", id)
		}
	}
}

func TestThePageOfAFolderThatCannotBeReadOffersNoDownloadNoDeleteAndNoScript(t *testing.T) {
	_, h := kindsRig()
	b := serveReq(h, newGet("/archived/cccccccccccc")).Body.String()
	if !strings.Contains(b, "Folder that cannot be read") || !strings.Contains(b, "ws_cbcdefghijklmnopqrstuvwxyz") || !strings.Contains(b, "cannot be downloaded or deleted from the console") {
		t.Errorf("it does not name the folder: %s", b)
	}
	for _, no := range []string{"/download", "arc-delete", scriptArchived, "<button"} {
		if strings.Contains(b, no) {
			t.Errorf("the page has %q", no)
		}
	}
}

func TestTheChoiceOfKindsIsShownAsItWasChosen(t *testing.T) {
	for also, want := range map[int][2]bool{0: {false, false}, 1: {true, false}, 2: {false, true}, 3: {true, true}} {
		f, h := kindsRig()
		f.also = also
		b := serveReq(h, newGet("/archived")).Body.String()
		ws := strings.Contains(b, `id="arc-also-ws" checked`)
		pr := strings.Contains(b, `id="arc-also-pr" checked`)
		if ws != want[0] || pr != want[1] || !strings.Contains(b, `id="arc-also-ws"`) || !strings.Contains(b, `id="arc-also-pr"`) {
			t.Errorf("also=%d: workspaces checked %v, projects checked %v", also, ws, pr)
		}
	}
}

func TestTheScriptPostsTheKindsTheBoxesChose(t *testing.T) {
	js := readAsset(t, scriptArchived)
	for _, want := range []string{"'arc-also-ws'", "'arc-also-pr'", "kw.checked ? 1 : 0", "kp.checked ? 2 : 0", `',"also":' + also`} {
		if !strings.Contains(js, want) {
			t.Errorf("the script lacks %q", want)
		}
	}
}
