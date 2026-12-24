package main

// ADR-038 A2 HP1 (D90): the Bridge's half of the console's harness profile forms. The dedicated profiles socket (console.profiles_socket) has two templates,
// POST /profiles/{name} (the non-secret fields) and POST /profiles/{name}/secrets/{secret} (set, replace or delete one secret), and the read-only source the
// dashboard page reads. Both use internal/profiles. A secret value enters here from the gate and goes into its own 0600 file; it is never in an answer, an error,
// a log or the audit line, and no MCP tool reaches this socket or this store's writers.

import (
	"context"
	"errors"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/console"
	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/githubflow"
	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/overlay"
	"github.com/nevzatcirak/cirak/internal/profiles"
)

// profilesService is what the page and the socket share: the store and the ADR-040 same-uid rule, asked on every page and every change.
type profilesService struct {
	store    *profiles.Store
	audit    func(profilesAudit)
	userGate func() (word, detail string)
	// workspaces reads the workspace records for the console's "Workspaces" table of a profile (ADR-038 A2 HP2). nil: none are shown. The docker provider is not wired
	// into a Bridge yet, so production leaves it nil; the table fills when the records exist.
	workspaces func() ([]overlay.WorkspaceRecord, error)
	// secretsOpen is workspace.profile_secrets as the page shows it (D98): true only with the docker provider and the value 1.
	secretsOpen bool
	// socketOn is whether console.profiles_socket is configured, and helper whether a throwaway-container runtime exists (the docker provider): the two facts, beside the
	// same-uid gate, that decide a Connect word (ADR-038 A4 section 7 as D100 item 4 rewrites it; internal/profiles ConnectWord).
	socketOn, helper bool
	// github is the Bridge's one GitHub device flow (ADR-038 A4 CN5); nil-safe. The dashboard's source and the socket are two services of one process, and they share it.
	github *githubflow.Manager
}

// githubTokenStore is what a finished device flow writes through: the profile's github_token, set or replaced, under the same-user rule asked again at the moment of the write
// (a deployment that became same-user while the operator typed the code fails closed). It never returns the token, and the store's errors are closed words.
type githubTokenStore struct {
	store *profiles.Store
	gate  func() (string, string)
}

func (g githubTokenStore) SaveToken(profile, token string) (string, error) {
	if g.gate != nil {
		if word, _ := g.gate(); word != "" {
			return "", errors.New("owner gate: " + word)
		}
	}
	name := profiles.AccountSecret(profiles.AccountGitHub)
	_, meta, err := g.store.PutSecret(profile, name, token, false, time.Time{})
	if profiles.Reason(err) == "exists" {
		_, meta, err = g.store.PutSecret(profile, name, token, true, time.Time{})
	}
	return meta.Fingerprint, err
}

var (
	githubFlowsMu sync.Mutex
	githubFlows   = map[string]*githubflow.Manager{}
)

// sharedGitHubFlow returns the one manager of a store and a client id for this process: the page reads the state the socket's handler writes, and a second service never
// starts a second flow (one connect at a time in the whole Bridge).
func sharedGitHubFlow(svc *profilesService, clientID string) *githubflow.Manager {
	githubFlowsMu.Lock()
	defer githubFlowsMu.Unlock()
	key := svc.store.Dir + "\x00" + clientID
	if m, ok := githubFlows[key]; ok {
		return m
	}
	m := githubflow.New(githubflow.Config{ClientID: clientID, Store: githubTokenStore{store: svc.store, gate: svc.ownerGate}, Audit: func(e githubflow.Event) {
		svc.audit(profilesAudit{Operator: e.Operator, Profile: e.Profile, Secret: profiles.AccountSecret(profiles.AccountGitHub), Action: "connect_github", Outcome: e.Outcome, Fingerprint: e.Fingerprint})
	}})
	githubFlows[key] = m
	return m
}

// profilesAudit is one AUDIT line of a change (ADR-033 section 2 shape): who, which profile and secret, the closed action, the outcome and, for a secret written, its
// fingerprint. Never a value.
type profilesAudit struct {
	Operator, Profile, Secret, Action, Outcome, Reason, Fingerprint string
	Version                                                         int
}

