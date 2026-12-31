// Package console is the ADR-031 remote operator console: the authenticated gate (`cirak console serve`) that fronts
// the read-only dashboard socket on a private TLS address. It is a separate process from the Bridge and holds no
// writer state, token or native client; its only upstream is the dashboard's Unix socket.
//
// Slice S1 (this file and its neighbours) is the gate itself: TLS-only start, the method, body and path rules, the
// three gates (Host and Origin, the shared secret, the identity pair), header stripping, the proxy to the socket and
// the failure budget. Slice S2 adds the identity matrix, the gate's journal line and the top-bar display; where the
// line between the two was drawn is in the S1 report and in the comments of identity() below.
package console

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"github.com/nevzatcirak/cirak/internal/access"
	"github.com/nevzatcirak/cirak/internal/owner"
	"github.com/nevzatcirak/cirak/internal/profiles"
	"github.com/nevzatcirak/cirak/internal/projects"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/i18n"
)

// Header names the gate reads or writes.
const (
	// HeaderGate carries the shared secret (ADR-031 section 2, gate 2).
	HeaderGate = "X-Cirak-Console-Gate"
	// HeaderUser and HeaderEmail are the identity pair of the forward-auth hop (gate 3).
	HeaderUser  = "X-Auth-Request-User"
	HeaderEmail = "X-Auth-Request-Email"
	// HeaderOperator is the one header the gate sends upstream, for display only.
	HeaderOperator = "X-Cirak-Operator"
	// HeaderLang (LANG-1, D205) is the language of the page, "en" or "tr": the gate alone sees the cookie and Accept-Language, which the allowlist does not forward, so it reads them,
	// chooses from the closed list (internal/i18n) and sends the one word. A value the client sends under this name is dropped with every other header.
	HeaderLang = "X-Cirak-Lang"
	// HeaderHost (RC29-EYES, #2813) is the Host the gate accepted (a console.hosts entry, lower-case), so the account page can name the address the person typed: the dashboard itself only sees the
	// stand-in authority upstreamHost. The gate alone writes it; what a client sends under the name is dropped like every header outside the allowlist.
	HeaderHost = "X-Cirak-Host"
	// LangCookie is the cookie that holds a person's language ("en" or "tr", nothing else).
	LangCookie = "cirak_lang"
	// LangPath is the one route that sets it (LANG-1b, D209): a plain form of the account page, no script.
	LangPath = "/account/language"
)

const (
	// upstreamHost is a placeholder authority: the transport dials the socket whatever the host is, and the
	// dashboard socket applies no Host allowlist.
	upstreamHost = "dashboard.invalid"
	minSecretLen = 32
	// failBudget refusals per budgetWindow, per TCP peer, then 429 for blockFor (ADR-031 section 3).
	failBudget   = 10
	budgetWindow = time.Minute
	blockFor     = time.Minute
	maxPeers     = 4096
)

// Identity is the one allowlisted identity pair (ADR-031 section 3, D44 Q3: the login and the verified email).
type Identity = config.ConsoleIdentity

// Options configure a Gate.
type Options struct {
	// Hosts is the Host allowlist (console.hosts); entries are lower-cased. There is no default.
	Hosts []string
	// Secret is the shared secret, at least 32 bytes, read once at start.
	Secret []byte
	// Identity is the single allowlisted pair.
	Identity Identity
	// Transport is the upstream round tripper. Nil means the dashboard Unix socket at SocketPath.
	Transport  http.RoundTripper
	SocketPath string
	// Now is the budget clock; nil means time.Now.
	Now func() time.Time
	// Observe, when set, receives the reason of every refusal: host, origin, secret, identity, method, body, path or
	// rate. It is the seam of the S2 journal line and never receives a request value.
	Observe func(reason string)
	// Journal, when set, receives one console_access record per request (S2). Nil uses the
	// process slog logger.
	Journal func(Access)
	// ProjectsSocketPath is the Bridge's projects socket (console.projects_socket, ADR-033 S5). Setting it, or ProjectsTransport, turns the write surface on:
	// the two POST templates of write.go. Unset, a POST is refused as it always was.
	ProjectsSocketPath string
	// ProjectsTransport is the round tripper of the write surface (a test seam). Nil with a ProjectsSocketPath means that Unix socket. It is never the
	// dashboard's transport.
	ProjectsTransport http.RoundTripper
	// ExtensionsSocketPath is the Bridge's worker-extension approval socket (console.extensions_socket, D85 item 4). Setting it, or ExtensionsTransport, turns the third
	// POST template on; it is never the projects socket and never the dashboard socket.
	ExtensionsSocketPath string
	// ExtensionsTransport is the round tripper of that template (a test seam).
	ExtensionsTransport http.RoundTripper
	// ProfilesSocketPath is the Bridge's harness profile socket (console.profiles_socket, ADR-038 A2 HP1). Setting it, or ProfilesTransport, turns the two profile POST
	// templates on; it is never the projects, extensions or dashboard socket.
	ProfilesSocketPath string
	// ProfilesTransport is the round tripper of those templates (a test seam).
	ProfilesTransport http.RoundTripper
	// WorkersSocketPath is the Bridge's add-worker socket (console.workers_socket, D91 of task #1448). Setting it, or WorkersTransport, turns the fourth POST
	// template on; it is never another write socket.
	WorkersSocketPath string
	// WorkersTransport is the round tripper of that template (a test seam).
	WorkersTransport http.RoundTripper
	// WorkspacesSocketPath is the Bridge's workspace socket (console.workspaces_socket, ADR-038 A6 TF1c). Setting it, or WorkspacesTransport, turns the two workspace POST
	// templates (start and stop) on; it is never another write socket.
	WorkspacesSocketPath string
	// WorkspacesTransport is the round tripper of those templates (a test seam).
	WorkspacesTransport http.RoundTripper
	// LoginSocketPath is the Bridge's login socket (console.login_socket, LOGIN-L2b-2, D161). Setting it, or LoginTransport, turns the four login POST templates on; it is never another write socket.
	LoginSocketPath string
	// LoginTransport is the round tripper of those templates (a test seam).
	LoginTransport http.RoundTripper
	// SettingsSocketPath is the Bridge's settings socket (console.settings_socket, SETTINGS-S5, task #2941). Setting it, or SettingsTransport, turns the one settings POST template on; it is never
	// another write socket.
	SettingsSocketPath string
	// SettingsTransport is the round tripper of that template (a test seam).
	SettingsTransport http.RoundTripper
	// ProjectAudit receives one record per write-surface request (event project_register or project_onboard). Nil uses the process slog logger.
	ProjectAudit func(ProjectAudit)
	// Code turns the per-workspace code-server surface on (ADR-031 amendment, ADR-038 A1 CS1). nil leaves the gate as it was.
	Code *CodeOptions
	// OIDC turns the gate's own login through one OIDC provider on, beside the forward-auth path (LOGIN-L1, ADR-031 A4). nil leaves the gate byte for byte as it was.
	OIDC *OIDCOptions
	// Password is the password sign-in from a setup code (FIRST-LOGIN, D188); never with OIDC.
	Password PasswordLogin
	// TrustedProxies are the reverse proxies whose X-Forwarded-For counts for the password sign-in (console.trusted_proxies, D191).
	TrustedProxies []netip.Prefix
}

