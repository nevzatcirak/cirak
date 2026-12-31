package console

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/access"
)

// ADR-031 amendment for ADR-038 A1 slice CS1 (task #1391): code-server of ONE workspace at a time, through the gate, on its own host(s) (console.code_hosts, never a console host).
//
//   - The route is one template, `/w/<workspace id>/<path>`. The id has the exact shape of workspace.ValidID and is nothing but a key into the Bridge's own record.
//   - The upstream is the workspace's code-server Unix socket, `<state_dir>/<id>/code.sock`, resolved by CodeTargets from that record: running, the template enables code_server, the
//     socket is a socket (not a link) owned by the Bridge's uid. NO request value names a socket, a path of the host or another workspace (ADR-031 invariant 5): the query is passed on
//     to code-server as its own text and is never read here; a header that names a target is not in the forwarded allowlist.
//   - The three gates run first, exactly as on the dashboard routes (host, origin, secret, identity); the record is not asked before they pass.
//   - Unlike the dashboard routes this surface carries what an editor needs: GET and HEAD, POST, PUT and DELETE (a write needs the same Origin as the host, an upgrade needs it too) and the
//     WebSocket upgrade. Nothing else.

// codeRouteTemplate is the one route the code surface serves, and the only name the journal gets for it.
const codeRouteTemplate = "/w/{workspace}/{path}"

// maxCodeBody bounds a request body to code-server (an upload, a save).
const maxCodeBody = 32 << 20

// maxCodeQuery bounds the query that is passed on.
const maxCodeQuery = 2048

// CodeTargets resolves a workspace id to the Unix socket of its code-server, from the Bridge's own record. It is asked with an id that has passed isWorkspaceID, after the gates.
type CodeTargets interface {
	Resolve(ctx context.Context, id string) (socket string, ok bool)
}

// CodeOptions turns the per-workspace code-server surface on.
type CodeOptions struct {
	// Hosts are the code hosts (console.code_hosts): lower-case DNS names, none of them a console host.
	Hosts []string
	// Targets is the Bridge's record. Required.
	Targets CodeTargets
	// Transport makes the round tripper for one workspace's socket (a test seam). Nil dials the Unix socket.
	Transport func(socket string) http.RoundTripper
}

type codeSurface struct {
	hosts     map[string]bool
	targets   CodeTargets
	transport func(string) http.RoundTripper
}

func newCodeSurface(o *CodeOptions, console map[string]bool) (*codeSurface, error) {
	if o == nil {
		return nil, nil
	}
	if len(o.Hosts) == 0 || o.Targets == nil {
		return nil, errors.New("the code surface needs console.code_hosts and the Bridge's record")
	}
	cs := &codeSurface{hosts: map[string]bool{}, targets: o.Targets, transport: o.Transport}
	for _, h := range o.Hosts {
		if !ValidHost(h) || strings.ToLower(h) != h || console[h] {
			return nil, fmt.Errorf("console.code_hosts entry %q is not a plain lower-case DNS name that differs from every console host", h)
		}
		cs.hosts[h] = true
	}
	if cs.transport == nil {
		cs.transport = codeSocketTransport
	}
	return cs, nil
}

// isWorkspaceID is the shape of a workspace id, the one the provider makes: "ws_" and 26 base32 characters (a-z, 2-7). It mirrors workspace.ValidID, which this package may not import
// (internal/workspace's own test allows one importer); the two tests that carry the same table of ids, here and in internal/workspace/codeid_test.go, keep them equal.
func isWorkspaceID(s string) bool {
	if len(s) != 3+26 || !strings.HasPrefix(s, "ws_") {
		return false
	}
	for _, c := range s[3:] {
		if !(c >= 'a' && c <= 'z' || c >= '2' && c <= '7') {
			return false
		}
	}
	return true
}

func codeSocketTransport(socket string) http.RoundTripper {
	return &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", socket)
		},
		ResponseHeaderTimeout: 30 * time.Second,
		DisableKeepAlives:     true, // one connection per request: nothing idle is kept for a workspace that may stop
		DisableCompression:    true,
	}
}