func slogProfilesAudit(a profilesAudit) {
	attrs := []any{"event", "profile_change", "source", "console_socket", "operator", a.Operator, "profile", a.Profile, "action", a.Action, "outcome", a.Outcome}
	for _, kv := range [][2]string{{"secret", a.Secret}, {"fingerprint", a.Fingerprint}, {"reason", a.Reason}} {
		if kv[1] != "" {
			attrs = append(attrs, kv[0], kv[1])
		}
	}
	if a.Version > 0 {
		attrs = append(attrs, "version", a.Version)
	}
	slog.Info("profile console", attrs...)
}

// profilesStoreDir is the directory of the store: <workspace.state_dir>/profiles. Empty when the state directory is not set (profiles are then off).
func profilesStoreDir(env func(string) string) string {
	d := env("CIRAK_WORKSPACE_STATE_DIR")
	if d == "" || !filepath.IsAbs(d) {
		return ""
	}
	return filepath.Join(d, "profiles")
}

func profilesServiceFromEnv(env func(string) string) *profilesService {
	dir := profilesStoreDir(env)
	if dir == "" {
		return nil
	}
	svc := &profilesService{store: &profiles.Store{Dir: dir}, audit: slogProfilesAudit, userGate: prodExtensionsGate(env, os.Geteuid(), prodProcNet),
		secretsOpen: env("CIRAK_WORKSPACE_PROVIDER") == "docker" && env("CIRAK_WORKSPACE_PROFILE_SECRETS") == "1",
		socketOn:    env(console.EnvProfilesSocket) != "", helper: env("CIRAK_WORKSPACE_PROVIDER") == "docker"}
	svc.github = sharedGitHubFlow(svc, env(console.EnvGitHubClientID))
	return svc
}

func (s *profilesService) ownerGate() (word, detail string) {
	if s.userGate == nil {
		return gateOwnerUnknown, "no same-user gate is configured"
	}
	return s.userGate()
}

// profilesSource is the dashboard's read-only source (dashboard.ProfilesSource); nil, never a typed nil, when profiles are not configured.
func profilesSource(env func(string) string) dashboard.ProfilesSource {
	if svc := profilesServiceFromEnv(env); svc != nil {
		return svc
	}
	return nil
}

// Profiles lists the profiles by name, fields, version and the secrets' fingerprint, set-at and expiry. A value is not in the model: the store has no way to read one.
func (s *profilesService) Profiles(_ context.Context) (dashboard.ProfilesModel, error) {
	ps, err := s.store.List()
	if err != nil {
		return dashboard.ProfilesModel{}, err
	}
	m := dashboard.ProfilesModel{Now: time.Now(), SecretsGate: "closed"}
	if s.secretsOpen {
		m.SecretsGate = "open"
	}
	ownerWord, _ := s.ownerGate()
	if ownerWord != "" {
		m.Blocked = ownerWord
	}
	in := profiles.ConnectInput{SocketOn: s.socketOn, OwnerWord: ownerWord, HelperRuntime: s.helper, ClientID: s.github.Configured()}
	if v := s.github.View(); v.State != "" {
		m.GitHub = dashboard.ConnectFlow{Profile: v.Profile, State: v.State, End: v.End, Code: v.Code, Link: v.Link, SecondsLeft: v.SecondsLeft, Starter: v.Starter}
	}
	connect := func(account string) string {
		in.Built = profiles.ConnectBuilt(account)
		return profiles.ConnectWord(account, in)
	}
	m.Connect = dashboard.ConnectWords{Claude: connect(profiles.AccountClaude), ClaudeLogin: connect(profiles.AccountClaudeLogin), GitHub: connect(profiles.AccountGitHub)}
	var recs []overlay.WorkspaceRecord
	if s.workspaces != nil {
		recs, _ = s.workspaces() // the profiles are shown even when the workspaces cannot be read
	}
	for _, p := range ps {
		row := dashboard.ProfileRow{Name: p.Name, Description: p.Description, Version: p.Version, Model: p.Model, GitName: p.GitName, GitEmail: p.GitEmail, OpenCode: p.OpenCode}
		for _, sec := range p.Secrets {
			row.Secrets = append(row.Secrets, dashboard.ProfileSecretRow{Name: sec.Name, Fingerprint: sec.Fingerprint, SetAt: sec.SetAt, Expires: sec.Expires})
		}
		for _, w := range recs {
			if w.Profile == p.Name && w.ProfileVersion > 0 {
				row.Workspaces = append(row.Workspaces, dashboard.ProfileWorkspaceRow{ID: w.ID, Version: w.ProfileVersion})
			}
		}
		m.Profiles = append(m.Profiles, row)
	}
	return m, nil
}

