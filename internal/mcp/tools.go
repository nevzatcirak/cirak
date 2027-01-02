package mcp

import (
	"context"
	"encoding/json"
	"reflect"
	"strconv"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/repository"
)

type EmptyInput struct{}
type SessionInput struct {
	SessionID string `json:"session_id"`
}
type ExecutionInput struct {
	ExecutionID string `json:"execution_id"`
}

// WaitInput is the wait_execution input (ADR-034 S1, D53). timeout_s is 1..25 (the Bridge's HTTP write deadline is 30 s) and defaults to 25;
// until is terminal or attention and defaults to attention.
type WaitInput struct {
	ExecutionID string `json:"execution_id"`
	TimeoutS    int    `json:"timeout_s,omitempty"`
	Until       string `json:"until,omitempty"`
}

// WaitOutput is the wait_execution result: the execution status object plus why the call returned. It never carries messages.
type WaitOutput struct {
	Execution execution.Execution `json:"execution"`
	Wait      execution.WaitInfo  `json:"wait"`
}

// ReplyPermissionInput is the whole input of reply_permission (ADR-024 section 4): four
// properties, additionalProperties false, supersedes the only optional one.
type ReplyPermissionInput struct {
	ExecutionID  string `json:"execution_id"`
	PermissionID string `json:"permission_id"`
	Decision     string `json:"decision"`
	Supersedes   string `json:"supersedes,omitempty"`
}
type PromptInput struct {
	SessionID      string `json:"session_id"`
	Prompt         string `json:"prompt"`
	IdempotencyKey string `json:"idempotency_key"`
	// ADR-030 S2: exact provider/model and visible primary agent; both are optional (the configured
	// default is used) and are always sent explicitly when a routing list is configured. The guidance text is a `jsonschema` tag:
	// jsonschema-go reads only that tag for the advertised description (a `description` tag is silently ignored; SCHEMA-DESC).
	Model string `json:"model,omitempty" jsonschema:"exact provider/model from harness.opencode.models for opencode:, or for claudecode: an exact model from harness.claude.models, or, when that is not set, one of default, opus, sonnet, haiku (a provider/model value for claudecode: is rejected server-side); omitted uses the configured default"`
	Agent string `json:"agent,omitempty" jsonschema:"exact visible primary agent from harness.opencode.agents (OpenCode only; a claudecode: session refuses agent); omitted uses the configured default"`
	// RUN-LIMITS (#2773): a lower limit for this one job; never above the session's own (get_session says them).
	MaxTurns   int `json:"max_turns,omitempty" jsonschema:"claudecode: only; at most this many turns for this one prompt, never above the session's own limit that get_session tells; omitted uses the session's limit"`
	MaxMinutes int `json:"max_minutes,omitempty" jsonschema:"claudecode: only; at most this many minutes for this one prompt, never above the session's own limit that get_session tells; omitted uses the session's limit"`
	// OC-ORPHAN (#3212): give up an assistant message of an OpenCode session that never ended, when the Bridge can prove it an orphan; refused as INVALID_INPUT for any other session.
	SettleOrphan bool `json:"settle_orphan,omitempty" jsonschema:"opencode: only; set it on the SAME prompt again when the refusal says an earlier answer of the session never ended and looks orphaned: the Bridge then gives that answer up (it checks again that this OpenCode server shows nothing running it, nothing was written for the no-progress bound, or for 30 minutes when a tool call of it still shows running, and no question is pending; it cannot see a turn that another OpenCode process runs) and sends the prompt; OpenCode offers no proof that a process its tool started is dead"`
}

// HistoryInput is the read_session_history input. ADR-034 S3 (D53): limit defaults to 5 (1..200) and parts to text_only (text and
// reasoning parts plus the tool name and status; parts=all is the raw native shape, an explicit opt-in).
type HistoryInput struct {
	SessionID string `json:"session_id"`
	Limit     int    `json:"limit,omitempty"`
	Before    string `json:"before,omitempty"`
	Parts     string `json:"parts,omitempty"`
}

