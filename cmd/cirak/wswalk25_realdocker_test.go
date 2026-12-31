//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nevzatcirak/cirak/internal/claudewire"
	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/publish"
	"github.com/nevzatcirak/cirak/internal/security"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

// WALK-25 (task #2184): publishing from end to end in one real-Docker case, in the manner of WALK-24. The "GitHub" is a local bare repository (the push reaches it through a rewritten URL, as the
// publisher's own tests do) and a fake GitHub in process (the two pull request calls reach it through the client's transport; the URL stays https://api.github.com). Everything else is the code
// main runs: the console's handler and its store, the switches, the credential helper, the publisher, the helper container that makes the bundle (real Docker), the tool publish_branch over MCP.
//
// The world: a project whose first workspace has the old shape (layout 1, running) and whose second has the new one (layout 2, two agents, stopped). Then:
//
//	0. the start check with no token file yet (the form can only replace a file that is there), the operator makes the empty file;
//	1. the console: the token form, the operator's switch (both statements, as a harness shares the user), the project's switch (the public yes);
//	2. publish_branch of an agent of the layout 2 workspace: nothing new, then a commit: the branch is pushed, a draft pull request is opened;
//	3. the other agent of that workspace, and main of the layout 1 workspace;
//	4. a second commit and a second publication: the same branch moves on and the same pull request is found, none is made twice;
//	5. a change of .github/ and a CODEOWNERS file are refused and nothing moves;
//	6. a running workspace: paused for the bundle's read, the commit published, the answer says for how long, the workspace is running afterwards (FREEZE, task #2749);
//	7. a restart of the Bridge in between: the switches, the token and the idempotency record survive;
//	8. the removal afterwards, and "Forget this branch".
//
// Every step reports its own failures (t.Errorf) so that one run names every place where the parts do not fit; a place where they do not fit is logged as WALK-25 GAP with the sentence a person
// gets. It runs only in GitHub Actions (REAL-DOCKER).

const walkToken = "github_pat_WALKtwentyfive" + "QQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQ"

// walkGitHub is the fake api.github.com: the two calls the client makes, for acme/api, with the bearer token the walk entered in the console's form.
type walkGitHub struct {
	mu      sync.Mutex
	prs     []walkPR
	calls   []string
	gets    int
	posts   int
	badAuth int
	want    string
	public  bool // the repository is public (FIX-W25: its visibility is read with the token)
	repos   int  // GET /repos/acme/api calls
}

type walkPR struct {
	Number int
	Head   string
	Title  string
	Body   string
	Draft  bool
	Base   string
}

func walkReply(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Status: fmt.Sprint(code), Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}
}

func (g *walkGitHub) RoundTrip(req *http.Request) (*http.Response, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, req.Method+" "+req.URL.Scheme+"://"+req.URL.Host+req.URL.Path)
	if req.URL.Scheme != "https" || req.URL.Host != "api.github.com" || (req.URL.Path != "/repos/acme/api/pulls" && req.URL.Path != "/repos/acme/api") {
		return walkReply(404, `{"message":"Not Found"}`), nil
	}
	if req.Header.Get("Authorization") != "Bearer "+g.want {
		g.badAuth++
		return walkReply(401, `{"message":"Bad credentials"}`), nil
	}
	if req.URL.Path == "/repos/acme/api" {
		g.repos++
		return walkReply(200, fmt.Sprintf(`{"full_name":"acme/api","private":%v}`, !g.public)), nil
	}
	item := func(p walkPR) string {
		return fmt.Sprintf(`{"number":%d,"state":"open","html_url":"https://github.com/acme/api/pull/%d","head":{"ref":%q,"repo":{"full_name":"acme/api"}}}`, p.Number, p.Number, p.Head)
	}
	switch req.Method {
	case http.MethodGet:
		g.gets++
		head := strings.TrimPrefix(req.URL.Query().Get("head"), "acme:")
		var items []string
		for _, p := range g.prs {
			if head == "" || p.Head == head {
				items = append(items, item(p))
			}
		}
		return walkReply(200, "["+strings.Join(items, ",")+"]"), nil
	case http.MethodPost:
		g.posts++
		var in struct {
			Title, Body, Head, Base string
			Draft                   bool
		}
		b, _ := io.ReadAll(req.Body)
		if err := json.Unmarshal(b, &in); err != nil {
			return walkReply(422, `{"message":"bad json"}`), nil
		}
		p := walkPR{Number: len(g.prs) + 1, Head: strings.TrimPrefix(in.Head, "acme:"), Title: in.Title, Body: in.Body, Draft: in.Draft, Base: in.Base}
		g.prs = append(g.prs, p)
		return walkReply(201, item(p)), nil
	}
	return walkReply(405, `{"message":"no"}`), nil
}