var (
	profOperatorShape = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
	profPath          = regexp.MustCompile(`^/profiles/([a-z0-9-]{1,32})(?:/secrets/([a-z0-9_]{1,32})|/(opencode)|/connect/(github)(/cancel)?)?$`)
)

const (
	profBodyMax = 4 << 10
	// profOpenCodeBodyMax is the bound of the OpenCode route alone (the schema allows 16 KiB of body); it equals the gate's.
	profOpenCodeBodyMax = 20 << 10
)

// ServeHTTP is the whole socket: every check before the store is touched.
func (s *profilesService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a := profilesAudit{}
	refuse := func(status int, code, reason string) {
		a.Outcome, a.Reason = "refused", reason
		s.audit(a)
		writeExtJSON(w, status, map[string]any{"error_code": code, "reason": reason})
	}
	if op := r.Header.Get("X-Cirak-Operator"); profOperatorShape.MatchString(op) {
		a.Operator = op
	}
	m := profPath.FindStringSubmatch(r.URL.Path)
	if m == nil || r.URL.RawQuery != "" || r.URL.RawPath != "" {
		a.Outcome, a.Reason = "refused", "path"
		s.audit(a)
		writeExtJSON(w, http.StatusNotFound, map[string]any{"error_code": "NOT_FOUND", "reason": "path"})
		return
	}
	a.Profile, a.Secret = m[1], m[2]
	isOpenCode, isConnect := m[3] != "", m[4] != ""
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		refuse(http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method")
		return
	}
	if a.Operator == "" {
		refuse(http.StatusForbidden, "FORBIDDEN", "operator")
		return
	}
	// ADR-040 3.1, asked on every change: a deployment that became same-user after the start refuses (fail closed). The harness that could read the secret file is the reason.
	if word, detail := s.ownerGate(); word != "" {
		log.Printf("profiles socket: change refused (%s): %s", word, detail)
		refuse(http.StatusForbidden, "FORBIDDEN", word)
		return
	}
	if ct := r.Header.Values("Content-Type"); len(ct) != 1 || ct[0] != "application/json" {
		refuse(http.StatusBadRequest, "INVALID_INPUT", "content_type")
		return
	}
	limit := int64(profBodyMax)
	if isOpenCode {
		limit = profOpenCodeBodyMax
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		refuse(http.StatusBadRequest, "INVALID_INPUT", "body")
		return
	}
	if isOpenCode {
		s.serveOpenCode(w, a, raw, refuse)
		return
	}
	if isConnect {
		s.serveConnect(w, a, raw, m[5] != "", refuse)
		return
	}
	if a.Secret == "" {
		s.serveFields(w, a, raw, refuse)
		return
	}
	s.serveSecret(w, a, raw, refuse)
}