// Gate is the http.Handler of the console gate.
type Gate struct {
	pw         *pwGate
	proxies    []netip.Prefix // console.trusted_proxies (D191)
	hosts      map[string]bool
	secretHash [sha256.Size]byte
	ident      Identity
	proxy      *httputil.ReverseProxy
	budget     *budget
	observe    func(string)
	journal    func(Access)
	// writeRT is the projects socket's round tripper; nil means the write surface is off (ADR-033 S5).
	writeRT http.RoundTripper
	// extRT is the extensions socket's round tripper; nil means the approval template is off (D85 item 4).
	extRT http.RoundTripper
	// profRT is the profiles socket's round tripper; nil means the two profile templates are off (ADR-038 A2 HP1).
	profRT http.RoundTripper
	// logRT is the login socket's round tripper; nil means the four login templates are off (LOGIN-L2b-2).
	logRT http.RoundTripper
	// setRT is the settings socket's round tripper; nil means the settings template is off (SETTINGS-S5).
	setRT http.RoundTripper
	// workRT is the add-worker socket's round tripper; nil means the add template is off (D91, task #1448).
	workRT http.RoundTripper
	// wspRT is the workspaces socket's round tripper; nil means the two workspace templates are off (ADR-038 A6 TF1c).
	wspRT        http.RoundTripper
	projectAudit func(ProjectAudit)
	// code is the per-workspace code-server surface (ADR-038 A1 CS1); nil means it is off.
	code *codeSurface
	// oidc is the gate's own login (LOGIN-L1); nil means it is off and no /login route exists.
	oidc *oidcLogin
}