// ProjectPlace is a project session's place (SHOW-PROJ, D138). Agent is absent when it is not known (a layout that could not be read, work/ itself); Path is "" at the agent's clone's root.
type ProjectPlace struct {
	Name      string `json:"name"`
	Workspace string `json:"workspace"`
	Agent     string `json:"agent,omitempty"`
	Path      string `json:"path"`
}

type Session struct {
	Repository        *repository.Repository `json:"repository,omitempty"`
	Workspace         *repository.Workspace  `json:"workspace,omitempty"`
	ParentSessionID   string                 `json:"parent_session_id,omitempty"`
	HarnessInstanceID string                 `json:"harness_instance_id,omitempty"`
	NativeProjectID   string                 `json:"native_project_id,omitempty"`
	NativeWorkspaceID string                 `json:"native_workspace_id,omitempty"`
	NativeState       string                 `json:"native_state,omitempty"`
	SessionID         string                 `json:"session_id"`
	NativeID          string                 `json:"native_id"`
	Harness           string                 `json:"harness"`
	Directory         string                 `json:"directory"`
	Title             string                 `json:"title"`
	State             string                 `json:"state"`
	// WaitingInput accompanies state waiting_for_input (D70, Claude Code sessions only).
	WaitingInput *WaitingInput `json:"waiting_input,omitempty"`
	// GuardReason is "archive" only while a lifecycle reservation (ADR-022 5.1) is held: the
	// session reads submitting/running (the existing conservative value, no new state).
	GuardReason string `json:"guard_reason,omitempty"`

	// Rights is what a Claude Code session of a Docker workspace may do (WS-WRITE, D119): "read" or "work" (it may write files and run commands, the container being the only
	// boundary). get_session only; empty for a session that is not a workspace's.
	Rights string `json:"rights,omitempty"`
	// Limits is what a run of this session may use: turns and minutes (RUN-LIMITS, #2773). get_session of a Claude Code session only.
	Limits *execution.RunLimits `json:"limits,omitempty"`
	// Model is the model the agent of this session was last asked to use; ModelRan is the model of its last run that named one, as the harness said it, and ModelRanShort its readable form
	// ("Opus 5.6") made by a rule. Each is absent when it is not known: the asked model is never shown in place of the one that ran (MODEL-PER-AGENT-2). get_session of a Claude Code session only.
	Model         string `json:"model,omitempty"`
	ModelRan      string `json:"model_ran,omitempty"`
	ModelRanShort string `json:"model_ran_short,omitempty"`

	// Project is where a session of a project's workspace is (SHOW-PROJ, D138): the project, the workspace, the agent and the path below the project. Absent for every other session.
	// `directory` is unchanged; the clone root and the state directory are never told.
	Project *ProjectPlace `json:"project,omitempty"`

	// Instructions is the ADR-033 S4 block (absent/file/unsafe for AGENTS.md and CLAUDE.md), set by get_session only, only for a session whose directory
	// is exactly a registered project's root.
	Instructions *Instructions `json:"instructions,omitempty"`

	// NativeStateInferredFromAbsence is true when native_state "idle" was inferred
	// because the session is absent from a successful native status read of its
	// own directory. Omitted otherwise, including for an explicit native "idle".
	NativeStateInferredFromAbsence bool `json:"native_state_inferred_from_absence,omitempty"`

	// NativeUnfinishedMessage is true when the session's native history has an
	// assistant message without time.completed (F-5). Such a session is never
	// reported idle; send_prompt admission refuses it with SESSION_BUSY.
	NativeUnfinishedMessage bool `json:"native_unfinished_message,omitempty"`

	// PendingPermissionCount is set only by get_session, only while state is
	// waiting_for_permission (ADR-024 S1). A count, never request details.
	PendingPermissionCount *int `json:"pending_permission_count,omitempty"`
	// PendingPermissionNote (ASK-STUCK #3217) says what to do with a question that waits and has no id here: interrupt_execution refuses it, then stops the run. Only with a count above zero.
	PendingPermissionNote string `json:"pending_permission_note,omitempty"`

	// WaitingMessage is the session's waiting or held message (ADR-043, MSG-1): who left it, when, its size and where it is, never its text. get_session only.
	WaitingMessage *WaitingMessage `json:"waiting_message,omitempty"`

	// DeletePreview is set only by get_session, only for a session under a delete-mode root (ADR-036 S1 guard 6): a hint, never a
	// grant. Children the caller could not authorize are only counted.
	DeletePreview *DeletePreview `json:"delete_preview,omitempty"`
}
type Sessions struct {
	Sessions []Session `json:"sessions"`
	// Unavailable names a part of the answer that could not be read, and why (G2-CAT, task #2181). Absent when every part was read: an empty list with no entry here is a list that
	// was read and has nothing in it.
	Unavailable []Unavailable `json:"unavailable,omitempty"`
}
type History struct {
	NextCursor string             `json:"next_cursor,omitempty"`
	Messages   []opencode.Message `json:"messages"`
	// ADR-021 §5/§9, Claude Code sessions only (omitted for OpenCode).
	Source           string     `json:"source,omitempty"`
	HistoryComplete  *bool      `json:"history_complete,omitempty"`
	FirstRecordedAt  *time.Time `json:"first_recorded_at,omitempty"`
	HistoryTruncated *bool      `json:"history_truncated,omitempty"`
	// threads is the thread of each Claude record message (ADR-041 T1), in the order of Messages; never serialized. The record projection leaves Thread out, so
	// the final-text extractor gets it here (review #1522 P2-1).
	threads []string
}

