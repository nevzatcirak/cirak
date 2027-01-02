package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
)

// OC-C2 (#3242, ADR-038 A19 part 4, D266 (c)), part 1: create_session{project, harness: opencode} makes the agent its OWN workspace (one OpenCode agent for each container), its own copy of the
// repository, a name from the craft list, and the session is made by THAT workspace's OpenCode. The answer tells the truth in the terms of a project (no host path); a key is used once.

type ocWS struct {
	*projWS
	mu       sync.Mutex
	agentErr error
	made     int  // workspaces made for a new agent
	resumed  int  // the workspace of a key that failed half way, taken again
	running  bool // a workspace of this source is running now
	stopped  int
	clientOf *httptest.Server
	cliErr   error
	gone     bool // the workspace of a resume is gone
	// meet, when set, makes OpenCodeClient wait until two creates are inside it: both have passed the first look at the hourly cap and neither has taken the create slot
	meet    chan struct{}
	arrived int
}

func (o *ocWS) ProjectOpenCodeAgent(ctx context.Context, root, subdir, resume string) (string, string, WorkspaceView, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.agentErr != nil {
		return "", "", WorkspaceView{}, o.agentErr
	}
	created := true
	if resume != "" {
		if o.gone || resume != "turing" {
			return "", "", WorkspaceView{}, &WorkspaceError{Reason: "workspace_agent_layout"}
		}
		o.resumed++
		created = false
	} else {
		o.made++
	}
	o.running = true
	dir := "/work/turing"
	if subdir != "" {
		dir += "/" + subdir
	}
	return "turing", wsID, WorkspaceView{State: "running", Created: created, Name: "turing", Agent: "turing", Dir: dir}, nil
}

func (o *ocWS) StopOpenCodeAgent(ctx context.Context, workspaceID string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.running = false
	o.stopped++
	return nil
}

func (o *ocWS) OpenCodeClient(ctx context.Context, workspaceID string) (*opencode.Client, error) {
	if o.meet != nil {
		o.mu.Lock()
		o.arrived++
		if o.arrived == 2 {
			close(o.meet)
		}
		o.mu.Unlock()
		select {
		case <-o.meet:
		case <-time.After(2 * time.Second):
		}
	}
	if o.cliErr != nil {
		return nil, o.cliErr
	}
	return opencode.New(o.clientOf.URL, "", "")
}

type ocNative struct {
	mu   sync.Mutex
	dirs []string
	body []string
	dir  string        // the directory the answer claims ("" = the one asked for)
	fail int           // an HTTP status to answer instead of a session
	hold chan struct{} // when set, the create answers only after it is closed
	drop bool          // close the connection with no answer (the outcome is unknown)
}

func (n *ocNative) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/session" {
		http.NotFound(w, r)
		return
	}
	if n.hold != nil {
		<-n.hold
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	d := r.URL.Query().Get("directory")
	n.dirs = append(n.dirs, d)
	var b map[string]any
	_ = json.NewDecoder(r.Body).Decode(&b)
	raw, _ := json.Marshal(b)
	n.body = append(n.body, string(raw))
	if n.drop {
		if hj, ok := w.(http.Hijacker); ok {
			if c, _, err := hj.Hijack(); err == nil {
				_ = c.Close()
			}
		}
		return
	}
	if n.fail != 0 {
		w.WriteHeader(n.fail)
		return
	}
	if n.dir != "" {
		d = n.dir
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"id": "ses_ocagent0001", "directory": d, "title": "t"})
}

func (n *ocNative) count() int { n.mu.Lock(); defer n.mu.Unlock(); return len(n.dirs) }

func ocEnv(t *testing.T) (*createEnv, *fakeCreator, *ocWS, *ocNative) {
	t.Helper()
	e, f, pw, _ := projEnv(t, "")
	n := &ocNative{}
	srv := httptest.NewServer(n)
	t.Cleanup(srv.Close)
	o := &ocWS{projWS: pw, clientOf: srv}
	e.cc.SetWorkspaces(o)
	e.cc.SetOpenCodeInWorkspaces(true)
	return e, f, o, n
}