var (
	idPattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`) // mirrors the dashboard's session ID shape
	knownHarness = map[string]bool{"opencode": true, "claudecode": true}
)

// ValidHost reports whether h is an acceptable console.hosts entry (lower-case DNS name, no port, no trailing dot).
func ValidHost(h string) bool { return config.ValidConsoleHost(h) }

// ValidIdentity checks one allowlist entry.
func ValidIdentity(i Identity) error { return config.ValidateConsoleIdentity(i) }

// NewGate validates the options and builds the gate.
func NewGate(o Options) (*Gate, error) {
	g := &Gate{hosts: map[string]bool{}, ident: o.Identity, observe: o.Observe, journal: o.Journal}
	if g.journal == nil {
		g.journal = slogAccess
	}
	if len(o.Hosts) == 0 {
		return nil, errors.New("console.hosts is required: the gate does not start without a host list")
	}
	for _, h := range o.Hosts {
		h = strings.ToLower(h)
		if !ValidHost(h) {
			return nil, fmt.Errorf("console.hosts entry %q is not a plain DNS name (no wildcard, port or trailing dot)", h)
		}
		g.hosts[h] = true
	}
	if len(o.Secret) < minSecretLen {
		return nil, fmt.Errorf("the gate secret must be at least %d bytes", minSecretLen)
	}
	g.secretHash = sha256.Sum256(o.Secret)
	if err := ValidIdentity(o.Identity); err != nil {
		return nil, err
	}
	rt := o.Transport
	if rt == nil {
		if o.SocketPath == "" || !strings.HasPrefix(o.SocketPath, "/") {
			return nil, errors.New("console.socket must be an absolute path")
		}
		rt = socketTransport(o.SocketPath)
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	g.budget = newBudget(now)
	code, err := newCodeSurface(o.Code, g.hosts)
	if err != nil {
		return nil, err
	}
	g.code = code
	if o.Password != nil {
		if o.OIDC != nil {
			return nil, errors.New("the password sign-in never exists beside an identity provider")
		}
		g.pw = newPwGate(o.Password, now)
		g.proxies = o.TrustedProxies
	}
	if o.OIDC != nil {
		if g.oidc, err = newOIDCLogin(*o.OIDC); err != nil {
			return nil, err
		}
		if !g.hosts[o.OIDC.LoginHost] {
			return nil, errors.New("the OIDC login host must be one of console.hosts")
		}
	}
	switch {
	case o.ProjectsTransport != nil:
		g.writeRT = o.ProjectsTransport
	case o.ProjectsSocketPath != "":
		if !strings.HasPrefix(o.ProjectsSocketPath, "/") {
			return nil, errors.New("console.projects_socket must be an absolute path")
		}
		g.writeRT = socketTransport(o.ProjectsSocketPath)
	}
	switch {
	case o.ExtensionsTransport != nil:
		g.extRT = o.ExtensionsTransport
	case o.ExtensionsSocketPath != "":
		if !strings.HasPrefix(o.ExtensionsSocketPath, "/") {
			return nil, errors.New("console.extensions_socket must be an absolute path")
		}
		g.extRT = socketTransport(o.ExtensionsSocketPath)
	}
	switch {
	case o.ProfilesTransport != nil:
		g.profRT = o.ProfilesTransport
	case o.ProfilesSocketPath != "":
		if !strings.HasPrefix(o.ProfilesSocketPath, "/") {
			return nil, errors.New("console.profiles_socket must be an absolute path")
		}
		g.profRT = socketTransport(o.ProfilesSocketPath)
	}
	switch {
	case o.WorkersTransport != nil:
		g.workRT = o.WorkersTransport
	case o.WorkersSocketPath != "":
		if !strings.HasPrefix(o.WorkersSocketPath, "/") {
			return nil, errors.New("console.workers_socket must be an absolute path")
		}
		g.workRT = socketTransport(o.WorkersSocketPath)
	}
	switch {
	case o.WorkspacesTransport != nil:
		g.wspRT = o.WorkspacesTransport
	case o.WorkspacesSocketPath != "":
		if !strings.HasPrefix(o.WorkspacesSocketPath, "/") {
			return nil, errors.New("console.workspaces_socket must be an absolute path")
		}
		g.wspRT = socketTransport(o.WorkspacesSocketPath)
	}
	switch {
	case o.LoginTransport != nil:
		g.logRT = o.LoginTransport
	case o.LoginSocketPath != "":
		if !strings.HasPrefix(o.LoginSocketPath, "/") {
			return nil, errors.New("console.login_socket must be an absolute path")
		}
		g.logRT = socketTransport(o.LoginSocketPath)
	}
	switch {
	case o.SettingsTransport != nil:
		g.setRT = o.SettingsTransport
	case o.SettingsSocketPath != "":
		if !strings.HasPrefix(o.SettingsSocketPath, "/") {
			return nil, errors.New("console.settings_socket must be an absolute path")
		}
		g.setRT = socketTransport(o.SettingsSocketPath)
	}
	if g.writeOn() {
		g.projectAudit = o.ProjectAudit
		if g.projectAudit == nil {
			g.projectAudit = slogProjectAudit
		}
	}
	g.proxy = &httputil.ReverseProxy{
		// Rewrite, not the deprecated Director hook. Go removes hop-by-hop headers (and every header a Connection header names) from the
		// outbound request BEFORE Rewrite runs but AFTER Director returns, so under Director a client
		// "Connection: X-Cirak-Operator" would delete the gate's own header (ADR-031 section 2).
		Rewrite:        rewriteRequest,
		Transport:      rt,
		ModifyResponse: g.upstreamResponse,
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			setSecurityHeaders(w.Header())
			http.Error(w, "bad gateway", http.StatusBadGateway)
		},
	}
	return g, nil
}

// upstreamResponse sets the security headers and, for one case, records what the browser alone cannot tell: the dashboard answered 404
// for an exact page route this gate allowlists. The gate and the dashboard share one route table, so that answer means the Bridge's
// dashboard is a different build than this console (the rc.6 report: "/sessions not found"), not a refused path. The response itself
// is passed through unchanged; the journal line carries the route template and the closed reason route_not_served, never the query.
func (g *Gate) upstreamResponse(r *http.Response) error {
	setSecurityHeaders(r.Header)
	if r.StatusCode == http.StatusNotFound && r.Request != nil {
		if t, ok := r.Request.Context().Value(targetKey{}).(target); ok && exactSet[t.path] {
			g.journal(Access{Operator: t.operator, Route: t.template, Outcome: "upstream_not_found", Reason: "route_not_served"})
		}
	}
	return nil
}

func socketTransport(socket string) http.RoundTripper {
	return &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", socket)
		},
		ResponseHeaderTimeout: 10 * time.Second,
		MaxIdleConns:          4,
		DisableCompression:    true,
	}
}

// setSecurityHeaders applies the response headers of ADR-031 section 2; the dashboard's CSP is kept as it is.
func setSecurityHeaders(h http.Header) {
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
}

// target is the validated upstream request: built from the matched route, never from the raw request string.
type target struct {
	path, query, template, operator, session, host string
}

type targetKey struct{}

// forwarded is the only set of client headers that reaches the dashboard (an allowlist: everything else, including
// every header ADR-031 section 2 names, is dropped).
var forwarded = []string{"Accept", "If-None-Match"}

func rewriteRequest(pr *httputil.ProxyRequest) {
	t, _ := pr.In.Context().Value(targetKey{}).(target)
	out := pr.Out
	out.URL = &url.URL{Scheme: "http", Host: upstreamHost, Path: t.path, RawQuery: t.query}
	out.Host = upstreamHost
	out.RequestURI = ""
	hdr := http.Header{}
	for _, k := range forwarded {
		if v := out.Header.Values(k); len(v) == 1 && v[0] != "" && len(v[0]) <= 512 && !strings.ContainsAny(v[0], "\r\n\x00") {
			hdr.Set(k, v[0])
		}
	}
	hdr.Set(HeaderOperator, t.operator)
	hdr.Set(HeaderLang, string(chooseLang(pr.In)))
	if t.host != "" && ValidHost(t.host) {
		hdr.Set(HeaderHost, t.host)
	}
	out.Header = hdr
}

// chooseLang is the language of a request: its one language cookie, else its one Accept-Language, else English (the person's own setting has no store yet: DQ-LANG-1). More than one
// cookie of the name, or more than one Accept-Language header, is read as none: a request that is not one browser's gives English.
func chooseLang(r *http.Request) i18n.Lang {
	cookie := ""
	n := 0
	for _, c := range r.Cookies() {
		if c.Name == LangCookie {
			n++
			cookie = c.Value
		}
	}
	if n != 1 {
		cookie = ""
	}
	al := ""
	if v := headerValues(r.Header, "Accept-Language"); len(v) == 1 {
		al = v[0]
	}
	return i18n.Choose("", cookie, al)
}

// headerValues returns every value of the header name, whatever the case of the map key: a server canonicalises keys,
// but a handler can be called directly, and a case-variant twin must count as a duplicate.
func headerValues(h http.Header, name string) []string {
	var out []string
	for k, v := range h {
		if strings.EqualFold(k, name) {
			out = append(out, v...)
		}
	}
	return out
}

// ServeHTTP applies, in this order: the failure budget, the method, the body, the path, then the three gates.
func (g *Gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setSecurityHeaders(w.Header())
	peer := peerOf(r)
	onCode := g.code != nil && g.code.hosts[strings.ToLower(r.Host)]
	if !onCode && g.serveLoginPage(w, r, peer) { // LOGIN-PAGE: /login and its style sheet, before every other
		return
	}
	if !onCode && g.pw != nil && g.servePassword(w, r, peer) { // FIRST-LOGIN: its own routes, before every other
		return
	}
	if !onCode && g.oidc != nil && strings.HasPrefix(r.URL.Path, loginPrefix) { // LOGIN-L1: the gate's own login; with no provider this branch does not exist
		// D147: no count is looked at before a login route, and none of its failures counts into the budget of the forward-auth path (behind one proxy every browser is one peer)
		g.serveLogin(w, r, peer)
		return
	}
	// D148: the proxy secret is checked FIRST, in constant time, on every route (and a valid session of the gate's own login with it). A request that carries either is never refused by a failure
	// count, none of its refusals is counted, and no count is looked at before that check: the failure budget slows only requests that brought neither. No list of "which refusal counts where" has to
	// be complete: the budget is keyed on the peer, and a proven request has no peer of the budget's.
	if g.proven(r, onCode) {
		peer = provenPeer
	}
	if wait, blocked := g.budget.blocked(peer); blocked {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait/time.Second)+1))
		g.refuse(w, peer, http.StatusTooManyRequests, "rate", false, target{})
		return
	}
	if onCode { // the code host serves the code surface and nothing else
		g.serveCode(w, r, peer)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == LangPath { // LANG-1b: the gate's own, with or without the write surface: it holds a cookie of the browser and nothing upstream
		g.serveLang(w, r, peer)
		return
	}
	if g.writeOn() && r.Method == http.MethodPost {
		g.servePost(w, r, peer)
		return
	}
	if g.writeOn() && r.Method != http.MethodGet && r.Method != http.MethodHead {
		g.serveOtherMethod(w, r, peer)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		g.refuse(w, peer, http.StatusMethodNotAllowed, "method", false, target{})
		return
	}
	if bodyPresent(r) {
		g.refuse(w, peer, http.StatusBadRequest, "body", false, target{})
		return
	}
	t, ok := matchTarget(r)
	if !ok {
		g.refuse(w, peer, http.StatusNotFound, "path", false, target{})
		return
	}
	// Gate 1: Host, then Origin.
	host, ok := g.checkHost(r)
	if !ok {
		g.refuse(w, peer, http.StatusForbidden, "host", true, t)
		return
	}
	if !originOK(r, host) {
		g.refuse(w, peer, http.StatusForbidden, "origin", true, t)
		return
	}
	// Gates 2 and 3: the shared secret, before the identity headers are looked at, then the identity pair (or, with the gate's own login on, a session of it).
	op, via, reason := g.authenticate(r)
	if reason != "" && g.pwWants(r) && (reason == "secret" || reason == "identity") {
		g.journal(Access{Route: t.template, Outcome: "refused", Reason: reason})
		http.Redirect(w, r, withReturn(pwPath, r.URL.Path), http.StatusSeeOther)
		return
	}
	if reason != "" && g.oidc != nil && g.oidc.signIn() && navigates(r) && (reason == "secret" || reason == "identity") { // LOGIN-PAGE: a browser that asks for a page and is not signed in is sent to the sign-in page
		g.journal(Access{Route: t.template, Outcome: "refused", Reason: reason})
		http.Redirect(w, r, withReturn(pagePath, r.URL.Path), http.StatusSeeOther)
		return
	}
	if reason != "" {
		g.refuse(w, peer, http.StatusForbidden, reason, true, t)
		return
	}
	t.operator = op
	t.host = host
	if !access.RouteAllowed(personOf(op), "", t.template) { // ADR-044 slice P0: the one place that decides; a route the table does not name is not there
		g.refuse(w, peer, http.StatusNotFound, "path", false, t)
		return
	}
	g.journal(Access{Operator: t.operator, Route: t.template, Outcome: "allowed", SessionID: t.session, Via: via})
	if t.template == tmplArchivedDownload { // ARCHIVE-DOWNLOAD: the server's 60 second write deadline is for pages; one archive may take longer (it is bounded by artifact_max_bytes)
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(archivedDownloadWrite))
	}
	g.proxy.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), targetKey{}, t)))
}

var refusalText = map[int]string{
	http.StatusForbidden:             "forbidden\n",
	http.StatusMethodNotAllowed:      "method not allowed\n",
	http.StatusBadRequest:            "bad request\n",
	http.StatusNotFound:              "not found\n",
	http.StatusRequestEntityTooLarge: "payload too large\n",
	http.StatusUnsupportedMediaType:  "unsupported media type\n",
	http.StatusTooManyRequests:       "too many refusals\n",
	http.StatusBadGateway:            "login unavailable\n", // the login's callback when the provider could not be reached: it used to be an empty page
}

// refuse answers with a fixed body that echoes nothing. Only authentication-class refusals (host, origin, secret,
// identity) count against the budget: a path, method or body refusal is not an authentication failure, and a browser
// asking for /favicon.ico behind the one Traefik peer must not lock everybody out.
func (g *Gate) refuse(w http.ResponseWriter, peer string, status int, reason string, countable bool, t target) {
	if countable {
		g.budget.fail(peer)
	}
	if g.observe != nil {
		g.observe(reason)
	}
	// A refusal never carries the operator or a session id (ADR-031 section 3): the
	// operator is empty until the identity pair has matched, and the session id is
	// recorded only for allowed session routes.
	g.journal(Access{Route: t.template, Outcome: "refused", Reason: reason})
	http.Error(w, refusalText[status], status)
}

func peerOf(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// bodyPresent is a test on the request object, not only on headers. An HTTP/2 GET with DATA frames and no
// content-length arrives with ContentLength -1, a live Body and no Transfer-Encoding header, so ContentLength != 0
// catches it. The "Body is not http.NoBody" test is applied to HTTP/1 only: Go's HTTP/2 server hands every GET, even one
// that ended its HEADERS frame, a non-NoBody Body (an S1 finding: applied to HTTP/2 it refuses every request), and
// probing that body would let an unauthenticated client hold a stream open. The upstream request never carries the
// body either way: the proxy builds it without one.
func bodyPresent(r *http.Request) bool {
	if r.ContentLength != 0 {
		return true
	}
	if r.ProtoMajor == 1 && r.Body != nil && r.Body != http.NoBody {
		return true
	}
	if len(r.TransferEncoding) > 0 || len(headerValues(r.Header, "Transfer-Encoding")) > 0 || len(headerValues(r.Header, "Expect")) > 0 {
		return true
	}
	return false
}

// checkHost wants exactly one Host, with no port and no trailing dot, equal to an entry after lower-casing.
func (g *Gate) checkHost(r *http.Request) (string, bool) { return hostIn(r, g.hosts) }

// hostIn is checkHost over one host set (the console's, or the code hosts').
func hostIn(r *http.Request, hosts map[string]bool) (string, bool) {
	if len(headerValues(r.Header, "Host")) > 1 {
		return "", false
	}
	h := r.Host
	if h == "" || strings.ContainsAny(h, ":@/\\ ") || strings.HasSuffix(h, ".") {
		return "", false
	}
	h = strings.ToLower(h)
	if !hosts[h] {
		return "", false
	}
	return h, true
}

// originOK: an absent Origin is allowed on GET and HEAD; a present one must be exactly https://<host>, once.
func originOK(r *http.Request, host string) bool {
	v := headerValues(r.Header, "Origin")
	switch len(v) {
	case 0:
		return true
	case 1:
		return v[0] == "https://"+host
	}
	return false
}

// authenticate is gates 2 and 3 in one place. With the gate's own login off it is exactly the two checks that were here (the secret, then the pair) and says "secret" or "identity" as before.
// With it on, a valid session of the gate wins; a request without one falls to the proxy path, whose refusals are the same words. It returns the operator, how it was proven ("" for the
// proxy, "oidc" for a session: only the second is told in the journal) and the closed reason of a refusal.
func (g *Gate) authenticate(r *http.Request) (operator, via, reason string) {
	if g.pw != nil && g.pw.session(r) { // FIRST-LOGIN: a live session of the password login is the one configured operator
		return g.ident.User, "password", ""
	}
	if g.oidc != nil {
		if op, ok := g.oidc.session(r); ok {
			return op, "oidc", ""
		}
	}
	if g.proxyClosed() { // console.login=oidc and the provider is on: the forward-auth path is not a way in (LOGIN-L2)
		return "", "", "identity"
	}
	if !g.secretOK(r) {
		return "", "", "secret"
	}
	if !g.identityOK(r) {
		return "", "", "identity"
	}
	return g.ident.User, "", ""
}

// provenPeer is the budget key of a request that carried the right secret or a valid session (D148): the budget neither counts it nor blocks it.
const provenPeer = "\x00proven"

// proven says that the request carries the right proxy secret (checked first, in constant time) or, off the code host, a valid session of the gate's own login.
func (g *Gate) proven(r *http.Request, onCode bool) bool {
	if g.secretOK(r) && (onCode || !g.proxyClosed()) { // the code hosts stay on the forward-auth path
		return true
	}
	if g.pw != nil && !onCode && g.pw.session(r) {
		return true
	}
	if g.oidc != nil && !onCode {
		_, ok := g.oidc.session(r)
		return ok
	}
	return false
}

// proxyClosed is true when the forward-auth path is closed as a way in: console.login=oidc with the provider on.
func (g *Gate) proxyClosed() bool {
	return g.oidc != nil && g.oidc.o.State != nil && g.oidc.o.State.ProxyClosed()
}

func (g *Gate) secretOK(r *http.Request) bool {
	v := headerValues(r.Header, HeaderGate)
	if len(v) != 1 || v[0] == "" {
		return false
	}
	sum := sha256.Sum256([]byte(v[0]))
	return subtle.ConstantTimeCompare(sum[:], g.secretHash[:]) == 1
}

// identityOK is where the S1/S2 line is drawn. S1 needs, and implements, the whole fail-closed check: both headers
// present exactly once and non-empty, and byte-equal to the one allowlisted entry (a gate that admitted any pair behind
// the secret would be unsafe to ship alone). S2 owns the test matrix (look-alikes, case and Unicode), the journal line
// and the top-bar display, and may extend this function; it must not weaken it.
func (g *Gate) identityOK(r *http.Request) bool {
	u, e := headerValues(r.Header, HeaderUser), headerValues(r.Header, HeaderEmail)
	if len(u) != 1 || len(e) != 1 || u[0] == "" || e[0] == "" {
		return false
	}
	return MatchIdentity(g.ident, u[0], e[0])
}

// ---- paths ----------------------------------------------------------------------------------------------------

// pageRoutes are the exact routes that accept the audit "page" query value.
var pageRoutes = map[string]bool{"/audit": true, "/api/audit": true}

type exactRoute struct{ path string }

type prefixRoute struct {
	prefix string
	match  func(rest string) (path, template, session string, ok bool)
}

// itemPartPattern mirrors the dashboard's shape of a message ID and of a part ID in the expand route.
var itemPartPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// validItem accepts "<message id>" and "<message id>:<part id>", nothing else.
func validItem(v string) bool {
	m, p, hasPart := strings.Cut(v, ":")
	return itemPartPattern.MatchString(m) && (!hasPart || itemPartPattern.MatchString(p))
}

// The session routes of the dashboard: the detail page, a turn's diff, (ADR-031 S4) the timeline page and the per-item
// expand page, and (ADR-041 G0) the transcript page and its per-item input or output route. Their templates are the journal's
// route names.
const (
	tmplSession    = "/session/{harness}/{id}"
	tmplTurn       = "/session/{harness}/{id}/turn/{message}"
	tmplTimeline   = "/session/{harness}/{id}/timeline"
	tmplItem       = "/session/{harness}/{id}/timeline/item/{item}"
	tmplTimelineJ  = "/api/session/{harness}/{id}/timeline"
	tmplTranscript = "/session/{harness}/{id}/transcript"
	// tmplDetails is the session's own details page (task #1474, review #1471 P1-1): the page the session URL showed before the transcript became a Claude session's main view.
	tmplDetails        = "/session/{harness}/{id}/details"
	tmplTranscriptItem = "/session/{harness}/{id}/transcript/output/{item}/{part}"
	// tmplTranscriptTail is the transcript's JSON tail (ADR-041 T5, in the shape of ADR-040 section 4.2, whose S1 is not accepted): the rows of the
	// latest run after the one query value `after`.
	tmplTranscriptTail = "/api/state/session/{harness}/{id}/transcript/tail"
)

// transcriptSeqMax bounds the sequence half of a transcript item.
const transcriptSeqMax = 9

// validTranscriptItem accepts exactly "<execution_id>:<seq>" (ADR-041 G0): the execution id in the shape of validItem's first
// half, then one colon, then one to transcriptSeqMax decimal digits. A doubled colon, a dot (so "..") or any other byte is
// refused, and cleanPath has already refused every percent escape. The Bridge resolves the item from its own store; the
// gate never builds a path from it beyond this one segment (ADR-031 invariant 5).
func validTranscriptItem(v string) bool {
	exec, seq, ok := strings.Cut(v, ":")
	if !ok || !validItem(v) || len(seq) == 0 || len(seq) > transcriptSeqMax || exec == "" {
		return false
	}
	for i := 0; i < len(seq); i++ {
		if seq[i] < '0' || seq[i] > '9' {
			return false
		}
	}
	return true
}

// transcriptParts are the one fixed word after a transcript item: its redacted input or its redacted output.
var transcriptParts = map[string]bool{"input": true, "output": true}

func matchSessionPath(rest string) (string, string, string, bool) {
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || !knownHarness[parts[0]] || !idPattern.MatchString(parts[1]) {
		return "", "", "", false
	}
	session := parts[0] + ":" + parts[1]
	base := "/session/" + parts[0] + "/" + parts[1]
	switch {
	case len(parts) == 2:
		return base, tmplSession, session, true
	case len(parts) == 4 && parts[2] == "turn" && idPattern.MatchString(parts[3]):
		return base + "/turn/" + parts[3], tmplTurn, session, true
	case len(parts) == 3 && parts[2] == "timeline":
		return base + "/timeline", tmplTimeline, session, true
	case len(parts) == 5 && parts[2] == "timeline" && parts[3] == "item" && validItem(parts[4]):
		return base + "/timeline/item/" + parts[4], tmplItem, session, true
	case len(parts) == 3 && parts[2] == "transcript":
		return base + "/transcript", tmplTranscript, session, true
	case len(parts) == 3 && parts[2] == "details":
		return base + "/details", tmplDetails, session, true
	case len(parts) == 6 && parts[2] == "transcript" && parts[3] == "output" && validTranscriptItem(parts[4]) && transcriptParts[parts[5]]:
		return base + "/transcript/output/" + parts[4] + "/" + parts[5], tmplTranscriptItem, session, true
	}
	return "", "", "", false
}

// matchAPISessionPath is the JSON twin of the timeline: GET /api/session/<harness>/<id>/timeline.
func matchAPISessionPath(rest string) (string, string, string, bool) {
	parts := strings.Split(rest, "/")
	if len(parts) != 3 || parts[2] != "timeline" || !knownHarness[parts[0]] || !idPattern.MatchString(parts[1]) {
		return "", "", "", false
	}
	return "/api/session/" + parts[0] + "/" + parts[1] + "/timeline", tmplTimelineJ, parts[0] + ":" + parts[1], true
}

func matchStateSessionPath(rest string) (string, string, string, bool) {
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || !knownHarness[parts[0]] || !idPattern.MatchString(parts[1]) {
		return "", "", "", false
	}
	base, session := "/api/state/session/"+parts[0]+"/"+parts[1], parts[0]+":"+parts[1]
	switch {
	case len(parts) == 2:
		return base, "/api/state/session/{harness}/{id}", session, true
	case len(parts) == 4 && parts[2] == "transcript" && parts[3] == "tail": // ADR-041 T5
		return base + "/transcript/tail", tmplTranscriptTail, session, true
	}
	return "", "", "", false
}

// prefixMatchers are the validators of the dashboard's two prefix routes. A prefix route the dashboard gains without a
// matcher here is NOT reachable through the gate (fail closed), and TestGateRoutesAreTheDashboardRouteTable fails.
var prefixMatchers = map[string]func(string) (string, string, string, bool){
	"/session/":           matchSessionPath,
	"/api/session/":       matchAPISessionPath,
	"/api/state/session/": matchStateSessionPath,
	workersPrefix:         matchWorkerPath,
	profilesPrefix:        matchProfilePath,
	workspacesPrefix:      matchWorkspacePath,
	projectsPrefix:        matchProjectPath,
	machinesPrefix:        matchMachinePath,
	archivedPrefix:        matchArchivedPath,
}

// projectsPrefix is the dashboard's project route (LIMITS-FORM); its page is GET /projects/{name} (the list is the exact route /projects). The write is the separate POST template
// /projects/{name}/limits (tmplLimits), matched by matchWrite and never by this read matcher.
const projectsPrefix = "/projects/"

const tmplProject = "/projects/{name}"

// tmplProjectRemove is the page that takes a project off the list (PROJECT-REMOVE, FIX-REMOVE-PAGE #2949): GET /projects/{name}/remove. The same string is the POST template of the removal
// itself (tmplRemove); reads and writes have separate tables (access.ReadRows and WriteRows), and the row of this page is the removal's own.
const tmplProjectRemove = "/projects/{name}/remove"

// tmplProjectAgent is the page of one agent (CONSOLE-S4): GET /projects/{name}/{workspace}/{agent}.
const tmplProjectAgent = "/projects/{name}/{workspace}/{agent}"

// tmplProjectAgentLines is the changed lines of one file of an agent (CHANGED-LINES-1, ADR-022 A5): GET /projects/{name}/{workspace}/{agent}/changes/{n}, n the file's place in the Changes tab's
// list (0 to 49, no leading zero). It is the row "see: changes" of ADR-044.
const tmplProjectAgentLines = "/projects/{name}/{workspace}/{agent}/changes/{n}"

// The archive pages (ARCHIVE-PAGES, task #2722): G-Cleanup and G-Archived of a project, G-Archive of one agent. Pages to read: the archive is the workspaces socket's POST.
const (
	tmplProjectCleanup      = "/projects/{name}/cleanup"
	tmplProjectArchived     = "/projects/{name}/archived"
	tmplProjectAgentArchive = "/projects/{name}/{workspace}/{agent}/archive"
)

var projectLinesIndex = regexp.MustCompile(`^(0|[1-9][0-9]?)$`)

var projectAgentSegment = regexp.MustCompile(`^[a-z][a-z0-9-]{0,15}$`)

// projectWriteWords are the second segments of the project's write templates (/projects/{name}/onboard, /limits, /publish, /publish/forget): such a path is never read as the page of an agent, so a
// path that is only a write is not a read as well. A workspace with one of these names has no agent page (it has its page of workspaces).
var projectWriteWords = map[string]bool{"onboard": true, "limits": true, "publish": true}

// matchProjectPath accepts "<name>" with the project name in its closed shape, or "<name>/<workspace>/<agent>" (CONSOLE-S4: the page of one agent) with each part in its closed shape. The upstream
// path is built from it.
func matchProjectPath(rest string) (string, string, string, bool) {
	if name, ok := strings.CutSuffix(rest, "/remove"); ok && projects.ValidName(name) == nil {
		return projectsPrefix + rest, tmplProjectRemove, "", true
	}
	if parts := strings.Split(rest, "/"); len(parts) == 5 && parts[3] == "changes" && projectLinesIndex.MatchString(parts[4]) {
		if projects.ValidName(parts[0]) != nil || projectWriteWords[parts[1]] || !projectAgentSegment.MatchString(parts[1]) || !projectAgentSegment.MatchString(parts[2]) {
			return "", "", "", false
		}
		return projectsPrefix + rest, tmplProjectAgentLines, "", true
	}
	if parts := strings.Split(rest, "/"); len(parts) == 4 && parts[3] == "archive" {
		if projects.ValidName(parts[0]) != nil || projectWriteWords[parts[1]] || !projectAgentSegment.MatchString(parts[1]) || !projectAgentSegment.MatchString(parts[2]) {
			return "", "", "", false
		}
		return projectsPrefix + rest, tmplProjectAgentArchive, "", true
	}
	if parts := strings.Split(rest, "/"); len(parts) == 2 && (parts[1] == "cleanup" || parts[1] == "archived") {
		if projects.ValidName(parts[0]) != nil {
			return "", "", "", false
		}
		if parts[1] == "cleanup" {
			return projectsPrefix + rest, tmplProjectCleanup, "", true
		}
		return projectsPrefix + rest, tmplProjectArchived, "", true
	}
	if parts := strings.Split(rest, "/"); len(parts) == 3 {
		if projects.ValidName(parts[0]) != nil || projectWriteWords[parts[1]] || !projectAgentSegment.MatchString(parts[1]) || !projectAgentSegment.MatchString(parts[2]) {
			return "", "", "", false
		}
		return projectsPrefix + rest, tmplProjectAgent, "", true
	}
	if projects.ValidName(rest) != nil {
		return "", "", "", false
	}
	return projectsPrefix + rest, tmplProject, "", true
}

// workspacesPrefix is the dashboard's workspace route (ADR-038 A6 TF1b); its page is GET /workspaces/{id} (the list is the exact route /workspaces). Read-only: no POST template exists.
const workspacesPrefix = "/workspaces/"

const tmplWorkspace = "/workspaces/{id}"

var workspaceIDPattern = regexp.MustCompile(`^ws_[a-z2-7]{26}$`)

// matchWorkspacePath accepts exactly "<id>" in the workspace ID's closed shape. The upstream path is built from it.
func matchWorkspacePath(rest string) (string, string, string, bool) {
	if !workspaceIDPattern.MatchString(rest) {
		return "", "", "", false
	}
	return workspacesPrefix + rest, tmplWorkspace, "", true
}

// archivedPrefix is the dashboard's archived-agent route (ARCHIVE-DOWNLOAD, D213): GET /archived/{id} and GET /archived/{id}/download (the list is the exact route /archived). Read-only.
// archivedDownloadWrite is how long the gate lets one archive download be written.
const archivedDownloadWrite = 15 * time.Minute

const archivedPrefix = "/archived/"

const (
	tmplArchived         = "/archived/{id}"
	tmplArchivedDownload = "/archived/{id}/download"
)

var archivedIDPattern = regexp.MustCompile(`^[0-9a-f]{12}$`)

// matchArchivedPath accepts exactly "<id>" or "<id>/download" with the id in its closed shape (12 lower-case hex digits). The upstream path is built from it.
func matchArchivedPath(rest string) (string, string, string, bool) {
	id, tail, more := strings.Cut(rest, "/")
	if !archivedIDPattern.MatchString(id) {
		return "", "", "", false
	}
	switch {
	case !more:
		return archivedPrefix + id, tmplArchived, "", true
	case tail == "download":
		return archivedPrefix + id + "/download", tmplArchivedDownload, "", true
	}
	return "", "", "", false
}

// machinesPrefix is the dashboard's machine route (CONSOLE-MACHINES); its page is GET /machines/{id} (the list is the exact route /machines). Read-only: no POST template exists yet.
const machinesPrefix = "/machines/"

const tmplMachine = "/machines/{id}"

var machineIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`) // the shape of a machine's id (internal/machine.ValidMachineID)

