package main

import (
	"context"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
	"log"
	"os"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/console"
	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/ocdata"
)

// openDashboard starts the ADR-023 read-only dashboard when
// CIRAK_DASHBOARD_SOCKET or CIRAK_DASHBOARD_ADDR is set, and returns nil, nil
// when neither is (the default: no listener, no port, no socket). A bad
// configuration (a non-loopback address, a socket directory that is not 0700,
// both settings at once, an invalid operator redaction pattern) is a startup error.
// source builds the read-only production data source; it is called only when the
// dashboard is enabled, so a disabled dashboard builds nothing and makes no native
// request. A nil source (tests) serves the NullSource.
func openDashboard(env func(string) string, source func() dashboard.Source) (*dashboard.Server, error) {
	return openDashboardWith(env, source, nil, nil)
}

// openDashboardWith is openDashboard with the workspace pages' reader (ADR-038 A6 TF1b): nil without the docker provider, and the project pages' reader (LIMITS-FORM): nil likewise.
func openDashboardWith(env func(string) string, source func() dashboard.Source, workspaces dashboard.WorkspacesSource, projectPages dashboard.ProjectPagesSource) (*dashboard.Server, error) {
	cfg, err := dashboard.ConfigFromEnv(env)
	if err != nil {
		return nil, err
	}
	red, err := dashboard.RedactorFromEnv(env)
	if err != nil {
		return nil, err
	}
	// ADR-031 S5: the "Open in VS Code" deep link, built by the console package from console.code_url and console.code_hosts (an
	// invalid value is a startup error; unset is no link)
	code, err := console.CodeLinkFromEnv(env)
	if err != nil {
		return nil, err
	}
	// D78: the agent workspaces (the homes of the project's workers) are shown apart from the repositories; an invalid list is a startup error.
	agents, err := agentWorkspacesFromEnv(env, os.Geteuid())
	if err != nil {
		return nil, err
	}
	var src dashboard.Source = dashboard.NullSource{}
	if cfg.Enabled() && source != nil {
		src = source()
	}
	// The audit ring is fed by a tee over the process logger, installed only when the
	// dashboard is enabled (ADR-023 section 1.1): the journal keeps receiving every
	// line unchanged, and the admin server, which logs through slog.Default() at call
	// time, is covered by the same tee.
	ring := dashboard.NewAuditRing()
	srv, err := dashboard.OpenWithOptions(cfg, src, os.Geteuid(), dashboard.Options{Logins: endedLogins{bridgeLogins}, NamesFile: sessionNamesFile(env), Archives: archivesSourceFromEnv(env, lifecycle.DefaultArtifactMaxBytes), History: openHistoryReader(env), Audit: ring, Redactor: red, AgentWorkspaces: dashboardAgentWorkspaces(agents), CodeLink: codeLinkFunc(code), WorkspaceCodeLink: workspaceCodeLinkFunc(code), SessionLink: sessionLinkFunc(code), DataNotice: withDiskNotice(withDiskNotice(withPreviousStop(dataNoticeFunc(env, processHome, os.Geteuid(), ocdata.OS{}, time.Now), startNotices), diskNoticeFunc(env, time.Now)), archiveNotice(env, time.Now)), Extensions: extensionsSource(env), WorkerAdd: workerAddSource(env, env("CIRAK_READ_ONLY") == "1"), Profiles: profilesSource(env), Workspaces: workspaces, Projects: projectPages, Live: bridgeSteps, LiveOpenCode: bridgeOpenCodeSteps, LiveMachine: liveMachineName(), Signin: loginPageSource(env, env("CIRAK_READ_ONLY") == "1"), SettingsList: settingsListSource(), SettingsChangeOn: settingsChangeOn})
	if err != nil {
		return nil, err
	}
	if srv != nil {
		srv.AtShutdown(dashboard.InstallAuditTeeRedacted(ring, red))
		log.Printf("dashboard (read-only) listening on %s", srv.Addr())
	}
	return srv, nil
}

// codeLinkFunc is the dashboard's deep-link builder: nil when no link is configured.
func codeLinkFunc(c console.CodeLink) func([]string, string) (string, bool) {
	if !c.Enabled() {
		return nil
	}
	return c.Build
}

