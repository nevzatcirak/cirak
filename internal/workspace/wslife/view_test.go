package wslife

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 A6 TF1a: the read model of the workspace pages. One View per record: what the Bridge's record says, what the daemon says, the last use, the sessions, the profile and whether
// it is stale. It holds names, states and counts, never a path outside a name, a receipt, a container, a mount or a daemon text.

type viewFakes struct {
	counts   map[workspace.ID][2]int
	countErr error
	versions map[string]int
	verErr   error
}

func (f viewFakes) Counts(_ context.Context, id workspace.ID) (int, int, error) {
	c := f.counts[id]
	return c[0], c[1], f.countErr
}
func (f viewFakes) Version(_ context.Context, name string) (int, error) {
	return f.versions[name], f.verErr
}

func newViews(w *world, f viewFakes) workspace.Viewer {
	return NewViews(ViewDeps{Records: recs{w}, Controls: ctl{w}, Evidence: evid{w}, Counts: f, Profiles: f})
}

func TestAViewHoldsTheRecordTheDaemonsWordTheLastUseTheSessionsAndTheStaleMark(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusRunning, 3*time.Hour)
	r := w.recs[wsA]
	r.Root, r.Profile, r.ProfileVersion, r.ProfileFiles, r.Receipt = "/srv/repos/acme-api", "work", 2, []string{"claude_oauth_token", "gitconfig"}, "RECEIPT-CANARY"
	w.recs[wsA] = r
	w.act[wsA] = Activity{LastActive: w.now.Add(-30 * time.Minute)}
	v, err := newViews(w, viewFakes{counts: map[workspace.ID][2]int{wsA: {2, 1}}, versions: map[string]int{"work": 3}}).View(context.Background(), wsA)
	if err != nil {
		t.Fatal(err)
	}
	if v.ID != wsA || v.Name != "acme-api" || v.Template != "go-worker" || v.Record != workspace.StatusRunning || v.Daemon != workspace.StatusRunning || !v.DaemonKnown || v.Drift {
		t.Errorf("identity and state: %+v", v)
	}
	if !v.LastUse.Equal(w.now.Add(-30 * time.Minute)) {
		t.Errorf("last use %v: the newest of the record's UpdatedAt and the last activity", v.LastUse)
	}
	if !v.SessionsKnown || v.Sessions != 2 || v.SessionsRunning != 1 {
		t.Errorf("sessions: %+v", v)
	}
	if v.Profile != "work" || v.ProfileVersion != 2 || !v.ProfileStale || len(v.ProfileFiles) != 2 || v.ProfileFiles[0] != "claude_oauth_token" {
		t.Errorf("profile: %+v", v)
	}
}

func TestAProfileAtItsCurrentVersionIsNotStale(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusStopped, time.Hour)
	r := w.recs[wsA]
	r.Profile, r.ProfileVersion = "work", 3
	w.recs[wsA] = r
	for cur, want := range map[int]bool{3: false, 2: false, 4: true} {
		v, _ := newViews(w, viewFakes{versions: map[string]int{"work": cur}}).View(context.Background(), wsA)
		if v.ProfileStale != want {
			t.Errorf("recorded 3, current %d: stale %v", cur, v.ProfileStale)
		}
	}
}

func TestAViewShowsADriftBetweenTheRecordAndTheDaemonAndNeverGuesses(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusRunning, time.Hour)
	w.status[wsA] = workspace.StatusStopped // the daemon says stopped
	v, _ := newViews(w, viewFakes{}).View(context.Background(), wsA)
	if !v.Drift || v.Record != workspace.StatusRunning || v.Daemon != workspace.StatusStopped {
		t.Errorf("drift: %+v", v)
	}
	// counts, versions and activity that cannot be read are "not known", never a number or a mark
	w.actErr = errors.New("store")
	v, err := newViews(w, viewFakes{countErr: errors.New("sessions"), verErr: errors.New("profiles")}).View(context.Background(), wsA)
	if err != nil {
		t.Fatalf("an unreadable part must not fail the whole view: %v", err)
	}
	if v.SessionsKnown || v.Sessions != 0 || v.ProfileStale || !v.LastUse.Equal(w.recs[wsA].UpdatedAt) {
		t.Errorf("unreadable parts: %+v", v)
	}
}

func TestAViewOfAWorkspaceTheDaemonDoesNotKnowSaysSo(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusRunning, time.Hour)
	delete(w.status, wsA)
	v, _ := newViews(w, viewFakes{}).View(context.Background(), wsA)
	if v.DaemonKnown && v.Daemon != "" && v.Daemon != workspace.StatusUnknown {
		t.Errorf("%+v", v)
	}
	if v.Record != workspace.StatusRunning {
		t.Errorf("the record's word is kept apart: %+v", v)
	}
}

func TestAViewNeverCarriesAPathAReceiptOrAControlCharacter(t *testing.T) {
	for root, want := range map[string]string{
		"/srv/repos/acme-api":                   "acme-api",
		"/srv/repos/acme.api_2":                 "acme.api_2",
		"/srv/repos/<script>alert(1)":           string(wsA), // a name outside the closed set falls back to the ID
		"/srv/repos/a\nb":                       string(wsA),
		"/srv/repos/" + strings.Repeat("x", 90): string(wsA),
		"":                                      string(wsA), "/": string(wsA), ".": string(wsA), "..": string(wsA),
	} {
		w := newWorld(t, Config{})
		w.add(wsA, workspace.StatusStopped, time.Hour)
		r := w.recs[wsA]
		r.Root, r.Receipt = root, "RECEIPT-CANARY"
		w.recs[wsA] = r
		v, err := newViews(w, viewFakes{}).View(context.Background(), wsA)
		if err != nil || v.Name != want {
			t.Errorf("root %q: name %q err %v, want %q", root, v.Name, err, want)
		}
		if strings.Contains(strings.Join([]string{v.Name, string(v.ID), v.Template, v.Profile}, "|"), "/srv") || strings.Contains(strings.Join(v.ProfileFiles, "|"), "CANARY") {
			t.Errorf("root %q: a path leaked: %+v", root, v)
		}
	}
}

func TestTheListIsNewestUseFirstAndAFailingRecordStoreFailsClosed(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusRunning, 5*time.Hour)
	w.add(wsB, workspace.StatusStopped, 2*time.Hour)
	w.add("ws_cccdefghijklmnopqrstuvwxyz", workspace.StatusStopped, 9*time.Hour)
	w.act[wsA] = Activity{LastActive: w.now.Add(-time.Hour)} // the activity makes A the newest
	vs, err := newViews(w, viewFakes{}).List(context.Background())
	if err != nil || len(vs) != 3 || vs[0].ID != wsA || vs[1].ID != wsB || vs[2].ID != "ws_cccdefghijklmnopqrstuvwxyz" {
		t.Fatalf("%v %+v", err, vs)
	}
	_, err = NewViews(ViewDeps{Records: failingRecs{}, Controls: ctl{w}, Evidence: evid{w}}).List(context.Background())
	var we *workspace.Error
	if !errors.As(err, &we) || we.Reason != workspace.ReasonUnavailable {
		t.Errorf("a failing store must be one closed reason: %v", err)
	}
	_, err = newViews(w, viewFakes{}).View(context.Background(), "ws_nobody")
	if !errors.As(err, &we) || we.Reason != workspace.ReasonUnknown {
		t.Errorf("an unknown workspace: %v", err)
	}
}

type failingRecs struct{ recs }

func (failingRecs) List(context.Context) ([]workspace.Record, error) {
	return nil, errors.New("/secret/path: disk")
}