// matchMachinePath accepts exactly "<id>" in the machine id's closed shape. The upstream path is built from it.
func matchMachinePath(rest string) (string, string, string, bool) {
	if !machineIDPattern.MatchString(rest) {
		return "", "", "", false
	}
	return machinesPrefix + rest, tmplMachine, "", true
}

// profilesPrefix is the dashboard's profile route (ADR-038 A2 HP1); its page is GET /profiles/{name} (the list is the exact route /profiles).
const profilesPrefix = "/profiles/"

const tmplProfile = "/profiles/{name}"

// matchProfilePath accepts exactly "<name>" with the profile name in its closed shape. The upstream path is built from it.
func matchProfilePath(rest string) (string, string, string, bool) {
	if !profiles.ValidName(rest) {
		return "", "", "", false
	}
	return profilesPrefix + rest, tmplProfile, "", true
}

// workersPrefix is the dashboard's worker route (D85 item 4); its only page is GET /workers/{name}/extensions.
const workersPrefix = "/workers/"

const tmplWorkerExtensions = "/workers/{name}/extensions"

// tmplWorkerAddPage and tmplWorkerAddJob are the two read routes of the add-worker page (D91): the page itself and the status of one add.
const (
	tmplWorkerAddPage = "/workers/add"
	tmplWorkerAddJob  = "/workers/add/{name}"
)

