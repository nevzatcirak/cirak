package main

import (
	"time"

	"context"
	"errors"
	"github.com/nevzatcirak/cirak/internal/projects"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/workspace/seed"
)

// SHARE-1 (task #2012, ADR-022 A2 slice 3, D128, D139): several agents of a project in one workspace. The ensurer makes the first agent with the seed (layout 2, work/<agent>), copies
// more in with the seeder's addAgent, answers a layout 1 workspace (made before) as the one agent main, and says closed words for what it refuses.

type agentRig struct {
	*seedRig
	mu      sync.Mutex
	layout  map[string]int      // the state directory -> its layout (absent: 1)
	agents  map[string][]string // the state directory -> its agents
	plain   map[string][]string // the state directory -> names in work/ that are not agents (a plain directory, a file, a link)
	added   []seed.AgentRequest
	addErr  error
	spaceN  int
	subdirs []string
}

func newAgentRig(t *testing.T) *agentRig {
	t.Helper()
	r := &agentRig{seedRig: newSeedRig(t), layout: map[string]int{}, agents: map[string][]string{}, plain: map[string][]string{}}
	old := r.e.seeder.seed
	r.e.seeder.seed = func(ctx context.Context, q seed.Request) error {
		if err := old(ctx, q); err != nil {
			return err
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		if q.Agent != "" {
			r.layout[q.Dir], r.agents[q.Dir] = 2, []string{q.Agent}
		}
		return nil
	}
	sd := r.e.seeder
	sd.layout2 = true
	sd.layout = func(dir string) (int, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if l := r.layout[dir]; l != 0 {
			return l, nil
		}
		return 1, nil
	}
	sd.agents = func(dir string) ([]string, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		return append([]string(nil), r.agents[dir]...), nil
	}
	sd.addAgent = func(_ context.Context, q seed.AgentRequest) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.added = append(r.added, q)
		if r.addErr != nil {
			return r.addErr
		}
		r.agents[q.Dir] = append(r.agents[q.Dir], q.Agent)
		sort.Strings(r.agents[q.Dir])
		return q.Space() // the free-space check is the request's own
	}
	sd.space = func(ctx context.Context, _ workspace.ID) error { r.spaceN++; return ctx.Err() } // the free-space check honours its context, as the provider's does
	sd.workNames = func(dir string) ([]string, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		return append(append([]string(nil), r.agents[dir]...), r.plain[dir]...), nil
	}
	r.e.mkSub = func(work, sub string, _ docker.ACL) error { r.subdirs = append(r.subdirs, sub); return nil }
	return r
}

func (r *agentRig) dirOf() string {
	return "/var/lib/cirak/ws-state/" + string(workspaceIDFor("b1", seedProject))
}