func TestAnOpenCodeAgentOfAProjectGetsItsOwnWorkspaceAndTheSessionIsMadeByItsOpenCode(t *testing.T) {
	e, f, o, n := ocEnv(t)
	out, err := e.create(args{Project: "api", Harness: "opencode", Subdirectory: "pkg", IdempotencyKey: "key-ocag-0001"})
	if err != nil {
		t.Fatal(err)
	}
	if o.made != 1 || n.count() != 1 || f.n() != 0 {
		t.Fatalf("workspace calls %d, native creates %d, Claude bootstraps %d", o.made, n.count(), f.n())
	}
	if n.dirs[0] != "/work/turing/pkg" || !strings.Contains(n.body[0], `"hb_origin":"bridge"`) {
		t.Errorf("the session was made for %q with %s", n.dirs[0], n.body[0])
	}
	if out.SessionID != "opencode:ses_ocagent0001" || !out.Created || out.Root != "" || out.Directory != "pkg" {
		t.Errorf("answer %+v", out)
	}
	ws := out.Workspace
	if ws == nil || ws.ID != wsID || ws.Name != "turing" || ws.Agent != "turing" || ws.Directory != "/work/turing/pkg" || !ws.Created {
		t.Errorf("workspace %+v", ws)
	}
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), wsStateDir) || strings.Contains(string(raw), "/srv/clones") {
		t.Errorf("a host path reached the client: %s", raw)
	}
	if out.Profile != "" || out.Tools != "" || out.Limits != nil {
		t.Errorf("Claude fields on an OpenCode session: %+v", out)
	}
}

func TestTheSameKeyMakesOneWorkspaceAndOneSession(t *testing.T) {
	e, _, o, n := ocEnv(t)
	a := args{Project: "api", Harness: "opencode", IdempotencyKey: "key-ocag-0002"}
	first, err := e.create(a)
	if err != nil {
		t.Fatal(err)
	}
	again, err := e.create(a)
	if err != nil || !again.Replay || again.SessionID != first.SessionID || o.made != 1 || n.count() != 1 {
		t.Fatalf("replay: %+v %v made %d creates %d", again, err, o.made, n.count())
	}
}

func TestWithoutTheSwitchAnOpenCodeProjectAgentIsRefusedAsBeforeAndNothingIsMade(t *testing.T) {
	e, f, o, n := ocEnv(t)
	e.cc.SetOpenCodeInWorkspaces(false)
	_, err := e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-ocag-0003"})
	if err == nil || !strings.Contains(err.Error(), "workspace_opencode_not_wired") || o.made != 0 || n.count() != 0 || f.n() != 0 {
		t.Fatalf("%v; made %d creates %d", err, o.made, n.count())
	}
}

func TestAnOpenCodeSessionByRootOnATemplatedRootIsStillRefusedAndSaysWhere(t *testing.T) {
	e, _, o, n := ocEnv(t)
	_, err := e.create(args{Harness: "opencode", Root: boundRoot, IdempotencyKey: "key-ocag-0004"})
	if err == nil || !strings.Contains(err.Error(), "workspace_opencode_one_agent") || !strings.Contains(err.Error(), "project") || o.made != 0 || n.count() != 0 {
		t.Fatalf("%v", err)
	}
}

func TestARefusalOfTheWorkspaceSourceStartsNothingAndFreesTheKey(t *testing.T) {
	e, _, o, n := ocEnv(t)
	o.agentErr = &WorkspaceError{Reason: "workspace_quota"}
	_, err := e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-ocag-0005"})
	if codeOf(err) != "FORBIDDEN" || n.count() != 0 {
		t.Fatalf("%v creates %d", err, n.count())
	}
	o.agentErr = nil
	if _, err := e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-ocag-0005"}); err != nil {
		t.Fatalf("the key was not free again: %v", err)
	}
	// the workspace's OpenCode cannot be reached: a closed refusal, no native create
	o.cliErr = &WorkspaceError{Reason: "workspace_opencode_not_wired"}
	if _, err := e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-ocag-0006"}); err == nil || !strings.Contains(err.Error(), "workspace_opencode_not_wired") {
		t.Fatalf("no client: %v", err)
	}
}