var workerNamePattern = regexp.MustCompile(`^[a-z0-9]{1,8}$`)

// matchWorkerPath accepts exactly "<name>/extensions", the worker name in the closed shape of ADR-035 (1 to 8 of a-z0-9). The upstream path is built from it.
func matchWorkerPath(rest string) (string, string, string, bool) {
	if rest == "add" {
		return "/workers/add", tmplWorkerAddPage, "", true
	}
	if job, ok := strings.CutPrefix(rest, "add/"); ok && workerNamePattern.MatchString(job) { // a worker named add keeps its /extensions page
		return "/workers/add/" + job, tmplWorkerAddJob, "", true
	}
	name, tail, ok := strings.Cut(rest, "/")
	if !ok || tail != "extensions" || !workerNamePattern.MatchString(name) {
		return "", "", "", false
	}
	return workersPrefix + name + "/extensions", tmplWorkerExtensions, "", true
}

var exactSet, prefixList = buildRoutes()

// aheadRoutes are exact routes the gate names before the dashboard serves them (ADR-041 invariant 9: the route and the script
// are in the gate and its pin tests before the slice that uses them merges). Until then the dashboard answers them 404. Empty since
// ADR-041 T5: the dashboard serves /dashboard-transcript.js, so its route table names it.
var aheadRoutes []string