// serveConnect starts or cancels the GitHub device flow of a profile (ADR-038 A4 CN5). The body is `{}` and nothing else. The answer is `{}`: the page reads the code and the
// state from its own model, so nothing GitHub said is in a response. A start that GitHub refuses is audited by the flow itself (with its closed ending); the refusals that
// never reached GitHub (busy, no client id) are audited here.
func (s *profilesService) serveConnect(w http.ResponseWriter, a profilesAudit, raw []byte, cancel bool, refuse func(int, string, string)) {
	if !profiles.DecodeConnect(raw) {
		refuse(http.StatusBadRequest, "INVALID_INPUT", "json")
		return
	}
	if _, err := s.store.Get(a.Profile); err != nil {
		e := profilesErrorAnswer(err)
		refuse(e.status, e.code, e.reason)
		return
	}
	if cancel {
		a.Action = "connect_cancel"
		if word := s.github.Cancel(a.Profile); word != "" {
			refuse(http.StatusConflict, "CONFLICT", word)
			return
		}
		a.Outcome = "accepted"
		s.audit(a)
		writeExtJSON(w, http.StatusOK, map[string]any{})
		return
	}
	a.Action = "connect_github"
	switch word := s.github.Start(a.Operator, a.Profile); word {
	case "":
		a.Outcome = "accepted"
		s.audit(a)
		writeExtJSON(w, http.StatusOK, map[string]any{})
	case githubflow.WordBusy, githubflow.WordNoClientID:
		refuse(http.StatusConflict, "CONFLICT", word)
	default: // GitHub could not give a code: the flow has written the audit line of its ending
		writeExtJSON(w, http.StatusConflict, map[string]any{"error_code": "CONFLICT", "reason": word})
	}
}

func (s *profilesService) serveFields(w http.ResponseWriter, a profilesAudit, raw []byte, refuse func(int, string, string)) {
	a.Action = "update"
	req, ok := profiles.DecodeFields(raw)
	if !ok {
		refuse(http.StatusBadRequest, "INVALID_INPUT", "json")
		return
	}
	p, err := s.store.SetFields(a.Profile, req.Version, req.Fields)
	if err != nil {
		e := profilesErrorAnswer(err)
		refuse(e.status, e.code, e.reason)
		return
	}
	a.Outcome, a.Version = "accepted", p.Version
	s.audit(a)
	writeExtJSON(w, http.StatusOK, map[string]any{"version": p.Version})
}

// serveOpenCode sets or clears the profile's OpenCode body (ADR-038 A2 HP4). The body was validated by the gate and is validated again here against the closed schema; a
// reference to a secret the profile does not hold is refused. The audit line names the profile and the action and never the body.
func (s *profilesService) serveOpenCode(w http.ResponseWriter, a profilesAudit, raw []byte, refuse func(int, string, string)) {
	a.Action = "opencode"
	req, ok := profiles.DecodeOpenCode(raw)
	if !ok {
		refuse(http.StatusBadRequest, "INVALID_INPUT", "json")
		return
	}
	if req.Body == nil {
		a.Action = "opencode_clear"
	}
	p, err := s.store.SetOpenCode(a.Profile, req.Version, req.Body)
	if err != nil {
		e := profilesErrorAnswer(err)
		if profiles.Reason(err) == "no_such_secret" {
			e = extAnswer{http.StatusBadRequest, "INVALID_INPUT", "no_such_secret"} // a reference the profile does not hold is a bad body, not a missing route
		}
		refuse(e.status, e.code, e.reason)
		return
	}
	a.Outcome, a.Version = "accepted", p.Version
	s.audit(a)
	writeExtJSON(w, http.StatusOK, map[string]any{"version": p.Version})
}

func (s *profilesService) serveSecret(w http.ResponseWriter, a profilesAudit, raw []byte, refuse func(int, string, string)) {
	req, ok := profiles.DecodeSecret(raw)
	if !ok {
		refuse(http.StatusBadRequest, "INVALID_INPUT", "json")
		return
	}
	a.Action = string(req.Action)
	if req.Action == profiles.ActionDelete {
		p, err := s.store.DeleteSecret(a.Profile, a.Secret)
		if err != nil {
			e := profilesErrorAnswer(err)
			refuse(e.status, e.code, e.reason)
			return
		}
		a.Outcome, a.Version = "accepted", p.Version
		s.audit(a)
		writeExtJSON(w, http.StatusOK, map[string]any{"version": p.Version})
		return
	}
	p, meta, err := s.store.PutSecret(a.Profile, a.Secret, req.Value, req.Action == profiles.ActionReplace, req.Expires)
	req.Value = "" // the value is not held past the write
	if err != nil {
		e := profilesErrorAnswer(err)
		refuse(e.status, e.code, e.reason)
		return
	}
	a.Outcome, a.Version, a.Fingerprint = "accepted", p.Version, meta.Fingerprint
	s.audit(a)
	writeExtJSON(w, http.StatusOK, map[string]any{"version": p.Version, "fingerprint": meta.Fingerprint})
}

