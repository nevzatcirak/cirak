package dashboard

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Usage is the declared token and cost usage of a session or an execution (ADR-023 A2 section 8 S5, D75 item 3). Every field is
// optional: a nil field was not declared by the harness and is shown as the dash, never as zero and never guessed. A source
// supplies raw values; the page clamps them again (a hostile number is read as not declared).
type Usage struct {
	Input, Output, Reasoning, CacheRead, CacheWrite *int64
	Cost                                            *float64
	// CostUnit is "USD" when the harness states the unit (Claude Code's reported total_cost_usd); empty when it does not (OpenCode:
	// the server does not state the unit), in which case the number is shown without a currency sign.
	CostUnit string
	// Partial marks a sum over only the newest messages of a session (the window the timeline read), not the whole session.
	Partial bool
}

// noValue is the text of a value that is not declared (the dash of the spec: not a zero, not a guess).
const noValue = "—"

const (
	maxUsageCount = int64(1_000_000_000_000)
	maxUsageCost  = 1_000_000.0
)

func clampUsageCount(p *int64) *int64 {
	if p == nil || *p < 0 || *p > maxUsageCount {
		return nil
	}
	v := *p
	return &v
}

func clampUsageCost(p *float64) *float64 {
	if p == nil || math.IsNaN(*p) || math.IsInf(*p, 0) || *p < 0 || *p > maxUsageCost {
		return nil
	}
	v := *p
	return &v
}

// sanitized returns a copy whose numbers are inside the bounds; nil when nothing is left.
func (u *Usage) sanitized() *Usage {
	if u == nil {
		return nil
	}
	o := &Usage{Input: clampUsageCount(u.Input), Output: clampUsageCount(u.Output), Reasoning: clampUsageCount(u.Reasoning),
		CacheRead: clampUsageCount(u.CacheRead), CacheWrite: clampUsageCount(u.CacheWrite), Cost: clampUsageCost(u.Cost), Partial: u.Partial}
	if u.CostUnit == "USD" {
		o.CostUnit = "USD"
	}
	if o.Input == nil && o.Output == nil && o.Reasoning == nil && o.CacheRead == nil && o.CacheWrite == nil && o.Cost == nil {
		return nil
	}
	return o
}

// compactCount formats a count with a k, M or G suffix (one decimal below 100 of the unit).
func compactCount(n int64) string {
	switch {
	case n < 1000:
		return strconv.FormatInt(n, 10)
	case n < 1_000_000:
		return trimUnit(float64(n)/1e3) + "k"
	case n < 1_000_000_000:
		return trimUnit(float64(n)/1e6) + "M"
	default:
		return trimUnit(float64(n)/1e9) + "G"
	}
}

func trimUnit(f float64) string {
	if f >= 100 {
		return strconv.FormatFloat(math.Round(f), 'f', 0, 64)
	}
	return strings.TrimSuffix(strconv.FormatFloat(f, 'f', 1, 64), ".0")
}

// tokensText is the one-line token figure: the declared parts only ("12.3k in, 4k out, 1k reasoning"), or the dash.
func tokensText(u *Usage) string {
	u = u.sanitized()
	if u == nil {
		return noValue
	}
	var parts []string
	add := func(p *int64, word string) {
		if p != nil {
			parts = append(parts, compactCount(*p)+" "+word)
		}
	}
	add(u.Input, "in")
	add(u.Output, "out")
	add(u.Reasoning, "reasoning")
	add(u.CacheRead, "cache read")
	add(u.CacheWrite, "cache write")
	if len(parts) == 0 {
		return noValue
	}
	s := strings.Join(parts, ", ")
	if u.Partial {
		s += " (newest messages)"
	}
	return s
}

// costText is the cost figure, with the currency sign only when the harness states the unit, or the dash.
func costText(u *Usage) string {
	u = u.sanitized()
	if u == nil || u.Cost == nil {
		return noValue
	}
	s := fmt.Sprintf("%.4f", *u.Cost)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	if s == "" {
		s = "0"
	}
	if u.CostUnit == "USD" {
		s = "$" + s
	}
	if u.Partial {
		s += " (newest messages)"
	}
	return s
}

// branchText is the branch and HEAD chip text: "branch @ abc1234", the branch alone, the short HEAD alone (a detached HEAD), or the
// dash. Both parts pass the page's redaction and caps before they get here (see toRow); an empty part is simply absent.
func branchText(branch, head string) string {
	switch {
	case branch != "" && head != "":
		return branch + " @ " + shortHead(head)
	case branch != "":
		return branch
	case head != "":
		return shortHead(head)
	}
	return noValue
}

func shortHead(h string) string {
	if utf8.RuneCountInString(h) > 12 {
		return string([]rune(h)[:12])
	}
	return h
}

// declaredText maps the dash to "" so an execution without declared usage shows nothing at all (omitted, never a dash per row).
func declaredText(s string) string {
	if s == noValue {
		return ""
	}
	return s
}
