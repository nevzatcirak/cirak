package main

// D85 item 4 (amends D81 item 1): the console approves the observed extension set of a worker. This file is the Bridge's half: the dedicated extensions socket
// (console.extensions_socket) with its one template, POST /workers/{name}/extensions/approve, and the read-only source the dashboard page reads. Both use
// claudewire.ExtensionStore, the same atomic store as `cirak claude extensions approve`. The approval is never reachable through MCP.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/claudewire"
	"github.com/nevzatcirak/cirak/internal/console"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// extensionsService is what the page and the socket share: the store of the host user, the opt-in and the deny list of the effective configuration.
type extensionsService struct {
	store   claudewire.ExtensionStore
	account bool
	deny    []string
	mu      sync.Mutex // one approval at a time: the re-read and the write are one step
	audit   func(extensionsAudit)
	// userGate is the ADR-040 same-uid rule, asked on every page and every approval: it returns a closed word ("" allowed) and a detail for logs.
	userGate func() (word, detail string)
}

// extensionsAudit is one line of the approval (ADR-033 section 2 shape): who (the operator the gate forwarded), which worker, how many names were written, when
// (the log line's own time) and the closed outcome. Never a name, a path or a digest.
type extensionsAudit struct {
	Operator, Worker, Outcome, Reason string
	Names                             int
}

func slogExtensionsAudit(a extensionsAudit) {
	attrs := []any{"event", "worker_extensions_approve", "source", "console_socket", "operator", a.Operator, "worker", a.Worker, "outcome", a.Outcome}
	if a.Outcome == "accepted" {
		attrs = append(attrs, "names", a.Names)
	}
	if a.Reason != "" {
		attrs = append(attrs, "reason", a.Reason)
	}
	slog.Info("worker extensions console", attrs...)
}

// newExtensionsService reads the same effective configuration the CLI reads. A configuration the CLI would refuse is an error.
func newExtensionsService(env func(string) string, home string, uid int) (*extensionsService, error) {
	account, deny, err := claudeWorkerExtensions(env)
	if err != nil {
		return nil, err
	}
	return &extensionsService{
		store:   claudewire.ExtensionStore{Dir: filepath.Join(claudeStateBase(os.Getenv, home), "claude-worker-extensions"), UID: uid},
		account: account, deny: deny, audit: slogExtensionsAudit, userGate: prodExtensionsGate(env, uid, prodProcNet),
	}, nil
}

// Extensions is the dashboard's read-only source (dashboard.ExtensionsSource). Its only write is none: it calls ExtensionView, which reads.
func (s *extensionsService) Extensions(_ context.Context, worker string) (dashboard.ExtensionsModel, error) {
	v, err := s.store.ExtensionView(worker, s.account, s.deny)
	if err != nil {
		return dashboard.ExtensionsModel{}, err
	}
	m := dashboard.ExtensionsModel{Worker: worker, Account: v.Account, Seen: v.Seen, Digest: v.Digest, Approvable: v.Approvable, New: v.New, Removed: v.Removed}
	if word, _ := s.ownerGate(); word != "" {
		m.Blocked, m.Approvable = word, false // a same-user deployment shows the request and offers no approve (ADR-040 3.1)
	}
	for _, r := range v.Rows {
		m.Rows = append(m.Rows, dashboard.ExtensionsRow{Kind: r.Kind, Name: r.Name, State: r.State})
	}
	return m, nil
}

