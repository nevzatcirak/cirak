package publish

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// PUB-2 (ADR-022 A3 section 5, task #2168): the pull request of a published branch. Only two kinds of call ever go to GitHub, both Bridge-built, to the one host fixed below, for the project's own
// owner/repo from the registry: `GET /repos/{o}/{r}/pulls?state=open&per_page=100` (with `head=` to find the branch's own, without it to count) and `POST /repos/{o}/{r}/pulls`. No merge, label,
// assignee, reviewer or auto-merge call exists in this file. GitHub's answers are untrusted: only a number, a state and a head are read from them, every other byte is dropped, and nothing of GitHub's
// text is ever logged or passed on.

// apiBase is the only address the publisher talks to over HTTP. It is a constant: no configuration, request or answer can change it.
const apiBase = "https://api.github.com"

// The bounds of one call.
const (
	ghCallTimeout  = 20 * time.Second // a whole call: connection, TLS, headers and body
	ghListMax      = 8 << 20          // a page of at most 100 pull requests (each a few tens of KiB in GitHub's documented shape)
	ghAnswerMax    = 1 << 20          // the answer to a POST
	ghPerPage      = 100              // the most GitHub gives in one page; more open pull requests than one page fail closed (publish_pr_limit)
	helperTimeout  = 10 * time.Second // the credential helper's whole run
	helperOutMax   = 4 << 10
	tokenMaxBytes  = 300 // the bound PUB-3's form saves (a fine-grained token; review #2179 P3-3)
	prTitleMaxRune = 200
	prBodyMaxBytes = 8 << 10
)

// GitHub is the client of the two calls. Its zero value is not usable: use NewGitHub.
type GitHub struct {
	hc      *http.Client
	timeout time.Duration
}

