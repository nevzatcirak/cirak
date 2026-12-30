package main

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"time"

	"github.com/nevzatcirak/cirak/internal/overlay"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/kubernetes"
	"github.com/nevzatcirak/cirak/internal/workspace/seed"
)

// K8S-6 (task #2660, D197): the seed of a Kubernetes workspace. DQ-2633-1 (a): the Bridge's own clone goes into the pod as a tar stream over pods/exec (kubernetes.SeedTree), so the pod
// runs before it is seeded; the seeder starts it itself, below the lifecycle, whose start guard (kubeSeedStartGuard) holds every other start of a bound workspace until the seed is done.
// DQ-2633-2 (a): the marker (copying, done), the layout and the agents are the registry's, never a file of the pod.

// podSeeder is what the seed needs of the provider.
type podSeeder interface {
	Start(ctx context.Context, id workspace.ID) error
	SeedTree(ctx context.Context, id workspace.ID, dir, agent string, maxBytes int64) error
}

func kubeSeeder(store *overlay.Store, p podSeeder, maxBytes int64, state string, refresh func(context.Context, string, projects.Remote) (time.Duration, error)) *workspaceSeeder {
	k := &kubeSeed{store: store, p: p, max: maxBytes, state: filepath.Clean(state)}
	return &workspaceSeeder{seed: k.seed, neverStarted: k.neverStarted, seeded: k.seeded, refresh: refresh, layout2: true, layout: k.layout, agents: k.agents, addAgent: k.addAgent}
}

type kubeSeed struct {
	store *overlay.Store
	p     podSeeder
	max   int64
	state string
}

// idOf is the workspace of a seed request's directory: exactly <state>/<id>.
func (k *kubeSeed) idOf(dir string) (workspace.ID, bool) {
	id := filepath.Base(dir)
	if filepath.Dir(dir) != k.state || !workspace.ValidID(id) {
		return "", false
	}
	return workspace.ID(id), true
}

func (k *kubeSeed) record(id workspace.ID) (overlay.WorkspaceRecord, error) {
	recs, err := k.store.WorkspaceRecords()
	if err != nil {
		return overlay.WorkspaceRecord{}, err
	}
	for _, r := range recs {
		if r.ID == string(id) {
			return r, nil
		}
	}
	return overlay.WorkspaceRecord{}, errors.New("no such workspace")
}

func (k *kubeSeed) recordOf(dir string) (overlay.WorkspaceRecord, error) {
	id, ok := k.idOf(dir)
	if !ok {
		return overlay.WorkspaceRecord{}, errors.New("not a workspace directory")
	}
	return k.record(id)
}

// seedWord is the closed word of a stream's refusal; anything else is seed_failed.
func seedWord(err error) error {
	var ke *kubernetes.SeedError
	if errors.As(err, &ke) {
		return &seed.Error{Reason: ke.Reason}
	}
	return &seed.Error{Reason: seed.ReasonFailed}
}

func (k *kubeSeed) seed(ctx context.Context, req seed.Request) error {
	id, ok := k.idOf(req.Dir)
	if !ok || req.Agent != "" && !seed.ValidAgent(req.Agent) {
		return &seed.Error{Reason: seed.ReasonInvalid}
	}
	layout, agents := 0, []string(nil)
	if req.Agent != "" {
		layout, agents = 2, []string{req.Agent}
	}
	if err := k.store.SetWorkspaceSeed(ctx, string(id), "copying", layout, agents); err != nil {
		return &seed.Error{Reason: seed.ReasonMarker}
	}
	if err := k.p.Start(ctx, id); err != nil {
		return &seed.Error{Reason: seed.ReasonFailed}
	}
	if err := k.p.SeedTree(ctx, id, req.Source, req.Agent, k.max); err != nil {
		return seedWord(err)
	}
	if err := k.store.SetWorkspaceSeed(ctx, string(id), "done", layout, agents); err != nil {
		return &seed.Error{Reason: seed.ReasonMarker}
	}
	return nil
}

// neverStarted says whether the workspace may still be seeded: no seed has begun. A seed that began and did not finish is not begun again (its /work is not empty): the closed answer.
func (k *kubeSeed) neverStarted(_ context.Context, id workspace.ID) (bool, error) {
	r, err := k.record(id)
	if err != nil {
		return false, err
	}
	return r.Seed == "", nil
}

func (k *kubeSeed) seeded(dir string) (bool, error) {
	r, err := k.recordOf(dir)
	if err != nil {
		return false, err
	}
	return r.Seed == "done", nil
}

func (k *kubeSeed) layout(dir string) (int, error) {
	r, err := k.recordOf(dir)
	if err != nil {
		return 0, err
	}
	if r.Layout == 0 {
		return 1, nil
	}
	return r.Layout, nil
}

func (k *kubeSeed) agents(dir string) ([]string, error) {
	r, err := k.recordOf(dir)
	if err != nil {
		return nil, err
	}
	return slices.Clone(r.Agents), nil
}

// addAgent streams the clone into /work/<agent> of the running pod and adds the agent to the registry; an agent the registry has, or whose directory is there, is agent_exists.
func (k *kubeSeed) addAgent(ctx context.Context, req seed.AgentRequest) error {
	id, ok := k.idOf(req.Dir)
	if !ok || !seed.ValidAgent(req.Agent) {
		return &seed.Error{Reason: seed.ReasonInvalid}
	}
	r, err := k.record(id)
	if err != nil || r.Seed != "done" || r.Layout != 2 {
		return &seed.Error{Reason: seed.ReasonInvalid}
	}
	if slices.Contains(r.Agents, req.Agent) {
		return &seed.Error{Reason: seed.ReasonAgentExists}
	}
	if err := k.p.SeedTree(ctx, id, req.Source, req.Agent, k.max); err != nil {
		var ke *kubernetes.SeedError
		if errors.As(err, &ke) && ke.Reason == seed.ReasonNotEmpty {
			return &seed.Error{Reason: seed.ReasonAgentExists}
		}
		return seedWord(err)
	}
	if err := k.store.SetWorkspaceSeed(ctx, string(id), "done", 2, append(slices.Clone(r.Agents), req.Agent)); err != nil {
		return &seed.Error{Reason: seed.ReasonMarker}
	}
	return nil
}