var (
	extOperatorShape = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`) // a GitHub login, as the gate's identity allowlist
	extDigestShape   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	extWorkerPath    = regexp.MustCompile(`^/workers/([a-z0-9]{1,8})/extensions/approve$`)
)

const extBodyMax = 4 << 10

type extAnswer struct {
	status       int
	code, reason string
}

// ServeHTTP is the whole socket: one template, every check before the store is touched.
func (s *extensionsService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a := extensionsAudit{}
	refuse := func(status int, code, reason string) {
		a.Outcome, a.Reason = "refused", reason
		s.audit(a)
		writeExtJSON(w, status, map[string]any{"error_code": code, "reason": reason})
	}
	if op := r.Header.Get("X-Cirak-Operator"); extOperatorShape.MatchString(op) {
		a.Operator = op
	}
	m := extWorkerPath.FindStringSubmatch(r.URL.Path)
	if m == nil || r.URL.RawQuery != "" || r.URL.RawPath != "" {
		a.Outcome, a.Reason = "refused", "path"
		s.audit(a)
		writeExtJSON(w, http.StatusNotFound, map[string]any{"error_code": "NOT_FOUND", "reason": "path"})
		return
	}
	a.Worker = m[1]
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		refuse(http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method")
		return
	}
	if a.Operator == "" {
		refuse(http.StatusForbidden, "FORBIDDEN", "operator")
		return
	}
	// ADR-040 3.1: asked on every approval, not only at start, so a deployment that became same-user after the start still refuses (fail closed).
	if word, detail := s.ownerGate(); word != "" {
		log.Printf("extensions socket: approval refused (%s): %s", word, detail)
		refuse(http.StatusForbidden, "FORBIDDEN", word)
		return
	}
	if ct := r.Header.Values("Content-Type"); len(ct) != 1 || ct[0] != "application/json" {
		refuse(http.StatusBadRequest, "INVALID_INPUT", "content_type")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, extBodyMax))
	if err != nil {
		refuse(http.StatusBadRequest, "INVALID_INPUT", "body")
		return
	}
	digest, ok := decodeExtApprove(raw)
	if !ok {
		refuse(http.StatusBadRequest, "INVALID_INPUT", "json")
		return
	}
	s.mu.Lock()
	v, err := s.store.ApproveObserved(a.Worker, s.account, s.deny, digest)
	s.mu.Unlock()
	if err != nil {
		e := extErrorAnswer(err)
		refuse(e.status, e.code, e.reason)
		return
	}
	names := 0
	for _, row := range v.Rows {
		if row.State == claudewire.ExtApproved || row.State == claudewire.ExtNew {
			names++
		}
	}
	a.Outcome, a.Names = "accepted", names
	s.audit(a)
	writeExtJSON(w, http.StatusOK, map[string]any{"approved": true, "names": names})
}

// extErrorAnswer maps the closed refusals of the store to the closed words of the answer; a store error never carries its text.
func extErrorAnswer(err error) extAnswer {
	switch {
	case errors.Is(err, claudewire.ErrExtStale):
		return extAnswer{http.StatusConflict, "CONFLICT", "stale"}
	case errors.Is(err, claudewire.ErrExtOff):
		return extAnswer{http.StatusForbidden, "FORBIDDEN", "account_extensions_off"}
	case errors.Is(err, claudewire.ErrExtNothing):
		return extAnswer{http.StatusConflict, "CONFLICT", "no_observed_set"}
	case errors.Is(err, claudewire.ErrExtUnchanged):
		return extAnswer{http.StatusConflict, "CONFLICT", "nothing_to_approve"}
	case errors.Is(err, claudewire.ErrExtBadWorker):
		return extAnswer{http.StatusNotFound, "NOT_FOUND", "worker"}
	}
	return extAnswer{http.StatusInternalServerError, "INTERNAL", "store_unusable"}
}

// decodeExtApprove accepts exactly {"digest":"<64 lower-case hex>"}: one field, no unknown or duplicate field, nothing after it.
func decodeExtApprove(raw []byte) (string, bool) {
	// F4 of the review of #1349: a JSON escape could spell a key or a value ("dig\u0065st") past the duplicate check below. A body of this shape never holds a
	// backslash, so any backslash is refused.
	if bytes.IndexByte(raw, '\\') >= 0 {
		return "", false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var v struct {
		Digest *string `json:"digest"`
	}
	if dec.Decode(&v) != nil || v.Digest == nil || !extDigestShape.MatchString(*v.Digest) {
		return "", false
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", false
	}
	var probe map[string]json.RawMessage
	if json.Unmarshal(raw, &probe) != nil || len(probe) != 1 || bytes.Count(raw, []byte(`"digest"`)) != 1 {
		return "", false
	}
	return *v.Digest, true
}

func writeExtJSON(w http.ResponseWriter, status int, body map[string]any) {
	b, _ := json.Marshal(body)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

type extensionsSocket struct {
	srv *http.Server
	ln  net.Listener
}

// openExtensionsSocket serves the extensions socket when console.extensions_socket is set. Unset: nil, nil. Set in a read-only process: ignored with a log line
// (no socket is created, so the gate's POST answers 502). Its path must be none of the admin, dashboard and projects sockets, and a worker configuration the CLI
// would refuse is a start refusal.
func openExtensionsSocket(env func(string) string, svc *extensionsService, readOnly bool) (*extensionsSocket, error) {
	path := env(console.EnvExtensionsSocket)
	if path == "" {
		return nil, nil
	}
	for _, other := range []string{"CIRAK_ADMIN_SOCKET", "CIRAK_DASHBOARD_SOCKET", console.EnvProjectsSocket} {
		if env(other) == path {
			return nil, errors.New("console.extensions_socket must not be the admin, dashboard or projects socket: every write surface has its own socket")
		}
	}
	if svc == nil {
		return nil, errors.New("console.extensions_socket is set but the worker extension configuration is unusable (harness.claude.worker_account_extensions, harness.claude.worker_mcp_deny)")
	}
	if readOnly {
		log.Printf("console.extensions_socket ignored: a read-only process opens no write socket")
		return nil, nil
	}
	if word, detail := svc.ownerGate(); word != "" {
		log.Printf("console.extensions_socket not opened (%s): %s", word, detail)
		return nil, nil
	}
	if !svc.account {
		log.Printf("console.extensions_socket: harness.claude.worker_account_extensions is off, so every approval will be refused")
	}
	ln, err := admin.Listen(path, os.Geteuid())
	if err != nil {
		return nil, err
	}
	srv := &http.Server{
		Handler: svc, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8 << 10,
	}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("extensions socket: %v", err)
		}
	}()
	log.Printf("extensions socket (D85 item 4, one POST template) listening on %s", path)
	return &extensionsSocket{srv: srv, ln: ln}, nil
}

// Close stops serving and removes the socket file. It is safe on a nil value.
func (p *extensionsSocket) Close() {
	if p == nil {
		return
	}
	_ = p.srv.Close()
}

// prodExtensionsGate is the production same-uid gate (ADR-040 3.1, D87 item 1 (3)): the OpenCode server of the effective configuration against the Bridge's uid,
// read from the kernel's tables each time it is asked. A nil reader means the tables cannot be read, which is a refusal.
func prodExtensionsGate(env func(string) string, uid int, read func(string) ([]byte, error)) func() (string, string) {
	return func() (string, string) {
		base := env("OPENCODE_URL")
		if base == "" {
			base = defaultOpenCode
		}
		return extensionsOwnerGate(base, uid, read)
	}
}

// ownerGate asks the same-uid gate; no gate at all is the fail-closed answer.
func (s *extensionsService) ownerGate() (word, detail string) {
	if s.userGate == nil {
		return gateOwnerUnknown, "no same-user gate is configured"
	}
	return s.userGate()
}
