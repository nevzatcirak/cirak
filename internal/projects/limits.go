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

// Check is nil when every field is zero or a whole number within the code's bound.
func (l Limits) Check() error {
	for _, f := range []struct {
		name     string
		v, bound int
	}{{"memory_mib", l.MemoryMiB, MaxLimitMemoryMiB}, {"cpus", l.CPUs, MaxLimitCPUs}, {"pids", l.PIDs, MaxLimitPIDs}, {"disk_gib", l.DiskGiB, MaxLimitDiskGiB}, {"max_runs", l.MaxRuns, MaxLimitRuns}, {"max_workspaces", l.MaxWorkspaces, MaxLimitWorkspaces}} {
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

// DecodeLimits is the one strict decoding of a limits body, shared by the gate and the handler: exactly one object with the six fields, each a whole number written without a fraction,
// an exponent or a sign other than a leading minus, no unknown or duplicate field and no data after it. reason is "" or the closed word body, field or range (a number outside the
// code's bound; the template's own ceiling is the Bridge's check).
func DecodeLimits(raw []byte) (Limits, string) {
	var l Limits
	obj, err := strictObject(raw, "memory_mib", "cpus", "pids", "disk_gib", "max_runs", "max_workspaces")
	if err != nil || len(obj) != 6 {
		return l, "body"
	}
	for k, dst := range map[string]*int{"memory_mib": &l.MemoryMiB, "cpus": &l.CPUs, "pids": &l.PIDs, "disk_gib": &l.DiskGiB, "max_runs": &l.MaxRuns, "max_workspaces": &l.MaxWorkspaces} {
		n, ok := wholeNumber(obj[k])
		if !ok {
			return Limits{}, "field"
		}
		*dst = n
	}
	if l.Check() != nil {
		return Limits{}, "range"
	}
	return l, ""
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

// EncodeLimits is the canonical body of a limits request: the six fields in a fixed order.
func EncodeLimits(l Limits) []byte {
	return []byte(fmt.Sprintf(`{"memory_mib":%d,"cpus":%d,"pids":%d,"disk_gib":%d,"max_runs":%d,"max_workspaces":%d}`, l.MemoryMiB, l.CPUs, l.PIDs, l.DiskGiB, l.MaxRuns, l.MaxWorkspaces))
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
	l, reason := DecodeLimits(raw)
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

var limitFieldShape = regexp.MustCompile(`^(memory_mib|cpus|pids|disk_gib|max_runs|max_workspaces)$`)