func init() {
	for _, p := range aheadRoutes {
		exactSet[p] = true
	}
}

// buildRoutes derives the allowlist from the dashboard route table: every read-only exact route, and the read-only
// prefix routes that have a matcher.
func buildRoutes() (map[string]bool, []prefixRoute) {
	exact := map[string]bool{}
	var prefixes []prefixRoute
	for _, r := range dashboard.Routes(dashboard.NullSource{}) {
		readOnly := len(r.Methods) > 0
		for _, m := range r.Methods {
			if m != http.MethodGet && m != http.MethodHead {
				readOnly = false
			}
		}
		if !readOnly {
			continue
		}
		if r.Prefix {
			if m, ok := prefixMatchers[r.Path]; ok {
				prefixes = append(prefixes, prefixRoute{prefix: r.Path, match: m})
			}
			continue
		}
		exact[r.Path] = true
	}
	return exact, prefixes
}

// routeTemplates lists the exact paths and the prefixes the gate allows.
func routeTemplates() (exact, prefixes []string) {
	for p := range exactSet {
		exact = append(exact, p)
	}
	for _, p := range prefixList {
		prefixes = append(prefixes, p.prefix)
	}
	sort.Strings(exact)
	sort.Strings(prefixes)
	return exact, prefixes
}

// cleanPath accepts only the raw path characters the dashboard routes ever need (letters, digits and / . _ : -), which
// refuses %2f %2e %5c %25 %00, backslash, ';' and every control or non-ASCII byte, and requires path.Clean(p) == p
// (no "//", "/./" or "/../", no trailing slash).
func cleanPath(p string) bool {
	if p == "" || p[0] != '/' || path.Clean(p) != p {
		return false
	}
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '/', c == '.', c == '_', c == ':', c == '-':
		default:
			return false
		}
	}
	return true
}