// codeForwarded is the set of client headers that reach code-server (an allowlist: every other header, the gate's own and the identity pair included, is dropped).
var codeForwarded = []string{"Accept", "Accept-Language", "Accept-Encoding", "Content-Type", "If-None-Match", "If-Modified-Since", "Range", "If-Range", "User-Agent",
	"Sec-Websocket-Key", "Sec-Websocket-Version", "Sec-Websocket-Protocol", "Sec-Websocket-Extensions"}

type codeKey struct{}

type codeTarget struct {
	host, path, rawPath, query, origin string
	upgrade                            bool
}

// matchCodePath reads `/w/<id>/<rest>` from the request's escaped path. It refuses (ok false) anything that could name another place: an encoded slash, backslash, dot or NUL, a
// raw backslash or control byte, an empty, `.` or `..` segment, an id that is not an id, and a path without the slash after the id.
func matchCodePath(r *http.Request) (id string, t codeTarget, ok bool) {
	raw := r.URL.EscapedPath()
	if r.URL.Opaque != "" || !strings.HasPrefix(raw, "/w/") || len(raw) > 2048 {
		return "", t, false
	}
	low := strings.ToLower(raw)
	for _, bad := range []string{"%2f", "%5c", "%2e", "%00", "%25"} {
		if strings.Contains(low, bad) {
			return "", t, false
		}
	}
	for i := 0; i < len(raw); i++ {
		if c := raw[i]; c < 0x21 || c == 0x7f || c == '\\' || c >= 0x80 {
			return "", t, false
		}
	}
	rest := raw[len("/w/"):]
	id, tail, found := strings.Cut(rest, "/")
	if !found || !isWorkspaceID(id) {
		return "", t, false
	}
	segs := strings.Split(tail, "/")
	for i, s := range segs {
		if s == "." || s == ".." || (s == "" && i != len(segs)-1) {
			return "", t, false
		}
	}
	rawPath := "/" + tail
	p, err := url.PathUnescape(rawPath)
	if err != nil || strings.ContainsAny(p, "\x00\\") {
		return "", t, false
	}
	t.path, t.rawPath = p, rawPath
	return id, t, true
}

// cleanCodeQuery passes the query on as code-server's own text: bounded, printable ASCII, no escaped NUL. It is never parsed or read here.
func cleanCodeQuery(q string) (string, bool) {
	if len(q) > maxCodeQuery || strings.Contains(strings.ToLower(q), "%00") {
		return "", false
	}
	for i := 0; i < len(q); i++ {
		if c := q[i]; c < 0x21 || c == 0x7f || c >= 0x80 {
			return "", false
		}
	}
	return q, true
}

func codeMethod(m string) bool {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodDelete:
		return true
	}
	return false
}

// upgradeOf says whether the request asks for a protocol switch: "" for none, "websocket" for the one kind served, and bad for any other use of Upgrade.
func upgradeOf(r *http.Request) (kind string, bad bool) {
	u := headerValues(r.Header, "Upgrade")
	if len(u) == 0 {
		return "", false
	}
	if len(u) != 1 || !strings.EqualFold(u[0], "websocket") {
		return "", true
	}
	return "websocket", false
}

