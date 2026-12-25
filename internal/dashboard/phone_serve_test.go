package dashboard

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// TestPhoneServe is the fixture server of the headless phone check (scripts/ui/phone-check.js, task #1616). It is OFF unless CIRAK_PHONE_SERVE=host:port is set,
// then it serves the console over fake data until it is killed: a session with a 200 character title and a 120 character path and 6 runs, the other pages with
// their fixtures. It reads no real file and contacts nothing.
func TestPhoneServe(t *testing.T) {
	addr := os.Getenv("CIRAK_PHONE_SERVE")
	if addr == "" {
		t.Skip("CIRAK_PHONE_SERVE is not set")
	}
	longTitle := strings.Repeat("Refactor the connector token handling and its tests ", 4)[:200]
	longPath := "/srv/demo/work/" + strings.Repeat("deeply-nested-directory/", 5)[:105]
	runs := make([]TranscriptRun, 0, 6)
	for i := 1; i <= 6; i++ {
		runs = append(runs, trRunOf(i, prose("hello "+strings.Repeat("word ", 40)), tool("Read", "/r/"+strings.Repeat("x", 90)+".go")))
	}
	claude := Session{Harness: "claudecode", ID: t8UUID, Title: longTitle, Root: longPath, State: "idle", LastActivity: v2Now.Add(-time.Hour)}
	rows := append(s3Catalog(), claude)
	exp := v2Now.Add(52 * time.Minute)
	fs := &fakeSource{rows: rows, execs: s3Execs(), health: s3Health(&exp), details: map[string]SessionDetail{
		"claudecode/" + t8UUID:  {Session: claude},
		"opencode/ses_demo0001": {Session: rows[0]},
	}}
	src := &trSource{fakeSource: fs, model: TranscriptModel{State: TranscriptOK, Runs: runs}}
	day := 24 * time.Hour
	o := v2Opts()
	o.Label = "bridge-a"
	o.Audit = fakeAuditOf(auditEntries(30, "session.create", "ok")...)
	o.CodeLink = func(_ []string, root string) (string, bool) { return "vscode://x?folder=" + root, true }
	o.Profiles = &fakeProfiles{model: ProfilesModel{SecretsGate: "open", Profiles: []ProfileRow{{Name: "default", Description: "the default", Version: 4, Model: "claude-opus-5-5", GitName: "Cirak Worker", GitEmail: "w@users.noreply.github.com", Secrets: []ProfileSecretRow{
		{Name: "github_token", Fingerprint: "0a1b2c3d", SetAt: pfNow.Add(-day), Expires: pfNow.Add(5 * day)}}}, {Name: "work", Version: 1}}}}
	o.Workspaces = &fakeWorkspaces{model: wsModel()} // ADR-038 A6 TF1b: the list and the pages of a running, a stopped and a failed workspace
	o.Extensions = &fakeExt{model: approvableModel()}
	o.WorkerAdd = &fakeAdd{model: WorkerAddModel{Job: goodJob("waiting_for_github")}}
	h := NewHandlerOptions(src, nil, o)
	t.Logf("serving on %s", addr)
	if err := http.ListenAndServe(addr, h); err != nil {
		t.Fatal(err)
	}
}
