package mcp

import (
	"context"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// AgentModelRecord is where the model of an agent is kept (MODEL-PER-AGENT-2, D225): the record of #2884 (the workspace's record in the overlay). The key is the session's directory, as the Bridge
// itself holds it; an agent that has no record of its own (a session outside a project's workspace) has none and nothing is kept for it. Only the Bridge calls the writers: after a request
// was accepted, never from anything an agent or a tool argument names. It never decides anything and cannot refuse a request.
type AgentModelRecord interface {
	// AgentModel is the model the agent was last asked to use ("" when none is kept).
	AgentModel(dir string) string
	// KeepAgentModel keeps it, replacing an earlier one, and says whether it was kept: false for a directory that is no agent's record (a session opened by root, a layout 1 workspace) and when
	// the record could not be written.
	KeepAgentModel(ctx context.Context, dir, model string) bool
	// RanModel is the model the agent's last run really used ("" when it is not known); it is written by the runner's own hook, not by this package.
	RanModel(dir string) string
}

// promptModel decides the model a prompt runs with and where it came from: the one the prompt names (it then becomes the agent's, once the prompt is accepted), else the one the agent
// keeps, else none (the configured default). A kept model that the closed list no longer allows is ignored, never an error of this prompt: the prompt runs with the default.
func (s *Server) promptModel(dir, requested string) (asked, from string) {
	if requested != "" {
		return requested, claudecode.ModelFromPrompt
	}
	if s.AgentModels == nil {
		return "", ""
	}
	kept := s.AgentModels.AgentModel(dir)
	if kept == "" {
		kept = s.pendingModel(dir) // a create that could not keep its model: it holds for the first prompt only
	}
	if kept == "" {
		return "", ""
	}
	if _, e := s.resolveClaudeModel(kept); e != nil {
		return "", ""
	}
	return kept, claudecode.ModelFromAgent
}

// keepPromptModel keeps the model a prompt named as the agent's once the prompt was accepted (not a replay, not a refusal).
func (s *Server) keepPromptModel(ctx context.Context, dir, named string, x *execution.Execution, e error, replay bool) {
	if x != nil && e == nil && !replay && s.AgentModels != nil {
		s.takePendingModel(dir) // the first accepted prompt uses it up, whether or not it names one itself
		if named != "" {
			s.AgentModels.KeepAgentModel(ctx, dir, named)
		}
	}
}

// sessionModels tells the model the agent was asked to use and the one its last run really used, each only when the record knows it.
func (s *Server) sessionModels(dir string, out *Session) {
	if s.AgentModels == nil {
		return
	}
	out.Model = s.AgentModels.AgentModel(dir)
	if ran := s.AgentModels.RanModel(dir); ran != "" {
		out.ModelRan, out.ModelRanShort = ran, claudecode.ShortModelName(ran)
	}
}

// maxPendingModels bounds the models that hold for one first prompt only.
const maxPendingModels = 64

// holdModelOnce keeps, in memory and not in the record, the model a create was asked for where the record cannot keep it: the first prompt of that session uses it (model_from agent) and uses it up.
func (s *Server) holdModelOnce(dir, model string) {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	if s.pendingModels == nil {
		s.pendingModels = map[string]string{}
	}
	if _, ok := s.pendingModels[dir]; !ok && len(s.pendingModels) >= maxPendingModels {
		for k := range s.pendingModels { // the bound: one older one goes
			delete(s.pendingModels, k)
			break
		}
	}
	s.pendingModels[dir] = model
}

func (s *Server) pendingModel(dir string) string {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	return s.pendingModels[dir]
}

func (s *Server) takePendingModel(dir string) {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	delete(s.pendingModels, dir)
}
