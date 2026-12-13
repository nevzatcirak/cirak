package docker

import (
	"context"
	"encoding/json"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// maxExecInspects bounds how many foreign exec instances are inspected one by one; more than that is a pile that blocks without being counted exactly.
const maxExecInspects = 64

// Attached counts the exec instances of a running workspace's container that the runner did not start (ADR-038 6.1, "an attached human"): the container's inspect lists its exec
// instances, the runner's own are known from its spawner, and each other one that still runs counts. An instance that cannot be inspected counts too (it is assumed to be a human). reliable
// is false when the daemon's inspect has no ExecIDs key at all (it cannot list them: U4); a stopped container has none. More than maxExecInspects instances block without being inspected.
func (p *Provider) Attached(ctx context.Context, id workspace.ID) (n int, reliable bool, err error) {
	if _, err := p.known(ctx, id); err != nil {
		return 0, false, err
	}
	if err := p.verify(ctx); err != nil {
		return 0, false, err
	}
	c, err := p.eng.InspectContainer(ctx, ContainerName(id))
	if err != nil {
		return 0, false, fail(err)
	}
	if stateOf(c.State.Status) != workspace.StatusRunning {
		return 0, true, nil
	}
	if c.ExecIDs == nil {
		return 0, false, nil
	}
	var ids []string
	if err := json.Unmarshal(c.ExecIDs, &ids); err != nil {
		return 0, false, nil // not a list: the daemon's answer is not understood
	}
	own := p.ownSnapshot()
	var foreign []string
	for _, x := range ids {
		if _, mine := own[x]; !mine {
			foreign = append(foreign, x)
		}
	}
	if len(foreign) > maxExecInspects {
		return len(foreign), true, nil
	}
	for _, x := range foreign {
		if !reExecID.MatchString(x) {
			n++ // a name the daemon would not give: assumed to be a human
			continue
		}
		i, err := p.eng.InspectExec(ctx, x)
		if err != nil {
			n++ // an instance the daemon lists and then cannot show: assumed to be a human
			continue
		}
		if i.Running {
			n++
		}
	}
	return n, true, nil
}

func (p *Provider) ownSnapshot() map[string]struct{} {
	p.ownMu.Lock()
	defer p.ownMu.Unlock()
	out := make(map[string]struct{}, len(p.own))
	for k := range p.own {
		out[k] = struct{}{}
	}
	return out
}

func (p *Provider) ownAdd(id string) {
	p.ownMu.Lock()
	defer p.ownMu.Unlock()
	if p.own == nil {
		p.own = map[string]struct{}{}
	}
	p.own[id] = struct{}{}
}

func (p *Provider) ownDrop(id string) {
	p.ownMu.Lock()
	defer p.ownMu.Unlock()
	delete(p.own, id)
}