func TestAnUnknownOutcomeOfTheNativeCreateIsNeverRetriedAndAWrongDirectoryIsNotUsed(t *testing.T) {
	e, _, _, n := ocEnv(t)
	n.fail = 500 // a definite refusal: nothing exists, the key is free again
	if _, err := e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-ocag-0007"}); err == nil || n.count() != 1 {
		t.Fatalf("%v creates %d", err, n.count())
	}
	n.fail, n.drop = 0, true // the connection ends with no answer: the session may exist
	if _, err := e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-ocag-0007"}); codeOf(err) != "UNKNOWN_OUTCOME" || n.count() != 2 {
		t.Fatalf("%v creates %d", err, n.count())
	}
	n.drop = false
	for i := 0; i < 2; i++ { // the same key answers the recorded outcome and POSTs nothing again
		_, err := e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-ocag-0007"})
		if codeOf(err) != "UNKNOWN_OUTCOME" || n.count() != 2 {
			t.Fatalf("retry %d: %v creates %d", i, err, n.count())
		}
	}
	n.dir = "/work/elsewhere"
	_, err := e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-ocag-0008"})
	if codeOf(err) != "UNKNOWN_OUTCOME" {
		t.Fatalf("a session in another directory: %v", err)
	}
}

func TestTheHourlyCapAndAModelAreCheckedBeforeAWorkspaceIsMade(t *testing.T) {
	e, _, o, _ := ocEnv(t)
	if _, err := e.create(args{Project: "api", Harness: "opencode", Model: "p/a", IdempotencyKey: "key-ocag-0009"}); err == nil || o.made != 0 {
		t.Fatalf("a model with no routing allowlist: %v made %d", err, o.made)
	}
	e2, _, o2, n2 := ocEnv(t)
	e2.cc.cfg.CreatePerHour = 1
	if _, err := e2.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-ocag-0010"}); err != nil {
		t.Fatal(err)
	}
	_, err := e2.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-ocag-0011"})
	if codeOf(err) != "SESSION_LIMIT" || o2.made != 1 || n2.count() != 1 {
		t.Fatalf("over the hourly cap: %v made %d creates %d", err, o2.made, n2.count())
	}
}

// FIX-3248 (#3260, B's P2-1): a create that fails half way leaves NOTHING THAT RUNS, and a retry with the same key takes the same workspace again instead of making another. My choice: the workspace is
// stopped on every failure before the native create (it holds no session yet; no removal path is built for it, so nothing is deleted that a person did not ask to delete) and is bound to the key in
// memory; the same key resumes it (start, same name). After the native create, an unknown outcome keeps the workspace running and the answer names it.
func TestAHalfWayCreateLeavesNothingRunningAndARetryTakesTheSameWorkspace(t *testing.T) {
	e, _, o, n := ocEnv(t)
	o.cliErr = &WorkspaceError{Reason: "workspace_opencode_not_wired"} // B's probe: the client of the workspace's OpenCode cannot be had
	for i := 0; i < 3; i++ {
		if _, err := e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-half-0001"}); err == nil {
			t.Fatal("a create with no OpenCode client answered")
		}
		if o.running {
			t.Fatalf("try %d left the workspace running", i)
		}
	}
	if o.made != 1 || o.resumed != 2 || o.stopped != 3 || n.count() != 0 {
		t.Fatalf("made %d resumed %d stopped %d native creates %d: a retry must take the workspace again, not make another", o.made, o.resumed, o.stopped, n.count())
	}
	o.cliErr = nil
	out, err := e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-half-0001"})
	if err != nil || out.SessionID == "" || o.made != 1 || !o.running || n.count() != 1 {
		t.Fatalf("the retry that works: %v made %d running %v creates %d", err, o.made, o.running, n.count())
	}
	// the binding ends with the success: another key is another agent
	if _, err := e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-half-0002"}); err != nil || o.made != 2 {
		t.Fatalf("another key: %v made %d", err, o.made)
	}
}

