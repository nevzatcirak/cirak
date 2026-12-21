package console

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
)

// D91 (task #1448): the fourth POST template, POST /workers/add, proxied ONLY to console.workers_socket. The body is exactly {"name","repo"} and, optionally,
// "gh_from": every value a string of a closed shape, no unknown or duplicate key, no escape, nothing after the object. The upstream body is re-encoded from the
// validated values in a fixed order.

// WorkerAddRequest is the validated body of the add-worker action.
type WorkerAddRequest struct {
	Name   string `json:"name"`
	Repo   string `json:"repo"`
	GHFrom string `json:"gh_from,omitempty"`
}

var (
	// the same closed shapes the CLI enforces (ADR-035 worker names; a GitHub owner and a repository name)
	addWorkerName = regexp.MustCompile(`^[a-z0-9]{1,8}$`)
	addWorkerRepo = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)
)

// validAddRepo is the owner/repo form: no "." or ".." repository, no ".git" suffix (the CLI strips it; the console does not accept it).
func validAddRepo(s string) bool {
	if !addWorkerRepo.MatchString(s) {
		return false
	}
	repo := s[indexSlash(s)+1:]
	return repo != "." && repo != ".." && !hasGitSuffix(repo)
}

func indexSlash(s string) int { return bytes.IndexByte([]byte(s), '/') }

func hasGitSuffix(s string) bool { return len(s) >= 4 && s[len(s)-4:] == ".git" }

// DecodeWorkerAdd decodes the body strictly; the Bridge's socket uses this same decoder, so the gate and the socket cannot disagree about what a valid body is. The decoder reads tokens, so a duplicate key is seen as it is read; a backslash anywhere is refused so that no
// escape can spell a key or a value past the checks (F4 of the review of #1349).
func DecodeWorkerAdd(raw []byte) (WorkerAddRequest, bool) {
	var req WorkerAddRequest
	if bytes.IndexByte(raw, '\\') >= 0 {
		return req, false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return req, false
	}
	seen := map[string]bool{}
	for dec.More() {
		kt, err := dec.Token()
		key, isStr := kt.(string)
		if err != nil || !isStr || seen[key] {
			return req, false
		}
		seen[key] = true
		vt, err := dec.Token()
		val, isStr := vt.(string)
		if err != nil || !isStr {
			return req, false
		}
		switch key {
		case "name":
			req.Name = val
		case "repo":
			req.Repo = val
		case "gh_from":
			req.GHFrom = val
		default:
			return req, false
		}
	}
	if t, err := dec.Token(); err != nil || t != json.Delim('}') {
		return req, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return req, false
	}
	if !seen["name"] || !seen["repo"] || !addWorkerName.MatchString(req.Name) || !validAddRepo(req.Repo) {
		return req, false
	}
	if seen["gh_from"] && (!addWorkerName.MatchString(req.GHFrom) || req.GHFrom == req.Name) {
		return req, false
	}
	return req, true
}
