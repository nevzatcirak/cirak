package docker

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

// ADR-038 slice W6 (sections 6.2 and 12, D67 Q2): delete only of a provider-created workspace, after a receipt, after its export re-verifies, default off. Fake daemon and fake file
// system only; the export is a real one in a real temporary directory.

type exportSource struct {
	items   map[string]string
	order   []string
	stashes int
}

func (s *exportSource) Export(_ context.Context, _ workspace.ID, emit func(wslife.Item) error) (wslife.NotKept, error) {
	for _, n := range s.order {
		if err := emit(wslife.Item{Name: n, Data: strings.NewReader(s.items[n])}); err != nil {
			return wslife.NotKept{}, err
		}
	}
	return wslife.NotKept{Stashes: s.stashes}, nil
}

type delRig struct {
	*ocRig
	art  string
	ref  string // <stamp>:<sha>, the record's receipt
	exp  wslife.ExportResult
	rcpt workspace.Receipt
}

func tmpArt(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "art")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	_ = os.Chmod(d, 0o755)
	return d
}

// newDelRig makes a workspace with its proxy and egress network, exports it for real, and records it dormant with that receipt; delete is configured unless off.
func newDelRig(t *testing.T, on bool, stashes int) *delRig {
	t.Helper()
	return newDelRigWith(t, on, stashes, nil)
}