func (g *walkGitHub) snapshot() (gets, posts, bad int, prs []walkPR) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.gets, g.posts, g.badAuth, append([]walkPR(nil), g.prs...)
}

// walkGit is the publisher's git runner: the real git, with the URL the Bridge builds rewritten to the local bare repository.
type walkGit struct {
	mu     sync.Mutex
	remote string
	real   *publish.ExecGit
	specs  []publish.GitSpec
}

func (g *walkGit) Run(ctx context.Context, spec publish.GitSpec) (publish.GitResult, error) {
	g.mu.Lock()
	g.specs = append(g.specs, spec)
	g.mu.Unlock()
	const url = "https://github.com/acme/api.git"
	pre := []string{spec.Argv[0], "-c", "url." + g.remote + ".insteadOf=" + url}
	for _, a := range spec.Argv {
		if a == url {
			pre = append(pre, "-c", "protocol.file.allow=always")
			break
		}
	}
	spec.Argv = append(pre, spec.Argv[1:]...)
	return g.real.Run(ctx, spec)
}

func TestRealDockerWalk25PublishingFromEndToEnd(t *testing.T) {
	r := newRealRigApps(t, "apps-walk25")
	ctx := context.Background()
	art := filepath.Join(filepath.Dir(r.state), "artifacts")
	if err := os.Mkdir(art, 0o700); err != nil {
		t.Fatal(err)
	}
	r.artifacts = art
	r.rebuild(r.apps)
	base := realDir(t)

	// ---- the "GitHub": a bare repository, the Bridge's clone of it (empty template, the URL the Bridge builds), and the project
	src := filepath.Join(base, "walk25-src")
	remote := filepath.Join(base, "walk25-remote.git")
	cloneRoot := filepath.Join(base, "clones")
	project := filepath.Join(cloneRoot, "api")
	for _, d := range []string{src, cloneRoot} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	gitHere(t, src, "init", "-q", "-b", "main")
	for p, s := range map[string]string{"README.md": "the api project\n", "src/main.go": "package main\n"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(src, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, p), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitHere(t, src, "add", "-A")
	gitHere(t, src, "commit", "-q", "-m", "init")
	gitHere(t, base, "clone", "-q", "--bare", src, remote)
	gitHere(t, base, "clone", "-q", "--template=", remote, project)
	gitHere(t, project, "remote", "set-url", "origin", "https://github.com/acme/api.git")
	remoteRef := func(ref string) string {
		b, _ := exec.Command("git", "--git-dir="+remote, "rev-parse", "-q", "--verify", ref).Output()
		return strings.TrimSpace(string(b))
	}
	mainHead := remoteRef("refs/heads/main")
	githome := filepath.Join(base, "githome")
	if err := os.Mkdir(githome, 0o700); err != nil {
		t.Fatal(err)
	}
	pcfg := &projects.Config{RemoteAllow: []string{"acme"}, CloneRoot: cloneRoot, RegistryDir: githome, DefaultHarnesses: []string{projects.HarnessClaude}, MaxProjects: 4, CloneMaxBytes: 1 << 30, OnboardPerHour: 10}
	preg, err := projects.Open(pcfg, map[string]bool{projects.HarnessClaude: true}, true)
	if err != nil {
		t.Fatalf("the project registry: %v", err)
	}
	t.Cleanup(preg.Close)
	if _, err := preg.Add("api", "acme/api", []string{projects.HarnessClaude}, false); err != nil {
		t.Fatal(err)
	}
	if err := preg.SetState("api", projects.StateRegistered, projects.StateCloned); err != nil {
		t.Fatal(err)
	}
	if err := preg.SetLimits("api", projects.Limits{MaxWorkspaces: 2}); err != nil {
		t.Fatalf("the number of workspaces: %v", err)
	}
	pw := &projectsWiring{cfg: pcfg, reg: preg}

	// ---- the publishing configuration the operator writes: a lifecycle root with mode publish on the clone root, the token file (made in step 0), the helper, the same-user statement
	cred := filepath.Join(base, "publish-token")
	helper := filepath.Join(base, "publish-helper")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\n[ \"$1\" = get ] || exit 0\ncat >/dev/null\nprintf 'username=x-access-token\\npassword=%s\\n' \"$(/bin/cat "+cred+")\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	lcfg := filepath.Join(base, "publish-lifecycle.json")
	if err := os.WriteFile(lcfg, []byte(`{"roots":[{"path":"`+cloneRoot+`","modes":["onboard","publish"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	penvMap := map[string]string{"CIRAK_PUBLISH_ENABLED": "1", "CIRAK_PUBLISH_CREDENTIAL_FILE": cred, "CIRAK_PUBLISH_CREDENTIAL_HELPER": helper, "CIRAK_PUBLISH_ACCEPT_SAME_USER": "1",
		"CIRAK_LIFECYCLE_CONFIG": lcfg, "CIRAK_CLAUDE_MODE": "single_user", "CIRAK_CLAUDE_COMMAND": "/opt/walk25/claude"}
	penv := func(k string) string { return penvMap[k] }

	gh := &walkGitHub{want: walkToken}
	wgit := &walkGit{remote: remote, real: &publish.ExecGit{Path: mustLookGit(t)}}
	var rtNow *workspaceRuntime
	wire := func(rc22 bool) func(*lifecycleWiring, *workspaceRuntime, *claudewire.Harness, *security.Policy) {
		return func(lc *lifecycleWiring, rt *workspaceRuntime, harness *claudewire.Harness, policy *security.Policy) {
			rt.defaultTemplate = "go-worker"
			rt.templates = r.templates
			rt.hostMemoryMiB = 8192
			wireProjectBindings(lc, rt, pw, harness, policy)
			rtNow = rt
			if rc22 {
				rt.Ensurer().seeder.layout2 = false
			}
		}
	}
	// a Bridge with publishing, as main makes one: the same checks and the same wiring, with the walk's git and its fake GitHub
	var startRefusal error
	var wired *mcp.Server
	bridge := func() *sdk.ClientSession {
		t.Helper()
		return rehearsalBridgeServing(t, r, wire(false), func(srv *mcp.Server) {
			wired = srv
			startRefusal = checkPublish(penv, os.Getuid(), pw, rtNow)
			if srv.Projects == nil {
				pw.apply(srv, false, nil) // main registers the projects service before wirePublish; the rehearsal's server does not
			}
			if startRefusal == nil {
				if err := installPublish(penv, srv, pw, rtNow, wgit, publish.NewGitHubOver(gh)); err != nil {
					t.Errorf("installPublish: %v", err)
				}
			}
		})
	}
	try := func(c *sdk.ClientSession, tool string, args map[string]any) (map[string]any, string) {
		t.Helper()
		cctx, cancel := context.WithTimeout(ctx, 180*time.Second)
		defer cancel()
		res, err := c.CallTool(cctx, &sdk.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			return nil, err.Error()
		}
		if res.IsError {
			var txt []string
			for _, ct := range res.Content {
				if tc, ok := ct.(*sdk.TextContent); ok {
					txt = append(txt, tc.Text)
				}
			}
			return nil, strings.Join(txt, " ")
		}
		var m map[string]any
		b, _ := json.Marshal(res.StructuredContent)
		_ = json.Unmarshal(b, &m)
		return m, ""
	}
	send := func(c *sdk.ClientSession, sid, key, prompt string) string {
		t.Helper()
		m, said := try(c, "send_prompt", map[string]any{"session_id": sid, "prompt": prompt, "idempotency_key": key})
		if said != "" {
			return "refused: " + said
		}
		done := rawait(t, c, m["execution_id"].(string))
		s, _ := done["state"].(string)
		return s
	}
	docState := func(id workspace.ID) string {
		return strings.TrimSpace(dockerQuiet("inspect", "-f", "{{.State.Status}}", docker.ContainerName(id)))
	}
	has := func(s string, words ...string) bool {
		for _, w := range words {
			if !strings.Contains(s, w) {
				return false
			}
		}
		return true
	}

	// ---- the world as rc.23 made it: main (layout 1, running), b (layout 2, agents main and nightingale, stopped)
	cs1 := rehearsalBridgeWith(t, r, wire(true))
	idMain := workspaceIDFor(realBridge, project)
	dirMain := filepath.Join(r.state, string(idMain))
	c1 := rcall(t, cs1, "create_session", map[string]any{"harness": "claudecode", "project": "api", "idempotency_key": "walk25-main-create"})
	sidMain, _ := c1["session_id"].(string)
	if !strings.HasPrefix(sidMain, "claudecode:") {
		t.Fatalf("the first workspace: create_session = %v", c1)
	}
	if fin := send(cs1, sidMain, "walk25-main-run1", "read src/main.go"); fin != "completed" {
		t.Fatalf("the first run of the old workspace ended %q", fin)
	}
	cs2 := rehearsalBridgeWith(t, r, wire(false))
	idB := namedWorkspaceIDForGen(realBridge, project, "b", 1)
	dirB := filepath.Join(r.state, string(idB))
	var sidB []string
	for i := 0; i < 2; i++ {
		c := rcall(t, cs2, "create_session", map[string]any{"harness": "claudecode", "project": "api", "workspace": "b", "idempotency_key": fmt.Sprintf("walk25-b-create-%d", i)})
		s, _ := c["session_id"].(string)
		if !strings.HasPrefix(s, "claudecode:") {
			t.Fatalf("the second workspace: create_session %d = %v", i, c)
		}
		sidB = append(sidB, s)
		if fin := send(cs2, s, fmt.Sprintf("walk25-b-run-%d", i), "read src/main.go"); fin != "completed" {
			t.Fatalf("the first run of agent %d of workspace b ended %q", i, fin)
		}
	}
	if err := r.p.Stop(ctx, idB); err != nil {
		t.Fatalf("Stop of workspace b: %v", err)
	}
	t.Logf("WALK-25 world: main %s (layout 1) %s; b %s (layout 2, 2 agents) %s", idMain, docState(idMain), idB, docState(idB))
	for _, a := range []string{"main", "nightingale"} {
		b := strings.TrimSpace(gitHere2(t, filepath.Join(dirB, "work", a), "branch", "--show-current"))
		t.Logf("WALK-25 the checkout of agent %s of b is on branch %q (the bundle reads refs/heads/cirak/%s)", a, b, a)
		if b != "cirak/"+a {
			t.Errorf("WALK-25 GAP: the agent %s's checkout in a layout 2 workspace is on %q, not cirak/%s: the bundle helper would find no branch (publish_not_found)", a, b, a)
			gitHere(t, filepath.Join(dirB, "work", a), "branch", "-f", "cirak/"+a, "HEAD")
		}
	}

	// the spawner as main installs it, with the lifecycle manager: a message to a stopped workspace starts it
	_ = r.withLife(t, &lifeAudit{})

	// ---- the Bridge, with publishing on and nothing set up
	cs := bridge()
	publishCall := func(ws, agent, key, title string) (map[string]any, string) {
		args := map[string]any{"project": "api", "workspace": ws, "agent": agent, "idempotency_key": key}
		if title != "" {
			args["pull_request"] = map[string]any{"title": title, "body": "published by the WALK-25 case"}
		}
		return try(cs, "publish_branch", args)
	}
	canPublish := func() (bool, bool) {
		m, said := try(cs, "create_session", map[string]any{"harness": "claudecode", "project": "api", "idempotency_key": fmt.Sprintf("walk25-can-%d", time.Now().UnixNano())})
		if said != "" {
			t.Logf("WALK-25 can_publish: create_session answered %q", said)
			return false, false
		}
		ws, _ := m["workspace"].(map[string]any)
		v, ok := ws["can_publish"].(bool)
		return v, ok
	}

	// 0. the start check with no token file yet: the Bridge starts (D158), nobody makes an empty file by hand; publishing is "not set up yet" until the form is used
	t.Logf("WALK-25 step 0 (start with publish.enabled and no token file yet): %v", startRefusal)
	if startRefusal != nil {
		t.Errorf("step 0: a Bridge with publish.enabled and no token file yet does not start: %v", startRefusal)
	}
	if _, err := os.Lstat(cred); err == nil {
		t.Fatal("step 0: the token file is there before the form was used")
	}
	if err := checkPublish(penv, os.Getuid(), pw, rtNow); err != nil {
		t.Fatalf("step 0: the start check with no token file: %v", err)
	}
	cs = bridge()
	if wired == nil || wired.Projects == nil || wired.Projects.Publisher == nil {
		t.Fatal("step 0: publish_branch is not registered")
	}
	// nothing is on yet: the refusal in words, and can_publish false
	_, said0 := publishCall("b", "nightingale", "walk25-0", "")
	t.Logf("WALK-25 step 0 (publish before any switch): %q", said0)
	if !has(said0, "publish_off") {
		t.Errorf("step 0: a publication with both switches off: %q, want publish_off", said0)
	}
	if v, ok := canPublish(); ok && v {
		t.Errorf("step 0: can_publish is true with both switches off")
	}

	// 1. the console: the token form, the operator's switch with both statements, the project's switch with the public yes
	var audit []projects.ConsoleAudit
	handler := projects.NewConsoleHandlerWithPublish(preg, nil, func(a projects.ConsoleAudit) { audit = append(audit, a) }, nil, nil, publishAdmin(penv, pw))
	console := func(path, body string) (int, string, string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Cirak-Operator", "nevzatcirak")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		var ans struct {
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &ans)
		return w.Code, ans.Reason, w.Body.String()
	}
	expires := time.Now().AddDate(0, 6, 0).Format("2006-01-02")
	if code, reason, body := console("/publish/token", `{"action":"set","value":"`+walkToken+`","expires":"`+expires+`"}`); code != http.StatusOK {
		t.Fatalf("step 1: the token form: %d %q %s", code, reason, body)
	} else if strings.Contains(body, "WALKtwentyfive") {
		t.Errorf("step 1: the token is in the answer of the form")
	}
	if b, err := os.ReadFile(cred); err != nil || string(b) != walkToken+"\n" {
		t.Errorf("step 1: the file the publisher reads holds %q (%v), want the token the form got", b, err)
	}
	if fi, err := os.Stat(cred); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("step 1: the token file's mode: %v %v", fi, err)
	}
	if code, reason, _ := console("/publish/switch", `{"on":true}`); code == http.StatusOK || reason != "same_user_unstated" {
		t.Errorf("step 1: the operator's switch without the two statements where a harness shares the user: %d %q, want same_user_unstated", code, reason)
	}
	if code, reason, body := console("/publish/switch", `{"on":true,"one_repository":true,"main_ruleset":true}`); code != http.StatusOK {
		t.Fatalf("step 1: the operator's switch with both statements: %d %q %s", code, reason, body)
	}
	_, said1 := publishCall("b", "nightingale", "walk25-1a", "")
	t.Logf("WALK-25 step 1 (operator on, project off): %q", said1)
	if !has(said1, "publish_project_off") {
		t.Errorf("step 1: the project's switch is off: %q, want publish_project_off", said1)
	}
	if code, reason, body := console("/projects/api/publish", `{"on":true}`); code != http.StatusOK {
		t.Fatalf("step 1: the project's switch: %d %q %s", code, reason, body)
	}
	// the repository is private (GitHub says so, to the token): no public yes is needed (FIX-W25 place 2)
	if v, ok := canPublish(); !ok || !v {
		t.Errorf("step 1: can_publish is %v (present %v) for a private repository with no public yes", v, ok)
	}
	// it turns public meanwhile: a publication reads it afresh and asks for the yes
	gh.mu.Lock()
	gh.public = true
	gh.mu.Unlock()
	_, said1b := publishCall("b", "nightingale", "walk25-1b", "")
	t.Logf("WALK-25 step 1 (the repository turned public, no yes): %q", said1b)
	if !has(said1b, "publish_public_repository") {
		t.Errorf("step 1: a public repository without the yes: %q, want publish_public_repository", said1b)
	}
	gh.mu.Lock()
	gh.public = false
	repoGets := gh.repos
	gh.mu.Unlock()
	if repoGets == 0 {
		t.Errorf("step 1: the Bridge never asked GitHub for the repository's visibility")
	}
	// (can_publish remembers what GitHub said for a minute, the public answer of the publication just now included; the restart of step 7 starts it afresh)

	// 2. an agent of the layout 2 workspace: nothing new first, then a commit
	commitIn := func(dir, file, content string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, file)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		gitHere(t, dir, "add", "-A")
		gitHere(t, dir, "commit", "-q", "-m", "walk25 "+file)
		return strings.TrimSpace(gitHere2(t, dir, "rev-parse", "HEAD"))
	}
	a2dir := filepath.Join(dirB, "work", "nightingale")
	maindir := filepath.Join(dirB, "work", "main")
	_, said2 := publishCall("b", "nightingale", "walk25-2a", "")
	t.Logf("WALK-25 step 2 (nothing new): %q", said2)
	if !has(said2, "publish_no_commits") {
		t.Errorf("step 2: nothing new on the agent's branch: %q, want publish_no_commits", said2)
	}
	tip1 := commitIn(a2dir, "feature.txt", "one\n")
	ans2, said2b := publishCall("b", "nightingale", "walk25-2b", "Walk 25: the first branch")
	if said2b != "" {
		t.Errorf("step 2: the publication of b/nightingale: %q", said2b)
	} else {
		pr, _ := ans2["pull_request"].(map[string]any)
		// D168 (task #2339): the first agent of b to publish is the one the record knows, so it takes the short name; b/main publishes second and takes the long one (step 3)
		if ans2["branch"] != "feat/cirak-b" || ans2["tip"] != tip1 || pr == nil || pr["opened"] != true || pr["draft"] != true || pr["number"] != float64(1) {
			t.Errorf("step 2: the answer: %v, want branch feat/cirak-b at %s and a draft pull request #1", ans2, tip1)
		}
	}
	if got := remoteRef("refs/heads/feat/cirak-b"); got != tip1 {
		t.Errorf("step 2: the remote branch is %q, want %q", got, tip1)
	}
	if got := remoteRef("refs/heads/main"); got != mainHead {
		t.Errorf("step 2: main of the remote moved to %q", got)
	}
	if st := docState(idB); st != "exited" {
		t.Errorf("step 2: the workspace was %q after the publication, it was stopped before", st)
	}

	// 3. the other agent of that workspace, and main of the layout 1 workspace
	tipM := commitIn(maindir, "main-agent.txt", "main agent\n")
	if ans, said := publishCall("b", "main", "walk25-3a", "Walk 25: the main agent"); said != "" {
		t.Errorf("step 3: the publication of b/main: %q", said)
	} else if pr, _ := ans["pull_request"].(map[string]any); ans["branch"] != "feat/cirak-b-main" || ans["tip"] != tipM || pr == nil || pr["number"] != float64(2) {
		t.Errorf("step 3: the answer of b/main: %v", ans)
	}
	if err := os.WriteFile(filepath.Join(dirMain, "work", "layout1.txt"), []byte("layout 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitHere(t, filepath.Join(dirMain, "work"), "add", "-A")
	gitHere(t, filepath.Join(dirMain, "work"), "commit", "-q", "-m", "walk25 layout 1")
	_, saidRun := publishCall("main", "main", "walk25-3b", "Walk 25: layout 1")
	t.Logf("WALK-25 step 3 (main of the layout 1 workspace, still running): %q", saidRun)
	// FREEZE (task #2749, D219 (1)): a running workspace is paused for the helper's read, so the answer is the layout's own word, and the workspace goes on after it
	if !has(saidRun, "publish_layout_old") || !has(saidRun, "new workspace") {
		t.Errorf("step 3: a publication from a running workspace (layout 1): %q, want publish_layout_old (the workspace was paused for the read); publish_workspace_running means this daemon cannot pause", saidRun)
	}
	if st := docState(idMain); st != "running" {
		t.Errorf("step 3: main is %q after the publication, want running (paused for the read and thawed, never stopped)", st)
	}
	if err := r.p.Stop(ctx, idMain); err != nil {
		t.Fatalf("step 3: Stop of main: %v", err)
	}
	_, saidL1 := publishCall("main", "main", "walk25-3c", "Walk 25: layout 1")
	t.Logf("WALK-25 step 3 (main of the layout 1 workspace, stopped): %q", saidL1)
	if !has(saidL1, "publish_layout_old") || !has(saidL1, "new workspace") {
		t.Errorf("step 3: main of a layout 1 workspace, stopped: %q, want publish_layout_old and its \"new workspace\"", saidL1)
	}

	// 4. a second commit and a second publication: the same branch moves on, the same pull request is found
	getsBefore, postsBefore, _, _ := gh.snapshot()
	tip2 := commitIn(a2dir, "feature.txt", "one\ntwo\n")
	if ans, said := publishCall("b", "nightingale", "walk25-4", "Walk 25: the first branch"); said != "" {
		t.Errorf("step 4: the second publication of b/nightingale: %q", said)
	} else {
		pr, _ := ans["pull_request"].(map[string]any)
		if ans["tip"] != tip2 || pr == nil || pr["number"] != float64(1) || pr["existing"] != true {
			t.Errorf("step 4: the answer: %v, want tip %s and the same pull request #1 found", ans, tip2)
		}
	}
	if got := remoteRef("refs/heads/feat/cirak-b"); got != tip2 {
		t.Errorf("step 4: the remote branch is %q, want %q", got, tip2)
	}
	if out := gitHere2(t, remote, "merge-base", "--is-ancestor", tip1, tip2); out != "" {
		t.Logf("step 4: %s", out)
	}
	gets, posts, bad, prs := gh.snapshot()
	t.Logf("WALK-25 step 4: GitHub saw %d lists and %d creations in all (%d and %d before this step), %d unauthorised calls, pull requests %+v", gets, posts, getsBefore, postsBefore, bad, prs)
	if posts != postsBefore || bad != 0 || gets <= getsBefore {
		t.Errorf("step 4: the second publication made %d new pull requests (want 0), %d calls were unauthorised (want 0), and it asked GitHub %d times (want at least one)", posts-postsBefore, bad, gets-getsBefore)
	}
	for _, p := range prs {
		if !p.Draft {
			t.Errorf("step 4: pull request #%d is not a draft", p.Number)
		}
	}

	// 6. (before 5, which leaves a refused commit on both branches) a running workspace: a message starts b, and publication says so
	if fin := send(cs, sidB[0], "walk25-6", "read src/main.go"); fin != "completed" {
		t.Errorf("step 6: a message to the stopped workspace b ended %q", fin)
	}
	tipRun := commitIn(a2dir, "later.txt", "later\n")
	ans6, said6 := publishCall("b", "nightingale", "walk25-6b", "")
	t.Logf("WALK-25 step 6 (b is running): %q %v", said6, ans6)
	// FREEZE (task #2749, D219 (1)): the running workspace is paused for the read, the commit is published, the answer says for how long, and the workspace is running afterwards
	if said6 != "" {
		t.Errorf("step 6: a publication while the workspace runs (state %q): %q, want it published (publish_workspace_running means this daemon cannot pause)", docState(idB), said6)
	} else {
		if ans6["tip"] != tipRun {
			t.Errorf("step 6: the published tip %v, want %s", ans6["tip"], tipRun)
		}
		if ms, _ := ans6["workspace_paused_ms"].(float64); ms < 1 {
			t.Errorf("step 6: the answer does not say the workspace was paused: %v", ans6)
		}
	}
	if st := docState(idB); st != "running" {
		t.Errorf("step 6: b is %q after the publication, want running (paused for the read and thawed)", st)
	}
	if err := r.p.Stop(ctx, idB); err != nil {
		t.Fatalf("step 6: Stop of b: %v", err)
	}

	// 5. .github/ and CODEOWNERS are refused and nothing moves
	tipBefore := remoteRef("refs/heads/feat/cirak-b")
	commitIn(a2dir, ".github/workflows/ci.yml", "name: ci\n")
	_, said5 := publishCall("b", "nightingale", "walk25-5a", "")
	t.Logf("WALK-25 step 5 (a workflow): %q", said5)
	if !has(said5, "publish_workflow_change") && !has(said5, "publish_protected") {
		t.Errorf("step 5: a change of .github/workflows: %q, want a refusal naming the CI workflows", said5)
	}
	if got := remoteRef("refs/heads/feat/cirak-b"); got != tipBefore {
		t.Errorf("step 5: the remote branch moved to %q", got)
	}
	commitIn(maindir, "CODEOWNERS", "* @someone\n")
	_, said5b := publishCall("b", "main", "walk25-5b", "")
	t.Logf("WALK-25 step 5 (CODEOWNERS): %q", said5b)
	if !has(said5b, "publish_codeowners_change") || !has(said5b, "CODEOWNERS") {
		t.Errorf("step 5: a CODEOWNERS file: %q, want publish_codeowners_change with its own sentence", said5b)
	}

	// 7. a restart of the Bridge in between: the files are the only memory
	cs = bridge()
	if startRefusal != nil {
		t.Errorf("step 7: the restarted Bridge refuses to start publishing: %v", startRefusal)
	}
	if v, ok := canPublish(); !ok || !v {
		t.Errorf("step 7: can_publish after the restart is %v (present %v)", v, ok)
	}
	getsR, postsR, _, _ := gh.snapshot()
	if ans, said := publishCall("b", "main", "walk25-3a", "Walk 25: the main agent"); said != "" {
		t.Errorf("step 7: the replay of walk25-3a after the restart: %q", said)
	} else if ans["replayed"] != true || ans["tip"] != tipM {
		t.Errorf("step 7: the replay after the restart: %v, want replayed at %s", ans, tipM)
	}
	if g2, p2, _, _ := gh.snapshot(); g2 != getsR || p2 != postsR {
		t.Errorf("step 7: the replay asked GitHub (%d lists, %d creations more)", g2-getsR, p2-postsR)
	}
	// the one refused earlier still is: the .github commit is on the branch of b/nightingale
	_, said7 := publishCall("b", "nightingale", "walk25-7", "")
	if !has(said7, "publish_workflow_change") && !has(said7, "publish_protected") {
		t.Errorf("step 7: the refused branch after the restart: %q", said7)
	}

	// 7b. "Remove the token" and a restart (D158): the Bridge starts without the file, publishing is "not set up yet", and the form writes the file afresh
	if code, reason, body := console("/publish/token", `{"action":"clear"}`); code != http.StatusOK {
		t.Errorf("step 7b: Remove the token: %d %q %s", code, reason, body)
	}
	if _, err := os.Lstat(cred); err == nil {
		t.Errorf("step 7b: the token file is still there after Remove")
	}
	cs = bridge()
	if startRefusal != nil {
		t.Errorf("step 7b: after Remove the restarted Bridge refuses to start: %v", startRefusal)
	}
	if v, ok := canPublish(); ok && v {
		t.Errorf("step 7b: can_publish is true with no token")
	}
	_, said7b := publishCall("b", "nightingale", "walk25-7b", "")
	t.Logf("WALK-25 step 7b (no token): %q", said7b)
	if !has(said7b, "publish_no_credential") || !has(said7b, "not set up") {
		t.Errorf("step 7b: a publication with no token: %q, want publish_no_credential and \"not set up\"", said7b)
	}
	if code, reason, body := console("/publish/token", `{"action":"set","value":"`+walkToken+`","expires":"`+expires+`"}`); code != http.StatusOK {
		t.Errorf("step 7b: the form after Remove: %d %q %s", code, reason, body)
	}
	if v, ok := canPublish(); !ok || !v {
		t.Errorf("step 7b: can_publish after the token is entered again: %v (present %v)", v, ok)
	}

	// 8. the removal afterwards, and "Forget this branch"
	audR := &lineLog{}
	sess := &sessionsDone{}
	mgr := wslife.New(wslife.Deps{Config: wslife.Config{ArtifactMaxBytes: 1 << 30}, Controls: r.p, Records: workspace.NewRegistry(r.store), Evidence: quietEvidence{}, Humans: r.p,
		Sessions: sess, Source: r.p.ExportSource(1 << 30), Audit: audR, Deleter: r.p, Manual: true, Kind: "docker", ArtifactDir: art, Now: time.Now, Health: func(context.Context, workspace.ID) error { return nil }})
	if err := mgr.Remove(ctx, idB); err != nil {
		t.Errorf("step 8: Remove of b: %v (audit %v)", err, audR.lines)
	}
	if got := remoteRef("refs/heads/feat/cirak-b"); got == "" {
		t.Errorf("step 8: the branch on GitHub went with the workspace; the Bridge never deletes one")
	}
	_, said8 := publishCall("b", "nightingale", "walk25-8a", "")
	t.Logf("WALK-25 step 8 (publish from the removed workspace): %q", said8)
	if !has(said8, "publish_workspace_gone") || !has(said8, "removed") {
		t.Errorf("step 8: a publication from a removed workspace: %q, want publish_workspace_gone and its \"removed\"", said8)
	}
	if code, reason, body := console("/projects/api/publish/forget", `{"workspace":"b","agent":"nightingale"}`); code != http.StatusOK {
		t.Errorf("step 8: Forget this branch: %d %q %s", code, reason, body)
	}
	if code, reason, _ := console("/projects/api/publish/forget", `{"workspace":"b","agent":"nightingale"}`); code == http.StatusOK || reason != "not_recorded" {
		t.Errorf("step 8: Forget of a branch the Bridge has no record of: %d %q, want not_recorded", code, reason)
	}
	if got := remoteRef("refs/heads/feat/cirak-b"); got == "" {
		t.Errorf("step 8: Forget touched the branch on GitHub")
	}
	rows, err := publish.ListPublished(githome, "api", publish.MaxPublishedListed)
	if err != nil {
		t.Errorf("step 8: the record: %v", err)
	}
	for _, p := range rows {
		if p.Workspace == "b" && p.Agent == "nightingale" {
			t.Errorf("step 8: b/nightingale is still in the record after Forget")
		}
	}

	// the token: in the file the form made, the helper's answer to GitHub, and nowhere else the walk can see
	for _, p := range []string{filepath.Join(githome, "publish_switches.json"), filepath.Join(githome, "api", "published.json")} {
		if b, err := os.ReadFile(p); err == nil && bytes.Contains(b, []byte("WALKtwentyfive")) {
			t.Errorf("the token is in %s", filepath.Base(p))
		}
	}
	for _, a := range audit {
		if b, _ := json.Marshal(a); bytes.Contains(b, []byte("WALKtwentyfive")) {
			t.Errorf("the token is in an audit event of the console: %s", b)
		}
	}
	wgit.mu.Lock()
	for _, sp := range wgit.specs {
		for _, a := range append(append([]string(nil), sp.Argv...), sp.Env...) {
			if strings.Contains(a, "WALKtwentyfive") {
				t.Errorf("the token is in a git command line or environment: %q", a)
			}
		}
	}
	wgit.mu.Unlock()
	if _, _, bad, _ := gh.snapshot(); bad != 0 {
		t.Errorf("GitHub got %d calls with a token that was not the one entered in the form", bad)
	}
	for _, c := range gh.calls {
		if c != "GET https://api.github.com/repos/acme/api" && !strings.Contains(c, "https://api.github.com/repos/acme/api/pulls") { // the two pull request calls, and the one read of the repository's visibility (FIX-W25)
			t.Errorf("a call to GitHub that is not one of the three: %q", c)
		}
	}
	if got := remoteRef("refs/heads/main"); got != mainHead {
		t.Errorf("main of the remote moved to %q in the walk", got)
	}
}

func mustLookGit(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on this machine")
	}
	return p
}
