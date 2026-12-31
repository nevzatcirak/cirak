package projects

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"time"
)

// Limits are a project's limits (ADR-022 A2 section 5.1, LIMITS-1): applied to every workspace of the project, set by the operator in the console and never through Chat. A zero field
// means "the template's own value". The bounds below are the code's, the same as a template's ceiling when it names none; a template's own ceiling (which may be lower) is checked where
// the templates are known (the Bridge), not here. MaxRuns is stored for slice 3, which enforces it.
type Limits struct {
	MemoryMiB int `json:"memory_mib"`
	CPUs      int `json:"cpus"`
	PIDs      int `json:"pids"`
	DiskGiB   int `json:"disk_gib"`
	MaxRuns   int `json:"max_runs"`
	// MaxWorkspaces is the number of workspaces (containers) the project may have (D136, SPLIT-1): set in the console only, never from Chat; 0 is 1, so nothing changes until the person
	// raises it. Unlike the four limits it is not a container's value: no template has it and the re-make never reads it.
	MaxWorkspaces int `json:"max_workspaces"`
	// MaxSteps and MaxHours (LIMITS-IN-CONSOLE, D228) are how long an agent of this project works in one run: the most steps (turns) and the most hours. Zero is "the common value"
	// (WorkLimits). They are not a container's values: no template has them and the re-make never reads them. A record written before them reads as before.
	MaxSteps int `json:"max_steps,omitempty"`
	MaxHours int `json:"max_hours,omitempty"`
}

// WorkLimits is how long agents work (LIMITS-IN-CONSOLE, D228, D233): at most Steps steps and Hours hours in one run. Zero is "the built-in default" (300 steps, 3 hours, or the larger
// value the operator's file names). It is the common value of the whole Cirak, and a project's own MaxSteps and MaxHours replace it for that project.
type WorkLimits struct {
	Steps int `json:"steps"`
	Hours int `json:"hours"`
}

// The bounds of how long agents work (D233): the turns bound of the runner, and a day.
const (
	MaxLimitSteps = 1000
	MaxLimitHours = 24
)

// IsZero reports that nothing is set.
func (w WorkLimits) IsZero() bool { return w == WorkLimits{} }

// Check is nil when each field is zero or a whole number within the bound.
func (w WorkLimits) Check() error {
	if w.Steps < 0 || w.Steps > MaxLimitSteps {
		return fmt.Errorf("steps must be 0 (the built-in value) or a whole number up to %d", MaxLimitSteps)
	}
	if w.Hours < 0 || w.Hours > MaxLimitHours {
		return fmt.Errorf("hours must be 0 (the built-in value) or a whole number up to %d", MaxLimitHours)
	}
	return nil
}

// Common is the common value of how long agents work.
func (r *Registry) Common() WorkLimits {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.common
}