// newDelRigWith is newDelRig with a change to the Config (the code-server tests of #1430 turn CodeServer on).
func newDelRigWith(t *testing.T, on bool, stashes int, mod func(*Config)) *delRig {
	t.Helper()
	art := tmpArt(t)
	r := newOCRig(t, func(c *Config, _ *OpenCodeConfig) {
		if on {
			c.Delete = &DeleteConfig{ArtifactDir: art}
		}
		if mod != nil {
			mod(c)
		}
	})
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	exp, err := wslife.Export(ctx, art, wsA, &exportSource{items: map[string]string{"work.bundle": "BUNDLE", "tree.diff": "DIFF"}, order: []string{"work.bundle", "tree.diff"}, stashes: stashes}, 1<<20, time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	rec := r.st.recs[wsA]
	rec.Status, rec.Receipt = workspace.StatusDormant, exp.Stamp+":"+exp.Manifest
	r.st.recs[wsA] = rec
	d := &delRig{ocRig: r, art: art, ref: rec.Receipt, exp: exp}
	d.rcpt = workspace.Receipt{ID: wsA, Kind: "docker", Exported: true, Ref: d.ref}
	return d
}

func (d *delRig) deletes() []string {
	var out []string
	for _, q := range d.d.requests() {
		if q.Method == "DELETE" {
			out = append(out, strings.TrimPrefix(q.Path, "/"+APIVersion))
		}
	}
	return out
}

func (d *delRig) untouched(t *testing.T, what string) {
	t.Helper()
	if n := d.deletes(); len(n) != 0 {
		t.Errorf("%s: a DELETE was sent: %v", what, n)
	}
	if len(d.fs.removed) != 0 {
		t.Errorf("%s: the storage was removed: %v", what, d.fs.removed)
	}
	if got := d.st.recs[wsA].Status; got != workspace.StatusDormant {
		t.Errorf("%s: the record is %s", what, got)
	}
	if _, err := wslife.Verify(d.exp.Dir, d.exp.Manifest); err != nil {
		t.Errorf("%s: the export changed: %v", what, err)
	}
}

func TestDeleteIsOffByDefaultAndNothingIsSentOrRemoved(t *testing.T) {
	d := newDelRig(t, false, 0)
	before := len(d.d.requests())
	wantErr(t, d.p.Delete(context.Background(), wsA, d.rcpt), workspace.CodeForbidden, workspace.ReasonDeleteOff)
	if len(d.d.requests()) != before {
		t.Errorf("a request was sent while delete is off")
	}
	d.untouched(t, "off")
}

func TestDeleteWithoutAReceiptThatIsThisWorkspacesDormantExportRefuses(t *testing.T) {
	for name, rc := range map[string]func(*delRig) workspace.Receipt{
		"the zero receipt":       func(*delRig) workspace.Receipt { return workspace.Receipt{} },
		"no ref":                 func(d *delRig) workspace.Receipt { r := d.rcpt; r.Ref = ""; return r },
		"not exported":           func(d *delRig) workspace.Receipt { r := d.rcpt; r.Exported = false; return r },
		"another workspace's id": func(d *delRig) workspace.Receipt { r := d.rcpt; r.ID = wsB; return r },
		"the host's kind":        func(d *delRig) workspace.Receipt { r := d.rcpt; r.Kind = "host"; return r },
		"another ref (another manifest)": func(d *delRig) workspace.Receipt {
			r := d.rcpt
			r.Ref = d.exp.Stamp + ":" + strings.Repeat("0", 64)
			return r
		},
		"another stamp, the right hash":    func(d *delRig) workspace.Receipt { r := d.rcpt; r.Ref = "20200101T000000Z:" + d.exp.Manifest; return r },
		"a malformed ref":                  func(d *delRig) workspace.Receipt { r := d.rcpt; r.Ref = "x"; return r },
		"a ref that walks out of the root": func(d *delRig) workspace.Receipt { r := d.rcpt; r.Ref = "../x:" + d.exp.Manifest; return r },
	} {
		d := newDelRig(t, true, 0)
		wantErr(t, d.p.Delete(context.Background(), wsA, rc(d)), workspace.CodeForbidden, workspace.ReasonReceipt)
		d.untouched(t, name)
	}
	// the record has no receipt at all (never dormant through an export): refused whatever the caller brings
	d := newDelRig(t, true, 0)
	r := d.st.recs[wsA]
	r.Receipt = ""
	d.st.recs[wsA] = r
	wantErr(t, d.p.Delete(context.Background(), wsA, d.rcpt), workspace.CodeForbidden, workspace.ReasonReceipt)
	if n := d.deletes(); len(n) != 0 {
		t.Errorf("deleted with no receipt on record: %v", n)
	}
}

func TestDeleteReVerifiesTheExportAtDeleteTime(t *testing.T) {
	for name, mod := range map[string]func(*delRig){
		"a file's content changed": func(d *delRig) { _ = os.WriteFile(filepath.Join(d.exp.Dir, "work.bundle"), []byte("BUNDLX"), 0o600) },
		"a file removed":           func(d *delRig) { _ = os.Remove(filepath.Join(d.exp.Dir, "tree.diff")) },
		"a file added":             func(d *delRig) { _ = os.WriteFile(filepath.Join(d.exp.Dir, "extra"), []byte("x"), 0o600) },
		"the manifest edited":      func(d *delRig) { _ = os.WriteFile(filepath.Join(d.exp.Dir, "manifest.json"), []byte("{}"), 0o600) },
		"a file's mode loosened":   func(d *delRig) { _ = os.Chmod(filepath.Join(d.exp.Dir, "work.bundle"), 0o644) },
		"the export removed":       func(d *delRig) { _ = os.RemoveAll(d.exp.Dir) },
	} {
		d := newDelRig(t, true, 0)
		mod(d)
		wantErr(t, d.p.Delete(context.Background(), wsA, d.rcpt), workspace.CodeForbidden, workspace.ReasonExportUnverified)
		if n := d.deletes(); len(n) != 0 || len(d.fs.removed) != 0 || d.st.recs[wsA].Status != workspace.StatusDormant {
			t.Errorf("%s: deletes %v removed %v record %s", name, n, d.fs.removed, d.st.recs[wsA].Status)
		}
	}
}

func TestAWorkspaceWithStashesIsNeverDeleted(t *testing.T) {
	d := newDelRig(t, true, 2)
	wantErr(t, d.p.Delete(context.Background(), wsA, d.rcpt), workspace.CodeForbidden, workspace.ReasonStashes)
	d.untouched(t, "stashes")
}

func TestOnlyADormantWorkspaceWhoseComputeIsDownIsDeleted(t *testing.T) {
	for _, st := range []workspace.Status{workspace.StatusRunning, workspace.StatusStopped, workspace.StatusFailed, workspace.StatusCreating, workspace.StatusDeleted} {
		d := newDelRig(t, true, 0)
		r := d.st.recs[wsA]
		r.Status = st
		d.st.recs[wsA] = r
		wantErr(t, d.p.Delete(context.Background(), wsA, d.rcpt), workspace.CodeForbidden, workspace.ReasonNotDormant)
		if n := d.deletes(); len(n) != 0 || len(d.fs.removed) != 0 {
			t.Errorf("%s: deletes %v removed %v", st, n, d.fs.removed)
		}
	}
	// a dormant record whose container the daemon says runs
	d := newDelRig(t, true, 0)
	d.d.setState("cirak-ws-"+string(wsA), "running")
	wantErr(t, d.p.Delete(context.Background(), wsA, d.rcpt), workspace.CodeForbidden, workspace.ReasonNotDormant)
	d.untouched(t, "a running container")
	// an unknown workspace
	wantErr(t, d.p.Delete(context.Background(), wsB, workspace.Receipt{ID: wsB, Kind: "docker", Exported: true, Ref: d.ref}), workspace.CodeForbidden, workspace.ReasonUnknown)
	wantErr(t, d.p.Delete(context.Background(), "ws_x", workspace.Receipt{}), workspace.CodeInvalid, workspace.ReasonInvalidSpec)
}

func TestDeleteRemovesTheComputeThenTheNetworksThenTheStorageAndKeepsTheExport(t *testing.T) {
	d := newDelRig(t, true, 0)
	before := len(d.d.requests())
	if err := d.p.Delete(context.Background(), wsA, d.rcpt); err != nil {
		t.Fatal(err)
	}
	var dels []string
	for _, q := range d.d.requests()[before:] {
		if q.Method == "DELETE" {
			dels = append(dels, strings.TrimPrefix(q.Path, "/"+APIVersion))
			if q.Query != "" || len(q.Body) != 0 {
				t.Errorf("a DELETE with a query or a body: %q %q (never forced, never with a volume)", q.Query, q.Body)
			}
		}
	}
	want := []string{"/containers/cirak-px-" + string(wsA), "/containers/cirak-ws-" + string(wsA), "/networks/cirak-eg-" + string(wsA), "/networks/cirak-ws-" + string(wsA)}
	if strings.Join(dels, " ") != strings.Join(want, " ") {
		t.Fatalf("deletes %v, want %v", dels, want)
	}
	if got := d.fs.removed; len(got) != 1 || got[0] != state+"/"+string(wsA) {
		t.Fatalf("the storage removed: %v", got)
	}
	rec := d.st.recs[wsA]
	if rec.Status != workspace.StatusDeleted || rec.Receipt != d.ref {
		t.Fatalf("record %+v: deleted, with its receipt kept", rec)
	}
	if _, err := wslife.Verify(d.exp.Dir, d.exp.Manifest); err != nil {
		t.Fatalf("the export is not intact after the delete: %v", err)
	}
	if d.d.containers["cirak-ws-"+string(wsA)] != nil || d.d.containers["cirak-px-"+string(wsA)] != nil || d.d.networks["cirak-ws-"+string(wsA)] != nil || d.d.networks["cirak-eg-"+string(wsA)] != nil {
		t.Fatal("something of the workspace is left in the daemon")
	}
	// never a forced removal, never another workspace's
	for _, q := range d.d.requests() {
		if q.Method == "DELETE" && strings.Contains(q.Path, string(wsB)) {
			t.Fatal("another workspace's object was deleted")
		}
	}
}

func TestADeleteThatWasHalfDoneCanBeRepeated(t *testing.T) {
	d := newDelRig(t, true, 0)
	ctx := context.Background()
	// the proxy and the harness are already gone (a first attempt removed them and then failed on the storage)
	_ = d.d.srvDelete("cirak-px-" + string(wsA))
	_ = d.d.srvDelete("cirak-ws-" + string(wsA))
	d.fs.removeErr = errors.New("permission denied: /secret/path")
	err := d.p.Delete(ctx, wsA, d.rcpt)
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonStorage)
	if strings.Contains(err.Error(), "secret") {
		t.Fatalf("the cause leaked: %v", err)
	}
	if d.st.recs[wsA].Status != workspace.StatusDormant {
		t.Fatalf("a failed delete changed the record: %s", d.st.recs[wsA].Status)
	}
	d.fs.removeErr = nil
	if err := d.p.Delete(ctx, wsA, d.rcpt); err != nil {
		t.Fatalf("the retry: %v", err)
	}
	if d.st.recs[wsA].Status != workspace.StatusDeleted {
		t.Fatalf("record %s", d.st.recs[wsA].Status)
	}
}