// NewGitHub is the production client: the system's trusted roots (TLS always verified, at least TLS 1.2), no proxy taken from the environment, no redirect followed, every call bounded in time.
func NewGitHub() *GitHub {
	tr := &http.Transport{
		Proxy:                  nil,
		DialContext:            (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  15 * time.Second,
		MaxResponseHeaderBytes: 64 << 10,
		ForceAttemptHTTP2:      true,
		MaxIdleConns:           2,
		IdleConnTimeout:        30 * time.Second,
	}
	return newGitHub(tr, ghCallTimeout)
}

// newGitHub builds the client over a transport (a test sends the connection to its fake and trusts the fake's CA; the URL, and so the host and the TLS name checked, stay apiBase's).
func newGitHub(rt http.RoundTripper, timeout time.Duration) *GitHub {
	return &GitHub{hc: &http.Client{Transport: rt, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, timeout: timeout}
}

// NewGitHubOver is the client over a given transport: the URL stays the constant https://api.github.com, only the way to it changes. A test's (the walk of WALK-25 routes the two calls to a fake
// GitHub in process); production uses NewGitHub.
func NewGitHubOver(rt http.RoundTripper) *GitHub { return newGitHub(rt, ghCallTimeout) }

// PullRequest is what a publication asks for (A3 section 5): the title and body are Chat's, checked before anything moves; draft is true unless Chat says otherwise.
type PullRequest struct {
	Title string
	Body  string
	Draft bool
}

// PRResult is the pull request of a publication: opened now, or found open already (Existing). When the branch was pushed and GitHub did not open the pull request, Word is its closed word and
// Number and URL are empty: a push is never rolled back.
type PRResult struct {
	Number   int
	URL      string
	Draft    bool
	Existing bool
	Word     string
}

// PRFailedSentence is what the answer says when the branch is pushed and the pull request is not: both, in one sentence.
func PRFailedSentence(word string) string {
	return "the branch is pushed; GitHub did not open the pull request: " + word + ": " + sentences[word]
}

// prURL is built by the Bridge from the number, never copied from an answer.
func prURL(rem projects.Remote, n int) string {
	return "https://github.com/" + rem.Org + "/" + rem.Repo + "/pull/" + strconv.Itoa(n)
}

// footer is the fixed last paragraph of every body.
func footer(ws, agent string) string {
	return "\n\n---\nOpened by Cirak from workspace `" + ws + "`, agent `" + agent + "`; the merge is the maintainer's."
}

// checkPRText is the check of the title and body (A3 section 5, PUB-DQ-6): a title of 1 to 200 printable characters on one line, a body of at most 8 KiB of valid UTF-8 with no control character but
// a line break, and in neither an `@` followed by a name character (a mention is refused, never rewritten).
func checkPRText(pr *PullRequest) *Error {
	t, b := pr.Title, pr.Body
	if t == "" || !utf8.ValidString(t) || utf8.RuneCountInString(t) > prTitleMaxRune || len(b) > prBodyMaxBytes || !utf8.ValidString(b) {
		return fail(WordPRText)
	}
	for _, c := range t {
		if !unicode.IsPrint(c) {
			return fail(WordPRText)
		}
	}
	for _, c := range b {
		if c != '\n' && c != '\t' && c != '\r' && (unicode.IsControl(c) || c == '\u2028' || c == '\u2029') {
			return fail(WordPRText)
		}
		// FIX-2172 (P3-1 of reviews #2178 and #2179): no hidden text a reader is not shown: format characters (bidi overrides and isolates, zero widths, the BOM, the soft hyphen, the tag
		// characters) and private-use characters; the emoji joiner U+200D only joins what is visible
		if (unicode.Is(unicode.Cf, c) && c != '\u200D') || unicode.Is(unicode.Co, c) {
			return fail(WordPRText)
		}
	}
	if mentions(t) || mentions(b) || references(t) || references(b) {
		return fail(WordPRMention)
	}
	return nil
}

// references is a character reference: `&#` (decimal or hexadecimal) or `&name;`. GitHub finds a mention in the RENDERED text, so `&#64;octocat` or `&commat;octocat` would be one (FIX-2172, P2-1
// of review #2178); every reference is refused, whatever it renders, because which one renders `@` is GitHub's table and not the Bridge's. A bare `&` is text.
func references(s string) bool {
	for i := 0; i+1 < len(s); i++ {
		if s[i] != '&' {
			continue
		}
		if s[i+1] == '#' {
			return true
		}
		j := i + 1
		for j < len(s) && j-i <= 32 && (s[j] >= 'a' && s[j] <= 'z' || s[j] >= 'A' && s[j] <= 'Z' || j > i+1 && s[j] >= '0' && s[j] <= '9') {
			j++
		}
		if j > i+1 && j < len(s) && s[j] == ';' {
			return true
		}
	}
	return false
}

// mentions is an `@` followed by a name character (a letter, a digit, `-` or `_`): what GitHub could read as a person or a team.
func mentions(s string) bool {
	for i := 0; i+1 < len(s); i++ {
		if s[i] != '@' {
			continue
		}
		c := s[i+1]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			return true
		}
	}
	return false
}

// readToken asks the operator's publish credential helper for the one repository's token, by git's credential-helper protocol (`<helper> get`, the request on standard input), exactly as git asks it
// for the push: Cirak still never opens the credential file itself. The helper is started directly (no shell), with the closed environment of the publication's gits, bounded in time and output.
// The token is returned as bytes the caller zeroes when its calls are done; it is checked to be one header-safe value (printable ASCII, no space, at most 255 bytes).
func readToken(ctx context.Context, cfg Config, rem projects.Remote, env []string, dir string) ([]byte, *Error) {
	ctx, cancel := context.WithTimeout(ctx, helperTimeout)
	defer cancel()
	name, args := cfg.helperRun()
	if name == "" { // no key for this project (its own is chosen and not usable): nothing is asked, nothing falls back
		return nil, fail(WordNoCredential)
	}
	cmd := exec.Command(name, args...)
	cmd.Env = append(make([]string, 0, len(env)), env...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader("protocol=https\nhost=github.com\npath=" + rem.Org + "/" + rem.Repo + ".git\n\n")
	out := &capWriter{}
	cmd.Stdout, cmd.Stderr = out, io.Discard
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	defer func() { // what the helper wrote is wiped, whatever happened
		b := out.b.Bytes()
		for i := range b {
			b[i] = 0
		}
	}()
	if err := cmd.Start(); err != nil {
		return nil, fail(WordNoCredential)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil || out.over || out.b.Len() > helperOutMax {
			return nil, fail(WordNoCredential)
		}
	case <-ctx.Done():
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done
		return nil, fail(WordNoCredential)
	}
	var tok []byte
	for _, line := range bytes.Split(out.b.Bytes(), []byte("\n")) {
		v, ok := bytes.CutPrefix(line, []byte("password="))
		if !ok {
			continue
		}
		if tok != nil { // one value, never a choice
			return nil, fail(WordNoCredential)
		}
		tok = append(make([]byte, 0, len(v)), v...)
	}
	if len(tok) == 0 || len(tok) > tokenMaxBytes {
		return nil, fail(WordNoCredential)
	}
	for _, c := range tok {
		if c < 0x21 || c > 0x7e {
			wipe(tok)
			return nil, fail(WordNoCredential)
		}
	}
	return tok, nil
}

func wipe(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// ghPull is all the Bridge reads of a pull request in an answer.
type ghPull struct {
	Number int    `json:"number"`
	State  string `json:"state"`
	Head   struct {
		Ref  string `json:"ref"`
		Repo *struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
}

// call is one request to apiBase with the token as a bearer header, and the bounded body of its answer. The word is the closed word of a failure: a transport error is publish_unreachable, a call
// that took too long publish_timeout, a redirect or an answer over max publish_pr_bad_answer; the status is the caller's to read.
func (g *GitHub) call(ctx context.Context, tok []byte, method, path string, query url.Values, body []byte, max int64) (int, http.Header, []byte, string) {
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	u := apiBase + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return 0, nil, nil, WordPRBadAnswer
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "cirak-bridge")
	req.Header.Set("Authorization", "Bearer "+string(tok))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := g.hc.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return 0, nil, nil, WordTimeout
		}
		return 0, nil, nil, WordUnreachable
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return resp.StatusCode, resp.Header, nil, WordPRBadAnswer // never followed
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return 0, nil, nil, WordTimeout
		}
		return 0, nil, nil, WordUnreachable
	}
	if int64(len(b)) > max {
		return resp.StatusCode, resp.Header, nil, WordPRBadAnswer
	}
	return resp.StatusCode, resp.Header, b, ""
}