// SetCommon replaces the common value and writes the registry atomically; the zero value clears it. On any failure nothing changes in memory or on disk.
func (r *Registry) SetCommon(w WorkLimits) error {
	if !r.writer {
		return errors.New("projects registry is read-only in this process")
	}
	if err := w.Check(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	prev := r.common
	r.common = w
	if err := r.write(r.entries); err != nil {
		r.common = prev
		return err
	}
	return nil
}

// WorkOf is how long an agent of the project may work in one run: the project's own value where it has one, else the common value, else zero (the built-in default). A project that is not
// listed has the common value. It is read at the start of a run, so a change counts from the next run.
func (r *Registry) WorkOf(project string) WorkLimits {
	r.mu.RLock()
	defer r.mu.RUnlock()
	w := r.common
	if e, ok := r.entries[project]; ok && e.Limits != nil {
		if e.Limits.MaxSteps > 0 {
			w.Steps = e.Limits.MaxSteps
		}
		if e.Limits.MaxHours > 0 {
			w.Hours = e.Limits.MaxHours
		}
	}
	return w
}

// The code's bounds of a project limit.
const (
	MaxLimitMemoryMiB  = 32 << 10
	MaxLimitCPUs       = 8
	MaxLimitPIDs       = 4096
	MaxLimitDiskGiB    = 200
	MaxLimitWorkspaces = 16 // ADR-022 A2 3.3: at most 16 names of one project
	MaxLimitRuns       = 16 // as the template's own max_runs (SHARE-1, #2023); FIX-2022-2 (review #2025 P3-3): one bound for both slices
	// the floors: below these a workspace does not work (an editor, a build and a shell do not fit in less; a few processes are all a shell and its children can have), so the console refuses
	// a value under them in words (FIX-2022-2, review #2025 P3-2); 0 stays "the template's value"
	MinLimitMemoryMiB = 512
	MinLimitPIDs      = 64
)

// IsZero reports that no field is set.
func (l Limits) IsZero() bool { return l == Limits{} }

// ContainerZero reports that no field that belongs to a container is set (how long agents work is not one): an application of the limits to the workspaces that exist has nothing to do then.
func (l Limits) ContainerZero() bool { l.MaxSteps, l.MaxHours = 0, 0; return l.IsZero() }

// Check is nil when every field is zero or a whole number within the code's bound.
func (l Limits) Check() error {
	for _, f := range []struct {
		name     string
		v, bound int
	}{{"memory_mib", l.MemoryMiB, MaxLimitMemoryMiB}, {"cpus", l.CPUs, MaxLimitCPUs}, {"pids", l.PIDs, MaxLimitPIDs}, {"disk_gib", l.DiskGiB, MaxLimitDiskGiB}, {"max_runs", l.MaxRuns, MaxLimitRuns}, {"max_steps", l.MaxSteps, MaxLimitSteps}, {"max_hours", l.MaxHours, MaxLimitHours}, {"max_workspaces", l.MaxWorkspaces, MaxLimitWorkspaces}} {
		if f.v < 0 || f.v > f.bound {
			return fmt.Errorf("%s must be 0 (the template's value) or a whole number up to %d", f.name, f.bound)
		}
	}
	return nil
}

// SetLimits replaces the limits of one project and writes the registry atomically; the zero value clears them. On any failure nothing changes in memory or on disk. It is the only write of
// Entry.Limits: the console's limits route calls it after the Bridge has checked the values against the template's ceilings and the host's memory.
func (r *Registry) SetLimits(name string, l Limits) error {
	if !r.writer {
		return errors.New("projects registry is read-only in this process")
	}
	if err := ValidName(name); err != nil {
		return err
	}
	if err := l.Check(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[name]
	if !ok {
		return errors.New("no project with this name")
	}
	e.Limits = nil
	if !l.IsZero() {
		e.Limits = &l
	}
	next := make(map[string]Entry, len(r.entries))
	for k, v := range r.entries {
		next[k] = v
	}
	next[name] = e
	if err := r.write(next); err != nil {
		return err
	}
	r.entries = next
	return nil
}

// DecodeLimits is the one strict decoding of a limits body, shared by the gate and the handler: see DecodeLimitsBody.
func DecodeLimits(raw []byte) (Limits, string) {
	l, _, why := DecodeLimitsBody(raw)
	return l, why
}

// DecodeLimitsBody reads a limits body: exactly one object with the six fields of a container, or with those and max_steps and max_hours (LIMITS-IN-CONSOLE: both or neither). work says the two
// were in the body: a body of the six leaves how long agents work as it is (a page of before them still works), a body of the eight sets them (zero: the common value). Each is a whole number
// written without a fraction, an exponent or a sign other than a leading minus, no unknown or duplicate field and no data after it. reason is "" or the closed word body, field or range (a number
// outside the code's bound; the template's own ceiling is the Bridge's check).
func DecodeLimitsBody(raw []byte) (l Limits, work bool, reason string) {
	obj, err := strictObject(raw, "memory_mib", "cpus", "pids", "disk_gib", "max_runs", "max_workspaces", "max_steps", "max_hours")
	if err != nil {
		return l, false, "body"
	}
	_, hasSteps := obj["max_steps"]
	_, hasHours := obj["max_hours"]
	if hasSteps != hasHours { // both or neither
		return l, false, "body"
	}
	for _, k := range []string{"memory_mib", "cpus", "pids", "disk_gib", "max_runs", "max_workspaces"} { // every field of a container is there, whatever else is
		if _, ok := obj[k]; !ok {
			return l, false, "body"
		}
	}
	dsts := map[string]*int{"memory_mib": &l.MemoryMiB, "cpus": &l.CPUs, "pids": &l.PIDs, "disk_gib": &l.DiskGiB, "max_runs": &l.MaxRuns, "max_workspaces": &l.MaxWorkspaces, "max_steps": &l.MaxSteps, "max_hours": &l.MaxHours}
	for k := range obj {
		n, ok := wholeNumber(obj[k])
		if !ok {
			return Limits{}, false, "field"
		}
		*dsts[k] = n
	}
	if l.Check() != nil {
		return Limits{}, false, "range"
	}
	return l, hasSteps, ""
}

var wholeShape = regexp.MustCompile(`^(0|-?[1-9][0-9]{0,8})$`)

// wholeNumber reads a JSON number that is digits only (an optional leading minus, no leading zero), of at most nine digits.
func wholeNumber(v []byte) (int, bool) {
	if !wholeShape.Match(v) {
		return 0, false
	}
	n, err := strconv.Atoi(string(v))
	return n, err == nil
}

// EncodeLimits is the canonical body of a limits request with how long agents work: the eight fields in a fixed order.
func EncodeLimits(l Limits) []byte { return EncodeLimitsBody(l, true) }

// EncodeLimitsBody is the canonical body that keeps the shape DecodeLimitsBody read: the six fields of a container, or all eight.
func EncodeLimitsBody(l Limits, work bool) []byte {
	if !work {
		return []byte(fmt.Sprintf(`{"memory_mib":%d,"cpus":%d,"pids":%d,"disk_gib":%d,"max_runs":%d,"max_workspaces":%d}`, l.MemoryMiB, l.CPUs, l.PIDs, l.DiskGiB, l.MaxRuns, l.MaxWorkspaces))
	}
	return []byte(fmt.Sprintf(`{"memory_mib":%d,"cpus":%d,"pids":%d,"disk_gib":%d,"max_runs":%d,"max_workspaces":%d,"max_steps":%d,"max_hours":%d}`, l.MemoryMiB, l.CPUs, l.PIDs, l.DiskGiB, l.MaxRuns, l.MaxWorkspaces, l.MaxSteps, l.MaxHours))
}

// DecodeWorkLimits is the one strict decoding of the body of the common value (LIMITS-IN-CONSOLE): exactly {"steps":n,"hours":n}, whole numbers within the bounds. reason is "" or body, field or range.
func DecodeWorkLimits(raw []byte) (WorkLimits, string) {
	var w WorkLimits
	obj, err := strictObject(raw, "steps", "hours")
	if err != nil || len(obj) != 2 {
		return w, "body"
	}
	for k, dst := range map[string]*int{"steps": &w.Steps, "hours": &w.Hours} {
		n, ok := wholeNumber(obj[k])
		if !ok {
			return WorkLimits{}, "field"
		}
		*dst = n
	}
	if w.Check() != nil {
		return WorkLimits{}, "range"
	}
	return w, ""
}

// EncodeWorkLimits is the canonical body of the common value.
func EncodeWorkLimits(w WorkLimits) []byte {
	return []byte(fmt.Sprintf(`{"steps":%d,"hours":%d}`, w.Steps, w.Hours))
}

// LimitsRefusal is the Bridge's answer to a limits request it will not store: a closed reason (over_ceiling: the template's ceiling of Field; disk_full: the disk the workspaces that exist would then add up to, Need, against workspace.host_disk_gib, Limit; host_full: the memory the running
// workspaces would then add up to, Need, against the host bound, Limit; bad_value), the closed field name and the two numbers, so the page can say them in plain words (D139 DQ-9).
type LimitsRefusal struct {
	Reason string
	Field  string
	Limit  int
	Need   int
}

// LimitsEffect says what the application of a project's limits to its existing workspaces did (LIMITS-2): changed at once, waiting for a stop (a lower memory), or not changed (the daemon
// refused, the host sum would be passed, the workspace is unreachable).
type LimitsEffect struct {
	Now     int `json:"now"`
	Waiting int `json:"waiting"`
	Failed  int `json:"failed"`
}

// LimitsApplier brings the existing workspaces of a project to its stored limits; it is bounded by the context it is given.
type LimitsApplier func(ctx context.Context, project string) LimitsEffect

// limitsApplyTimeout bounds the whole application to one project's workspaces: the answer of the console's request does not wait for a slow daemon beyond it.
const limitsApplyTimeout = 12 * time.Second

// LimitsChecker decides whether the limits may be set on the project: nil means yes.
type LimitsChecker func(name string, l Limits) *LimitsRefusal

func (h *consoleHandler) setLimits(w http.ResponseWriter, a ConsoleAudit, name string, raw []byte) {
	l, work, reason := DecodeLimitsBody(raw)
	if reason != "" {
		h.refuse(w, a, cerr("INVALID_INPUT", reason))
		return
	}
	if h.limits == nil {
		h.refuse(w, a, cerr("FORBIDDEN", "limits_disabled"))
		return
	}
	if _, ok := h.reg.Get(name); !ok {
		h.refuse(w, a, cerr("NOT_FOUND", "project_unknown"))
		return
	}
	if cur, ok := h.reg.Get(name); ok && !work && cur.Limits != nil { // a body of the six fields of a container leaves how long agents work as it is
		l.MaxSteps, l.MaxHours = cur.Limits.MaxSteps, cur.Limits.MaxHours
	}
	if r := h.limits(name, l); r != nil {
		a.Outcome, a.Code, a.Reason = "refused", "INVALID_INPUT", r.Reason
		if !reasonShape.MatchString(a.Reason) {
			a.Reason = "bad_value"
		}
		h.audit(a)
		body := map[string]any{"error_code": "INVALID_INPUT", "reason": a.Reason}
		if limitFieldShape.MatchString(r.Field) {
			body["field"] = r.Field
		}
		if r.Limit > 0 && r.Limit < 1<<31 {
			body["limit"] = r.Limit
		}
		if r.Need > 0 && r.Need < 1<<31 {
			body["need"] = r.Need
		}
		h.write(w, http.StatusBadRequest, body)
		return
	}
	if err := h.reg.SetLimits(name, l); err != nil {
		h.refuse(w, a, cerr("INTERNAL", ""))
		return
	}
	a.Outcome = "limits_set"
	h.audit(a)
	e, _ := h.reg.Get(name)
	out := map[string]any{"project": e}
	if h.apply != nil {
		ctx, cancel := context.WithTimeout(context.Background(), limitsApplyTimeout)
		eff := h.apply(ctx, name)
		cancel()
		if eff.Now < 0 || eff.Waiting < 0 || eff.Failed < 0 || eff.Now > 1<<16 || eff.Waiting > 1<<16 || eff.Failed > 1<<16 {
			eff = LimitsEffect{}
		}
		out["applied"] = eff
	}
	h.write(w, http.StatusOK, out)
}

var limitFieldShape = regexp.MustCompile(`^(memory_mib|cpus|pids|disk_gib|max_runs|max_workspaces|max_steps|max_hours)$`)

// setWorkLimits sets the common value of how long agents work (LIMITS-IN-CONSOLE, D228): the operator's, from the console, never Chat's. It counts from the next run of any project that has no value of
// its own; nothing is restarted and no workspace is touched.
func (h *consoleHandler) setWorkLimits(w http.ResponseWriter, a ConsoleAudit, raw []byte) {
	l, reason := DecodeWorkLimits(raw)
	if reason != "" {
		h.refuse(w, a, cerr("INVALID_INPUT", reason))
		return
	}
	if err := h.reg.SetCommon(l); err != nil {
		h.refuse(w, a, cerr("INTERNAL", ""))
		return
	}
	a.Outcome = "work_limits_set"
	h.audit(a)
	h.write(w, http.StatusOK, map[string]any{"common": h.reg.Common()})
}
