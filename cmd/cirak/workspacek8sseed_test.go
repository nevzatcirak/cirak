package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/overlay"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/kubernetes"
	"github.com/nevzatcirak/cirak/internal/workspace/seed"
)

type fakePodSeed struct {
	calls  []string
	seedFn func(dir, agent string) error
}

func (f *fakePodSeed) Start(_ context.Context, id workspace.ID) error {
	f.calls = append(f.calls, "start "+string(id))
	return nil
}

func (f *fakePodSeed) SeedTree(_ context.Context, id workspace.ID, dir, agent string, max int64) error {
	f.calls = append(f.calls, "seed "+string(id)+" "+dir+" "+agent)
	if max != 1<<20 {
		return errors.New("the bound")
	}
	if f.seedFn != nil {
		return f.seedFn(dir, agent)
	}
	return nil
}

func k8sSeedStore(t *testing.T) *overlay.Store {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := overlay.Open(dir, overlay.Options{Writer: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.PutWorkspace(context.Background(), overlay.WorkspaceRecord{ID: k8sWS, Template: "t", Root: "/r/p", State: "stopped", Project: "p", ProjectRemote: "o/p", RootIno: 7,
		CreatedAt: time.Unix(1, 0).UTC(), UpdatedAt: time.Unix(1, 0).UTC()}); err != nil {
		t.Fatal(err)
	}
	return st
}

// K8S-6 (task #2660, D197): the seed of a Kubernetes workspace starts its pod (below the lifecycle, whose guard holds it until the seed is done), streams the Bridge's clone into /work/<agent>
// (SeedTree) and keeps the marker, the layout and the agents in the registry (DQ-2633-2 (a)): copying, then done. A refusal of the stream keeps its closed word and leaves the marker
// copying; one more agent goes to /work/<agent> of the running pod and is added to the registry.
func TestTheKubernetesSeedStreamsTheCloneAndKeepsTheMarkerInTheRegistry(t *testing.T) {
	st := k8sSeedStore(t)
	f := &fakePodSeed{}
	sd := kubeSeeder(st, f, 1<<20, "/state", nil)
	ctx := context.Background()
	dir := filepath.Join("/state", k8sWS)
	if never, err := sd.neverStarted(ctx, k8sWS); err != nil || !never {
		t.Fatalf("an unseeded workspace: %v %v", never, err)
	}
	if ok, err := sd.seeded(dir); err != nil || ok {
		t.Fatalf("seeded before: %v %v", ok, err)
	}
	if err := sd.seed(ctx, seed.Request{Dir: dir, Source: "/clones/p", Agent: "coder"}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.calls, "|") != "start "+k8sWS+"|seed "+k8sWS+" /clones/p coder" {
		t.Errorf("calls %q", f.calls)
	}
	if ok, _ := sd.seeded(dir); !ok {
		t.Error("not seeded after")
	}
	if l, _ := sd.layout(dir); l != 2 {
		t.Errorf("layout %d", l)
	}
	if a, _ := sd.agents(dir); strings.Join(a, ",") != "coder" {
		t.Errorf("agents %q", a)
	}
	if never, _ := sd.neverStarted(ctx, k8sWS); never {
		t.Error("a seeded workspace can be seeded again")
	}
	// one more agent
	f.calls = nil
	if err := sd.addAgent(ctx, seed.AgentRequest{Dir: dir, Source: "/clones/p", Agent: "tester"}); err != nil {
		t.Fatal(err)
	}
	if a, _ := sd.agents(dir); strings.Join(a, ",") != "coder,tester" || strings.Join(f.calls, "|") != "seed "+k8sWS+" /clones/p tester" {
		t.Errorf("agents %q calls %q", a, f.calls)
	}
	var se *seed.Error
	if err := sd.addAgent(ctx, seed.AgentRequest{Dir: dir, Source: "/clones/p", Agent: "tester"}); !errors.As(err, &se) || se.Reason != seed.ReasonAgentExists {
		t.Errorf("the same agent twice: %v", err)
	}
	f.seedFn = func(string, string) error { return &kubernetes.SeedError{Reason: seed.ReasonNotEmpty} }
	if err := sd.addAgent(ctx, seed.AgentRequest{Dir: dir, Source: "/clones/p", Agent: "other"}); !errors.As(err, &se) || se.Reason != seed.ReasonAgentExists {
		t.Errorf("an agent's directory that is there: %v", err)
	}
	if a, _ := sd.agents(dir); strings.Join(a, ",") != "coder,tester" {
		t.Errorf("a refused agent was added: %q", a)
	}
}

func TestAKubernetesSeedThatIsRefusedKeepsItsWordAndStaysCopying(t *testing.T) {
	st := k8sSeedStore(t)
	f := &fakePodSeed{seedFn: func(string, string) error { return &kubernetes.SeedError{Reason: seed.ReasonTooLarge} }}
	sd := kubeSeeder(st, f, 1<<20, "/state", nil)
	dir := filepath.Join("/state", k8sWS)
	var se *seed.Error
	if err := sd.seed(context.Background(), seed.Request{Dir: dir, Source: "/clones/p", Agent: "coder"}); !errors.As(err, &se) || se.Reason != seed.ReasonTooLarge {
		t.Fatalf("%v", err)
	}
	recs, _ := st.WorkspaceRecords()
	if len(recs) != 1 || recs[0].Seed != "copying" {
		t.Errorf("%+v", recs)
	}
	if ok, _ := sd.seeded(dir); ok {
		t.Error("seeded")
	}
	if never, err := sd.neverStarted(context.Background(), k8sWS); err != nil || never {
		t.Errorf("a seed that began is begun again: %v %v", never, err)
	}
	f.seedFn = func(string, string) error { return errors.New("the stream broke") }
	if err := sd.seed(context.Background(), seed.Request{Dir: dir, Source: "/clones/p"}); !errors.As(err, &se) || se.Reason != seed.ReasonFailed {
		t.Errorf("another error: %v", err)
	}
	for _, bad := range []string{"/state/ws_x", "/other/" + k8sWS, "/state/" + k8sWS + "/work"} {
		if err := sd.seed(context.Background(), seed.Request{Dir: bad, Source: "/clones/p"}); !errors.As(err, &se) || se.Reason != seed.ReasonInvalid {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

// The project seeder of a Kubernetes runtime is the stream into the pod, not the Docker copy into a host directory.
func TestTheProjectSeederOfAKubernetesRuntimeIsTheStream(t *testing.T) {
	st := k8sSeedStore(t)
	rt := &workspaceRuntime{provider: &kubeProvider{}, store: st, state: "/state"}
	sd := projectSeeder(rt, &projects.Config{CloneMaxBytes: 1 << 20}, "/usr/bin/git", 1000)
	if sd == nil || sd.addAgent == nil || sd.space != nil || sd.workNames != nil || sd.refresh == nil {
		t.Fatalf("%+v", sd)
	}
	if ok, err := sd.seeded("/state/" + k8sWS); err != nil || ok {
		t.Errorf("%v %v", ok, err)
	}
	// a seed without an agent is layout 1: the repository is /work itself
	f := &fakePodSeed{}
	st2 := k8sSeedStore(t)
	sd2 := kubeSeeder(st2, f, 1<<20, "/state", nil)
	if err := sd2.seed(context.Background(), seed.Request{Dir: "/state/" + k8sWS, Source: "/clones/p"}); err != nil {
		t.Fatal(err)
	}
	if l, err := sd2.layout("/state/" + k8sWS); err != nil || l != 1 {
		t.Errorf("layout %d %v", l, err)
	}
	if a, _ := sd2.agents("/state/" + k8sWS); len(a) != 0 || strings.Join(f.calls, "|") != "start "+k8sWS+"|seed "+k8sWS+" /clones/p " {
		t.Errorf("agents %q calls %q", a, f.calls)
	}
}
