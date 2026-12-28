package main

// LOGIN-L2b-2 (D161, ADR-031 A4 section 4): the Bridge's half of the console login's writes. The dedicated login socket (console.login_socket) has four POST templates,
// /login/test, /login/on, /login/off and /login/link, and nothing else. It changes only console.login_state_file, as the Bridge's user (which must be the console's: the file is the
// service user's, and the place check refuses another owner). No MCP tool reaches it and the admin socket never does. The shell code and the tickets are never in an audit line.

import (
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"regexp"
	"time"

	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/console"
	"github.com/nevzatcirak/cirak/internal/console/loginsettings"
	"github.com/nevzatcirak/cirak/internal/console/loginstate"
)

// loginService is what the socket needs of the console's configuration: the one provider, the host of its flow, the mode and the state file. A nil cfg means the socket refuses everything
// (no_provider): console.login is proxy, or the provider is not configured.
type loginService struct {
	cfg *console.Config
	uid int
	// userGate is the ADR-040 same-user rule, asked on every write, like the other write sockets.
	userGate func() (word, detail string)
}

var loginPath = regexp.MustCompile(`^/login/(test|on|off|link|unlink|settings)(?:/([0-9a-f]{12}))?$`)

const loginBodyMax = 4 << 10

// loginServiceFromEnv reads the same configuration the console reads. Anything that is not a valid console configuration with one provider gives a service that refuses.
func loginServiceFromEnv(env func(string) string) *loginService {
	svc := &loginService{uid: os.Geteuid(), userGate: prodExtensionsGate(env, os.Geteuid(), prodProcNet)}
	cfg, err := console.ConfigFromEnv(env)
	// the first setup (LOGIN-L2b-3) has no provider yet: the settings file is named and nothing is in it, so the socket serves the one write that makes it (`settings`) and refuses the rest
	if err != nil || (len(cfg.Providers) != 1 && cfg.LoginSettingsFile == "") || len(cfg.Hosts) == 0 || cfg.LoginStateFile == "" || (cfg.Login != "both" && cfg.Login != "oidc") {
		return svc
	}
	svc.cfg = &cfg
	return svc
}

func (s *loginService) store() *loginstate.Store {
	return &loginstate.Store{Path: s.cfg.LoginStateFile}
}

func (s *loginService) ownerGate() (word, detail string) {
	if s.userGate == nil {
		return gateOwnerUnknown, "no same-user gate is configured"
	}
	return s.userGate()
}

// ServeHTTP is the whole socket: every check before the state is touched.
func (s *loginService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	operator, action := "", ""
	st := (*loginstate.Store)(nil)
	audited := false
	refuse := func(status int, code, reason string) {
		writeExtJSON(w, status, map[string]any{"error_code": code, "reason": reason})
	}
	fail := func(act string, err error) {
		if st != nil && !audited {
			audited = true
			_ = st.AuditAs(act, loginstate.OutcomeRefused, err, s.uid, operator)
		}
		status, code, reason := loginErrorAnswer(err)
		refuse(status, code, reason)
	}
	if op := r.Header.Get("X-Cirak-Operator"); profOperatorShape.MatchString(op) {
		operator = op
	}
	m := loginPath.FindStringSubmatch(r.URL.Path)
	if m == nil || r.URL.RawQuery != "" || r.URL.RawPath != "" {
		refuse(http.StatusNotFound, "NOT_FOUND", "path")
		return
	}
	action = m[1]
	if (action == "unlink") != (m[2] != "") { // the hash is for unlink and for nothing else
		refuse(http.StatusNotFound, "NOT_FOUND", "path")
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		refuse(http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method")
		return
	}
	if operator == "" {
		refuse(http.StatusForbidden, "FORBIDDEN", "operator")
		return
	}
	if word, detail := s.ownerGate(); word != "" {
		log.Printf("login socket: write refused (%s): %s", word, detail)
		refuse(http.StatusForbidden, "FORBIDDEN", word)
		return
	}
	if s.cfg == nil || (action != "settings" && len(s.cfg.Providers) != 1) {
		refuse(http.StatusConflict, "CONFLICT", "no_provider")
		return
	}
	if ct := r.Header.Values("Content-Type"); len(ct) != 1 || ct[0] != "application/json" {
		refuse(http.StatusBadRequest, "INVALID_INPUT", "content_type")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, loginBodyMax))
	if err != nil {
		refuse(http.StatusBadRequest, "INVALID_INPUT", "body")
		return
	}
	var code string
	var ok bool
	var sb console.LoginSettingsBody
	if action == "settings" {
		sb, ok = console.DecodeLoginSettings(raw)
		code = sb.Code
	} else {
		code, ok = console.DecodeLoginBody(raw)
	}
	needs := action == "on" || action == "link" || action == "settings"
	if !ok || needs != (code != "") { // the code is for on and link and for nothing else
		refuse(http.StatusBadRequest, "INVALID_INPUT", "json")
		return
	}
	st = s.store()
	rec, err := st.Read()
	if err != nil {
		fail(auditAction(action), err)
		return
	}
	var set loginstate.Settings
	if len(s.cfg.Providers) == 1 {
		set = console.LoginSettings(console.EffectiveProvider(s.cfg.Providers[0], rec.Linked), s.cfg.Hosts[0])
	}
	var ticket, unlinked string
	switch action {
	case "test":
		ticket, err = st.NewTicketFor("")
	case "link":
		ticket, err = st.NewLinkTicket(code, s.cfg.Login, s.cfg.Providers[0].Subs())
	case "on":
		err = st.OnWith(set, code)
	case "off":
		err = st.Off(s.cfg.Login, set)
	case "unlink":
		err = unlinkByHash(st, s.cfg, rec.Linked, m[2], &unlinked)
	case "settings":
		err = changeSettings(st, s.cfg, sb)
	}
	if err != nil {
		fail(auditAction(action), err)
		return
	}
	if action == "unlink" {
		_ = st.AuditSub(loginstate.ActionUnlinked, loginstate.OutcomeDone, nil, s.uid, operator, m[2])
	} else {
		_ = st.AuditAs(auditAction(action), loginstate.OutcomeDone, nil, s.uid, operator)
	}
	out := map[string]any{}
	if ticket != "" {
		out["ticket"] = ticket
	}
	if back, err := st.Read(); err == nil && len(back.Linked) > 0 && len(s.cfg.Providers) == 1 { // for the page: the hashes of the linked subjects, never a subject (FIX-2234)
		var hs []string
		for _, l := range back.Linked {
			hs = append(hs, loginstate.SubHash(s.cfg.Providers[0].Issuer, l))
		}
		out["linked"] = hs
	}
	writeExtJSON(w, http.StatusOK, out)
}