// statusWord is the closed word of a status that is not the one asked for.
func statusWord(status int, h http.Header) string {
	switch {
	case status == http.StatusUnauthorized:
		return WordCredentialRefused
	case status == http.StatusTooManyRequests, status == http.StatusForbidden && (h.Get("X-RateLimit-Remaining") == "0" || h.Get("Retry-After") != ""):
		return WordPRRateLimited
	case status >= 500:
		return WordUnreachable
	case status >= 400:
		return WordPRRefused
	}
	return WordPRBadAnswer
}

// list is one page of open pull requests, with head= when head is set; more says GitHub has a further page (a Link rel="next", or a full page).
func (g *GitHub) list(ctx context.Context, tok []byte, rem projects.Remote, head string) (pulls []ghPull, more bool, word string) {
	q := url.Values{"state": {"open"}, "per_page": {strconv.Itoa(ghPerPage)}}
	if head != "" {
		q.Set("head", rem.Org+":"+head)
	}
	st, h, b, w := g.call(ctx, tok, http.MethodGet, "/repos/"+rem.Org+"/"+rem.Repo+"/pulls", q, nil, ghListMax)
	if w != "" {
		return nil, false, w
	}
	if st != http.StatusOK {
		return nil, false, statusWord(st, h)
	}
	if json.Unmarshal(b, &pulls) != nil {
		return nil, false, WordPRBadAnswer
	}
	for _, p := range pulls {
		if p.Number <= 0 {
			return nil, false, WordPRBadAnswer
		}
	}
	return pulls, len(pulls) >= ghPerPage || strings.Contains(h.Get("Link"), `rel="next"`), ""
}

