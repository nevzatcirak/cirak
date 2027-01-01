package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/claudewire"
	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/security"
	"github.com/nevzatcirak/cirak/internal/version"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	if topLevelHelp(os.Args[1:], os.Stdout) {
		return
	}
	// FIX-SECOND-SERVE (incident #2315): a bare `cirak` typed on a terminal prints the help and starts nothing; the service units start it with no terminal.
	if bareOnTerminal(os.Args[1:], isTerminal(int(os.Stdin.Fd())), isTerminal(int(os.Stdout.Fd())), os.Stdout) {
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Print(version.Text())
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "config" {
		os.Exit(runConfig(os.Args[2:], os.Getenv, os.Environ(), os.Geteuid(), os.Stdout, os.Stderr))
	}
	// CLONE-KEY (D210): git's credential helper for the key for reading private projects; it reads no configuration and no environment, only its own arguments and what git writes to it.
	if len(os.Args) > 1 && os.Args[1] == "clone-credential" {
		os.Exit(runCloneCredential(os.Args[2:], os.Stdin, os.Stdout, time.Now()))
	}
	// PROJECT-KEY (D211): git's credential helper for one project's own publishing key; it reads no configuration and no environment, only its own arguments and what git writes to it.
	if len(os.Args) > 1 && os.Args[1] == "project-credential" {
		os.Exit(runProjectCredential(os.Args[2:], os.Stdin, os.Stdout, time.Now()))
	}
	// DOCKER-1 (ADR-038 A17): the filter in front of the daemon's socket; it reads no configuration and no environment.
	if len(os.Args) > 1 && os.Args[1] == "docker-filter" {
		os.Exit(runDockerFilter(os.Args[2:], os.Stdout, os.Stderr))
	}
	// DOCKER-3 (ADR-038 A17 4.2): the first start of Cirak in a container; it writes a configuration, a token and a certificate and starts nothing.
	if len(os.Args) > 1 && os.Args[1] == "container-init" {
		os.Exit(runContainerInit(os.Args[2:], os.Stdout, os.Stderr, time.Now()))
	}
	if len(os.Args) > 1 && os.Args[1] == "container-health" {
		os.Exit(runContainerHealth(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "doctor" {
		os.Exit(productionDoctor(os.Args[2:], os.Getenv, os.Environ(), os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "init" {
		os.Exit(productionInit(os.Args[2:], os.Getenv, os.Stdin, os.Stdout, os.Stderr))
	}
	// ADR-026 section 2.3: the one reader of the process environment. A conflict between a CIRAK_
	// name and its legacy twin refuses to start here, before any listener, lock or native call.
	envOnly, warnings, err := cirakEnv(os.Getenv, legacyPhaseFor(version.Version()))
	if err != nil {
		log.Fatal(err)
	}
	for _, w := range warnings {
		log.Print(w)
	}
	// ADR-029 S5: `token rotate` reads the same effective configuration and goes through the S3 restart guard.
	if len(os.Args) > 1 && os.Args[1] == "token" {
		os.Exit(runToken(os.Args[2:], productionTokenDeps(envOnly)))
	}
	// PUB-3: `cirak publish forget`, the host twin of the console's "Forget this branch"; it reads only the registry directory.
	if len(os.Args) > 1 && os.Args[1] == "publish" {
		os.Exit(runPublish(os.Args[2:], envOnly, os.Stdout, os.Stderr))
	}
	// ADR-039 S1 (A1): the grant store's own commands; they read no configuration and touch only the store file.
	if len(os.Args) > 1 && os.Args[1] == "oauth" {
		os.Exit(runOAuth(os.Args[2:], os.Stdout, os.Stderr, time.Now))
	}
	// ADR-029 S3: the user service commands read the same effective configuration as the daemon, after the
	// ADR-026 conflict rule. They never need --config (the default discovery is used), never run a shell and
	// never run as root.
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "start", "stop", "restart", "status", "uninstall":
			os.Exit(runService(os.Args[1], os.Args[2:], productionServiceDeps(envOnly)))
		}
	}
	// ADR-032 S3: the signed-by-default upgrade command (D54 Q1), the same effective configuration as the
	// service commands.
	if len(os.Args) > 1 && os.Args[1] == "upgrade" {
		os.Exit(runUpgrade(os.Args[2:], productionUpgradeDeps(envOnly)))
	}
	// D85 item 1 (task #1308): the opt-in update timer.
	if len(os.Args) > 1 && os.Args[1] == "autoupdate" {
		os.Exit(runAutoupdate(os.Args[2:], productionAutoupdateDeps(envOnly)))
	}
	// ADR-029 S4: connect prints the connector values and, with --tunnel cloudflared (experimental), runs the
	// quick tunnel helper in the foreground until it is interrupted.
	if len(os.Args) > 1 && os.Args[1] == "connect" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		code := runConnect(os.Args[2:], productionConnectDeps(envOnly, os.Environ(), ctx))
		stop()
		os.Exit(code)
	}
	// D81: the host CLI of the approved-extension set of the Claude worker profile; files only, never through MCP or the console.
	if len(os.Args) > 2 && os.Args[1] == "claude" && os.Args[2] == "extensions" {
		os.Exit(productionClaudeExtensions(os.Args[3:], envOnly))
	}
	if len(os.Args) > 1 && os.Args[1] == "worker" {
		os.Exit(productionWorker(os.Args[2:], envOnly))
	}
	if len(os.Args) > 1 && os.Args[1] == "admin" {
		os.Exit(runAdminWith(os.Args[2:], envOnly, adminConfigSocket(envOnly), os.Stdout, os.Stderr))
	}
	// ADR-031 S1: the console gate, a separate process of the same binary; it never opens the writer lock, the
	// native client or the Bridge listener.
	// W7 (task #1693): `cirak workspace apps build|pin` makes the apps volume's directory and prints its pin; it reads no configuration and contacts no daemon.
	if len(os.Args) > 1 && os.Args[1] == "workspace" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		wd := productionAppsDeps(ctx, os.Stdout, os.Stderr)
		wd.env, wd.adminConfig = envOnly, adminConfigSocket(envOnly) // `cirak workspace cache clear` resolves the admin socket as release-guard does
		code := runWorkspace(os.Args[2:], wd)
		stop()
		os.Exit(code)
	}
	// ADR-042 M1.2 (D163): `cirak machine join` pairs this computer with a server; it reads no configuration.
	if len(os.Args) > 1 && os.Args[1] == "machine" {
		os.Exit(runMachine(os.Args[2:], envOnly, os.Stdout, os.Stderr))
	}
	// ADR-042 A2 N2: `cirak node code` and `cirak node password reset`; files only, as the same user.
	if len(os.Args) > 1 && os.Args[1] == "node" {
		os.Exit(runNode(os.Args[2:], envOnly, os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "console" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		code := runConsole(os.Args[2:], productionConsoleDeps(ctx, envOnly, os.Stdout, os.Stderr))
		stop()
		os.Exit(code)
	}
	// ADR-027 section 1.2: flag, then environment, then the config file, then the default. With no file
	// the effective environment is the process environment, exactly as before. Every start logs the path.
	flags, err := parseServeFlags(os.Args[1:], os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		os.Exit(2)
	}
	cfgLoaded, err := loadEffective(flags, envOnly, uint32(os.Geteuid()), processHome)
	if err != nil {
		log.Fatal(err)
	}
	log.Print(cfgLoaded.describePath())
	for _, l := range cfgLoaded.skipLines() {
		log.Print(l)
	}
	for _, w := range cfgLoaded.warnings {
		log.Print(w)
	}
	if vs := cfgLoaded.floorViolations(processHome); len(vs) > 0 { // SETTINGS-S1, D200 (8): a folder given to agents that holds Cirak's own keys, settings or state, or the system's, is a refused start
		log.Fatalf("config floor (D200 (8)): %s; run `cirak config check` to see them all", vs[0])
	}
	if u := cfgLoaded.res.SortedUnresolved(); len(u) > 0 {
		log.Fatalf("config key %s names a systemd credential but CREDENTIALS_DIRECTORY is not set: start under systemd with LoadCredential=", u[0])
	}
	env := cfgLoaded.res.Get
	// ADR-042 A2 N0: in the node role nothing of the Bridge starts: no token, no listener, no lock, no socket. The main role goes on below, byte for byte.
	if np, isNode, key, msg := nodePlanOf(env, inContainerFn(), processHome); msg != "" {
		log.Fatalf("config key %s: %s", key, msg)
	} else if isNode {
		os.Exit(runNodeServe(np, os.Stderr))
	}
	token, cfg, err := loadStartup(env)
	if err != nil {
		log.Fatal(err)
	}
	for _, w := range cfg.warnings {
		log.Print(w)
	}
	// FIX-SECOND-SERVE (incident #2315): the TCP listener is bound FIRST, before any lock, state or audit file and before any socket. It is the one instance of this
	// configuration's address: a second start refuses HERE, having changed nothing, and every socket below is opened only while it is held (a socket a process
	// answers on is never removed either: internal/unixsock). The admin status gets the bound listener once the admin server exists.
	var bound admin.Listener
	ln, line, err := bindBridge(cfg.addr, cfg.remote != nil, func(l admin.Listener) { bound = l }, time.Now)
	if err != nil {
		log.Fatal(secondStartRefusal("the Bridge", cfg.addr, err))
	}
	// FIX-2324 (review #2320 P2-1): a configuration copied with another port gets past the bind; its sockets are the live Bridge's, probed before anything else
	if err := refuseLiveSockets(env); err != nil {
		log.Fatal(err)
	}
	// ADR-017 A2 S3: the operator liveness thresholds are validated before any
	// writer lock, native client or adapter is opened; an invalid value stops the
	// start naming its variable. They resolve through the same effective
	// configuration as every other key (CIRAK_* or the ADR-027 file).
	liveness, err := execution.ParseLivenessEnv(env)
	if err != nil {
		log.Fatal(err)
	}
	base := env("OPENCODE_URL")
	if base == "" {
		base = "http://127.0.0.1:4096"
	}
	password, err := readSecret(env, "OPENCODE_SERVER_PASSWORD")
	if err != nil {
		log.Fatal(err)
	}
	client, err := opencode.New(base, env("OPENCODE_SERVER_USERNAME"), password)
	if err != nil {
		log.Fatal(err)
	}
	policy, err := newPolicy(env)
	if err != nil {
		log.Fatal(err)
	}
	// Read-only ingress cannot mutate and does not acquire writer ownership.
	// Every cooperating writer on this host must share this protected directory.
	allSessions := make([]string, 0, len(policy.Sessions))
	for id := range policy.Sessions {
		allSessions = append(allSessions, id)
	}
	// ADR-029 A1: with no explicit session list there is nothing to lock at start; the writer takes each
	// session's lock at the session's first mutation (the same directory, file names and flock), so single
	// writer per session (ADR-010) holds in both modes. A reader takes none.
	var sessionLocks *execution.SessionLocks
	if !cfg.readOnly && policy.RootAdmission() {
		sessionLocks, err = execution.OpenSessionLocks(env("CIRAK_WRITER_LOCK_DIR"))
		if err != nil {
			log.Fatal(err)
		}
		defer sessionLocks.Close()
	}
	if !cfg.readOnly {
		owner, err := acquireOpenCodeOwnership(env("CIRAK_WRITER_LOCK_DIR"), allSessions)
		if err != nil {
			log.Fatal(err)
		}
		if owner != nil {
			defer owner.Close()
		}
	}
	// ADR-038 W1/WIRE-1a: the workspace settings (host by default) are checked before any listener opens; a docker configuration that passes builds the provider, and the
	// Claude runs of a workspace's directory go to its container. The host provider builds nothing and changes nothing.
	wsrt, err := startWorkspaces(env, os.Geteuid(), prodWorkspaceDeps(), cfg.readOnly)
	if err != nil {
		log.Fatal(err)
	}
	defer wsrt.Close()
	if wsrt != nil {
		claudeSpawnerOverride = wsrt.Spawner(runner.ExecSpawner{})
		wsrt.StartLifecycle() // WIRE-1f: idle stop of the workspaces, on the Bridge's own evidence (stopped by Close)
	}
	claude, err := openClaudeAt(env, nil, splitList(env("CIRAK_ALLOWED_ROOTS"), string(os.PathListSeparator)), allSessions, cfg.readOnly, cfgLoaded.path)
	if err != nil {
		log.Fatal(err)
	}
	if claude != nil {
		defer claude.Close()
		if wsrt != nil { // WIRE-1d (D97 item 1): the Claude sessions of the registered Docker workspaces are found and admitted from their own directories
			wsrt.installInto(claude)
		}
		// ADR-021 A1 slice S3: in the single-user mode the third admission rule is on (a claudecode: session is admitted
		// by root, per call); never in the two-user mode.
		wireClaudeRootAdmission(claude, policy)
	}
	runs := execution.NewWithLiveness(client, liveness)
	defer runs.Close()
	bridgeOpenCodeSteps.set(runs.Steps()) // OPENCODE-LIVE (#3089, D250): the live view reads the steps of the runs this Manager monitors
	defer openHistory(env, runs)()        // CONSOLE-S5a: the History store (D182); off while workspace.state_dir is not set
	// ADR-022/ADR-025 lifecycle surface (D22): enabled by default, inert until CIRAK_LIFECYCLE_CONFIG
	// (and, for archive, CIRAK_OVERLAY_DIR) is set; an invalid value refuses to start.
	lc, err := openLifecycle(env, os.Geteuid(), cfg.readOnly)
	if err != nil {
		log.Fatal(err)
	}
	defer lc.Close()
	if wsrt != nil && claude != nil && lc.store != nil { // WS-DELETE: the sessions of a removal need the harness and the overlay
		wsrt.installRemoval(claude.ListByRootChecked, lc.store)
	}
	lc.setWorkspaces(wsrt)                 // WIRE-1e-2: create_session on a templated root makes the root's workspace and runs the bootstrap in it (nil runtime: stays refused)
	var claudeRelease admin.ClaudeReleaser // stays a nil interface unless the adapter runs
	if claude != nil {
		claudeRelease = claude
	}
	adminServer, err := openAdmin(env, cfg.readOnly, runs, claudeRelease, wsrt.AdminClear(), wsrt.AdminRemove())
	if err != nil {
		log.Fatal(err)
	}
	if adminServer != nil {
		defer adminServer.Close()
	}
	// ADR-023 read-only dashboard: disabled unless CIRAK_DASHBOARD_SOCKET or
	// CIRAK_DASHBOARD_ADDR is set; local transports only.
	// The one server builder (#291): a nil Claude adapter never reaches the interface.
	mcpServer := newMCPServer(client, runs, token, policy, cfg.remote, cfg.readOnly, claude)
	// ADR-039 S2: the authorization side (the consent page and the pairing), only in the both and oauth modes; bearer opens no store.
	oauthAz, err := openOAuth(env, cfg)
	if err != nil {
		log.Fatal(err)
	}
	attachOAuth(mcpServer, adminServer, oauthAz)
	mcpServer.ClaudeActiveWindow = time.Duration(liveness.NoProgressS) * time.Second // task #1237: a terminal-run Claude session reads active inside liveness.no_progress_s
	routing, err := routingConfig(env)
	if err != nil {
		log.Fatal(err)
	}
	mcpServer.Routing = routing
	if sessionLocks != nil {
		mcpServer.Locks = sessionLocks // never a nil pointer in the interface
	}
	lc.apply(mcpServer, runs)
	log.Print(lc.summary(cfg.readOnly))
	// ADR-033 S1 (D55): the project registry and the read-only list_projects tool; inert until a projects key is set.
	pw, err := openProjects(env, claude != nil, cfg.readOnly)
	if err != nil {
		log.Fatal(err)
	}
	defer pw.Close()
	if claude != nil && pw != nil && pw.reg != nil { // LIMITS-IN-CONSOLE (D228): how long agents work, as the console set it, read at the start of each run that works
		claude.SetWorkLimits(workLimitsFor(pw.reg))
	}
	wireProjectBindings(lc, wsrt, pw, claude, policy)                      // ADR-022 A1 WP1: the workspaces of cloned projects
	pw.wireCleanup(env, wsrt, projectRemover(env, pw, wsrt), cfg.readOnly) // CLEAN-UP-REQUEST (#2780): the tools, the routes and the cards share this one service
	pw.apply(mcpServer, projectSessionsEnabled(env, pw), claudeRootCheck(env, nil, claude != nil, policy, cfgLoaded.path))
	// ADR-044 P2: the owner of a project and of a workspace is read from its record
	wireOwners(mcpServer, pw, wsrt)
	wireFirstRequests(mcpServer, wsrt, env)                                                  // HOME-WORDS: the first request of an agent is kept in its workspace's record
	wireSizer(mcpServer, pw, wsrt, cfg.readOnly)                                             // RESOURCES-BY-JOB part 2: set_workspace_resources
	if err := wirePublish(env, os.Getuid(), mcpServer, pw, wsrt, cfg.readOnly); err != nil { // ADR-022 A3 PUB-1: publish_branch, off by default
		log.Fatal(err)
	}
	wireAgentDiff(mcpServer, pw, wsrt) // AGENT-DIFF (D219 (4)): get_agent_diff, read-only
	log.Print(pw.summary())
	msgEngine := wireMessages(mcpServer, pw, cfg.readOnly) // ADR-043 MSG-1: a message that waits until the agent finishes; its loop starts with the Bridge's context
	if pw != nil {
		for _, w := range pw.reg.Warnings() {
			log.Printf("projects: %s", w)
		}
	}
	// ADR-024 S5 (D15 Q3): reply_permission is registered in reject_only by default;
	// CIRAK_PERMISSION_RELAY=off keeps the eleven-tool surface.
	relay, err := permissionRelayMode(env)
	if err != nil {
		log.Fatal(err)
	}
	incMode, err := permissionIncarnationMode(env)
	if err != nil {
		log.Fatal(err)
	}
	inc, stopIncarnation, err := startIncarnation(relay, incMode, client)
	if err != nil {
		log.Fatal(err)
	}
	defer stopIncarnation()
	if err := wirePermissionRelayWith(mcpServer, runs, client, relay, inc); err != nil {
		log.Fatal(err)
	}
	switch {
	case relay == "reject_only" && inc != nil:
		log.Print("permission relay: reject_only; incarnation=observed (ADR-024 A1 S7): requests are attributed only for runs admitted under the current Bridge-observed continuity epoch, which proves continuity of observation, not native identity")
	case relay == "reject_only":
		log.Print("permission relay: reject_only; no native incarnation source (CIRAK_PERMISSION_INCARNATION is off), so permission requests stay unattributed and reply_permission refuses with not_verified (docs/CONTRACTS.md, ADR-024 S6)")
	case incMode == "observed":
		log.Print("CIRAK_PERMISSION_INCARNATION=observed has no effect: CIRAK_PERMISSION_RELAY=off starts no tracker")
	}
	startNotices = previousStopRow(env) // task #1491: the Previous stop row of the Health page, from the run record and the manager's stop time

	settingsChanger = settingsChangerFromEnv(env, cfgLoaded.res, time.Now()) // SETTINGS-S4: the dashboard's read-only list and the settings socket read the same one
	dash, err := openDashboardWith(env, func() dashboard.Source { return mcpServer.DashboardSource(nil) }, workspacePagesSource(env, wsrt), projectPagesSource(env, pw, wsrt))
	if err != nil {
		log.Fatal(err)
	}
	// ADR-033 S5: the dedicated projects socket for the console's two POST templates; inert unless console.projects_socket is set.
	psock, err := openProjectsSocketRemove(env, pw, cfg.readOnly, projectLimitsCheck(wsrt), limitsApplier(wsrt), publishAdmin(env, pw), projectRemover(env, pw, wsrt))
	if err != nil {
		log.Fatal(err)
	}
	defer psock.Close()
	// D85 item 4: the dedicated extensions socket for the console's one worker-extension approval; inert unless console.extensions_socket is set.
	esock, err := openExtensionsSocket(env, extensionsServiceFromEnv(env), cfg.readOnly)
	if err != nil {
		log.Fatal(err)
	}
	defer esock.Close()
	// ADR-038 A2 HP1: the dedicated profiles socket for the console's two profile templates; inert unless console.profiles_socket is set.
	psvc := profilesServiceFromEnv(env)
	psvc.attachWorkspaces(wsrt)
	prsock, err := openProfilesSocket(env, psvc, cfg.readOnly)
	if err != nil {
		log.Fatal(err)
	}
	defer prsock.Close()
	// ADR-038 A6 TF1c: the dedicated workspaces socket for the console's two workspace templates (start, stop); inert unless console.workspaces_socket is set.
	wspsock, err := openWorkspacesSocket(env, workspacesServiceFromEnv(env, wsrt), cfg.readOnly)
	if err != nil {
		log.Fatal(err)
	}
	defer wspsock.Close()
	defer startArchiveSweep(env, cfg.readOnly, time.Now)() // ARCHIVE-POLICY (#2723): "Delete by itself"; inert without workspace.artifact_dir
	// SETTINGS-S4 (D202): the settings socket, two templates; inert unless console.settings_socket is set.
	setsock, err := openSettingsSocket(env, settingsServiceFromEnv(env, settingsChanger), cfg.readOnly)
	if err != nil {
		log.Fatal(err)
	}
	settingsWriteOn.Store(setsock != nil) // SETTINGS-S5: the page offers a Change only while the socket that takes it is open
	defer setsock.Close()
	// ADR-042 M1.1 (task #2240): the machines' loopback listener; inert unless machines.listen is set.
	mhub, err := openMachineHub(env, cfg.readOnly)
	if err != nil {
		log.Fatal(err)
	}
	defer mhub.Close()
	// LOGIN-L2b-2 (D161): the console login's write socket (test, on, off, link); inert unless console.login_socket is set.
	lgsock, err := openLoginSocket(env, loginServiceFromEnv(env), cfg.readOnly)
	if err != nil {
		log.Fatal(err)
	}
	defer lgsock.Close()
	// D91 (task #1448): the add-worker socket, and the end of an add whose restart brought this Bridge up.
	wsvc := workerAddServiceFromEnv(env, cfg.readOnly)
	wsock, err := openWorkersSocket(env, wsvc, cfg.readOnly)
	if err != nil {
		log.Fatal(err)
	}
	defer wsock.Close()
	if wsvc != nil && !cfg.readOnly {
		go wsvc.Resume()
	}
	srv := newMCPHTTPServer(cfg.addr, bridgeMux(mcpServer, cfg.remote.Mode()))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	shutdownDone := make(chan struct{})
	if msgEngine != nil {
		go msgEngine.Run(ctx, 0)
	}
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		recordCleanShutdown(env) // task #1491: the next start can say this stop was clean
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(c)
		if dash != nil {
			_ = dash.Shutdown(c)
		}
	}()
	if adminServer != nil {
		adminServer.SetListen(bound) // the admin status reports the listener the process bound (ADR-032 S2), bound at the start (FIX-SECOND-SERVE)
	}
	log.Print(line)
	var serveErr error
	if cfg.remote != nil {
		serveErr = srv.ServeTLS(ln, cfg.cert, cfg.key)
	} else {
		serveErr = srv.Serve(ln)
	}
	if err := serveErr; err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
	// ListenAndServe returns http.ErrServerClosed as soon as srv.Shutdown BEGINS, not when it ends: wait for the
	// shutdown goroutine, so that dash.Shutdown (it closes the dashboard listener and removes its unix socket) is
	// not cut off by main returning (review #198 P3-1; pinned by TestMainWaitsForTheShutdownGoroutine).
	if serveErr == http.ErrServerClosed {
		<-shutdownDone
	}
}

// wireClaudeRootAdmission turns the single-user root admission on in the Policy and installs the Policy's identity check in
// the runner (which repeats it on the resolved directory before every start; until installed the runner refuses). The
// two-user mode (RootAdmission false) is untouched.
func wireClaudeRootAdmission(claude *claudewire.Harness, policy *security.Policy) {
	if claude == nil || !claude.RootAdmission() {
		return
	}
	policy.EnableClaudeRootAdmission()
	claude.SetRootCheck(policy.AllowsContext)
	// D101 item 1: a session in a registered Docker workspace is checked as its record's root plus the relative path, by the same Policy
	claude.SetWorkspaceRootCheck(policy.AllowsWorkspace)
}