// WaitingInput is the D70 block of a Claude session that is waiting for an answer: the question its native transcript ends with (redacted, capped), when it was asked and
// how long ago. Cirak never answers it. It is present only with state waiting_for_input.
type WaitingInput struct {
	Question   string `json:"question"`
	AskedAt    string `json:"asked_at,omitempty"`
	AgeSeconds int64  `json:"age_seconds"`
	Source     string `json:"source"`
}

type Result struct {
	Execution execution.Execution `json:"execution"`
	Messages  []opencode.Message  `json:"messages"`
}

func nonnil[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

// SDK inference supplies strict object schemas. Raw native parts/errors retain
// their upstream JSON shape rather than being misrepresented as base64 bytes.
func schema[T any]() *jsonschema.Schema {
	s, err := jsonschema.For[T](&jsonschema.ForOptions{TypeSchemas: map[reflect.Type]*jsonschema.Schema{reflect.TypeFor[json.RawMessage](): {}}})
	if err != nil {
		panic(err)
	}
	return s
}
func register[I, O any](server *sdk.Server, bridge *Server, name, description string, convert func(I) args) {
	input := schema[I]()
	for key, p := range input.Properties {
		switch key {
		case "session_id", "confirm_session_id":
			// ADR-021 §9: an anyOf of the two harness patterns. The Claude pattern is the
			// lowercase 8-4-4-4-12 UUID. Accepting the shape is not serving it: a
			// claudecode: ID is refused at execution until the adapter is wired.
			p.AnyOf = []*jsonschema.Schema{{Pattern: `^opencode:ses[A-Za-z0-9_-]+$`}, {Pattern: claudeSessionPattern}}
			p.MaxLength = intp(265)
		case "root":
			p.MaxLength = intp(maxCatalogRootBytes)
		case "state":
			p.Enum = stateFilterEnum()
		case "updated_since":
			p.MaxLength = intp(40)
		case "harness_name":
			p.Pattern = harnessNamePattern.String()
		case "harness":
			p.Enum = []any{"opencode", "claudecode"}
		case "subdirectory":
			p.MaxLength = intp(maxCreateSubdir)
		case "title":
			p.MinLength = intp(1)
			p.MaxLength = intp(maxCreateTitle)
		case "short_job":
			p.MinLength = intp(1)
			p.MaxLength = intp(MaxShortJob)
		case "execution_id":
			p.MinLength = intp(1)
		case "timeout_s":
			p.Minimum, p.Maximum = floatp(1), floatp(float64(maxWaitSeconds))
			p.Default = json.RawMessage(strconv.Itoa(maxWaitSeconds))
		case "until":
			p.Enum = []any{execution.WaitTerminal, execution.WaitAttention}
			p.Default = json.RawMessage(`"attention"`)
		case "view":
			p.Enum = []any{ResultViewSummary, ResultViewFinalText, ResultViewFull}
			p.Default = json.RawMessage(`"summary"`)
		case "max_bytes":
			p.Minimum, p.Maximum = floatp(resultMinBytes), floatp(resultMaxBytes)
			p.Default = json.RawMessage(strconv.Itoa(resultDefaultBytes))
		case "cursor":
			p.MaxLength = intp(resultCursorMax)
		case "name":
			// ADR-033 S2: the project name becomes the directory <clone_root>/<name>; the closed shape of projects.ValidName.
			p.Pattern = `^[a-z0-9][a-z0-9._-]{0,63}$`
			p.MinLength = intp(1)
			p.MaxLength = intp(64)
		case "remote":
			// <org>/<repo> or github.com/<org>/<repo>(.git): a closed character set with no scheme, @, :, ?, # or space; the service validates the rest.
			p.Pattern = `^[A-Za-z0-9._/-]{3,200}$`
			p.MaxLength = intp(projects.MaxRemoteInput)
		case "harnesses":
			p.MaxItems = intp(2)
			p.UniqueItems = true
			if p.Items != nil {
				p.Items.Enum = []any{projects.HarnessOpenCode, projects.HarnessClaude}
			}
		case "prompt":
			p.MinLength = intp(1)
			p.MaxLength = intp(32768)
		case "idempotency_key":
			p.MinLength = intp(8)
			p.MaxLength = intp(128)
		case "type":
			// D168: the branch type of publish_branch, a closed list (the service checks it again)
			for _, t := range PublishTypes {
				p.Enum = append(p.Enum, t)
			}
		case "pull_request":
			// PUB-2 (ADR-022 A3 section 5): the bounds of the title and body, re-checked by the service (which also refuses a line break, a control character and an @ mention)
			if t := p.Properties["title"]; t != nil {
				t.MinLength, t.MaxLength = intp(1), intp(200)
			}
			if b := p.Properties["body"]; b != nil {
				b.MaxLength = intp(8 << 10)
			}
		case "model":
			// ADR-030 S2/S3: the one input serves both harnesses. OpenCode is an exact
			// provider/model; Claude is an exact alias/full name. The server re-validates and
			// resolves it against the per-harness allowlist (and the live inventory for OpenCode).
			p.AnyOf = []*jsonschema.Schema{
				{Pattern: `^[A-Za-z0-9][A-Za-z0-9._:@+-]*/[A-Za-z0-9][A-Za-z0-9._:@+/-]*$`},
				{Pattern: `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`},
			}
			p.MaxLength = intp(128)
		case "agent":
			if name == "create_session" { // SHARE-1: an agent of a project's workspace, a directory name
				p.Pattern, p.MaxLength = agentName.String(), intp(16)
				break
			}
			p.Pattern = `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`
			p.MaxLength = intp(64)
		case "resources":
			// RESOURCES-BY-JOB (D227): each field's bounds in the schema, checked again by the call and by the Bridge against the project's ceiling
			for k, b := range map[string][2]int{"memory_mib": {minResMemoryMiB, maxResMemoryMiB}, "cpus": {1, maxResCPUs}, "agents": {1, maxResAgents}, "disk_gib": {1, maxResDiskGiB}} {
				if f := p.Properties[k]; f != nil {
					f.Minimum, f.Maximum = floatp(float64(b[0])), floatp(float64(b[1]))
				}
			}
		case "workspace":
			if name == "create_session" { // SPLIT-1: the name of a project's workspace, the same shape as an agent's
				p.Pattern, p.MaxLength = agentName.String(), intp(16)
			}
		case "confirm_tree_size":
			// ADR-036 guard 6: the live tree size, 1 to 200.
			p.Minimum, p.Maximum = floatp(1), floatp(deleteMaxNodes)
		case "permission_id":
			// ADR-024 section 4: native IDs start with per; closed pattern, no free text.
			p.Pattern = `^per[A-Za-z0-9_-]{1,125}$`
		case "decision":
			// No always, ever: the schema rejects any other value.
			p.Enum = []any{"reject", "allow_once"}
		case "supersedes":
			p.Pattern = `^[A-Za-z0-9_-]{22}$`
		case "limit":
			if name == "read_session_history" {
				p.Minimum, p.Maximum = floatp(1), floatp(historyMaxLimit)
				p.Default = json.RawMessage(strconv.Itoa(historyDefaultLimit))
			}
		case "parts":
			p.Enum = []any{historyPartsTextOnly, historyPartsAll}
			p.Default = json.RawMessage(`"` + historyPartsTextOnly + `"`)
		}
	}
	sdk.AddTool(server, &sdk.Tool{Name: name, Description: description, Annotations: toolAnnotations[name], InputSchema: input, OutputSchema: &jsonschema.Schema{Type: "object", AnyOf: []*jsonschema.Schema{schema[O](), schema[execution.Error]()}}}, func(ctx context.Context, _ *sdk.CallToolRequest, in I) (*sdk.CallToolResult, toolOutput[O], error) {
		a := convert(in)
		err := validateArgs(name, a)
		var value any
		if err == nil {
			value, err = bridge.call(ctx, name, a)
		} else if mutating(name) {
			// Schema-valid but rejected arguments still produce one audit line.
			bridge.audit(ctx, &auditRecord{tool: name}, a, nil, err)
		}
		if err != nil {
			e := envelope(err)
			return &sdk.CallToolResult{IsError: true}, toolOutput[O]{failure: e}, nil
		}
		out := value.(O)
		return nil, toolOutput[O]{success: &out}, nil
	})
}

// toolAnnotations are untrusted hints to the client (research section 3), never authority.
// reply_permission (ADR-024 section 8) is marked as a destructive, non-read-only mutation so a
// client that honours per-call approval asks a human first; the server cannot see whether it did.
var toolAnnotations = map[string]*sdk.ToolAnnotations{
	"reply_permission": {ReadOnlyHint: false, DestructiveHint: boolp(true), IdempotentHint: false, OpenWorldHint: boolp(false)},
	// ADR-036 guard 7: an irreversible native delete. Configure claude.ai per-call approval for it; the server cannot verify it.
	"delete_session": {ReadOnlyHint: false, DestructiveHint: boolp(true), IdempotentHint: false, OpenWorldHint: boolp(false)},
	// AGENT-DIFF: reads the agent's own copy in its container, writes nothing, reaches nothing outside.
	"get_agent_diff": {ReadOnlyHint: true, DestructiveHint: boolp(false), IdempotentHint: true, OpenWorldHint: boolp(false)},
}

func boolp(b bool) *bool        { return &b }
func intp(n int) *int           { return &n }
func floatp(f float64) *float64 { return &f }

// maxWaitSeconds is the longest wait_execution timeout_s (execution.MaxWait in whole seconds).
const maxWaitSeconds = int(execution.MaxWait / time.Second)

const claudeSessionPattern = `^claudecode:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`

// Keep the H1 success shape while declaring and validating structured failures.
type toolOutput[T any] struct {
	success *T
	failure *execution.Error
}

func (o toolOutput[T]) MarshalJSON() ([]byte, error) {
	if o.failure != nil {
		return json.Marshal(o.failure)
	}
	return json.Marshal(o.success)
}