// matchTarget matches the RAW request target (r.RequestURI, which must start with '/': an absolute-form target is
// refused) and builds the upstream path and query from the matched route.
func matchTarget(r *http.Request) (target, bool) {
	raw := r.RequestURI
	if raw == "" || raw[0] != '/' {
		return target{}, false
	}
	p, q, _ := strings.Cut(raw, "?")
	if !cleanPath(p) {
		return target{}, false
	}
	if exactSet[p] {
		return target{path: p, query: cleanQuery(q, queryPolicy{page: pageRoutes[p], sessions: p == "/sessions", history: p == "/history"}), template: p}, true
	}
	for _, pr := range prefixList {
		if rest, ok := strings.CutPrefix(p, pr.prefix); ok {
			if built, tmpl, session, ok := pr.match(rest); ok {
				return target{path: built, query: cleanQuery(q, queryPolicy{timeline: tmpl == tmplTimeline || tmpl == tmplTimelineJ, transcript: tmpl == tmplTranscript, tail: tmpl == tmplTranscriptTail}), template: tmpl, session: session}, true
			}
			return target{}, false
		}
	}
	return target{}, false
}

// queryPolicy says which of the optional query values a route reads: page (the audit routes), the timeline's before and
// limit (the timeline page and its JSON twin; the expand route reads neither) and the transcript page's view, run and q
// (ADR-041 G0; the transcript's per-item route reads none), and the transcript tail's after (ADR-041 T5).
type queryPolicy struct{ page, timeline, sessions, transcript, tail, history bool }

// transcriptViews is the closed word set of the transcript filter (ADR-041 section 2.4).
var transcriptViews = map[string]bool{"all": true, "conversation": true, "tools": true, "problems": true}

// transcriptQueryMax is the bound of q in bytes: the bound of the sessions search field (dashboard shell.go).
const transcriptQueryMax = 64

