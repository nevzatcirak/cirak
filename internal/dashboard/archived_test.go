package dashboard

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// ARCHIVE-DOWNLOAD (#2723, D213, D214): the list, the page of one archive and the download.

type fakeArchives struct {
	rows  []ArchivedRow
	bad   int
	err   error
	derr  error
	body  string
	sendE error
	calls []string
	open  int
	keep  int
	kerr  error
	also  int
}

func (f *fakeArchives) Archived() ([]ArchivedRow, int, error) { return f.rows, f.bad, f.err }
func (f *fakeArchives) ArchivedOne(id string) (ArchivedRow, bool) {
	for _, r := range f.rows {
		if r.ID == id {
			return r, true
		}
	}
	return ArchivedRow{}, false
}
func (f *fakeArchives) ArchivedPolicy() (int, error) { return f.keep, f.kerr }
func (f *fakeArchives) ArchivedAlso() (int, error)   { return f.also, f.kerr }
func (f *fakeArchives) ArchivedDownload(id string) (ArchivedSend, error) {
	f.calls = append(f.calls, id)
	if f.derr != nil {
		return nil, f.derr
	}
	f.open++
	return &fakeSend{f: f}, nil
}

type fakeSend struct{ f *fakeArchives }

func (s *fakeSend) Name() string { return "cirak-portfolio-hopper-20261213T102030Z.tar" }
func (s *fakeSend) Size() int64  { return int64(len(s.f.body)) }
func (s *fakeSend) Send(w io.Writer) error {
	_, _ = io.WriteString(w, s.f.body)
	return s.f.sendE
}
func (s *fakeSend) Close() { s.f.open-- }

var arcT = time.Date(2026, 12, 13, 10, 20, 30, 0, time.UTC)

func archivesRig() (*fakeArchives, http.Handler) {
	f := &fakeArchives{rows: []ArchivedRow{
		{ID: "0123456789ab", Project: "portfolio", Workspace: "main", Agent: "hopper", At: arcT, Bytes: 3 << 20, Files: 3, LastJob: "Fixed the menu <b>x</b>", Branch: "fix/menu", OnGitHub: true},
		{ID: "ba9876543210", Project: "shop", Workspace: "main", Agent: "kindi", At: arcT.Add(-time.Hour), Bytes: 100, Files: 2},
	}, body: "TARBYTES"}
	return f, NewHandlerOptions(NullSource{}, nil, Options{Archives: f})
}

func TestTheArchivedListShowsDateSizeJobAndEscapesWhatItShows(t *testing.T) {
	_, h := archivesRig()
	rr := serveReq(h, newGet("/archived"))
	b := rr.Body.String()
	if rr.Code != 200 || !strings.Contains(b, "<h1 id=\"h-main\">Archives</h1>") || !strings.Contains(b, "/archived/0123456789ab") || !strings.Contains(b, "portfolio") || !strings.Contains(b, "13 Dec 2026, 10:20 UTC") || !strings.Contains(b, "2 archives, 3 MB on this server.") {
		t.Fatalf("%d %s", rr.Code, b)
	}
	if strings.Contains(b, "<b>x</b>") || !strings.Contains(b, "&lt;b&gt;x&lt;/b&gt;") {
		t.Error("a job text was not escaped")
	}
	if strings.Contains(b, "/download") || strings.Contains(b, "ws_") {
		t.Error("the list names a download or a workspace id")
	}
}

