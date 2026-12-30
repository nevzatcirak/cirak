package main

// SETTINGS-S4 (D200, D202): the Bridge's dedicated settings socket (console.settings_socket). TWO templates and nothing else: GET /settings (the list of the free class, with each key's
// state) and POST /settings/change (one key of the free class to one value). It asks config.Changer, which keeps the closed list, the class, the environment's pin, the operator's locks, the
// kind of the value, the direction (a wider value is the second yes, not built here) and the overlay's own record. Everything the socket says is a closed word; no MCP tool reaches it.

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/console"
)

const settingsBodyMax = 8 << 10

var settingsKeyShape = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}(\.[a-z][a-z0-9_]{0,40}){0,3}$`)

// settingsAudit is the AUDIT line of a change: who, which key, the old and the new value (non-secret, bounded, a URL without userinfo and query: D202 DQ-SETTINGS-5), the outcome and a closed
// reason. The values appear on this line only.
type settingsAudit = config.ChangeAudit

func slogSettingsAudit(a settingsAudit) {
	attrs := []any{"event", "settings_change", "source", "console_socket", "operator", a.Who, "key", a.Key, "outcome", a.Outcome}
	if a.Reason != "" {
		attrs = append(attrs, "reason", a.Reason)
	}
	if a.Outcome == "applied" {
		attrs = append(attrs, "old", a.Old, "new", a.New, "restart_needed", true)
	}
	slog.Info("settings console", attrs...)
}

type settingsService struct {
	ch       *config.Changer
	userGate func() (word, detail string)
}

// settingsChangerFromEnv is the Changer of this start: the settings in force, where each came from, the operator's locks as read now. It is made always (without settings.dir it lists and
// changes nothing), once, by main before the dashboard opens.
func settingsChangerFromEnv(env func(string) string, res *config.Result, started time.Time) *config.Changer {
	return &config.Changer{Dir: env("CIRAK_SETTINGS_DIR"), UID: uint32(os.Geteuid()), Started: started, Now: time.Now, Eff: res.Get,
		Source: func(p string) config.Source { return res.Source[p] }, Audit: slogSettingsAudit,
		Locked: func() []string { return lockedKeysOf(env("CIRAK_CONSOLE_LOCKED_KEYS")) }}
}

// settingsServiceFromEnv is nil when there is no settings.dir (nothing could be written), never a typed nil.
func settingsServiceFromEnv(env func(string) string, ch *config.Changer) *settingsService {
	if ch == nil || ch.Dir == "" {
		return nil
	}
	return &settingsService{ch: ch, userGate: prodExtensionsGate(env, os.Geteuid(), prodProcNet)}
}

func lockedKeysOf(v string) []string {
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func (s *settingsService) ownerGate() (string, string) {
	if s.userGate == nil {
		return gateOwnerUnknown, "no same-user gate is configured"
	}
	return s.userGate()
}

// settingsStatus maps a closed refusal code to its status.
func settingsStatus(code string) int {
	switch code {
	case config.ChangeUnknownKey:
		return http.StatusNotFound
	case config.ChangeInvalid:
		return http.StatusBadRequest
	case config.ChangeRestartDue, config.ChangeUnchanged:
		return http.StatusConflict
	case config.ChangeWriteFailed, config.ChangeReadFailed, config.ChangeNoDir:
		return http.StatusServiceUnavailable
	}
	return http.StatusForbidden // not changeable, second yes, set where started, locked
}

func (s *settingsService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	refuse := func(status int, code, reason string) {
		writeExtJSON(w, status, map[string]any{"error_code": code, "reason": reason})
	}
	op := r.Header.Get("X-Cirak-Operator")
	if !profOperatorShape.MatchString(op) {
		op = ""
	}
	if r.URL.RawQuery != "" || r.URL.RawPath != "" || (r.URL.Path != "/settings" && r.URL.Path != "/settings/change") {
		refuse(http.StatusNotFound, "NOT_FOUND", "path")
		return
	}
	want := http.MethodGet
	if r.URL.Path == "/settings/change" {
		want = http.MethodPost
	}
	if r.Method != want {
		w.Header().Set("Allow", want)
		refuse(http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method")
		return
	}
	if op == "" {
		refuse(http.StatusForbidden, "FORBIDDEN", "operator")
		return
	}
	// ADR-040 3.1, asked on every request: a deployment that became same-user after the start refuses (fail closed).
	if word, detail := s.ownerGate(); word != "" {
		log.Printf("settings socket: refused (%s): %s", word, detail)
		refuse(http.StatusForbidden, "FORBIDDEN", word)
		return
	}
	if want == http.MethodGet {
		writeExtJSON(w, http.StatusOK, map[string]any{"rows": s.ch.List()})
		return
	}
	if ct := r.Header.Values("Content-Type"); len(ct) != 1 || ct[0] != "application/json" {
		refuse(http.StatusBadRequest, "INVALID_INPUT", "content_type")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, settingsBodyMax))
	if err != nil {
		refuse(http.StatusBadRequest, "INVALID_INPUT", "body")
		return
	}
	key, value, ok := decodeSettingsChange(raw)
	if !ok {
		refuse(http.StatusBadRequest, "INVALID_INPUT", "json")
		return
	}
	res, err := s.ch.Change(op, key, value)
	if err != nil {
		var ce *config.ChangeError
		code := config.ChangeWriteFailed
		if errors.As(err, &ce) {
			code = ce.Code
		}
		refuse(settingsStatus(code), "REFUSED", code)
		return
	}
	writeExtJSON(w, http.StatusOK, map[string]any{"restart_needed": res.RestartNeeded})
}

// decodeSettingsChange is exactly {"key":"<path>","value":<json>}: the names are read token by token and are exactly "key" and "value" (encoding/json would match them without regard to
// case and keep the last), each once, in either order; nothing else, nothing after the object, a key of the closed shape. A name inside the value is a part of the value.
func decodeSettingsChange(raw []byte) (string, json.RawMessage, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return "", nil, false
	}
	var key string
	var value json.RawMessage
	var haveKey, haveValue bool
	for dec.More() {
		t, err := dec.Token()
		name, ok := t.(string)
		if err != nil || !ok {
			return "", nil, false
		}
		switch {
		case name == "key" && !haveKey:
			if dec.Decode(&key) != nil {
				return "", nil, false
			}
			haveKey = true
		case name == "value" && !haveValue:
			if dec.Decode(&value) != nil {
				return "", nil, false
			}
			haveValue = true
		default: // another name, a different case of one, or a name again
			return "", nil, false
		}
	}
	if t, err := dec.Token(); err != nil || t != json.Delim('}') || !haveKey || !haveValue || !settingsKeyShape.MatchString(key) {
		return "", nil, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", nil, false
	}
	return key, value, true
}

type settingsSocket struct{ srv *http.Server }

// openSettingsSocket serves the settings socket when console.settings_socket is set. Unset: nil, nil. Set without settings.dir: an error (a socket that can write nothing is a misconfiguration),
// except in a read-only process, which opens no write socket and says so; a deployment the same-user rule refuses is ignored with a log line, as the other sockets do.
func openSettingsSocket(env func(string) string, svc *settingsService, readOnly bool) (*settingsSocket, error) {
	path := env(console.EnvSettingsSocket)
	if path == "" {
		return nil, nil
	}
	if other := sharedSocket(env, console.EnvSettingsSocket); other != "" {
		return nil, errors.New("console.settings_socket must not be another socket of the Bridge (" + other + "): every write surface has its own socket")
	}
	if readOnly {
		log.Printf("console.settings_socket ignored: a read-only process opens no write socket")
		return nil, nil
	}
	if svc == nil {
		return nil, errors.New("console.settings_socket is set but settings.dir is not: there is nowhere to write a change")
	}
	if word, detail := svc.ownerGate(); word != "" {
		log.Printf("console.settings_socket not opened (%s): %s", word, detail)
		return nil, nil
	}
	ln, err := admin.Listen(path, os.Geteuid())
	if err != nil {
		return nil, err
	}
	srv := &http.Server{Handler: svc, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8 << 10}
	go func(ln net.Listener) {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("settings socket: %v", err)
		}
	}(ln)
	log.Printf("settings socket (SETTINGS-S4, GET /settings and POST /settings/change) listening on %s", path)
	return &settingsSocket{srv: srv}, nil
}

// Close stops serving. It is safe on a nil value.
func (p *settingsSocket) Close() {
	if p == nil {
		return
	}
	_ = p.srv.Close()
}