// validRun is a run number: one to three decimal digits.
func validRun(v string) bool {
	if len(v) == 0 || len(v) > 3 {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < '0' || v[i] > '9' {
			return false
		}
	}
	return true
}

// cleanTranscriptQuery decodes one q value and returns it re-encoded in its canonical form, or false. The decoded text is at
// most transcriptQueryMax bytes of [A-Za-z0-9 ._:/-]; anything else (markup, a quote, a percent sign, a control or non-ASCII
// byte, an empty value) is dropped, and the page then renders unfiltered.
func cleanTranscriptQuery(v string) (string, bool) {
	d, err := url.QueryUnescape(v)
	if err != nil || d == "" || len(d) > transcriptQueryMax {
		return "", false
	}
	for i := 0; i < len(d); i++ {
		c := d[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == ' ', c == '.', c == '_', c == ':', c == '/', c == '-':
		default:
			return "", false
		}
	}
	return url.QueryEscape(d), true
}

// cleanQuery keeps only the query values the dashboard reads, each in its one valid form: archived=1, on the audit routes
// page=<digits>, on /sessions repo=<12 hex> (RepoKey), state=<a filter word> and harness=<opencode|claudecode> (rc.6 hotfix, D68), on the timeline routes before=<URL-safe base64, at most 4 KiB> and limit=<1 to 3 digits, not zero>,
// on the transcript page (ADR-041 G0) view=<all|conversation|tools|problems>, run=<1 to 3 digits> and q=<at most 64 bytes of [A-Za-z0-9 ._:/-], decoded and re-encoded>,
// and on the transcript tail (ADR-041 T5) after=<execution_id>:<1 to 9 digits>, raw, in the shape of a transcript item.
// The first occurrence of a key decides (as url.Values.Get does); every other pair is dropped, never forwarded and never
// an error.
func cleanQuery(q string, pol queryPolicy) string {
	if q == "" {
		return ""
	}
	seen := map[string]bool{}
	var out []string
	for _, kv := range strings.Split(q, "&") {
		k, v, _ := strings.Cut(kv, "=")
		if seen[k] {
			continue
		}
		seen[k] = true
		switch {
		case k == "archived" && v == "1":
			out = append(out, "archived=1")
		case k == "page" && pol.page && validPage(v):
			out = append(out, "page="+v)
		case k == "before" && pol.timeline && validCursor(v):
			out = append(out, "before="+v)
		case k == "limit" && pol.timeline && validLimit(v):
			out = append(out, "limit="+v)
		case k == "repo" && pol.sessions && dashboard.ValidRepoKey(v):
			out = append(out, "repo="+v)
		case k == "day" && pol.history && validHistoryDay(v): // CONSOLE-S5: the History page's day, a UTC date
			out = append(out, "day="+v)
		case k == "state" && pol.sessions && validStateFilter(v):
			out = append(out, "state="+v)
		case k == "harness" && pol.sessions && (v == "opencode" || v == "claudecode"):
			out = append(out, "harness="+v)
		case k == "view" && pol.transcript && transcriptViews[v]:
			out = append(out, "view="+v)
		case k == "run" && pol.transcript && validRun(v):
			out = append(out, "run="+v)
		case k == "after" && pol.tail && validTranscriptItem(v): // the raw value, so an escaped colon or slash is dropped
			out = append(out, "after="+v)
		case k == "q" && pol.transcript:
			if c, ok := cleanTranscriptQuery(v); ok {
				out = append(out, "q="+c)
			}
		}
	}
	sort.Strings(out)
	return strings.Join(out, "&")
}

var historyDayPattern = regexp.MustCompile(`^20[0-9]{2}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])$`)

// validHistoryDay is a calendar date in the shape YYYY-MM-DD (the page itself refuses a day outside the kept 90).
func validHistoryDay(v string) bool { return historyDayPattern.MatchString(v) }

// validStateFilter is a state word of the Sessions page filter (the dashboard's own closed set, so the two never drift).
func validStateFilter(v string) bool {
	_, ok := dashboard.CanonicalStateFilter(v)
	return ok
}

// maxCursorBytes mirrors dashboard.TimelineMaxCursorBytes.
const maxCursorBytes = 4 << 10

func validCursor(v string) bool {
	if v == "" || len(v) > maxCursorBytes {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_', c == '-', c == '=':
		default:
			return false
		}
	}
	return true
}

func validLimit(v string) bool {
	if len(v) == 0 || len(v) > 3 || v == "0" || v == "00" || v == "000" {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < '0' || v[i] > '9' {
			return false
		}
	}
	return true
}

func validPage(v string) bool {
	if len(v) == 0 || len(v) > 6 {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < '0' || v[i] > '9' {
			return false
		}
	}
	return true
}

// ---- failure budget ------------------------------------------------------------------------------------------------

// budget is the failure budget per TCP peer (ADR-031 section 3): failBudget refusals per budgetWindow, then the peer is
// blocked for blockFor. It is keyed on the TCP peer only; X-Forwarded-* are ignored.
type budget struct {
	mu    sync.Mutex
	now   func() time.Time
	peers map[string]*peerState
}

type peerState struct {
	start   time.Time
	fails   int
	blocked time.Time
}

func newBudget(now func() time.Time) *budget {
	return &budget{now: now, peers: map[string]*peerState{}}
}

const overflowPeer = "\x00overflow"

func (b *budget) state(peer string, create bool) *peerState {
	if s, ok := b.peers[peer]; ok {
		return s
	}
	if !create {
		return nil
	}
	if len(b.peers) >= maxPeers {
		now := b.now()
		for k, s := range b.peers {
			if !now.Before(s.blocked) && now.Sub(s.start) >= budgetWindow {
				delete(b.peers, k)
			}
		}
		if len(b.peers) >= maxPeers {
			peer = overflowPeer
			if s, ok := b.peers[peer]; ok {
				return s
			}
		}
	}
	s := &peerState{}
	b.peers[peer] = s
	return s
}

func (b *budget) blocked(peer string) (time.Duration, bool) {
	if peer == provenPeer {
		return 0, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.state(peer, false)
	if s == nil {
		if o := b.peers[overflowPeer]; o != nil && len(b.peers) >= maxPeers {
			s = o
		} else {
			return 0, false
		}
	}
	if now := b.now(); now.Before(s.blocked) {
		return s.blocked.Sub(now), true
	}
	return 0, false
}

func (b *budget) fail(peer string) {
	if peer == provenPeer {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	s := b.state(peer, true)
	if s.start.IsZero() || now.Sub(s.start) >= budgetWindow {
		s.start, s.fails = now, 0
	}
	s.fails++
	if s.fails >= failBudget {
		s.blocked = now.Add(blockFor)
		s.start, s.fails = now, 0
	}
}

// personOf is the person a signed-in operator is (ADR-044): today the one owner, whoever the login. The later slices make it the person record of (iss, sub); the gate asks
// internal/access with it, so a second person is refused whatever a route is until the table lets them in. A variable so a test can be the second person.
var personOf = owner.OwnerOf
