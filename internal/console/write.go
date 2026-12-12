package console

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// ADR-033 S5 (D55 Q1): the gate's write surface. The amendment of ADR-031 invariant 1 and of the gate's "GET/HEAD only" rule is exactly this: GET and HEAD, plus
// the TWO templates below, proxied ONLY to the Bridge's dedicated projects socket (console.projects_socket): never to the dashboard socket and never to the
// admin socket. Every ADR-031 check stays (Host, secret, identity pair) and a POST adds, in this order: the exact Origin (required), the custom header
// X-Cirak-Console-Action: 1 and, when the browser sends it, Sec-Fetch-Site: same-origin (a simple HTML form cannot set the header; a cross-origin script cannot
// without a CORS preflight, and the gate sends no CORS header); no query; Content-Type exactly application/json; a body of at most 4 KiB; a strictly decoded
// body (no unknown or duplicate field). The upstream request is BUILT from the matched template and the validated body: no client header and no client byte
// outside the validated fields reaches the socket. A write surface exists only when a projects socket is configured; without one a POST is refused as before.

// The route templates of the write surface.
const (
	tmplRegister = "/projects"
	tmplOnboard  = "/projects/{name}/onboard"

	// HeaderAction is the custom header every POST must carry, exactly once, with the value 1.
	HeaderAction = "X-Cirak-Console-Action"

	// writeBodyMax is the largest body the gate reads (the same 4 KiB the Bridge's handler enforces).
	writeBodyMax = 4 << 10
	// answerMax bounds what the gate reads back from the projects socket.
	answerMax = 64 << 10

	projectsHost = "projects.invalid" // a placeholder authority: the transport dials the socket whatever the host is
)

// WriteTemplates lists the POST templates the gate serves, in a fixed order. A test pins that there are exactly two.
func WriteTemplates() []string { return []string{tmplRegister, tmplOnboard} }

// ProjectAudit is one gate-side audit record of the write surface (ADR-033 section 2): event project_register or project_onboard (project_console for a
// request that matched no template), the operator login (empty until the identity pair matched), the route template, the validated project name, the outcome
// (refused, accepted, upstream_error) and a closed reason (the gate's refusal word) or the closed error code and reason the projects socket answered with.
// Never a URL query, a header or a body value beyond the validated name.
type ProjectAudit struct {
	Event, Operator, Route, Project, Outcome, Code, Reason string
}

func slogProjectAudit(a ProjectAudit) {
	attrs := []any{"event", a.Event, "source", "console_gate", "operator", a.Operator, "route", a.Route, "outcome", a.Outcome}
	for _, kv := range [][2]string{{"project", a.Project}, {"error_code", a.Code}, {"reason", a.Reason}} {
		if kv[1] != "" {
			attrs = append(attrs, kv[0], kv[1])
		}
	}
	slog.Info("project console gate", attrs...)
}

type writeTarget struct {
	path, template, event, name string
	query                       bool
}

// matchWrite matches the RAW request target against the two templates. The name of the onboard template is taken from the path only when it is a valid
// project name; the upstream path is built from it, never copied.
func matchWrite(raw string) (writeTarget, bool) {
	if raw == "" || raw[0] != '/' {
		return writeTarget{}, false
	}
	p, _, hasQuery := strings.Cut(raw, "?")
	if !cleanPath(p) {
		return writeTarget{}, false
	}
	if p == "/projects" {
		return writeTarget{path: "/projects", template: tmplRegister, event: "project_register", query: hasQuery}, true
	}
	if rest, ok := strings.CutPrefix(p, "/projects/"); ok {
		if name, ok := strings.CutSuffix(rest, "/onboard"); ok && projects.ValidName(name) == nil {
			return writeTarget{path: "/projects/" + name + "/onboard", template: tmplOnboard, event: "project_onboard", name: name, query: hasQuery}, true
		}
	}
	return writeTarget{}, false
}

func (g *Gate) auditProject(a ProjectAudit) {
	if g.projectAudit != nil {
		g.projectAudit(a)
	}
}

// refuseWrite is refuse plus the project audit line of the refusal. The operator is empty until the identity pair has matched.
func (g *Gate) refuseWrite(w http.ResponseWriter, peer string, status int, reason string, countable bool, t target, a ProjectAudit) {
	a.Outcome, a.Reason = "refused", reason
	g.auditProject(a)
	g.refuse(w, peer, status, reason, countable, t)
}

// serveOtherMethod answers a method other than GET, HEAD and POST when the write surface is on.
func (g *Gate) serveOtherMethod(w http.ResponseWriter, r *http.Request, peer string) {
	w.Header().Set("Allow", "GET, HEAD, POST")
	a := ProjectAudit{Event: "project_console"}
	if wt, ok := matchWrite(r.RequestURI); ok {
		a.Event, a.Route, a.Project = wt.event, wt.template, wt.name
	}
	g.refuseWrite(w, peer, http.StatusMethodNotAllowed, "method", false, target{}, a)
}

var (
	closedCode   = regexp.MustCompile(`^[A-Z][A-Z_]{2,40}$`)
	closedReason = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)
)