// serveCode serves one request on a code host.
func (g *Gate) serveCode(w http.ResponseWriter, r *http.Request, peer string) {
	cs := g.code
	if !codeMethod(r.Method) {
		w.Header().Set("Allow", "GET, HEAD, POST, PUT, DELETE")
		g.refuse(w, peer, http.StatusMethodNotAllowed, "method", false, target{})
		return
	}
	id, ct, ok := matchCodePath(r)
	if ok {
		ct.query, ok = cleanCodeQuery(r.URL.RawQuery)
	}
	if !ok {
		g.refuse(w, peer, http.StatusNotFound, "path", false, target{})
		return
	}
	tt := target{template: codeRouteTemplate}
	// Gate 1: Host (a code host), then Origin: a write or an upgrade needs the same origin as the host, a plain GET may have none.
	host, ok := hostIn(r, cs.hosts)
	if !ok {
		g.refuse(w, peer, http.StatusForbidden, "host", true, tt)
		return
	}
	kind, badUp := upgradeOf(r)
	if badUp {
		g.refuse(w, peer, http.StatusForbidden, "origin", true, tt)
		return
	}
	needOrigin := kind != "" || (r.Method != http.MethodGet && r.Method != http.MethodHead)
	ov := headerValues(r.Header, "Origin")
	if !originOK(r, host) || (needOrigin && len(ov) != 1) {
		g.refuse(w, peer, http.StatusForbidden, "origin", true, tt)
		return
	}
	// Gate 2 and 3: the shared secret, then the identity pair.
	if !g.secretOK(r) {
		g.refuse(w, peer, http.StatusForbidden, "secret", true, tt)
		return
	}
	if !g.identityOK(r) {
		g.refuse(w, peer, http.StatusForbidden, "identity", true, tt)
		return
	}
	// The body: none on a GET or HEAD; on a write a known length within the bound.
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		if bodyPresent(r) {
			g.refuse(w, peer, http.StatusBadRequest, "body", false, tt)
			return
		}
	} else {
		switch {
		case r.ContentLength > maxCodeBody:
			g.refuse(w, peer, http.StatusRequestEntityTooLarge, "body", false, tt)
			return
		case r.ContentLength < 0 || len(r.TransferEncoding) > 0 || len(headerValues(r.Header, "Expect")) > 0:
			g.refuse(w, peer, http.StatusBadRequest, "body", false, tt)
			return
		}
	}
	// The record, after the gates: the socket comes from it and from nothing in the request.
	socket, ok := cs.targets.Resolve(r.Context(), id)
	if !ok || socket == "" {
		g.refuse(w, peer, http.StatusNotFound, "workspace", false, tt)
		return
	}
	ct.host, ct.upgrade = host, kind == "websocket"
	if len(ov) == 1 {
		ct.origin = ov[0]
	}
	if !access.RouteAllowed(personOf(g.ident.User), "", codeRouteTemplate) { // ADR-044 slice P0
		g.refuse(w, peer, http.StatusNotFound, "path", false, tt)
		return
	}
	g.journal(Access{Operator: g.ident.User, Route: codeRouteTemplate, Outcome: "allowed", SessionID: id})
	proxy := &httputil.ReverseProxy{
		Rewrite:       rewriteCode,
		Transport:     cs.transport(socket),
		FlushInterval: -1,
		ModifyResponse: func(resp *http.Response) error {
			// The response of a workspace process reaches the browser on the shared code origin: an ALLOW-list (reviews #1426 and #1427), then the gate's own headers.
			cleanCodeResponse(resp.Header, resp.StatusCode, ct.host)
			resp.Trailer = nil
			setCodeSecurityHeaders(resp.Header)
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, _ error) {
			setCodeSecurityHeaders(w.Header())
			if !ct.upgrade && (r.Method == http.MethodGet || r.Method == http.MethodHead) && wantsPage(r) { // D212: the editor cannot open: one sentence, not "bad gateway"
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(http.StatusBadGateway)
				if r.Method == http.MethodGet {
					_, _ = io.WriteString(w, editorUnsetPage)
				}
				return
			}
			http.Error(w, "bad gateway", http.StatusBadGateway)
		},
	}
	for _, h := range []string{"Cache-Control", "Referrer-Policy", "X-Content-Type-Options", "Content-Security-Policy"} {
		w.Header().Del(h) // ModifyResponse and the error handler set them on the way out: one value each, never ours beside the workspace's
	}
	if r.Body != nil && r.Body != http.NoBody {
		r.Body = http.MaxBytesReader(w, r.Body, maxCodeBody)
	}
	proxy.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), codeKey{}, ct)))
}

