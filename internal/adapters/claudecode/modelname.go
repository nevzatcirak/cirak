package claudecode

import (
	"regexp"
	"strings"
)

// ranModelPattern is the shape of a model id as the stream reports it (MODEL-PER-AGENT-2): what the CLI says it used, kept only when it is a plain name of at most 80 characters.
var ranModelPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._\-\[\]]{0,79}$`)

// RanModel returns the model the stream named if it has the shape of a model id, else "": an unknown or odd value is absent, never replaced by the model that was asked for.
func RanModel(s string) string {
	if ranModelPattern.MatchString(s) {
		return s
	}
	return ""
}

// ShortModelName is the readable form of a model id, made by a rule and not by a list of today's models: "claude-opus-5-6-20261101" is "Opus 5.6", "claude-sonnet-4-5" is
// "Sonnet 4.5", "claude-3-5-haiku-20241022" is "Haiku 3.5". The rule: drop a trailing [..] tag, the "claude-" prefix and an 8-digit date; every other part must be letters only or
// digits only (else the shape is unknown and the answer is ""); the first word made of letters is the family, in capitals at its start; the numbers, in order, are the version joined by dots.
// With no family, or more than three numbers, or a number of more than three digits, the answer is "".
func ShortModelName(id string) string {
	if !ranModelPattern.MatchString(id) {
		return ""
	}
	s := strings.ToLower(id)
	if i := strings.IndexByte(s, '['); i > 0 {
		if !strings.HasSuffix(s, "]") {
			return ""
		}
		s = s[:i]
	}
	s = strings.TrimPrefix(s, "claude-")
	parts := strings.Split(s, "-")
	if n := len(parts); n > 1 && len(parts[n-1]) == 8 && allDigits(parts[n-1]) {
		parts = parts[:n-1]
	}
	family := ""
	var nums []string
	for _, p := range parts {
		switch {
		case p == "":
			return ""
		case allDigits(p):
			if len(p) > 3 {
				return ""
			}
			nums = append(nums, p)
		case allLetters(p):
			if len(p) < 3 {
				return "" // too short to be a family name
			}
			if family == "" {
				family = strings.ToUpper(p[:1]) + p[1:]
			} else {
				return "" // a second word: not a shape this rule knows
			}
		default:
			return ""
		}
	}
	if family == "" || len(nums) > 3 {
		return ""
	}
	if len(nums) == 0 {
		return family
	}
	return family + " " + strings.Join(nums, ".")
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

func allLetters(s string) bool {
	for _, r := range s {
		if r < 'a' || r > 'z' {
			return false
		}
	}
	return s != ""
}