// ownHead says that a pull request is open, of the branch, from the project's own repository (a fork's branch of the same name is not the Bridge's).
func ownHead(p ghPull, rem projects.Remote, branch string) bool {
	return p.State == "open" && p.Head.Ref == branch && p.Head.Repo != nil && strings.EqualFold(p.Head.Repo.FullName, rem.Org+"/"+rem.Repo)
}

// find is the open pull request of the branch, 0 when there is none.
func (g *GitHub) find(ctx context.Context, tok []byte, rem projects.Remote, branch string) (int, string) {
	pulls, _, w := g.list(ctx, tok, rem, branch)
	if w != "" {
		return 0, w
	}
	n := 0
	for _, p := range pulls {
		if ownHead(p, rem, branch) && (n == 0 || p.Number < n) {
			n = p.Number
		}
	}
	return n, ""
}

// countOpen counts the open pull requests whose head is a branch the record lists (D168: by the record, not by a prefix) of the project's own repository that the record lists (A3 section 5, FIX-2130 P3-3). complete is false when GitHub has
// more open pull requests than one page: they are not counted, and the caller fails closed.
func (g *GitHub) countOpen(ctx context.Context, tok []byte, rem projects.Remote, listed map[string]bool) (n int, complete bool, word string) {
	pulls, more, w := g.list(ctx, tok, rem, "")
	if w != "" {
		return 0, false, w
	}
	if more {
		return 0, false, ""
	}
	for _, p := range pulls {
		if ValidBranch(p.Head.Ref) && listed[p.Head.Ref] && ownHead(p, rem, p.Head.Ref) {
			n++
		}
	}
	return n, true, ""
}

// ghRepoMax bounds the answer of the repository call (GitHub's own is some ten KiB; only one flag of it is read).
const ghRepoMax = 256 << 10

// visibility reads GET /repos/<org>/<repo> with the publish token and takes ONE flag of the answer: "private": true is private, false is public. Anything else (a status, a shape, an error, a redirect)
// is unknown, which the gate treats as public. Nothing else of the answer is read, kept or passed on.
func (g *GitHub) visibility(ctx context.Context, tok []byte, rem projects.Remote) Visibility {
	st, _, b, w := g.call(ctx, tok, http.MethodGet, "/repos/"+rem.Org+"/"+rem.Repo, nil, nil, ghRepoMax)
	if w != "" || st != http.StatusOK {
		return VisibilityUnknown
	}
	var v struct {
		Private *bool `json:"private"`
	}
	if json.Unmarshal(b, &v) != nil || v.Private == nil {
		return VisibilityUnknown
	}
	if *v.Private {
		return VisibilityPrivate
	}
	return VisibilityPublic
}

// probe is the status (and headers) of the same repository call, for the one question "is it the token?" after a git call failed (Publisher.explain). The body is never read further than its bound and never used.
func (g *GitHub) probe(ctx context.Context, tok []byte, rem projects.Remote) (int, http.Header, string) {
	st, h, _, w := g.call(ctx, tok, http.MethodGet, "/repos/"+rem.Org+"/"+rem.Repo, nil, nil, ghRepoMax)
	return st, h, w
}

// create opens the pull request. 0 with no word means GitHub refused because one exists for the head (422): the caller looks it up.
func (g *GitHub) create(ctx context.Context, tok []byte, rem projects.Remote, head, base, title, body string, draft bool) (int, string) {
	payload, err := json.Marshal(map[string]any{"title": title, "head": head, "base": base, "body": body, "draft": draft})
	if err != nil {
		return 0, WordPRBadAnswer
	}
	st, h, b, w := g.call(ctx, tok, http.MethodPost, "/repos/"+rem.Org+"/"+rem.Repo+"/pulls", nil, payload, ghAnswerMax)
	switch {
	case w != "":
		return 0, w
	case st == http.StatusUnprocessableEntity:
		return 0, "" // GitHub's text is not read: the lookup tells whether it exists
	case st != http.StatusCreated:
		return 0, statusWord(st, h)
	}
	var p ghPull
	if json.Unmarshal(b, &p) != nil || p.Number <= 0 || p.Head.Ref != head {
		return 0, WordPRBadAnswer
	}
	return p.Number, ""
}
