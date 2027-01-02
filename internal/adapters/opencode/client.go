// Package opencode connects only to an already running loopback server.
package opencode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/repository"
)

type Session struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Directory   string `json:"directory"`
	ProjectID   string `json:"projectID"`
	ParentID    string `json:"parentID,omitempty"`
	WorkspaceID string `json:"workspaceID,omitempty"`
	// Time and Metadata are kept raw: a native shape this client does not expect must
	// never fail a session read (and with it every discovery). The accessors below read
	// them tolerantly and report "unknown" rather than guess.
	Time     json.RawMessage `json:"time,omitempty"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
}

// UpdatedAt is the native time.updated (epoch milliseconds). ok is false when the
// session carries no usable value; the catalog then neither guesses one nor lets the
// session satisfy an updated_since filter.
func (s Session) UpdatedAt() (t time.Time, ok bool) {
	var v struct {
		Updated *float64 `json:"updated"`
	}
	if len(s.Time) == 0 || json.Unmarshal(s.Time, &v) != nil || v.Updated == nil || *v.Updated <= 0 || *v.Updated > 1e15 {
		return time.Time{}, false
	}
	return time.UnixMilli(int64(*v.Updated)).UTC(), true
}

// CreatedByBridge reports the best-effort provenance label metadata.hb_origin ==
// "bridge" (ADR-022 section 3.3). It is a label only: any client with direct
// OpenCode access can write or strip it, so it is never an authority.
func (s Session) CreatedByBridge() bool {
	var v struct {
		Origin string `json:"hb_origin"`
	}
	return len(s.Metadata) > 0 && json.Unmarshal(s.Metadata, &v) == nil && v.Origin == "bridge"
}

type MessageInfo struct {
	ID        string          `json:"id"`
	Role      string          `json:"role"`
	SessionID string          `json:"sessionID"`
	ParentID  string          `json:"parentID,omitempty"`
	Finish    string          `json:"finish,omitempty"`
	Error     json.RawMessage `json:"error,omitempty"`
	Time      struct {
		Created   int64 `json:"created"`
		Completed int64 `json:"completed,omitempty"`
	} `json:"time"`
	Path struct {
		Cwd  string `json:"cwd"`
		Root string `json:"root"`
	} `json:"path,omitempty"`
	// Summary is the raw info.summary of a user message (title, body, diffs). It is
	// kept raw so that an unexpected shape can never fail a history read; DiffState
	// reads the presence rule from it.
	Summary json.RawMessage `json:"summary,omitempty"`
}

// Usage is the declared token and cost usage of one assistant message. nil fields were not declared (or were not a finite
// number inside the bounds below); they are never zero-filled.
type Usage struct {
	Input, Output, Reasoning, CacheRead, CacheWrite *int64
	Cost                                            *float64
}

// maxUsageCount and maxUsageCost bound a declared number: anything above, below zero, or not finite is read as not declared.
const (
	maxUsageCount = 1_000_000_000_000
	maxUsageCost  = 1_000_000.0
)

func usageCount(raw json.RawMessage) *int64 {
	var f float64
	if len(raw) == 0 || json.Unmarshal(raw, &f) != nil || f != f || f < 0 || f > maxUsageCount {
		return nil
	}
	n := int64(f)
	return &n
}

// UsageOf reads info.cost and info.tokens{input, output, reasoning, cache{read, write}} of an ASSISTANT message. A user message,
// or a message that declares none of them, returns ok=false.
func usageFromRaw(role string, rawCost, rawTokens json.RawMessage) (u Usage, ok bool) {
	if role != "assistant" {
		return Usage{}, false
	}
	var c float64
	if len(rawCost) > 0 && json.Unmarshal(rawCost, &c) == nil && c == c && c >= 0 && c <= maxUsageCost {
		u.Cost = &c
	}
	var t struct {
		Input     json.RawMessage `json:"input"`
		Output    json.RawMessage `json:"output"`
		Reasoning json.RawMessage `json:"reasoning"`
		Cache     struct {
			Read  json.RawMessage `json:"read"`
			Write json.RawMessage `json:"write"`
		} `json:"cache"`
	}
	if len(rawTokens) > 0 && json.Unmarshal(rawTokens, &t) == nil {
		u.Input, u.Output, u.Reasoning = usageCount(t.Input), usageCount(t.Output), usageCount(t.Reasoning)
		u.CacheRead, u.CacheWrite = usageCount(t.Cache.Read), usageCount(t.Cache.Write)
	}
	ok = u.Cost != nil || u.Input != nil || u.Output != nil || u.Reasoning != nil || u.CacheRead != nil || u.CacheWrite != nil
	return u, ok
}

type Message struct {
	Info  MessageInfo       `json:"info"`
	Parts []json.RawMessage `json:"parts"`
	// usage is the declared info.cost and info.tokens of an assistant message (ADR-023 A2 S5), filled by UnmarshalJSON. It is unexported on
	// purpose: it never reaches a tool schema, a tool output or a golden of the MCP contract.
	usage    Usage
	hasUsage bool
	// model is the flat info.modelID of an assistant message (OPENCODE-LIVE, #3089), filled by UnmarshalJSON and unexported for the same reason as usage: a field of MessageInfo would
	// change the published schema of a tool.
	model string
}

// Model returns the model id an assistant message declares ("" for any other message, or one that declares none or a value that is not a string). It is untrusted text: the live view
// shows it only through steps.OpenCodeModel's rule.
func (m Message) Model() string { return m.model }

// Usage returns the declared usage of an assistant message; ok is false for a user message or one that declares none.
func (m Message) Usage() (Usage, bool) { return m.usage, m.hasUsage }

// UnmarshalJSON decodes the message as before and, from the same bytes, the usage fields read leniently: a cost or tokens value of an unexpected
// shape leaves the usage undeclared and never fails the history read.
func (m *Message) UnmarshalJSON(b []byte) error {
	type plain Message
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	var x struct {
		Info struct {
			Cost   json.RawMessage `json:"cost"`
			Tokens json.RawMessage `json:"tokens"`
			Model  json.RawMessage `json:"modelID"`
		} `json:"info"`
	}
	*m = Message(p)
	if json.Unmarshal(b, &x) == nil {
		m.usage, m.hasUsage = usageFromRaw(m.Info.Role, x.Info.Cost, x.Info.Tokens)
		if m.Info.Role == "assistant" && len(x.Info.Model) > 0 && len(x.Info.Model) <= 512 {
			_ = json.Unmarshal(x.Info.Model, &m.model) // a value of another type leaves it empty
		}
	}
	return nil
}

// UnfinishedAssistant reports whether any assistant message in msgs has no
// completion time. send_prompt admission refuses such a session (SESSION_BUSY)
// and discovery reports it unknown (F-5); both use this one predicate so they
// cannot diverge.
func UnfinishedAssistant(msgs []Message) bool {
	for _, msg := range msgs {
		if msg.Info.Role == "assistant" && msg.Info.Time.Completed <= 0 {
			return true
		}
	}
	return false
}

type Status struct {
	Type string `json:"type"`
	// Attempt and Next accompany type "retry" (attempt count; next attempt as
	// epoch milliseconds). They are kept raw so an unexpected value never fails
	// the whole status read; execution parses them leniently (ADR-017).
	Attempt json.RawMessage `json:"attempt,omitempty"`
	Next    json.RawMessage `json:"next,omitempty"`
	// Message is the retry free-text message and Action the structured retry
	// action ({reason,provider,title,message,label,link?}); both are kept raw so
	// an unexpected shape can never fail the status read. Execution maps them to
	// the closed ADR-017 A2 cause set and never exports the text.
	Message json.RawMessage `json:"message,omitempty"`
	Action  json.RawMessage `json:"action,omitempty"`
}
type Permission struct {
	// ID is the native request id (ASK-STUCK #3217: a stop refuses the run's pending questions by it); empty when the server did not give one.
	ID        string `json:"id,omitempty"`
	SessionID string `json:"sessionID"`
}
type HTTPError struct{ Status int }

func (e *HTTPError) Error() string { return fmt.Sprintf("opencode HTTP %d", e.Status) }

// Error classes of a native read (ADR-017 A2.4 item 1). The execution layer
// classifies these sentinels; the messages stay the stable ones callers saw
// before. HTTP failures are *HTTPError; the rest are transport/read/decode
// failures that must be told apart so only a transport/read failure counts as
// a native-unavailable probe.
var (
	ErrTransport        = errors.New("opencode transport unavailable or request canceled")
	ErrResponseRead     = errors.New("opencode response read failed")
	ErrResponseTooLarge = errors.New("opencode response exceeds 8 MiB")
	// ErrMessageTooLarge is what a read of ONE message answers when that message is over the bounds (OC-BIG-2, #3247); it is an ErrResponseTooLarge too (errors.Is), so every caller that knew the
	// generic one still does. A page of many messages that is over the bound is the generic error alone: a smaller page reads it.
	ErrMessageTooLarge error = messageTooLarge{}
	ErrInvalidResponse       = errors.New("invalid opencode JSON response")
)

var identifier = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func ValidID(id, prefix string) bool {
	return len(id) > len(prefix) && len(id) <= 256 && strings.HasPrefix(id, prefix) && identifier.MatchString(id)
}

type Client struct {
	base                          *url.URL
	http                          *http.Client
	username, password, directory string
}

func New(base, username, password string) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil {
		return nil, errors.New("invalid OpenCode URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("invalid OpenCode URL scheme")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" && u.Path != "/" {
		return nil, errors.New("unexpected URL components")
	}
	if u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost" && u.Hostname() != "::1" {
		return nil, errors.New("OpenCode must use loopback")
	}
	if username == "" {
		username = "opencode"
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &Client{base: u, http: &http.Client{Timeout: 10 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, username: username, password: password}, nil
}

// NewUnix is the client of a workspace's OpenCode (ADR-038 A19, OC-C2): the endpoint the provider gives is a Unix socket (the forwarder of the exec relay) and a password, never a URL. The requests go
// over the socket, with the same Basic credential, the same bounds and the same loopback Host as every other client; the socket path must be absolute and clean.
func NewUnix(socket, username, password string) (*Client, error) {
	if !filepath.IsAbs(socket) || filepath.Clean(socket) != socket || strings.ContainsAny(socket, "\x00\n\r") {
		return nil, errors.New("invalid OpenCode socket path")
	}
	c, err := New("http://127.0.0.1:4096", username, password)
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
	}
	c.http = &http.Client{Timeout: c.http.Timeout, Transport: transport, CheckRedirect: c.http.CheckRedirect}
	return c, nil
}

// Directory is the immutable routing scope captured by the execution manager.
func (c *Client) Directory() string { return c.directory }

// WithDirectory routes every request to the native session's original workspace.
func (c *Client) WithDirectory(directory string) *Client { v := *c; v.directory = directory; return &v }
func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	return c.doHeaders(ctx, method, path, body, out, nil)
}
func (c *Client) doHeaders(ctx context.Context, method, path string, body, out any, headers *http.Header) error {
	return c.doConsume(ctx, method, path, body, headers, func(res io.Reader) error {
		if out == nil {
			return nil
		}
		data, err := io.ReadAll(io.LimitReader(res, (8<<20)+1))
		if err != nil {
			return ErrResponseRead
		}
		if len(data) > 8<<20 {
			return ErrResponseTooLarge
		}
		if err = json.Unmarshal(data, out); err != nil {
			return ErrInvalidResponse
		}
		return nil
	})
}

// doConsume sends the request and hands the body of a 2xx answer to consume (which decides how much of it is read).
func (c *Client) doConsume(ctx context.Context, method, path string, body any, headers *http.Header, consume func(io.Reader) error) error {
	u := *c.base
	parts := strings.SplitN(path, "?", 2)
	u.Path = parts[0]
	if len(parts) == 2 {
		u.RawQuery = parts[1]
	}
	if c.directory != "" {
		q := u.Query()
		q.Set("directory", c.directory)
		u.RawQuery = q.Encode()
	}
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), r)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.password != "" {
		req.SetBasicAuth(c.username, c.password)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return ErrTransport
	}
	defer res.Body.Close()
	if headers != nil {
		*headers = res.Header.Clone()
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return &HTTPError{Status: res.StatusCode}
	}
	return consume(res.Body)
}
func (c *Client) List(ctx context.Context) ([]Session, error) { return c.ListLimit(ctx, 0) }

// ListLimit is List with an optional server-side limit on the plain GET /session (the server's own current
// project). A limit of 0 keeps the server default (100 on OpenCode 1.19.4); the R4-DISC 404 fallback asks for
// maxDiscovered+1 so a long fallback list is not silently cut at 100.
func (c *Client) ListLimit(ctx context.Context, limit int) ([]Session, error) {
	path := "/session"
	if limit > 0 {
		path += "?limit=" + strconv.Itoa(limit)
	}
	var s []Session
	e := c.do(ctx, "GET", path, nil, &s)
	return s, e
}

// Project is one OpenCode project as GET /project (OpenCode 1.19.4) returns it. Worktree is the project's main checkout;
// the extra sandboxes are not part of admission (the session's own Directory is revalidated per call).
type Project struct {
	ID       string `json:"id"`
	Worktree string `json:"worktree"`
}

// Projects lists every project the server knows (GET /project), independent of the server's current working directory.
// An older server without this endpoint answers 404; the caller may fall back to List (its current project only).
func (c *Client) Projects(ctx context.Context) ([]Project, error) {
	var p []Project
	e := c.do(ctx, "GET", "/project", nil, &p)
	return p, e
}

// ListScoped lists the sessions of the project selected by this client's directory (GET /session with scope=project,
// OpenCode 1.19.4). The server's plain GET /session is project-scoped to its own cwd; scope=project resolves the project
// from the request directory and returns all its sessions. limit > 0 bounds the page; the caller checks the bound.
func (c *Client) ListScoped(ctx context.Context, limit int) ([]Session, error) {
	q := url.Values{}
	q.Set("scope", "project")
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var s []Session
	e := c.do(ctx, "GET", "/session?"+q.Encode(), nil, &s)
	return s, e
}
func (c *Client) Get(ctx context.Context, id string) (Session, error) {
	var s Session
	if !ValidID(id, "ses") {
		return s, errors.New("invalid native session ID")
	}
	e := c.do(ctx, "GET", "/session/"+id, nil, &s)
	return s, e
}
func (c *Client) History(ctx context.Context, id string) ([]Message, error) {
	if !ValidID(id, "ses") {
		return nil, errors.New("invalid native session ID")
	}
	var m []Message
	e := c.doConsume(ctx, "GET", "/session/"+id+"/message", nil, nil, func(r io.Reader) (err error) { m, err = decodeMessages(r); return })
	return m, e
}
func (c *Client) Status(ctx context.Context) (map[string]Status, error) {
	var s map[string]Status
	e := c.do(ctx, "GET", "/session/status", nil, &s)
	return s, e
}
func (c *Client) Permissions(ctx context.Context) ([]Permission, error) {
	var p []Permission
	e := c.do(ctx, "GET", "/permission", nil, &p)
	return p, e
}
func (c *Client) Prompt(ctx context.Context, id, prompt, messageID string) error {
	return c.PromptRequest(ctx, PromptRequest{Session: id, Prompt: prompt, MessageID: messageID})
}

// PromptRequest is the per-prompt selection body of ADR-030 S2.
type PromptRequest struct {
	Session   string
	Prompt    string
	MessageID string
	Model     string
	Agent     string
}

// PromptRequest sends the additive model/agent pair on the existing prompt_async body (ADR-030 S2).
// The native body is unchanged when both are empty.
func (c *Client) PromptRequest(ctx context.Context, req PromptRequest) error {
	if !ValidID(req.Session, "ses") || !ValidID(req.MessageID, "msg") {
		return errors.New("invalid native ID")
	}
	body := map[string]any{"messageID": req.MessageID, "parts": []any{map[string]string{"type": "text", "text": req.Prompt}}}
	if req.Model != "" {
		i := strings.IndexByte(req.Model, '/')
		if i <= 0 || i == len(req.Model)-1 {
			return errors.New("invalid model selection")
		}
		body["model"] = map[string]string{"providerID": req.Model[:i], "modelID": req.Model[i+1:]}
	}
	if req.Agent != "" {
		body["agent"] = req.Agent
	}
	return c.do(ctx, "POST", "/session/"+req.Session+"/prompt_async", body, nil)
}
func (c *Client) Abort(ctx context.Context, id string) error {
	if !ValidID(id, "ses") {
		return errors.New("invalid native session ID")
	}
	var acknowledged bool
	if e := c.do(ctx, "POST", "/session/"+id+"/abort", nil, &acknowledged); e != nil {
		return e
	}
	if !acknowledged {
		return errors.New("abort rejected")
	}
	return nil
}

// ReplyPermission sends the one native permission reply of the permission relay (ADR-024 4.2 step
// 8): POST /permission/:requestID/reply with {"reply":"reject"}, routed to the session's directory,
// and nothing else: no message (a reject with feedback lets the native loop continue), no session
// route (the deprecated one has no binding). Only "reject" is accepted: no code path of the Bridge
// sends once or always (allow_once is slice S4, not started; D15 Q1). A 4xx/5xx is an *HTTPError for
// the caller to classify.
func (c *Client) ReplyPermission(ctx context.Context, session, directory, requestID, reply string) error {
	if reply != "reject" {
		return errors.New("only reject may be sent")
	}
	if !ValidID(session, "ses") || !ValidID(requestID, "per") || !filepath.IsAbs(directory) {
		return errors.New("invalid native permission reply target")
	}
	return c.WithDirectory(directory).do(ctx, "POST", "/permission/"+requestID+"/reply", map[string]string{"reply": reply}, nil)
}

// InstanceID identifies the configured endpoint, not a verified process lifetime.
func (c *Client) InstanceID() string { return repository.Identity("harness", c.base.String()) }

type Agent struct {
	Name   string `json:"name"`
	Mode   string `json:"mode"`
	Hidden bool   `json:"hidden,omitempty"`
}

func (c *Client) Agents(ctx context.Context) ([]Agent, error) {
	var a []Agent
	e := c.do(ctx, "GET", "/agent", nil, &a)
	return a, e
}
func (c *Client) Documented(ctx context.Context) (map[string]map[string]json.RawMessage, error) {
	var d struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	e := c.do(ctx, "GET", "/doc", nil, &d)
	return d.Paths, e
}

var cursorPattern = regexp.MustCompile(`^[A-Za-z0-9_=-]+$`)

func ValidCursor(v string) bool { return len(v) <= 2048 && (v == "" || cursorPattern.MatchString(v)) }
func (c *Client) HistoryPage(ctx context.Context, id string, limit int, before string) ([]Message, string, error) {
	if !ValidID(id, "ses") || limit < 1 || limit > 200 || !ValidCursor(before) {
		return nil, "", errors.New("invalid history page")
	}
	q := url.Values{}
	q.Set("limit", strconv.Itoa(limit))
	if before != "" {
		q.Set("before", before)
	}
	var m []Message
	var headers http.Header
	e := c.doConsume(ctx, "GET", "/session/"+id+"/message?"+q.Encode(), nil, &headers, func(r io.Reader) (err error) { m, err = decodeMessages(r); return })
	if limit == 1 && errors.Is(e, ErrResponseTooLarge) { // OC-BIG-2: a read of ONE message that is over the bound says so; a page of many does not
		e = ErrMessageTooLarge
	}
	if len(m) > limit {
		return nil, "", errors.New("upstream ignored history bound")
	}
	next := headers.Get("X-Next-Cursor")
	if !ValidCursor(next) {
		return nil, "", errors.New("invalid upstream cursor")
	}
	return m, next, e
}

// Message reads one native message by ID (GET /session/<id>/message/<messageID>), with its parts. It is a read; the IDs are
// validated before any request. ErrResponseTooLarge applies as for every read.
func (c *Client) Message(ctx context.Context, id, messageID string) (Message, error) {
	var m Message
	if !ValidID(id, "ses") || !ValidID(messageID, "msg") {
		return m, errors.New("invalid native session or message ID")
	}
	e := c.doConsume(ctx, "GET", "/session/"+id+"/message/"+messageID, nil, nil, func(r io.Reader) (err error) { m, err = decodeMessage(r); return })
	if errors.Is(e, ErrResponseTooLarge) {
		e = ErrMessageTooLarge
	}
	return m, e
}

// DeleteSession is the one native write of ADR-036 S1: DELETE /session/:id on the pinned 1.19.x route (O1, O2), routed to the
// client's directory (WithDirectory: the admitted session's canonical directory, never caller text). The body must be a bare JSON
// boolean; anything else, including the newer route's empty 204 (O9), is ErrInvalidResponse and never guessed. A 4xx/5xx is an
// *HTTPError. It is never retried here or by any caller (guard 12).
func (c *Client) DeleteSession(ctx context.Context, id string) (bool, error) {
	if !ValidID(id, "ses") {
		return false, errors.New("invalid native session ID")
	}
	if !filepath.IsAbs(c.directory) {
		return false, errors.New("a session delete needs the session's directory")
	}
	var raw json.RawMessage
	if err := c.do(ctx, "DELETE", "/session/"+id, nil, &raw); err != nil {
		if errors.Is(err, ErrInvalidResponse) {
			return false, ErrInvalidResponse
		}
		return false, err
	}
	switch strings.TrimSpace(string(raw)) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, ErrInvalidResponse
}

// Children is GET /session/:id/children (O11): the direct children by parent_id, the relation the native remove walks, with no
// limit and no directory filter. directory is routing only.
func (c *Client) Children(ctx context.Context, id string) ([]Session, error) {
	if !ValidID(id, "ses") {
		return nil, errors.New("invalid native session ID")
	}
	var out []Session
	if err := c.do(ctx, "GET", "/session/"+id+"/children", nil, &out); err != nil {
		return nil, err
	}
	if out == nil {
		return nil, ErrInvalidResponse
	}
	return out, nil
}

type messageTooLarge struct{}

func (messageTooLarge) Error() string        { return "opencode message exceeds the 8 MiB bound of one read" }
func (messageTooLarge) Is(target error) bool { return target == ErrResponseTooLarge }