// A workspace made now has the layout 2: the seed makes the first agent, `main` unless the caller named one, and the session's directory is that agent's.
func TestTheFirstOpenOfAProjectSeedsTheFirstAgentAndRunsInItsDirectory(t *testing.T) {
	r := newAgentRig(t)
	dir, id, got, err := r.e.workDirAgent(context.Background(), seedProject, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if q := r.reqs[0]; q.Agent != "main" {
		t.Errorf("the seed's first agent is %q, want main", q.Agent)
	}
	if want := r.dirOf() + "/work/main"; dir != want || got.agent != "main" || got.layout != 2 || id != workspaceIDFor("b1", seedProject) {
		t.Errorf("dir %q agent %q layout %d, want %q main 2", dir, got.agent, got.layout, want)
	}
	if len(r.added) != 0 {
		t.Errorf("the first agent was copied in as a second one: %v", r.added)
	}
	// the first agent can be named
	r2 := newAgentRig(t)
	if dir, _, got, err = r2.e.workDirAgent(context.Background(), seedProject, "docs", ""); err != nil || r2.reqs[0].Agent != "docs" || got.agent != "docs" || !strings.HasSuffix(dir, "/work/docs") {
		t.Errorf("named first agent: %q %+v %v (seed agent %q)", dir, got, err, r2.reqs[0].Agent)
	}
}

// No name is a new agent each time (a2, a3), a name that is an agent is that agent (no copy), a new name is a copy.
func TestAnAgentIsNewWhenNoNameIsGivenAndExistingWhenItsNameIsKnown(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	if _, _, _, err := r.e.workDirAgent(ctx, seedProject, "", ""); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"nightingale", "cezeri"} {
		dir, _, got, err := r.e.workDirAgent(ctx, seedProject, "", "")
		if err != nil || got.agent != want || !strings.HasSuffix(dir, "/work/"+want) {
			t.Fatalf("call %d: %q %+v %v, want a new agent %s", i, dir, got, err, want)
		}
	}
	if len(r.added) != 2 || r.added[0].Agent != "nightingale" || r.added[1].Agent != "cezeri" {
		t.Fatalf("copies %v", r.added)
	}
	q := r.added[0]
	if q.Dir != r.dirOf() || q.Source != seedProject || q.Remote.URL() != "https://github.com/acme/api.git" || q.ContainerUID != 437680 || q.Space == nil {
		t.Errorf("the copy's request: %+v", q)
	}
	// an agent that exists: the same directory, a subdirectory below it, no copy
	n := len(r.added)
	dir, _, got, err := r.e.workDirAgent(ctx, seedProject, "nightingale", "pkg/x")
	if err != nil || got.agent != "nightingale" || !strings.HasSuffix(dir, "/work/nightingale/pkg/x") || len(r.added) != n {
		t.Errorf("an existing agent: %q %+v %v, copies %d", dir, got, err, len(r.added))
	}
	if last := r.subdirs[len(r.subdirs)-1]; last != "nightingale/pkg/x" {
		t.Errorf("the subdirectory is made as %q, want nightingale/pkg/x", last)
	}
	// a new name is copied in
	if dir, _, got, err = r.e.workDirAgent(ctx, seedProject, "docs", ""); err != nil || got.agent != "docs" || !strings.HasSuffix(dir, "/work/docs") || len(r.added) != n+1 || r.added[n].Agent != "docs" {
		t.Errorf("a new name: %q %+v %v", dir, got, err)
	}
	if r.spaceN == 0 {
		t.Error("the free-space check was never asked")
	}
}

// A workspace made before has the layout 1: the one agent is main and its directory is work/ itself; another agent is refused, never copied.
func TestAWorkspaceMadeBeforeIsLayout1WithTheOneAgentMain(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	if _, _, _, err := r.e.workDirAgent(ctx, seedProject, "", ""); err != nil { // makes it, layout 2 ...
		t.Fatal(err)
	}
	delete(r.layout, r.dirOf()) // ... and now it is one that was made before: no layout file
	delete(r.agents, r.dirOf())
	dir, _, got, err := r.e.workDirAgent(ctx, seedProject, "", "sub")
	if err != nil || got.layout != 1 || got.agent != "main" || dir != r.dirOf()+"/work/sub" {
		t.Errorf("layout 1: %q %+v %v", dir, got, err)
	}
	if dir, _, got, err = r.e.workDirAgent(ctx, seedProject, "main", ""); err != nil || dir != r.dirOf()+"/work" {
		t.Errorf("layout 1 agent main: %q %v", dir, err)
	}
	_, _, _, err = r.e.workDirAgent(ctx, seedProject, "a2", "")
	var we *workspace.Error
	if !errors.As(err, &we) || we.Reason != workspace.ReasonAgentLayout || len(r.added) != 0 {
		t.Errorf("another agent in a layout 1 workspace: %v (copies %d)", err, len(r.added))
	}
}

