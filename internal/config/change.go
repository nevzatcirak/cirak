package config

import (
	"encoding/json"
	"errors"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// SETTINGS-S4 (D200, D202): the change of one key of the free class through the overlay. Everything here is a closed word: a refusal names the key's code and never a value; the audit line
// carries the old and the new value of a non-secret key (D202 DQ-SETTINGS-5), with the userinfo and the query of a URL removed.

// Closed refusal codes of a change.
const (
	ChangeUnknownKey   = "unknown_key"
	ChangeClosed       = "not_changeable"     // a key of the operator only (settings.dir, console.locked_keys, the private-issuer key)
	ChangeSecondYes    = "second_yes_needed"  // a class above free, or a free key made wider: not built in this slice
	ChangePinned       = "set_where_started"  // the environment or a flag fixes the key: "set where Cirak is started"
	ChangeLocked       = "locked_by_operator" // console.locked_keys
	ChangeInvalid      = "invalid_value"      // the value does not parse as the key's kind
	ChangeUnchanged    = "unchanged"          // the value is the one in force
	ChangeRestartDue   = "restart_pending"    // a change already waits for the restart
	ChangeNoDir        = "no_settings_dir"    // settings.dir is not set: nothing can be written
	ChangeWriteFailed  = "write_failed"
	ChangeReadFailed   = "overlay_unreadable"
	maxChangeValueText = 200
)

// ChangeError is a refusal with its closed code.
type ChangeError struct{ Code string }

func (e *ChangeError) Error() string { return "settings change refused: " + e.Code }

// taste keys of the free class: no direction of theirs widens anything (the class table says so in its reason).
var tasteKeys = map[string]bool{
	"token.expires": true, "harness.claude.model": true, "harness.claude.lang": true, "dashboard.redact_extra": true, "console.github_client_id": true, "console.agent_workspaces": true,
	"doctor.acknowledge": true, "liveness.no_progress_s": true, "liveness.tool_long_s": true, "liveness.monitor_max_s": true,
}

// documented defaults of the keys where a lowering widens and the schema does not hold the default (the runtime applies its own).
const startMinFreeDefault = "2"

// FreeKeysWithADirection are the free keys where one direction of change widens and so needs the second yes (the class table's reasons): the check of Widens is theirs.
var FreeKeysWithADirection = []string{"server.read_only", "harness.claude.deny_paths", "harness.claude.worker_mcp_deny", "workspace.start_min_free_gib", "limits.claude_worker_min_free"}

// Widens says the change from old to new (both in the environment form, "" for unset) makes the key wider. A value that cannot be read is wider (fail closed).
func Widens(path, old, new string) bool {
	k, ok := byPath[path]
	if !ok {
		return true
	}
	if old == "" {
		old = k.Default
		if path == "workspace.start_min_free_gib" {
			old = startMinFreeDefault
		}
	}
	switch path {
	case "server.read_only":
		return old == "1" && new != "1"
	case "harness.claude.deny_paths", "harness.claude.worker_mcp_deny":
		have := map[string]bool{}
		for _, s := range splitFor(*k, new) {
			have[s] = true
		}
		for _, s := range splitFor(*k, old) {
			if !have[s] {
				return true
			}
		}
		return false
	case "workspace.start_min_free_gib", "limits.claude_worker_min_free":
		o, e1 := strconv.ParseInt(old, 10, 64)
		n, e2 := strconv.ParseInt(new, 10, 64)
		return e1 != nil || e2 != nil || n < o
	}
	return !tasteKeys[path]
}

func splitFor(k Key, v string) []string {
	if v == "" {
		return nil
	}
	if k.List == PathList {
		return strings.Split(v, ":")
	}
	return strings.Split(v, ",")
}

// JSON is the file as one JSON object, nested by the dots of its keys, for the overlay writer.
func (f *File) JSON() []byte {
	root := map[string]any{}
	if f != nil {
		for path, v := range f.Values {
			k, ok := byPath[path]
			if !ok {
				continue
			}
			var val any
			switch k.Kind {
			case Bool:
				val = v.Bool
			case Int:
				val = v.Int
			case List:
				val = append([]string{}, v.List...)
			default:
				val = v.Str
			}
			parts := strings.Split(path, ".")
			m := root
			for _, p := range parts[:len(parts)-1] {
				next, ok := m[p].(map[string]any)
				if !ok {
					next = map[string]any{}
					m[p] = next
				}
				m = next
			}
			m[parts[len(parts)-1]] = val
		}
	}
	b, _ := json.Marshal(root)
	return b
}

// valueDoc is the document of one key with a raw JSON value: {"a":{"b":value}}.
func valueDoc(path string, raw json.RawMessage) []byte {
	parts := strings.Split(path, ".")
	var b strings.Builder
	for _, p := range parts {
		q, _ := json.Marshal(p)
		b.WriteString("{" + string(q) + ":")
	}
	b.Write(raw)
	b.WriteString(strings.Repeat("}", len(parts)))
	return []byte(b.String())
}

// AuditValue is a value as the audit line may carry it (D202 DQ-SETTINGS-5): a secret key only as set or unset; a URL without its userinfo and query; the rest cut to a bound.
func AuditValue(path, v string) string {
	k, ok := byPath[path]
	if !ok {
		return ""
	}
	if k.Secret {
		if v == "" {
			return "unset"
		}
		return "set"
	}
	if k.URL && v != "" {
		if u, err := url.Parse(v); err == nil && u.Host != "" {
			u.User, u.RawQuery, u.Fragment = nil, "", ""
			v = u.String()
		} else {
			v = "(not shown)"
		}
	}
	if r := []rune(v); len(r) > maxChangeValueText {
		v = string(r[:maxChangeValueText]) + "..."
	}
	return v
}

// Changer changes the keys of the free class through the overlay of dir. It is made once by the running Bridge, with the settings that were in force at its start.
type Changer struct {
	Dir     string
	UID     uint32
	Locked  func() []string // console.locked_keys as read now (the operator's file may have changed it)
	Now     func() time.Time
	Started time.Time                // when this process started: a pending change older than this has passed a start
	Eff     func(env string) string  // the effective settings of this start
	Source  func(path string) Source // where each of them came from
	Audit   func(ChangeAudit)
	Window  time.Duration
}

// ChangeAudit is one line of the settings audit: who, which key, the old and the new value (non-secret, bounded), the outcome and a closed reason.
type ChangeAudit struct {
	Who, Key, Old, New, Outcome, Reason string
}

// Applied is the answer of a change that was written.
type Applied struct{ RestartNeeded bool }

func (c *Changer) refuse(a ChangeAudit, code string) error {
	a.Outcome, a.Reason, a.Old, a.New = "refused", code, "", ""
	if c.Audit != nil {
		c.Audit(a)
	}
	return &ChangeError{Code: code}
}

func (c *Changer) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// settleOld drops the record of a change that was made before this start: the start passed the check, so it is kept. A change made since this start still waits for its restart.
func (c *Changer) settleOld() (waiting bool, err error) {
	p, err := ReadPending(c.Dir)
	if err != nil {
		return false, err
	}
	if p == nil {
		return false, nil
	}
	at, perr := time.Parse(time.RFC3339, p.At)
	if perr == nil && at.Before(c.Started) {
		return false, KeepOverlay(c.Dir)
	}
	return true, nil
}

// Change sets one key of the free class to the JSON value raw.
func (c *Changer) Change(who, path string, raw json.RawMessage) (Applied, error) {
	a := ChangeAudit{Who: who, Key: path}
	k, ok := byPath[path]
	cl, classed := ClassOf(path)
	switch {
	case !ok || !classed:
		return Applied{}, c.refuse(a, ChangeUnknownKey)
	case cl.Closed:
		return Applied{}, c.refuse(a, ChangeClosed)
	case cl.Class != ClassFree:
		return Applied{}, c.refuse(a, ChangeSecondYes)
	case c.Dir == "":
		return Applied{}, c.refuse(a, ChangeNoDir)
	}
	if s := c.Source(path); s == FromEnv || s == FromFlag {
		return Applied{}, c.refuse(a, ChangePinned)
	}
	for _, l := range c.lockedKeys() {
		if l == path {
			return Applied{}, c.refuse(a, ChangeLocked)
		}
	}
	nf, err := Parse(valueDoc(path, raw))
	if err != nil || !nf.Has(path) {
		return Applied{}, c.refuse(a, ChangeInvalid)
	}
	waiting, err := c.settleOld()
	if err != nil {
		return Applied{}, c.refuse(a, ChangeReadFailed)
	}
	if waiting {
		return Applied{}, c.refuse(a, ChangeRestartDue)
	}
	cur, err := ReadOverlay(c.Dir, c.UID)
	if err != nil {
		return Applied{}, c.refuse(a, ChangeReadFailed)
	}
	old := c.Eff(k.Env)
	nw := nf.EnvForm(path)
	if old == nw {
		return Applied{}, c.refuse(a, ChangeUnchanged)
	}
	if Widens(path, old, nw) {
		return Applied{}, c.refuse(a, ChangeSecondYes)
	}
	merged := &File{Values: map[string]Value{}}
	if cur != nil {
		for p, v := range cur.Values {
			merged.Values[p] = v
		}
	}
	merged.Values[path] = nf.Values[path]
	win := c.Window
	if win == 0 {
		win = 5 * time.Minute
	}
	if err := ApplyOverlay(c.Dir, merged.JSON(), c.lockedKeys(), who, c.now(), win); err != nil {
		if errors.Is(err, ErrChangePending) {
			return Applied{}, c.refuse(a, ChangeRestartDue)
		}
		return Applied{}, c.refuse(a, ChangeWriteFailed)
	}
	a.Outcome, a.Old, a.New = "applied", AuditValue(path, old), AuditValue(path, nw)
	if c.Audit != nil {
		c.Audit(a)
	}
	return Applied{RestartNeeded: true}, nil
}

func (c *Changer) lockedKeys() []string {
	if c.Locked == nil {
		return nil
	}
	return c.Locked()
}

// Row is one line of the read-only list: the key, where its value comes from, the value as shown, and the state in a closed word.
type Row struct {
	Key, Source, Value, State, Why string
}

// States of a row.
const (
	StateChangeable   = "changeable"
	StateSetAtStart   = "set_where_started"
	StateLocked       = "locked_by_operator"
	StateRestartDue   = "restart_needed"
	StateNoSettingsOn = "no_settings_dir"
)

// List is the keys of the free class, sorted, with their state. A secret is shown as set or unset and nothing else.
func (c *Changer) List() []Row {
	waiting := false
	if c.Dir != "" {
		if p, err := ReadPending(c.Dir); err == nil && p != nil {
			if at, perr := time.Parse(time.RFC3339, p.At); perr != nil || !at.Before(c.Started) {
				waiting = true
			}
		}
	}
	locked := map[string]bool{}
	for _, l := range c.lockedKeys() {
		locked[l] = true
	}
	var rows []Row
	for _, k := range Keys {
		cl, ok := ClassOf(k.Path)
		if !ok || cl.Closed || cl.Class != ClassFree {
			continue
		}
		v := c.Eff(k.Env)
		if k.Secret {
			if v != "" {
				v = "set"
			} else {
				v = "unset"
			}
		} else {
			v = AuditValue(k.Path, v)
		}
		st := StateChangeable
		src := c.Source(k.Path)
		switch {
		case src == FromEnv || src == FromFlag:
			st = StateSetAtStart
		case c.Dir == "":
			st = StateNoSettingsOn
		case locked[k.Path]:
			st = StateLocked
		case waiting:
			st = StateRestartDue
		}
		rows = append(rows, Row{Key: k.Path, Source: string(src), Value: v, State: st, Why: cl.Why})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Key < rows[j].Key })
	return rows
}
