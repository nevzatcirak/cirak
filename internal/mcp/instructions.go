package mcp

import (
	"fmt"
	"path/filepath"

	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/repository"
)

// ADR-033 S4 (D55 Q5): instruction files at the MCP layer. get_session and get_repository carry the two closed words for a registered project's root;
// send_prompt appends the harness's CONSTANT preamble to the first execution of a session of a project marked trust_instructions. Nothing here reads an
// instruction file: the words come from a bounded Lstat and the preamble is a compile-time constant (projects.Preamble).

// InstructionsRegistry is the projects registry as the instructions feature uses it (*projects.Registry).
type InstructionsRegistry interface {
	ProjectAt(dir, harness string) (name string, trusted, ok bool)
	ClaimFirst(session, key string) (ok, fresh bool)
	ReleaseFirst(session, key string)
}

// Instructions is the additive instructions block: each word is absent, file or unsafe.
type Instructions struct {
	AgentsMD string `json:"agents_md"`
	ClaudeMD string `json:"claude_md"`
}

// RepositoryView is get_repository's answer: the repository identity plus, for a registered project's repository, the instructions block.
type RepositoryView struct {
	ID              string        `json:"repository_id"`
	CommonDirectory string        `json:"common_directory"`
	DisplayName     string        `json:"display_name,omitempty"`
	Instructions    *Instructions `json:"instructions,omitempty"`
}

func (s *Server) instructionsRegistry() InstructionsRegistry {
	if s.Projects == nil || s.Projects.Instructions == nil {
		return nil
	}
	return s.Projects.Instructions
}

// instructionsAt is the block for a directory that is exactly a registered project's root (of that harness when set), or nil.
func (s *Server) instructionsAt(dir, harness string) *Instructions {
	reg := s.instructionsRegistry()
	if reg == nil {
		return nil
	}
	if _, _, ok := reg.ProjectAt(dir, harness); !ok {
		return nil
	}
	a, c := projects.InstructionFiles(dir)
	return &Instructions{AgentsMD: a, ClaudeMD: c}
}

func (s *Server) repositoryView(r repository.Repository) RepositoryView {
	v := RepositoryView{ID: r.ID, CommonDirectory: r.CommonDirectory, DisplayName: r.DisplayName}
	if filepath.Base(r.CommonDirectory) == ".git" {
		v.Instructions = s.instructionsAt(filepath.Dir(r.CommonDirectory), "")
	}
	return v
}

// firstPrompt returns the prompt to send: the operator's prompt, with the constant preamble appended when this is the first execution (by idempotency
// key) of a session in a registered project's root and the project is trusted. Every prompt of a project session records the first-execution flag, so a
// project trusted later never gets the preamble on a session that already ran. release gives a fresh claim back after a definite refusal.
func (s *Server) firstPrompt(dir, harness, session, prompt, key string, record *auditRecord) (string, func(error), error) {
	none := func(error) {}
	reg := s.instructionsRegistry()
	if reg == nil {
		return prompt, none, nil
	}
	_, trusted, ok := reg.ProjectAt(dir, harness)
	if !ok {
		return prompt, none, nil
	}
	first, fresh := reg.ClaimFirst(session, key)
	release := none
	if fresh {
		release = func(err error) {
			if err != nil && definiteRefusal(err) {
				reg.ReleaseFirst(session, key)
			}
		}
	}
	if !first || !trusted {
		return prompt, release, nil
	}
	out := projects.WithPreamble(prompt, harness)
	if len(out) > maxPrompt && len(prompt) <= maxPrompt {
		err := execution.Fail("INVALID_INPUT", fmt.Sprintf("the prompt plus the project's instruction preamble (%d bytes) exceeds %d bytes; shorten the prompt by %d bytes", len(out)-len(prompt), maxPrompt, len(out)-maxPrompt))
		release(err)
		return "", release, err
	}
	if record != nil {
		record.preamble = true
	}
	return out, release, nil
}

// definiteRefusal is an error after which nothing reached the harness: only the closed refusals decided before any native write (the input and
// session checks, the selection allowlist and its live read (MODEL_UNAVAILABLE, AGENT_UNAVAILABLE come from the validation that runs before admission),
// and the Claude worker's caps such as disk_low (SESSION_LIMIT, before the spawn)). Every other error (an unknown outcome, a timeout, an upstream failure)
// keeps the claim, so a prompt that may have run is never followed by a second preamble. A PRE_SUBMISSION_UNAVAILABLE execution is decided after
// send_prompt returned, on the execution itself, so it keeps the claim too (CONTRACTS, ADR-033 S4).
func definiteRefusal(err error) bool {
	switch envelope(err).Code {
	case "INVALID_INPUT", "SESSION_BUSY", "IDEMPOTENCY_CONFLICT", "MODEL_NOT_ALLOWED", "AGENT_NOT_ALLOWED", "FORBIDDEN", "NOT_FOUND",
		"SESSION_LIMIT", "MODEL_UNAVAILABLE", "AGENT_UNAVAILABLE":
		return true
	}
	return false
}

// maxPrompt is the send_prompt prompt bound (execution.Manager and the Claude adapter refuse a longer prompt).
const maxPrompt = 32768