func TestADaemonThatFailsLeavesTheStorageAndTheRecordAlone(t *testing.T) {
	d := newDelRig(t, true, 0)
	d.d.failOn = "DELETE /containers/cirak-ws-" + string(wsA)
	err := d.p.Delete(context.Background(), wsA, d.rcpt)
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
	if strings.Contains(err.Error(), "DAEMONSECRET") {
		t.Fatalf("the daemon's text leaked: %v", err)
	}
	if len(d.fs.removed) != 0 || d.st.recs[wsA].Status != workspace.StatusDormant {
		t.Fatalf("removed %v record %s", d.fs.removed, d.st.recs[wsA].Status)
	}
}

func TestTheStorageIsCheckedBeforeAnythingIsDeleted(t *testing.T) {
	for name, mod := range map[string]func(*delRig){
		"the workspace directory is a link": func(d *delRig) {
			d.fs.files[state+"/"+string(wsA)] = FileInfo{Mode: os.ModeSymlink | 0o777, UID: 1000, GID: 1000}
		},
		"the workspace directory is not a directory": func(d *delRig) { d.fs.files[state+"/"+string(wsA)] = FileInfo{Mode: 0o600, UID: 1000, GID: 1000} },
		"another owner": func(d *delRig) {
			d.fs.files[state+"/"+string(wsA)] = FileInfo{Mode: os.ModeDir | 0o700, UID: 4242, GID: 4242}
		},
	} {
		d := newDelRig(t, true, 0)
		mod(d)
		wantErr(t, d.p.Delete(context.Background(), wsA, d.rcpt), workspace.CodeForbidden, workspace.ReasonOwnership)
		if n := d.deletes(); len(n) != 0 || len(d.fs.removed) != 0 {
			t.Errorf("%s: deletes %v removed %v", name, n, d.fs.removed)
		}
	}
}