// rewriteCode builds the upstream request from the validated target and the allowlisted headers only. The Host is the code host the request was admitted on, unchanged (code-server
// compares it with the Origin of a WebSocket).
func rewriteCode(pr *httputil.ProxyRequest) {
	ct, _ := pr.In.Context().Value(codeKey{}).(codeTarget)
	out := pr.Out
	out.URL = &url.URL{Scheme: "http", Host: ct.host, Path: ct.path, RawPath: ct.rawPath, RawQuery: ct.query}
	if ct.rawPath == ct.path || ct.rawPath == (&url.URL{Path: ct.path}).EscapedPath() {
		out.URL.RawPath = ""
	}
	out.Host = ct.host
	out.RequestURI = ""
	hdr := http.Header{}
	for _, k := range codeForwarded {
		if v := pr.In.Header.Values(k); len(v) == 1 && v[0] != "" && len(v[0]) <= 2048 && !strings.ContainsAny(v[0], "\r\n\x00") {
			hdr.Set(k, v[0])
		}
	}
	if ct.origin != "" {
		hdr.Set("Origin", ct.origin)
	}
	if ct.upgrade { // the one protocol switch served; the proxy reads it from the rewritten request and completes the hand-over
		hdr.Set("Connection", "Upgrade")
		hdr.Set("Upgrade", "websocket")
	}
	out.Header = hdr
}

// ---- the Bridge's record -------------------------------------------------------------------------------------------------------------------------------------------

// TargetRecord is what the gate needs of one workspace record: its id, whether its template enables code-server and whether it runs.
type TargetRecord struct {
	ID         string
	CodeServer bool
	Running    bool
}

// RecordSource is the Bridge's own record of workspaces (read only).
type RecordSource interface {
	Records(ctx context.Context) ([]TargetRecord, error)
}

// SocketInfo is what an lstat of the socket path says.
type SocketInfo struct {
	IsSocket, IsLink bool
	UID              uint32
}

// RecordTargets resolves a workspace to its code-server socket from the Bridge's record.
type RecordTargets struct {
	stateDir string
	uid      uint32
	src      RecordSource
	lstat    func(string) (SocketInfo, error)
}

// NewRecordTargets makes the resolver: stateDir is the Bridge's workspace state directory (a clean absolute path), uid the Bridge's own uid (never 0), src the record and lstat
// the file system (nil is the operating system's).
func NewRecordTargets(stateDir string, uid uint32, src RecordSource, lstat func(string) (SocketInfo, error)) *RecordTargets {
	if lstat == nil {
		lstat = osLstatSocket
	}
	return &RecordTargets{stateDir: stateDir, uid: uid, src: src, lstat: lstat}
}

// Resolve returns `<state_dir>/<id>/code.sock` for a workspace the record says runs with code-server, when that path is a socket (not a link) of the Bridge's uid. The path is built
// from the state directory and the id the RECORD holds (equal to the asked id); the asked string is never joined into a path.
func (t *RecordTargets) Resolve(ctx context.Context, id string) (string, bool) {
	if t == nil || t.src == nil || !isWorkspaceID(id) || t.uid == 0 || !filepath.IsAbs(t.stateDir) || filepath.Clean(t.stateDir) != t.stateDir || t.stateDir == "/" {
		return "", false
	}
	recs, err := t.src.Records(ctx)
	if err != nil {
		return "", false
	}
	for _, rec := range recs {
		if rec.ID != id {
			continue
		}
		if !rec.CodeServer || !rec.Running {
			return "", false
		}
		sock := filepath.Join(t.stateDir, rec.ID, "code.sock")
		i, err := t.lstat(sock)
		if err != nil || i.IsLink || !i.IsSocket || i.UID != t.uid {
			return "", false
		}
		return sock, true
	}
	return "", false
}