// unlinkByHash removes the linked subject whose hash (twelve hex digits of the issuer and the subject) is id. A configured identity is never one of them, and an id that names none is refused.
func unlinkByHash(st *loginstate.Store, cfg *console.Config, linked []string, id string, done *string) error {
	for _, l := range linked {
		if loginstate.SubHash(cfg.Providers[0].Issuer, l) == id {
			*done = id
			return st.Unlink(cfg.Login, l)
		}
	}
	return loginstate.ErrNoIdentity
}

var (
	errTwoSources    = errors.New("login_two_sources")
	errNoSettingsKey = errors.New("no_settings_file")
)

// changeSettings is the write of the provider's settings (LOGIN-L2b-3): every value is checked before the shell code is spent; the code is spent in the same write that makes the state draft for the
// NEW settings; and only then are the secret and the settings written. A failure after the state was written leaves the provider draft, which is the safe side. Linked identities of another
// issuer are dropped (a subject belongs to its issuer), and the one entered here is not also kept as a linked one.
func changeSettings(st *loginstate.Store, cfg *console.Config, in console.LoginSettingsBody) error {
	if cfg.ProvidersFromKey {
		return errTwoSources
	}
	path := cfg.LoginSettingsFile
	if path == "" {
		return errNoSettingsKey
	}
	old, present, err := loginsettings.Read(path)
	if err != nil {
		return err
	}
	plan, err := loginsettings.Prepare(loginsettings.Input{Issuer: in.Issuer, ClientID: in.ClientID, ClientSecret: in.ClientSecret, Sub: in.Sub, Name: in.Name}, old, present)
	if err != nil {
		return err
	}
	next, err := plan.Provider(path)
	if err != nil {
		return loginsettings.ErrInput
	}
	if err := st.Changed(cfg.Login, in.Code, func(linked []string) (loginstate.Settings, []string) {
		var keep []string
		for _, l := range linked {
			if present && old.Issuer == next.Issuer && l != in.Sub {
				keep = append(keep, l)
			}
		}
		return console.LoginSettings(console.EffectiveProvider(next, keep), cfg.Hosts[0]), keep
	}); err != nil {
		return err
	}
	return loginsettings.Commit(path, plan)
}

// auditAction is the audit word of a socket action: the test is the ticket of the shell command, the rest are their own.
func auditAction(a string) string {
	switch a {
	case "on":
		return loginstate.ActionOn
	case "off":
		return loginstate.ActionOff
	case "link":
		return loginstate.ActionLink
	case "unlink":
		return loginstate.ActionUnlinked
	case "settings":
		return loginstate.ActionSettings
	}
	return loginstate.ActionTicket
}