// workspaceCodeLinkFunc is the link to the browser editor of one workspace (CONSOLE-S3b, ADR-038 A1 CS1: code-server behind the gate at /w/<id>/): nil when no code host is configured. The page draws
// it only for a workspace that runs; the gate admits the route only for a workspace whose template has the editor and whose code socket exists.
func workspaceCodeLinkFunc(c console.CodeLink) func(string) (string, bool) {
	if !c.Enabled() {
		return nil
	}
	return func(id string) (string, bool) { return c.BuildWorkspace([]string{id}, id) }
}

// sessionLinkFunc is the dashboard's OpenCode attach-link builder (ADR-037 S1): nil when no link is configured.
func sessionLinkFunc(c console.CodeLink) func([]string, string, string, string) (string, bool) {
	if !c.Enabled() {
		return nil
	}
	return c.BuildSession
}

// dataNoticeFunc is the console Health page's OpenCode data row (task #1090): the doctor's check (ocdata.Inspect) for the Bridge's own user, reduced to one
// closed line, and cached for a minute so a page refresh does not touch the file system each time.
func dataNoticeFunc(env func(string) string, home func() (string, error), uid int, fsys ocdata.FS, now func() time.Time) func() []dashboard.DataNotice {
	var mu sync.Mutex
	var at time.Time
	var cached []dashboard.DataNotice
	return func() []dashboard.DataNotice {
		mu.Lock()
		defer mu.Unlock()
		if cached != nil && now().Sub(at) < time.Minute {
			return cached
		}
		dir, err := ocdata.Dir(env, home)
		if err != nil {
			cached = []dashboard.DataNotice{{Label: "OpenCode data", Level: ocdata.Unverified, Text: "the OpenCode data directory is unknown; run `cirak doctor`"}}
		} else {
			level, text := ocdata.Summarize(ocdata.Inspect(dir, uid, fsys))
			cached = []dashboard.DataNotice{{Label: "OpenCode data", Level: level, Text: text}}
		}
		at = now()
		return cached
	}
}

// extensionsServiceFromEnv builds the worker-extension service from the effective configuration, or nil when the home directory or the worker configuration is
// unusable (the page then says it is not enabled and an extensions socket refuses to start).
func extensionsServiceFromEnv(env func(string) string) *extensionsService {
	home, err := processHome()
	if err != nil {
		return nil
	}
	svc, err := newExtensionsService(env, home, os.Geteuid())
	if err != nil {
		return nil
	}
	return svc
}

// workerAddSource is the dashboard's read-only source of the add-worker page (D91); a nil interface when there is none (never a typed nil).
func workerAddSource(env func(string) string, readOnly bool) dashboard.WorkerAddSource {
	if svc := workerAddServiceFromEnv(env, readOnly); svc != nil {
		return svc
	}
	return nil
}

// extensionsSource is the dashboard's read-only source of the worker extension page; a nil interface when there is none (never a typed nil).
func extensionsSource(env func(string) string) dashboard.ExtensionsSource {
	if svc := extensionsServiceFromEnv(env); svc != nil {
		return svc
	}
	return nil
}

// startNotices are the Health rows made once when the Bridge starts (set by main before openDashboard; nil in every other process and in tests, so opening a dashboard
// never runs systemctl or writes the run record).
var startNotices []dashboard.DataNotice

// previousStopRow is the console Health row about the stop before this run (task #1491): computed once, when the Bridge starts, from the run record and the user
// manager's own stop record. A read-only Bridge process and one with no user manager write and show nothing.
func previousStopRow(env func(string) string) []dashboard.DataNotice {
	if env("CIRAK_READ_ONLY") == "1" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s := &service{d: productionServiceDeps(env)}
	if n := s.previousStopNotice(ctx, time.Now()); n.Text != "" {
		return []dashboard.DataNotice{n}
	}
	return nil
}

// withPreviousStop adds the rows of the start to the notices of the host checks.
func withPreviousStop(f func() []dashboard.DataNotice, extra []dashboard.DataNotice) func() []dashboard.DataNotice {
	if len(extra) == 0 {
		return f
	}
	return func() []dashboard.DataNotice {
		var out []dashboard.DataNotice
		if f != nil {
			out = append(out, f()...)
		}
		return append(out, extra...)
	}
}

// recordCleanShutdown notes the clean end of this run in the run record (task #1491).
func recordCleanShutdown(env func(string) string) {
	if env("CIRAK_READ_ONLY") == "1" {
		return
	}
	s := &service{d: productionServiceDeps(env)}
	s.recordCleanStop(time.Now())
}