// BuildWorkspace is the deep link of one workspace's code-server (ADR-038 A1 CS1): `https://<code host>/w/<id>/?folder=/work`. The id must have the shape of a workspace id and be
// byte-equal to one of admittedIDs (the workspaces the record lists with code-server); it has no way to read a request.
func (c CodeLink) BuildWorkspace(admittedIDs []string, id string) (string, bool) {
	if !c.Enabled() || !isWorkspaceID(id) {
		return "", false
	}
	for _, a := range admittedIDs {
		if a == id {
			return "https://" + c.host + "/w/" + id + "/?folder=" + encodeFolder("/work"), true
		}
	}
	return "", false
}

// codeResponseAllowed is the response headers of a workspace process that the browser may see (canonical form). Everything else is dropped: Set-Cookie and Set-Cookie2, Service-Worker-Allowed,
// Clear-Site-Data, Strict-Transport-Security, Refresh, Content-Security-Policy and X-Frame-Options, Alt-Svc, Link, Access-Control-*, Content-Disposition, Report-To and the rest. A header the
// list does not name is dropped, so a header invented tomorrow is dropped too. Content-Disposition is left out on purpose (downloads are off: --disable-file-downloads).
var codeResponseAllowed = map[string]bool{
	"Content-Type": true, "Content-Length": true, "Content-Encoding": true, "Content-Range": true, "Accept-Ranges": true, "Etag": true, "Last-Modified": true, "Vary": true,
	"Content-Language": true, "Date": true,
}

// codeUpgradeAllowed is added on a 101: the handshake of the one protocol switch served.
var codeUpgradeAllowed = map[string]bool{
	"Connection": true, "Upgrade": true, "Sec-Websocket-Accept": true, "Sec-Websocket-Protocol": true, "Sec-Websocket-Extensions": true,
}

// cleanCodeResponse keeps only the allowed headers. Location stays only on a redirect or a creation and only as a relative reference or an https URL of the same code host the request was
// admitted on (never another host, a scheme-relative URL, a backslash or another scheme).
func cleanCodeResponse(h http.Header, status int, codeHost string) {
	loc := h.Get("Location")
	for k := range h {
		if codeResponseAllowed[k] || (status == http.StatusSwitchingProtocols && codeUpgradeAllowed[k]) {
			continue
		}
		delete(h, k)
	}
	if (status >= 300 && status < 400 || status == http.StatusCreated) && codeLocationOK(loc, codeHost) {
		h.Set("Location", loc)
	}
}

func codeLocationOK(loc, codeHost string) bool {
	if loc == "" || len(loc) > 2048 || strings.ContainsAny(loc, "\\\r\n\x00") || strings.HasPrefix(loc, "//") {
		return false
	}
	u, err := url.Parse(loc)
	if err != nil || u.User != nil {
		return false
	}
	if u.Scheme == "" && u.Host == "" {
		return true // a relative reference: it resolves against the code host
	}
	return u.Scheme == "https" && u.Host == codeHost && u.Opaque == ""
}

// setCodeSecurityHeaders is setSecurityHeaders plus the frame protection of the shared code origin: the editor's own frames are same-origin, nothing else may frame it.
func setCodeSecurityHeaders(h http.Header) {
	setSecurityHeaders(h)
	h.Set("Content-Security-Policy", "frame-ancestors 'self'")
}

// wantsPage says the browser asked for a document: exactly one Accept header that names text/html.
func wantsPage(r *http.Request) bool {
	v := headerValues(r.Header, "Accept")
	return len(v) == 1 && strings.Contains(v[0], "text/html")
}

// editorUnsetPage is the whole answer of an editor that cannot open (D212): one sentence, nothing of the upstream's error, no script and no style (the code surface's policy allows none).
// It is English until the console's catalogue (LANG-1) is on main.
const editorUnsetPage = "<!doctype html>\n<html lang=\"en\"><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width, initial-scale=1\"><title>The editor is not set up for this workspace</title></head><body><p>The editor is not set up for this workspace.</p></body></html>\n"