func TestTheArchivedPageOfOneSaysBranchOnGitHubAndWarnsThatItMayHoldSecrets(t *testing.T) {
	_, h := archivesRig()
	b := serveReq(h, newGet("/archived/0123456789ab")).Body.String()
	for _, want := range []string{"fix/menu, on GitHub", "may hold secrets", "/archived/0123456789ab/download", "3 MB", "Fixed the menu"} {
		if !strings.Contains(b, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	b2 := serveReq(h, newGet("/archived/ba9876543210")).Body.String()
	if strings.Count(b2, "Not known") != 2 {
		t.Errorf("an archive with no job and no branch must say so: %s", b2)
	}
}

func TestTheArchivedRoutesAnswer404ForWhatIsNotAnId(t *testing.T) {
	f, h := archivesRig()
	for _, p := range []string{"/archived/", "/archived/xyz", "/archived/0123456789AB", "/archived/0123456789abc", "/archived/0123456789ab/other", "/archived/0123456789ab/download/x", "/archived/ffffffffffff", "/archived/ffffffffffff/download", "/archived?x=1", "/archived/0123456789ab?x=1", "/archived/0123456789ab/download?path=/etc/passwd"} {
		if rr := serveReq(h, newGet(p)); rr.Code != 404 {
			t.Errorf("%s: %d", p, rr.Code)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("a download was prepared for a request that names no archive: %v", f.calls)
	}
	if rr := serveReq(NewHandlerOptions(NullSource{}, nil, Options{}), newGet("/archived")); rr.Code != 404 {
		t.Errorf("without a source: %d", rr.Code)
	}
}

func TestTheDownloadIsAnAttachmentOfAFixedNameWithTheLengthItPromised(t *testing.T) {
	f, h := archivesRig()
	rr := serveReq(h, newGet("/archived/0123456789ab/download"))
	hd := rr.Header()
	if rr.Code != 200 || rr.Body.String() != "TARBYTES" || hd.Get("Content-Disposition") != `attachment; filename="cirak-portfolio-hopper-20261213T102030Z.tar"` || hd.Get("Content-Type") != "application/x-tar" ||
		hd.Get("X-Content-Type-Options") != "nosniff" || hd.Get("Content-Length") != "8" || hd.Get("Cache-Control") != "no-store" || !strings.Contains(hd.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("%d %v %q", rr.Code, hd, rr.Body.String())
	}
	if f.open != 0 {
		t.Error("the slot was not given back")
	}
	if len(f.calls) != 1 || f.calls[0] != "0123456789ab" {
		t.Errorf("calls %v", f.calls)
	}
	head := serveReq(h, httptest.NewRequest(http.MethodHead, "/archived/0123456789ab/download", nil))
	if head.Code != 200 || head.Body.Len() != 0 || f.open != 0 {
		t.Errorf("HEAD %d %d", head.Code, head.Body.Len())
	}
	if p := serveReq(h, httptest.NewRequest(http.MethodPost, "/archived/0123456789ab/download", nil)); p.Code != 405 && p.Code != 404 {
		t.Errorf("POST %d", p.Code)
	}
}

func TestADownloadThatIsRefusedSaysWhyAndSendsNothing(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		code int
	}{"busy": {ErrArchivedBusy, 429}, "too big": {ErrArchivedTooBig, 413}, "unverified": {ErrArchivedUnverified, 409}, "another error": {errors.New("disk /secret/path"), 409}} {
		f, h := archivesRig()
		f.derr = c.err
		rr := serveReq(h, newGet("/archived/0123456789ab/download"))
		if rr.Code != c.code || strings.Contains(rr.Body.String(), "TARBYTES") || strings.Contains(rr.Body.String(), "/secret") || rr.Header().Get("Content-Disposition") != "" {
			t.Errorf("%s: %d %q", name, rr.Code, rr.Body.String())
		}
	}
}

func TestABrokenStreamEndsTheConnectionInsteadOfLookingWhole(t *testing.T) {
	f, h := archivesRig()
	f.sendE = ErrArchivedBroken
	defer func() {
		if r := recover(); r != http.ErrAbortHandler {
			t.Errorf("recovered %v", r)
		}
		if f.open != 0 {
			t.Error("the slot was not given back")
		}
	}()
	serveReq(h, newGet("/archived/0123456789ab/download"))
	t.Error("the handler returned normally")
}

func TestTheListSaysSoWhenARecordCannotBeReadOrNothingIsArchived(t *testing.T) {
	f, h := archivesRig()
	f.bad = 1
	if b := serveReq(h, newGet("/archived")).Body.String(); !strings.Contains(b, "could not be read, so some archives are not listed") {
		t.Error("an unreadable record is not said")
	}
	f.rows, f.bad = nil, 0
	if b := serveReq(h, newGet("/archived")).Body.String(); !strings.Contains(b, "Nothing is archived.") {
		t.Error("the empty list says nothing")
	}
	f.err = errors.New("x")
	if rr := serveReq(h, newGet("/archived")); rr.Code != 503 {
		t.Errorf("an error: %d", rr.Code)
	}
}

func TestTheArchivePageHasTheTypedIdDeleteAndItsScriptAndTheListHasNoDeleteCard(t *testing.T) {
	_, h := archivesRig()
	b := serveReq(h, newGet("/archived/0123456789ab")).Body.String()
	for _, want := range []string{`id="arc-delete-id"`, `id="arc-delete"`, `data-arc="0123456789ab"`, `disabled`, `<script src="/dashboard-archived.js"></script>`, "cannot be undone", "type its ID, <code>0123456789ab</code>"} {
		if !strings.Contains(b, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if l := serveReq(h, newGet("/archived")).Body.String(); strings.Contains(l, "arc-delete") {
		t.Error("the list carries the delete")
	}
}

func TestTheArchivedScriptPostsOnlyTheIdTheCardNamesToTheDeleteRoute(t *testing.T) {
	js := readAsset(t, scriptArchived)
	for _, want := range []string{"'/archived/' + id + '/delete'", `'{"confirm":"' + id + '"}'`, "/^[0-9a-f]{12}$/", "X-Cirak-Console-Action", "redirect: 'error'", "di.value !== id"} {
		if !strings.Contains(js, want) {
			t.Errorf("the script lacks %q", want)
		}
	}
}

func TestTheListOffersTheDeleteByItselfChoiceWithTheCurrentValueSelected(t *testing.T) {
	for keep, want := range map[int]string{0: `<option value="0" selected>`, 90: `<option value="90" selected>`, 365: `<option value="365" selected>`} {
		f, h := archivesRig()
		f.keep = keep
		b := serveReq(h, newGet("/archived")).Body.String()
		if !strings.Contains(b, want) || strings.Count(b, " selected>") != 1 || !strings.Contains(b, `id="arc-keep-save"`) || !strings.Contains(b, `<script src="/dashboard-archived.js">`) || !strings.Contains(b, "a week before") {
			t.Errorf("keep %d: %s", keep, b)
		}
	}
	f, h := archivesRig()
	f.kerr = errors.New("x")
	if b := serveReq(h, newGet("/archived")).Body.String(); strings.Contains(b, "arc-keep") {
		t.Error("an unreadable choice is offered: saving over it would hide it")
	}
}

func TestTheArchivedScriptPostsOnlyTheThreeChoices(t *testing.T) {
	js := readAsset(t, scriptArchived)
	for _, want := range []string{"'/archived/policy'", `'{"keep_days":' + n + ',"also":' + also + '}'`, "n !== '0' && n !== '90' && n !== '365'"} {
		if !strings.Contains(js, want) {
			t.Errorf("the script lacks %q", want)
		}
	}
}
