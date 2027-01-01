package console

import (
	"context"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// FIX-2979 (D's P2-1 of #2971): the fixture of the full walk gives every page of the dashboard its source, so no page is left out of the walk for want of one: profiles, archives, machines, the
// list of settings keys, the read key, the worker-add page and an extension page.

type fullProfiles struct{ now time.Time }

func (f fullProfiles) Profiles(context.Context) (dashboard.ProfilesModel, error) {
	return dashboard.ProfilesModel{Now: f.now, SecretsGate: "open", Profiles: []dashboard.ProfileRow{{Name: "p1", Description: "the first", Version: 1, Model: "m", GitName: "A", GitEmail: "a@x.invalid",
		Secrets: []dashboard.ProfileSecretRow{{Name: "tok", Fingerprint: "00000001", SetAt: f.now, Expires: f.now.Add(24 * time.Hour)}}}}}, nil
}

const fullArchiveID = "0123456789ab"

type fullArchives struct{ now time.Time }

func (f fullArchives) row() dashboard.ArchivedRow {
	return dashboard.ArchivedRow{ID: fullArchiveID, Project: "api", Workspace: "main", Agent: "hopper", At: f.now.Add(-48 * time.Hour), Bytes: 4096, Files: 3, LastJob: "Fix it", Branch: "cirak/hopper"}
}
func (f fullArchives) Archived() ([]dashboard.ArchivedRow, int, error) {
	return []dashboard.ArchivedRow{f.row()}, 0, nil
}
func (f fullArchives) ArchivedOne(id string) (dashboard.ArchivedRow, bool) {
	return f.row(), id == fullArchiveID
}
func (f fullArchives) ArchivedDownload(string) (dashboard.ArchivedSend, error) {
	return nil, dashboard.ErrArchivedUnverified
}
func (f fullArchives) ArchivedPolicy() (int, error) { return 90, nil }
func (f fullArchives) ArchivedAlso() (int, error)   { return 0, nil }

type fullMachines struct{}

func (fullMachines) Machines(context.Context) ([]dashboard.MachineRow, error) {
	return []dashboard.MachineRow{{ID: "m1", Name: "box", OS: "Linux", Cores: 4, CoresTotal: 8, State: "on", MemUsedGB: 2, MemForAgentGB: 8, Agents: []string{"hopper"}}}, nil
}
func (fullMachines) Machine(_ context.Context, id string) (dashboard.MachineDetail, bool, error) {
	return dashboard.MachineDetail{MachineRow: dashboard.MachineRow{ID: "m1", Name: "box", OS: "Linux", State: "on"}, RemoveAfterDays: 30}, id == "m1", nil
}

type fullSettings struct{}

func (fullSettings) SettingsRows(context.Context) []dashboard.SettingsRow {
	return []dashboard.SettingsRow{{Key: "workspace.max", Value: "4", Source: "default", State: "changeable"}}
}

type fullWorkerAdd struct{}

func (fullWorkerAdd) WorkerAdd(context.Context, string) (dashboard.WorkerAddModel, error) {
	return dashboard.WorkerAddModel{}, nil
}

type fullExtensions struct{}

func (fullExtensions) Extensions(_ context.Context, w string) (dashboard.ExtensionsModel, error) {
	return dashboard.ExtensionsModel{Worker: w, Seen: true, Approvable: true, Digest: "0123456789012345678901234567890123456789012345678901234567890123",
		Rows: []dashboard.ExtensionsRow{{Kind: "plugin", Name: "x", State: "new"}}, New: 1}, nil
}

// spyTransport counts what the gate forwarded: a 404 the gate gave without forwarding is the gate's own (no route); one the dashboard gave is an address it does not know.
type spyTransport struct {
	h      http.Handler
	passed *atomic.Int64
}

func (s spyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	s.passed.Add(1)
	return handlerTransport{s.h}.RoundTrip(r)
}
