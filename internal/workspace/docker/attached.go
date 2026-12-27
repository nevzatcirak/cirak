package docker

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wsagent"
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
	n += p.codeOpenN(id) // CS2: an open editor is use: it keeps the workspace (a code-server nobody is connected to does not)
	if p.agentUntrusted(id, c) {
		return n, true, nil
	}
	return p.agentAttached(ctx, id, n)
}

// agentUntrusted is true for a container this Bridge made whose parts folder is not the configured one: the agent inside it is the one of ANOTHER release (LIVE-23-D, task #2122, LIVE-6).
// Before HOTFIX-HOLDER (#1930) that agent counted the container's own main process as a Claude, so such a workspace had one attached human for ever and was never stopped for idleness (33 h on
// a real host). Its answer is not asked and not believed; the exec listing, the editor and the Bridge's own runs and guard (the manager's evidence) still decide. A container that is not
// ours, or a Bridge with no parts folder, is left to the agent as before.
func (p *Provider) agentUntrusted(id workspace.ID, c containerInfo) bool {
	return p.cfg.AppsDir != "" && p.ours(id, c) && p.partsOld(c)
}

// agentAttached adds the agent's answer to the exec count (AG1, DQ1: the attached-human signal is the same answer): in a workspace whose template
// enables the agent, a claude anywhere in the container is an attached human, and an agent that cannot answer freshly makes the signal unreliable.
// A workspace without the agent (it cannot run Claude either) keeps the exec listing.
func (p *Provider) agentAttached(ctx context.Context, id workspace.ID, n int) (int, bool, error) {
	r, err := p.known(ctx, id)
	if err != nil {
		return 0, false, err
	}
	if tpl, ok := p.cfg.Templates.Lookup(r.Template); !ok || !tpl.Apps.Agent {
		return n, true, nil
	}
	h, err := p.agentCheck(id).Holders(ctx, "/")
	switch {
	case err == nil:
		return n, true, nil
	case errors.Is(err, wsagent.ErrHeld):
		return n + h, true, nil
	}
	return n, false, nil
}

func (p *Provider) ownSnapshot() map[string]struct{} {
	p.ownMu.Lock()
	defer p.ownMu.Unlock()
	out := make(map[string]struct{}, len(p.own))
	for k := range p.own {
		out[k] = struct{}{}
	}
	p.relayMu.Lock()
	defer p.relayMu.Unlock()
	for k := range p.relaySet { // A3 UP2: a relay exec stays ours after it ended, so a daemon that forgot it never makes it a human
		out[k] = struct{}{}
	}
	return out
}

// execKind says what the Bridge started an exec for. The zero value is a service exec: a new kind of exec is closed until it is made a run on purpose (review #1768 P2-1).
type execKind uint8

const (
	execService execKind = iota // a relay, the agent, a probe, code-server, OpenCode, a connect shell: its root process only
	execRun                     // a Claude run, started by the Claude spawner (claude.go): its whole tree
)

// ownLive is the execs the Bridge has made and not yet seen end, with their kinds (the ended relays that only stay ours for the human count are not in it).
func (p *Provider) ownLive() map[string]execKind {
	p.ownMu.Lock()
	defer p.ownMu.Unlock()
	out := make(map[string]execKind, len(p.own))
	for k := range p.own {
		out[k] = p.ownRun[k]
	}
	return out
}

// ownAddRun is ownAdd for a Claude run: the one place an exec becomes a run (a test pins that it is the only one).
func (p *Provider) ownAddRun(id string) {
	p.ownAdd(id)
	p.ownMu.Lock()
	defer p.ownMu.Unlock()
	if p.ownRun == nil {
		p.ownRun = map[string]execKind{}
	}
	p.ownRun[id] = execRun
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
	delete(p.ownRun, id)
}
