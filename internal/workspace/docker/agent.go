package docker

import (
	"bytes"
	"context"
	"errors"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wsagent"
)

// ADR-038 A1 AG1 (D86 item 2 DQ1): the host's single-writer scan does not see a container's processes (subordinate uids, the container's mount
// namespace), so a human's `claude --resume` in a code-server terminal is invisible to it. The workspace agent answers instead: cirak-ws-agent from
// the read-only volume (`apps.agent`), run as `holders <dir> <nonce>` over Engine exec (ADR-038 D67 Q3: Engine API exec in Docker mode until the dial-back agent), runs
// the shared claudecode.HolderScan over the workspace's own /proc. A Claude start, and the attached-human signal of 6.1, need a fresh answer.

// maxAgentStream bounds every byte the agent's exec sends (stdout and stderr together); the answer itself is at most wsagent.MaxAnswer.
const maxAgentStream = 64 << 10

// agentChannel is the Engine exec channel to one workspace's agent.
type agentChannel struct {
	p  *Provider
	id workspace.ID
}

// Ask runs the question as an exec of its own (recorded as the runner's, so it is never an attached human): no environment, no stdin, no TTY, from
// the root. The answer is stdout, bounded; stderr is read and dropped, the whole stream bounded by maxAgentStream; anything but exit 0 is no answer.
func (c agentChannel) Ask(ctx context.Context, dir, nonce string) ([]byte, error) {
	id, err := c.p.eng.CreateExec(ctx, ContainerName(c.id), ExecBody{AttachStdout: true, AttachStderr: true, Env: []string{}, WorkingDir: "/", Cmd: []string{AgentPath, "holders", dir, nonce}})
	if err != nil {
		return nil, fail(err)
	}
	c.p.ownAdd(id)
	defer c.p.ownDrop(id)
	conn, br, err := c.p.eng.StartExec(ctx, id)
	if err != nil {
		return nil, fail(err)
	}
	deadline := time.Now().Add(callTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	var out bytes.Buffer
	total := 0
	errLong := errors.New("docker: the agent's answer is over its bound")
	err = demux(br, func(stream byte, p []byte) error {
		if total += len(p); total > maxAgentStream { // stderr is dropped, but the stream as a whole is bounded too (review #1408 P3-4)
			return errLong
		}
		if stream == 1 {
			if out.Len()+len(p) > wsagent.MaxAnswer {
				return errLong
			}
			out.Write(p)
		}
		return nil
	})
	_ = conn.Close()
	if err != nil {
		return nil, err
	}
	i, err := c.p.eng.InspectExec(ctx, id)
	if err != nil || i.Running || i.ExitCode != 0 {
		return nil, errors.New("docker: the agent did not exit 0")
	}
	return out.Bytes(), nil
}

// agentCheck is the Bridge side for one workspace.
func (p *Provider) agentCheck(id workspace.ID) wsagent.Check {
	return wsagent.Check{Channel: agentChannel{p: p, id: id}}
}

// holderRefusal maps the agent's outcome onto the provider's closed reasons: found is workspace_session_held, every other refusal (no answer,
// malformed, stale, replayed, unknown) is workspace_agent_answer. Neither carries the agent's or the daemon's text.
func holderRefusal(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, wsagent.ErrHeld):
		return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonSessionHeld}
	}
	return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonAgentAnswer}
}