// The closed words of a refused copy: the name is taken, the repository's own branch is `cirak`, and everything else (no space, a failed clone, a failed grant) is workspace_storage.
func TestARefusedCopyHasOneClosedWordAndNothingOfGitsText(t *testing.T) {
	for reason, want := range map[string]string{
		seed.ReasonAgentExists: workspace.ReasonAgentExists, seed.ReasonAgentBranch: workspace.ReasonAgentBranch,
		seed.ReasonNoSpace: workspace.ReasonStorage, seed.ReasonFailed: workspace.ReasonStorage, seed.ReasonTooLarge: workspace.ReasonStorage,
	} {
		r := newAgentRig(t)
		ctx := context.Background()
		if _, _, _, err := r.e.workDirAgent(ctx, seedProject, "", ""); err != nil {
			t.Fatal(err)
		}
		r.addErr = &seed.Error{Reason: reason}
		_, _, _, err := r.e.workDirAgent(ctx, seedProject, "a2", "")
		var we *workspace.Error
		if !errors.As(err, &we) || we.Reason != want {
			t.Errorf("%s: %v, want %s", reason, err, want)
		}
	}
	// an error that is not the seed's: storage, and the text never reaches the caller
	r := newAgentRig(t)
	ctx := context.Background()
	_, _, _, _ = r.e.workDirAgent(ctx, seedProject, "", "")
	r.addErr = errors.New("fatal: https://token@github.com/acme/api.git: /srv/secret")
	_, _, _, err := r.e.workDirAgent(ctx, seedProject, "a2", "")
	var we *workspace.Error
	if !errors.As(err, &we) || we.Reason != workspace.ReasonStorage || strings.Contains(err.Error(), "token") || strings.Contains(err.Error(), "/srv/secret") {
		t.Errorf("a foreign error: %v", err)
	}
}