func TestADefiniteRefusalOfTheNativeCreateStopsTheWorkspaceAndTheRetryResumesIt(t *testing.T) {
	e, _, o, n := ocEnv(t)
	n.fail = 400
	if _, err := e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-half-0003"}); err == nil || o.running || o.stopped != 1 {
		t.Fatalf("%v running %v stopped %d", err, o.running, o.stopped)
	}
	n.fail = 0
	if _, err := e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-half-0003"}); err != nil || o.made != 1 || o.resumed != 1 {
		t.Fatalf("retry: %v made %d resumed %d", err, o.made, o.resumed)
	}
}

func TestAnUnknownOutcomeKeepsTheWorkspaceRunningAndNamesIt(t *testing.T) {
	e, _, o, n := ocEnv(t)
	n.drop = true
	_, err := e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-half-0004"})
	if codeOf(err) != "UNKNOWN_OUTCOME" || !o.running || o.stopped != 0 || !strings.Contains(err.Error(), "turing") {
		t.Fatalf("%v running %v stopped %d", err, o.running, o.stopped)
	}
}

func TestAWorkspaceThatIsGoneIsNotResumedAndTheNextTryIsFresh(t *testing.T) {
	e, _, o, _ := ocEnv(t)
	o.cliErr = &WorkspaceError{Reason: "workspace_opencode_not_wired"}
	_, _ = e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-half-0005"})
	o.cliErr, o.gone = nil, true
	if _, err := e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-half-0005"}); err == nil {
		t.Fatal("a workspace that is gone was taken")
	}
	o.gone = false
	if _, err := e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-half-0005"}); err != nil || o.made != 2 {
		t.Fatalf("after the refusal the key starts fresh: %v made %d", err, o.made)
	}
}

// P3-1: the answer says that prompts to this session come with the next part; P3-2 (L7): a model that was asked for and is not kept says so
func TestTheAnswerSaysPromptsComeWithTheNextPartAndAModelIsSaidNotKept(t *testing.T) {
	e, _, _, _ := ocEnv(t)
	e.s.Routing = &RoutingConfig{AllowedModels: []string{"p/a"}, DefaultModel: "p/a"}
	out, err := e.create(args{Project: "api", Harness: "opencode", Model: "p/a", IdempotencyKey: "key-half-0006"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Note, "next part") || out.ModelNote == "" || out.Model != "" {
		t.Fatalf("note %q model %q model_note %q", out.Note, out.Model, out.ModelNote)
	}
}

// P3-2 (L5): the hourly cap is looked at AGAIN under the create slot: two creates that both passed the first look, the second waits for the slot and is refused, its workspace stopped and held
func TestTheHourlyCapIsReadAgainUnderTheSlot(t *testing.T) {
	e, _, o, n := ocEnv(t)
	e.cc.cfg.CreatePerHour = 1
	o.meet = make(chan struct{}) // both creates are past the first look at the cap before either takes the slot
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-slot-000" + string(rune('1'+i))})
		}()
	}
	wg.Wait()
	ok, refused := 0, 0
	for _, err := range errs {
		if err == nil {
			ok++
		} else if codeOf(err) == "SESSION_LIMIT" {
			refused++
		}
	}
	if ok != 1 || refused != 1 || n.count() != 1 || o.stopped != 1 {
		t.Fatalf("ok %d refused %d native creates %d stopped %d: %v", ok, refused, n.count(), o.stopped, errs)
	}
}