// servePost is the whole write path. It runs after the failure budget; nothing here calls an upstream before every check has passed.
func (g *Gate) servePost(w http.ResponseWriter, r *http.Request, peer string) {
	wt, ok := matchWrite(r.RequestURI)
	if !ok {
		a := ProjectAudit{Event: "project_console"}
		if _, readable := matchTarget(r); readable {
			// a path the dashboard serves for GET: the method is the refusal
			w.Header().Set("Allow", "GET, HEAD")
			g.refuseWrite(w, peer, http.StatusMethodNotAllowed, "method", false, target{}, a)
			return
		}
		g.refuseWrite(w, peer, http.StatusNotFound, "path", false, target{}, a)
		return
	}
	t := target{template: wt.template}
	a := ProjectAudit{Event: wt.event, Route: wt.template, Project: wt.name}
	// Gate 1: Host, then the exact Origin (required on a POST).
	host, ok := g.checkHost(r)
	if !ok {
		g.refuseWrite(w, peer, http.StatusForbidden, "host", true, t, a)
		return
	}
	if v := headerValues(r.Header, "Origin"); len(v) != 1 || v[0] != "https://"+host {
		g.refuseWrite(w, peer, http.StatusForbidden, "origin", true, t, a)
		return
	}
	// Gates 2 and 3: the shared secret, then the identity pair.
	if !g.secretOK(r) {
		g.refuseWrite(w, peer, http.StatusForbidden, "secret", true, t, a)
		return
	}
	if !g.identityOK(r) {
		g.refuseWrite(w, peer, http.StatusForbidden, "identity", true, t, a)
		return
	}
	a.Operator = g.ident.User
	t.operator = a.Operator
	// CSRF without a token store: the custom header, exactly once, and Sec-Fetch-Site when the browser sends it.
	if v := headerValues(r.Header, HeaderAction); len(v) != 1 || v[0] != "1" {
		g.refuseWrite(w, peer, http.StatusForbidden, "csrf", true, t, a)
		return
	}
	if v := headerValues(r.Header, "Sec-Fetch-Site"); len(v) > 1 || len(v) == 1 && v[0] != "same-origin" {
		g.refuseWrite(w, peer, http.StatusForbidden, "csrf", true, t, a)
		return
	}
	if wt.query {
		g.refuseWrite(w, peer, http.StatusBadRequest, "query", false, t, a)
		return
	}
	if v := headerValues(r.Header, "Content-Type"); len(v) != 1 || v[0] != "application/json" {
		g.refuseWrite(w, peer, http.StatusUnsupportedMediaType, "content_type", false, t, a)
		return
	}
	if r.ContentLength > writeBodyMax {
		g.refuseWrite(w, peer, http.StatusRequestEntityTooLarge, "body", false, t, a)
		return
	}
	var buf bytes.Buffer
	if r.Body != nil {
		if _, err := buf.ReadFrom(http.MaxBytesReader(w, r.Body, writeBodyMax)); err != nil {
			status := http.StatusBadRequest
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				status = http.StatusRequestEntityTooLarge
			}
			g.refuseWrite(w, peer, status, "body", false, t, a)
			return
		}
	}
	canonical, name, ok := canonicalBody(wt, buf.Bytes())
	if !ok {
		g.refuseWrite(w, peer, http.StatusBadRequest, "json", false, t, a)
		return
	}
	if name != "" {
		a.Project = name
	}
	g.journal(Access{Operator: a.Operator, Route: wt.template, Outcome: "allowed"})
	g.forwardWrite(w, r.Context(), wt, canonical, a)
}

// canonicalBody decodes the body with the projects package's own strict decoders and re-encodes it: the bytes the socket receives are the validated fields,
// in a fixed order, and nothing else the client sent.
func canonicalBody(wt writeTarget, raw []byte) (body []byte, project string, ok bool) {
	if wt.template == tmplOnboard {
		key, reason := projects.DecodeOnboard(raw)
		if reason != "" {
			return nil, "", false
		}
		b, err := json.Marshal(struct {
			Key string `json:"idempotency_key"`
		}{key})
		return b, "", err == nil
	}
	req, reason := projects.DecodeRegister(raw)
	if reason != "" {
		return nil, "", false
	}
	b, err := json.Marshal(req)
	return b, req.Name, err == nil
}

func (g *Gate) forwardWrite(w http.ResponseWriter, ctx context.Context, wt writeTarget, body []byte, a ProjectAudit) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	out, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+projectsHost+wt.path, bytes.NewReader(body))
	if err != nil {
		g.upstreamFailed(w, a)
		return
	}
	out.Header = http.Header{}
	out.Header.Set("Content-Type", "application/json")
	out.Header.Set(HeaderOperator, a.Operator)
	out.ContentLength = int64(len(body))
	client := &http.Client{Transport: g.writeRT, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(out)
	if err != nil {
		g.upstreamFailed(w, a)
		return
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, answerMax+1))
	if err != nil || len(answer) > answerMax || resp.StatusCode < 200 || resp.StatusCode > 599 {
		g.upstreamFailed(w, a)
		return
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		a.Outcome = "accepted"
	} else {
		a.Outcome = "refused"
		var e struct {
			Code   string `json:"error_code"`
			Reason string `json:"reason"`
		}
		if json.Unmarshal(answer, &e) == nil {
			if closedCode.MatchString(e.Code) {
				a.Code = e.Code
			}
			if closedReason.MatchString(e.Reason) {
				a.Reason = e.Reason
			}
		}
	}
	g.auditProject(a)
	setSecurityHeaders(w.Header())
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(answer)))
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(answer)
}

func (g *Gate) upstreamFailed(w http.ResponseWriter, a ProjectAudit) {
	a.Outcome = "upstream_error"
	g.auditProject(a)
	setSecurityHeaders(w.Header())
	http.Error(w, "bad gateway", http.StatusBadGateway)
}