// A name that is not an agent's, an agent on a root that is not a project's, and a build without sharing wired.
func TestAnAgentNameThatIsNotCleanAndAnAgentOnAnotherRootAreRefused(t *testing.T) {
	r := newAgentRig(t)
	for _, bad := range []string{"Main", "a b", "../x", "a/b", ".git", strings.Repeat("a", 17)} {
		_, _, _, err := r.e.workDirAgent(context.Background(), seedProject, bad, "")
		var we *workspace.Error
		if !errors.As(err, &we) || we.Reason != workspace.ReasonAgentName {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if len(r.reqs) != 0 {
		t.Errorf("a refused name made a workspace: %v", r.reqs)
	}
	_, _, _, err := r.e.workDirAgent(context.Background(), "/srv/py", "a2", "")
	var we *workspace.Error
	if !errors.As(err, &we) || we.Reason != workspace.ReasonAgentLayout {
		t.Errorf("an agent on a templated root: %v", err)
	}
	// a seeder that does not wire sharing: layout 1 and only main
	old := newSeedRig(t)
	if _, _, got, err := old.e.workDirAgent(context.Background(), seedProject, "", ""); err != nil || got.layout != 1 || got.agent != "main" || old.reqs[0].Agent != "" {
		t.Errorf("without sharing wired: %+v %v (seed agent %q)", got, err, old.reqs[0].Agent)
	}
}

// The view Chat is told: the agent and its directory in the container's own terms, with the branch of that agent's repository.
func TestTheProjectViewNamesTheAgentAndItsContainerDirectory(t *testing.T) {
	r := newAgentRig(t)
	cw := createWorkspaces{e: r.e}
	_, _, v, err := cw.ProjectAgentWorkDir(context.Background(), seedProject, "", "")
	if err != nil || v.Agent != "main" || v.Dir != "/work/main" {
		t.Fatalf("%+v %v", v, err)
	}
	_, _, v, err = cw.ProjectAgentWorkDir(context.Background(), seedProject, "", "pkg")
	if err != nil || v.Agent != "nightingale" || v.Dir != "/work/nightingale/pkg" {
		t.Errorf("%+v %v", v, err)
	}
}

// list_catalog's agents (ADR-022 A2 section 6): a layout 2 workspace lists its agents with their container directories, a layout 1 workspace the one agent main at /work, running comes from
// the provider's run slots, and a workspace whose layout cannot be read lists none.
func TestTheCatalogListsTheAgentsOfAWorkspaceAndWhichOnesRun(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, _, _, err := r.e.workDirAgent(ctx, seedProject, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	id := workspaceIDFor("b1", seedProject)
	running := func(w workspace.ID, dir string) bool { return w == id && dir == "/work/nightingale" }
	got := r.e.catalogAgents(running)(workspace.Record{ID: id})
	if len(got) != 3 || got[0].Name != "cezeri" || got[1].Name != "main" || got[2].Name != "nightingale" {
		t.Fatalf("agents %+v", got)
	}
	for _, a := range got {
		if a.Directory != "/work/"+a.Name || a.Running != (a.Name == "nightingale") {
			t.Errorf("agent %+v", a)
		}
	}
	delete(r.layout, r.dirOf()) // made before: layout 1
	got = r.e.catalogAgents(func(workspace.ID, string) bool { return true })(workspace.Record{ID: id})
	if len(got) != 1 || got[0].Name != "main" || got[0].Directory != "/work" || !got[0].Running {
		t.Errorf("layout 1: %+v", got)
	}
	r.e.seeder.layout = func(string) (int, error) { return 0, errors.New("unreadable") }
	if got = r.e.catalogAgents(nil)(workspace.Record{ID: id}); len(got) != 0 {
		t.Errorf("an unreadable layout lists %+v", got)
	}
}

// D139 DQ-11: the Bridge's clone is refreshed before each new agent's copy; when the refresh fails the copy is made from what is there, and the view says so.
func TestTheCloneIsRefreshedBeforeEachNewAgentsCopyAndAFailureStillCopies(t *testing.T) {
	var order []string
	failNext := false
	r := newAgentRig(t)
	r.withRefresh(func(_ context.Context, name string, _ projects.Remote) (time.Duration, error) {
		order = append(order, "refresh:"+name)
		if failNext {
			return 30 * time.Hour, &projects.Error{Code: "UPSTREAM_FAILURE", Reason: projects.ReasonRefreshFailed, Message: "git fetch failed: https://x:SECRET@github.com/acme/api.git"}
		}
		return 0, nil
	})
	add := r.e.seeder.addAgent
	r.e.seeder.addAgent = func(ctx context.Context, q seed.AgentRequest) error {
		order = append(order, "copy:"+q.Agent)
		return add(ctx, q)
	}
	ctx := context.Background()
	if _, _, _, err := r.e.workDirAgent(ctx, seedProject, "", ""); err != nil { // the first agent: the seed's own refresh
		t.Fatal(err)
	}
	order = nil
	if _, _, got, err := r.e.workDirAgent(ctx, seedProject, "", ""); err != nil || got.refreshFailed {
		t.Fatalf("nightingale: %+v %v", got, err)
	}
	failNext = true
	_, _, got, err := r.e.workDirAgent(ctx, seedProject, "", "")
	if err != nil || !got.refreshFailed || got.staleAge != 30*time.Hour || got.agent != "cezeri" {
		t.Fatalf("a refresh that failed stopped the copy or was not told: %+v %v", got, err)
	}
	if want := "refresh:api,copy:nightingale,refresh:api,copy:cezeri"; strings.Join(order, ",") != want {
		t.Errorf("the order is %q, want %q", strings.Join(order, ","), want)
	}
	// an agent that exists is not a copy: no refresh
	order = nil
	if _, _, _, err := r.e.workDirAgent(ctx, seedProject, "nightingale", ""); err != nil || len(order) != 0 {
		t.Errorf("an existing agent refreshed or copied: %v %v", order, err)
	}
}

// FIX-2023 (task #2033), planner's note 1: the free-space check has a context of its own. A refresh of the clone that takes longer than the ensure's bound must not leave the check with a
// context that has already ended (that was workspace_storage though nothing was wrong).
func TestASlowRefreshDoesNotEndTheSpaceCheckInStorage(t *testing.T) {
	r := newAgentRig(t)
	r.e.timeout = 60 * time.Millisecond
	r.withRefresh(func(context.Context, string, projects.Remote) (time.Duration, error) { return 0, nil })
	ctx := context.Background()
	if _, _, _, err := r.e.workDirAgent(ctx, seedProject, "", ""); err != nil {
		t.Fatal(err)
	}
	slow := r.e.seeder.refresh
	r.e.seeder.refresh = func(c context.Context, name string, rem projects.Remote) (time.Duration, error) {
		time.Sleep(120 * time.Millisecond) // longer than the ensure's own bound
		return slow(c, name, rem)
	}
	_, _, got, err := r.e.workDirAgent(ctx, seedProject, "", "")
	if err != nil || got.agent != "nightingale" {
		t.Fatalf("a slow refresh ended the copy: %+v %v", got, err)
	}
}

// P3-1 of #2027: a name that exists in work/ as anything (a plain directory, a file, a link) is not free: a create without a name skips it, so that one directory does not block every
// create until a person removes it.
func TestAPlainDirectoryUnderAFreeLookingNameDoesNotBlockACreateWithoutAName(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	if _, _, _, err := r.e.workDirAgent(ctx, seedProject, "", ""); err != nil {
		t.Fatal(err)
	}
	r.plain[r.dirOf()] = []string{"nightingale", "cezeri"} // the container made them; neither is an agent
	_, _, got, err := r.e.workDirAgent(ctx, seedProject, "", "")
	if err != nil || got.agent != "kindi" {
		t.Fatalf("a create without a name: %+v %v, want kindi", got, err)
	}
	// a name asked for that is taken by a plain directory is the seeder's refusal (agent_exists), not a guess
	r.addErr = &seed.Error{Reason: seed.ReasonAgentExists}
	_, _, _, err = r.e.workDirAgent(ctx, seedProject, "a3", "")
	var we *workspace.Error
	if !errors.As(err, &we) || we.Reason != workspace.ReasonAgentExists {
		t.Errorf("a named agent over a plain directory: %v", err)
	}
}

// P3-4 of #2027: two creates at the same moment without a name get two names (the root's lock holds the choice and the copy).
func TestTwoCreatesAtOnceWithoutANameGetTwoNames(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	if _, _, _, err := r.e.workDirAgent(ctx, seedProject, "", ""); err != nil {
		t.Fatal(err)
	}
	const n = 8
	var wg sync.WaitGroup
	names := make([]string, n)
	errs := make([]error, n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, _, got, err := r.e.workDirAgent(ctx, seedProject, "", "")
			names[i], errs[i] = got.agent, err
		}()
	}
	close(start)
	wg.Wait()
	seen := map[string]bool{}
	for i := range names {
		if errs[i] != nil || names[i] == "" || seen[names[i]] {
			t.Fatalf("create %d: %q %v (names so far %v)", i, names[i], errs[i], seen)
		}
		seen[names[i]] = true
	}
	if len(seen) != n {
		t.Errorf("%d names for %d creates: %v", len(seen), n, seen)
	}
}

// A work/ whose names cannot be listed is storage, and nothing is copied (the chooser never guesses a name).
func TestANamesListThatCannotBeReadEndsInStorageAndCopiesNothing(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	if _, _, _, err := r.e.workDirAgent(ctx, seedProject, "", ""); err != nil {
		t.Fatal(err)
	}
	r.e.seeder.workNames = func(string) ([]string, error) { return nil, errors.New("unreadable") }
	_, _, _, err := r.e.workDirAgent(ctx, seedProject, "", "")
	var we *workspace.Error
	if !errors.As(err, &we) || we.Reason != workspace.ReasonStorage || len(r.added) != 0 {
		t.Errorf("an unlistable work/: %v (copies %d)", err, len(r.added))
	}
}

// FIX-2343 (P3-1 of review #2369): several creates with no name at one moment, in one workspace, each get their own agent. The ensure of one root runs under the root's lock,
// so the second one sees the first one's directory; a copy that takes a while makes the window wide.
func TestSeveralCreatesWithNoNameAtOnceGetDifferentAgents(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	if _, _, _, err := r.e.workDirAgent(ctx, seedProject, "", ""); err != nil {
		t.Fatal(err)
	}
	slow := r.e.seeder.addAgent
	r.e.seeder.addAgent = func(c context.Context, q seed.AgentRequest) error {
		time.Sleep(5 * time.Millisecond) // between the choice of a name and the copy that makes it taken
		return slow(c, q)
	}
	const n = 6
	names := make(chan string, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, got, err := r.e.workDirAgent(ctx, seedProject, "", "")
			if err != nil {
				t.Error(err)
				return
			}
			names <- got.agent
		}()
	}
	wg.Wait()
	close(names)
	seen := map[string]bool{}
	for nm := range names {
		if seen[nm] {
			t.Errorf("two creates got the agent %q", nm)
		}
		seen[nm] = true
	}
	if len(seen) != n {
		t.Errorf("%d different agents for %d creates: %v", len(seen), n, seen)
	}
	copied := map[string]bool{}
	for _, q := range r.added {
		if copied[q.Agent] {
			t.Errorf("%q was copied in twice", q.Agent)
		}
		copied[q.Agent] = true
	}
}