// loginErrorAnswer maps the closed refusals of the state to a status, a closed code and a closed reason. Nothing else is passed on.
func loginErrorAnswer(err error) (int, string, string) {
	switch {
	case errors.Is(err, loginstate.ErrNoCode):
		return http.StatusForbidden, "FORBIDDEN", "login_no_code"
	case errors.Is(err, loginstate.ErrNotTested):
		return http.StatusConflict, "CONFLICT", "login_not_tested"
	case errors.Is(err, loginstate.ErrTestStale):
		return http.StatusConflict, "CONFLICT", "login_test_stale"
	case errors.Is(err, loginstate.ErrLastWayIn):
		return http.StatusConflict, "CONFLICT", "login_last_way_in"
	case errors.Is(err, loginstate.ErrLinkFull):
		return http.StatusConflict, "CONFLICT", "login_link_full"
	case errors.Is(err, loginstate.ErrNoIdentity):
		return http.StatusConflict, "CONFLICT", "login_no_identity"
	case errors.Is(err, loginstate.ErrLinkKnown):
		return http.StatusConflict, "CONFLICT", "login_link_known"
	case errors.Is(err, errTwoSources):
		return http.StatusConflict, "CONFLICT", "login_two_sources"
	case errors.Is(err, errNoSettingsKey):
		return http.StatusConflict, "CONFLICT", "no_settings_file"
	case errors.Is(err, loginsettings.ErrIssuer):
		return http.StatusBadRequest, "INVALID_INPUT", "login_settings_issuer"
	case errors.Is(err, loginsettings.ErrNoSecret):
		return http.StatusBadRequest, "INVALID_INPUT", "login_settings_no_secret"
	case errors.Is(err, loginsettings.ErrInput):
		return http.StatusBadRequest, "INVALID_INPUT", "login_settings_input"
	case errors.Is(err, loginsettings.ErrFile):
		return http.StatusServiceUnavailable, "UPSTREAM_FAILURE", "login_settings_file"
	case errors.Is(err, loginstate.ErrBusy):
		return http.StatusServiceUnavailable, "UPSTREAM_FAILURE", "login_state_busy"
	}
	return http.StatusServiceUnavailable, "UPSTREAM_FAILURE", "login_state_file"
}

type loginSocket struct{ srv *http.Server }

// openLoginSocket serves the login socket when console.login_socket is set. Unset: nil, nil. Set in a read-only process or in a deployment the same-user rule refuses (ADR-040 3.1): ignored
// with a log line, so the gate's POST answers 502. A state file whose place is refused for this process's user is not opened either: the console would refuse that file.
func openLoginSocket(env func(string) string, svc *loginService, readOnly bool) (*loginSocket, error) {
	path := env(console.EnvLoginSocket)
	if path == "" {
		return nil, nil
	}
	for _, other := range []string{"CIRAK_ADMIN_SOCKET", "CIRAK_DASHBOARD_SOCKET", console.EnvProjectsSocket, console.EnvExtensionsSocket, console.EnvProfilesSocket, console.EnvWorkersSocket, console.EnvWorkspacesSocket} {
		if env(other) == path {
			return nil, errors.New("console.login_socket must not be another socket: every write surface has its own socket")
		}
	}
	if readOnly {
		log.Printf("console.login_socket ignored: a read-only process opens no write socket")
		return nil, nil
	}
	if svc == nil || svc.cfg == nil { // a typo in the console's settings must not take the Bridge down: said and ignored, the gate's POST answers 502
		log.Printf("console.login_socket not opened: console.login is not both or oidc with one provider, console.hosts and console.login_state_file")
		return nil, nil
	}
	if word, detail := svc.ownerGate(); word != "" {
		log.Printf("console.login_socket not opened (%s): %s", word, detail)
		return nil, nil
	}
	if err := svc.store().CheckPlace(uint32(svc.uid)); err != nil {
		log.Printf("console.login_socket not opened: console.login_state_file: %v", err)
		return nil, nil
	}
	if f := svc.cfg.LoginSettingsFile; f != "" {
		if err := (&loginstate.Store{Path: f}).CheckPlace(uint32(svc.uid)); err != nil {
			log.Printf("console.login_socket not opened: console.login_settings_file: %v", err)
			return nil, nil
		}
	}
	ln, err := admin.Listen(path, os.Geteuid())
	if err != nil {
		return nil, err
	}
	srv := &http.Server{Handler: svc, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8 << 10}
	go func(ln net.Listener) {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("login socket: %v", err)
		}
	}(ln)
	log.Printf("login socket (LOGIN-L2b-2, four POST templates) listening on %s", path)
	return &loginSocket{srv: srv}, nil
}

// Close stops serving. It is safe on a nil value.
func (p *loginSocket) Close() {
	if p == nil {
		return
	}
	_ = p.srv.Close()
}