func TestADeleteWithoutOpenCodeHasNoProxyToRemove(t *testing.T) {
	art := tmpArt(t)
	r := newRig(t, func(c *Config) { c.Delete = &DeleteConfig{ArtifactDir: art} })
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	exp, err := wslife.Export(ctx, art, wsA, &exportSource{items: map[string]string{"a": "x"}, order: []string{"a"}}, 1<<20, time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	rec := r.st.recs[wsA]
	rec.Status, rec.Receipt = workspace.StatusDormant, exp.Stamp+":"+exp.Manifest
	r.st.recs[wsA] = rec
	if err := r.p.Delete(ctx, wsA, workspace.Receipt{ID: wsA, Kind: "docker", Exported: true, Ref: rec.Receipt}); err != nil {
		t.Fatal(err)
	}
	for _, q := range r.d.requests() {
		if q.Method == "DELETE" && (strings.Contains(q.Path, "cirak-px-") || strings.Contains(q.Path, "cirak-eg-")) {
			t.Fatalf("a request for a proxy this workspace never had: %s", q.Path)
		}
	}
}

func TestTheArtifactDirectoryMayNotBeTheStateDirectoryOrNestedWithIt(t *testing.T) {
	for name, art := range map[string]string{"the state directory": state, "inside it": state + "/art", "above it": "/var/lib/cirak", "a relative path": "art", "empty": ""} {
		d := newFakeDaemon(t)
		f := newFakeFS()
		f.socket(d.Socket, 1005)
		ts, _ := workspace.ParseTemplates([]byte(`{"formatVersion":1,"templates":{"go-worker":{"image":"` + image + `","harnesses":["opencode"],"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20}}}`))
		_, err := New(Config{Socket: d.Socket, BridgeID: bridg, StateDir: state, Group: "cirak-wsx", BridgeUID: 1000, BridgeGID: 1000, Templates: ts, Registry: workspace.NewRegistry(&memState{}),
			MaxWorkspaces: 8, FS: f, Delete: &DeleteConfig{ArtifactDir: art}})
		if err == nil {
			t.Errorf("%s: accepted: an export could be deleted with its workspace", name)
		}
	}
}

func TestADeletedWorkspaceDoesNotCountAgainstTheCap(t *testing.T) {
	art := tmpArt(t)
	r := newOCRig(t, func(c *Config, _ *OpenCodeConfig) { c.MaxWorkspaces = 1; c.Delete = &DeleteConfig{ArtifactDir: art} })
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	rec := r.st.recs[wsA]
	rec.Status = workspace.StatusDeleted
	r.st.recs[wsA] = rec
	if _, err := r.p.Create(ctx, workspace.Spec{ID: wsB, Root: "/srv/work/proj", Template: "go-worker"}); err != nil {
		t.Fatalf("a deleted workspace still takes a slot: %v", err)
	}
}

func TestEveryDeleteRefusalSaysNothingOfPathsOrDaemonText(t *testing.T) {
	d := newDelRig(t, true, 0)
	_ = os.WriteFile(filepath.Join(d.exp.Dir, "work.bundle"), []byte("changed"), 0o600)
	err := d.p.Delete(context.Background(), wsA, d.rcpt)
	for _, bad := range []string{d.art, state, "/tmp", "work.bundle"} {
		if err != nil && strings.Contains(err.Error(), bad) {
			t.Errorf("the refusal carries %q: %v", bad, err)
		}
	}
}

// The ADR and CONTRACTS say what W6 built, what stays off, and the questions it leaves open.
func TestADR038AsBuiltW6AndTheContractNameWhatIsBuiltAndWhatIsOpen(t *testing.T) {
	a, err := os.ReadFile("../../../docs/adr/ADR-038-workspace-providers.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(a)
	i := strings.Index(s, "**As built (W6, task #1187).**")
	if i < 0 {
		t.Fatal("ADR-038 lacks the W6 as-built note")
	}
	note := s[i:]
	if j := strings.Index(note, "\n## "); j >= 0 {
		note = note[:j]
	}
	for _, want := range []string{"fake daemon", "not used by the Bridge yet", "default off", "`DeleteConfig`", "`workspace_delete_off`", "`workspace_receipt`", "re-verifies", "`workspace_export_unverified`",
		"`workspace_has_stashes`", "`workspace_not_dormant`", "`DELETE /containers/{name}`", "`DELETE /networks/{name}`", "never forced", "the export is never deleted", "tombstone", "never deletes a host workspace",
		"no path from the assistant or a worker", "`go list -deps`", "directly or through any other package", "for linux and darwin", "cannot host such an import", "Wiring rule", "a function value", "any `Lstat` error other than \"does not exist\"", "`delete_after_days`", "`delete_manual`", "audit", "UNVERIFIED", "DESIGN-QUESTIONs", "`workspace_storage`"} {
		if !strings.Contains(note, want) {
			t.Errorf("the W6 note lacks %q", want)
		}
	}
	c, err := os.ReadFile("../../../docs/CONTRACTS.md")
	if err != nil {
		t.Fatal(err)
	}
	k := strings.Index(string(c), "### ADR-038 W6: delete of a provider-created workspace")
	if k < 0 {
		t.Fatal("CONTRACTS lacks the W6 section")
	}
	sec := string(c)[k:]
	if e := strings.Index(sec[3:], "\n### "); e >= 0 {
		sec = sec[:e+3]
	}
	for _, want := range []string{"default off", "`workspace_delete_off`", "receipt", "re-verifies", "never deletes a host workspace", "the export is never deleted", "no path from the assistant or a worker", "directly or through any other package", "UNVERIFIED"} {
		if !strings.Contains(sec, want) {
			t.Errorf("the CONTRACTS W6 section lacks %q", want)
		}
	}
}

// A record whose own receipt is not a plain timestamp (a hand-edited workspaces.json) is no receipt: the path of the export is never built from it.
func TestARecordWhoseReceiptWalksOutOfItsDirectoryIsNoReceipt(t *testing.T) {
	for name, stamp := range map[string]string{
		"a path that lands on the real export": "../" + string(wsA) + "/" + "20261213T100000Z",
		"a dot segment":                        "..",
		"a slash":                              "a/b",
		"empty":                                "",
	} {
		d := newDelRig(t, true, 0)
		r := d.st.recs[wsA]
		r.Receipt = stamp + ":" + d.exp.Manifest
		d.st.recs[wsA] = r
		rc := d.rcpt
		rc.Ref = r.Receipt
		wantErr(t, d.p.Delete(context.Background(), wsA, rc), workspace.CodeForbidden, workspace.ReasonReceipt)
		if n := d.deletes(); len(n) != 0 || len(d.fs.removed) != 0 {
			t.Errorf("%s: deletes %v removed %v", name, n, d.fs.removed)
		}
	}
}

// ---- review #1190 (task #1191) ---------------------------------------------------------------------------------------------------------------------------------

// P2-1, B's probe P1: only "does not exist" means there is no storage directory. Any other error of the Lstat (a permission, an I/O error, a path that is not a directory) is
// a directory whose owner is not known: nothing is deleted, nothing is recorded.
func TestAnLstatErrorThatIsNotDoesNotExistRefusesBeforeAnyDelete(t *testing.T) {
	for name, e := range map[string]error{
		"a permission error": &os.PathError{Op: "lstat", Path: "/x", Err: os.ErrPermission},
		"an I/O error":       &os.PathError{Op: "lstat", Path: "/x", Err: errors.New("input/output error")},
		"not a directory":    &os.PathError{Op: "lstat", Path: "/x", Err: errors.New("not a directory")},
		"a plain error":      errors.New("boom /secret/path"),
	} {
		d := newDelRig(t, true, 0)
		d.fs.lstatErr = map[string]error{state + "/" + string(wsA): e}
		before := len(d.d.requests())
		err := d.p.Delete(context.Background(), wsA, d.rcpt)
		wantErr(t, err, workspace.CodeUpstream, workspace.ReasonStorage)
		if strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: the cause leaked: %v", name, err)
		}
		if n := d.deletes(); len(n) != 0 || len(d.fs.removed) != 0 {
			t.Errorf("%s: deletes %v removed %v", name, n, d.fs.removed)
		}
		for _, q := range d.d.requests()[before:] {
			if q.Method == "DELETE" {
				t.Errorf("%s: a DELETE was sent", name)
			}
		}
		if d.st.recs[wsA].Status != workspace.StatusDormant {
			t.Errorf("%s: the record is %s: a delete that could not look at the storage is not a delete", name, d.st.recs[wsA].Status)
		}
	}
}

func TestAStorageDirectoryThatIsAlreadyGoneIsNotAnError(t *testing.T) {
	d := newDelRig(t, true, 0)
	for k := range d.fs.files { // a first attempt removed it
		if k == state+"/"+string(wsA) || strings.HasPrefix(k, state+"/"+string(wsA)+"/") {
			delete(d.fs.files, k)
		}
	}
	if err := d.p.Delete(context.Background(), wsA, d.rcpt); err != nil {
		t.Fatal(err)
	}
	if len(d.fs.removed) != 0 || d.st.recs[wsA].Status != workspace.StatusDeleted {
		t.Fatalf("removed %v record %s", d.fs.removed, d.st.recs[wsA].Status)
	}
}

// P3-1: the engine itself refuses a DELETE that carries a query (a force flag, a volume), whoever built it: nothing is sent and the call is counted.
func TestTheEngineRefusesADeleteWithAQueryBeforeItIsSent(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	n := int64(0)
	for _, q := range []url.Values{{"force": {"1"}}, {"v": {"1"}}, {"link": {"true"}}, {"x": {""}}} {
		for _, p := range []string{"/containers/cirak-ws-" + string(wsA), "/networks/cirak-ws-" + string(wsA)} {
			n++
			if err := r.p.eng.call(ctx, "DELETE", p, q, nil, nil); err == nil {
				t.Fatalf("DELETE %s?%s was sent", p, q.Encode())
			}
		}
	}
	if len(r.d.requests()) != 0 {
		t.Fatalf("a refused DELETE reached the daemon: %v", r.d.requests())
	}
	if got := r.p.RefusedCalls(); got != n {
		t.Fatalf("refused %d, want %d", got, n)
	}
	r.refusedWant = n
}