// profilesErrorAnswer maps the closed refusals of the store to the closed words of the answer; a store error never carries its text.
func profilesErrorAnswer(err error) extAnswer {
	reason := profiles.Reason(err)
	switch reason {
	case "stale", "exists", "too_many":
		return extAnswer{http.StatusConflict, "CONFLICT", reason}
	case "not_found", "no_such_secret":
		return extAnswer{http.StatusNotFound, "NOT_FOUND", reason}
	case "name", "secret_name", "field", "value", "expiry", "opencode_invalid":
		return extAnswer{http.StatusBadRequest, "INVALID_INPUT", reason}
	}
	return extAnswer{http.StatusInternalServerError, "INTERNAL", "store_unusable"}
}

type profilesSocket struct{ srv *http.Server }

// openProfilesSocket serves the profiles socket when console.profiles_socket is set. Unset: nil, nil. Set in a read-only process, or in a deployment the same-user
// rule refuses (ADR-040 3.1): ignored with a log line, so the gate's POST answers 502 and the page shows the form disabled with the reason.
func openProfilesSocket(env func(string) string, svc *profilesService, readOnly bool) (*profilesSocket, error) {
	path := env(console.EnvProfilesSocket)
	if path == "" {
		return nil, nil
	}
	for _, other := range []string{"CIRAK_ADMIN_SOCKET", "CIRAK_DASHBOARD_SOCKET", console.EnvProjectsSocket, console.EnvExtensionsSocket} {
		if env(other) == path {
			return nil, errors.New("console.profiles_socket must not be the admin, dashboard, projects or extensions socket: every write surface has its own socket")
		}
	}
	if svc == nil {
		return nil, errors.New("console.profiles_socket is set but workspace.state_dir is not: the profile store has no directory")
	}
	if readOnly {
		log.Printf("console.profiles_socket ignored: a read-only process opens no write socket")
		return nil, nil
	}
	if word, detail := svc.ownerGate(); word != "" {
		log.Printf("console.profiles_socket not opened (%s): %s", word, detail)
		return nil, nil
	}
	ln, err := admin.Listen(path, os.Geteuid())
	if err != nil {
		return nil, err
	}
	srv := &http.Server{Handler: svc, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8 << 10}
	go func(ln net.Listener) {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("profiles socket: %v", err)
		}
	}(ln)
	log.Printf("profiles socket (ADR-038 A2 HP1, two POST templates) listening on %s", path)
	return &profilesSocket{srv: srv}, nil
}

// Close stops serving. It is safe on a nil value.
func (p *profilesSocket) Close() {
	if p == nil {
		return
	}
	_ = p.srv.Close()
}

// chatProfiles is the Chat-side view of the store (ADR-038 A2 2.5): the names and descriptions, through the one read the page uses, and nothing else. It holds
// no writer and the type it hands out (mcp.CatalogProfile) has no field for a secret.
type chatProfiles struct{ store *profiles.Store }

func (c chatProfiles) ChatProfiles() []mcp.CatalogProfile {
	ps, err := c.store.ListIfExists()
	if err != nil {
		return nil
	}
	var out []mcp.CatalogProfile
	for _, p := range ps {
		d := p.Description
		if strings.ContainsAny(d, `/\`) {
			d = "" // a description with a path separator is never shown to Chat (as description_for_chat: no path)
		}
		out = append(out, mcp.CatalogProfile{Name: p.Name, Description: d})
	}
	return out
}

// profilesChat is nil, never a typed nil, when profiles are not configured.
func profilesChat(env func(string) string) mcp.ProfileLister {
	if dir := profilesStoreDir(env); dir != "" {
		return chatProfiles{store: &profiles.Store{Dir: dir}}
	}
	return nil
}
