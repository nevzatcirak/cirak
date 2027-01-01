package steps

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"
)

// OPENCODE-LIVE (#3089, D249, D250), part 1: the steps of a run OpenCode does for the Bridge. The monitor's probe already reads the turn's history every interval; its tool parts are turned into
// the same steps as a Claude Code run's here, and nothing more is asked of OpenCode. A step is a kind, a time, a failed mark and at most a file's base name. The tool's name, its input (command, code,
// address, prompt), its output and its title are read to decide those and dropped; no field that holds them exists in what comes out.

// maxPartBytes bounds a part that is parsed at all (the same bound as the liveness read's): a larger one is no step.
const maxPartBytes = 1 << 20

// maxMillis bounds a native epoch-millisecond time (year 9999).
const maxMillis = 253402300799999

var (
	callIDRe  = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)
	sessionRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	modelRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/+-]{0,63}$`)
)

// OpenCodeKey is the key of an OpenCode session on a Board. It has its own prefix and no "/", so it can never be the key of a workspace's agent (AgentKey always holds one). "" for an id that is not
// of the closed shape.
func OpenCodeKey(session string) string {
	if !sessionRe.MatchString(session) {
		return ""
	}
	return "opencode:" + session
}

// OpenCodeModel is the model id a run of OpenCode named, as it may go out: a plain id (letters, digits and . _ : / + -, 64 characters at most, no space), else "". It is never guessed and never
// replaced by the model that was configured.
func OpenCodeModel(id string) string {
	if !modelRe.MatchString(id) || strings.Contains(id, "//") { // "//" is an address, not a model
		return ""
	}
	return id
}

// SetOpenCodeModel keeps the model the run's own history named (OpenCodeModel's rule); an id that is not plain keeps nothing.
func (b *Board) SetOpenCodeModel(key, id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.get(key).model = OpenCodeModel(id)
}

// Part is what one tool part of a turn says, and nothing else. Status is pending, running, completed or error, "" for any other word.
type Part struct {
	ID     string // the call's id when it is of the closed shape, so that a later part can mark a step failed
	Kind   Kind
	Name   string // at most a file's base name
	Status string
	Start  time.Time
}

// openCodeKinds are the tools whose kind is not "works" (Command). The names are the ones OpenCode's registry and its common ids use; both are listed because which of them a run writes as a part's
// `tool` was not read (UNVERIFIED). An unknown tool, an MCP tool and a shell are Command: what was run is not read for a closer kind.
var openCodeKinds = map[string]Kind{
	"read": Read, "glob": Read, "grep": Read, "list": Read, "ls": Read,
	"edit": Write, "write": Write, "multiedit": Write, "patch": Write, "apply_patch": Write,
	"webfetch": Net, "fetch": Net, "websearch": Net, "search": Net, "codesearch": Net,
	"task":      Helper,
	"todowrite": Think, "todoread": Think, "todo": Think,
}

// openCodeFiles are the tools whose one input file's base name is kept.
var openCodeFiles = map[string]bool{"read": true, "edit": true, "write": true, "multiedit": true}

// ParseOpenCodePart reads one part of a message as OpenCode's history gives it. ok is false for a part that is not a tool's, is not an object, is over maxPartBytes, has no start time in range (a
// pending tool has none: it is a step when it runs) or cannot be read.
func ParseOpenCodePart(raw []byte) (Part, bool) {
	if len(raw) == 0 || len(raw) > maxPartBytes {
		return Part{}, false
	}
	var p struct {
		Type   string `json:"type"`
		CallID string `json:"callID"`
		Tool   string `json:"tool"`
		State  struct {
			Status string          `json:"status"`
			Input  json.RawMessage `json:"input"`
			Time   struct {
				Start *float64 `json:"start"`
			} `json:"time"`
		} `json:"state"`
	}
	if json.Unmarshal(raw, &p) != nil || p.Type != "tool" || p.State.Time.Start == nil {
		return Part{}, false
	}
	ms := *p.State.Time.Start
	if ms <= 0 || ms > maxMillis {
		return Part{}, false
	}
	out := Part{Start: time.UnixMilli(int64(ms)).UTC()}
	if callIDRe.MatchString(p.CallID) {
		out.ID = p.CallID
	}
	switch p.State.Status {
	case "pending", "running", "completed", "error":
		out.Status = p.State.Status
	}
	tool := strings.ToLower(p.Tool)
	out.Kind = Command
	if k, known := openCodeKinds[tool]; known {
		out.Kind = k
	}
	if openCodeFiles[tool] {
		var in struct {
			FilePath  string `json:"filePath"`
			FilePath2 string `json:"file_path"`
			Path      string `json:"path"`
		}
		_ = json.Unmarshal(p.State.Input, &in) // an input that is not an object, or a key of another type, gives no name
		out.Name = SafeName(first(in.FilePath, first(in.FilePath2, in.Path)))
	}
	return out, true
}
