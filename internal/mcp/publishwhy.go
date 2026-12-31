package mcp

import (
	"context"
	"strings"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// PUBLISH-WHY-EARLY (task #2775, D224 (3)): create_session, get_session's workspace and list_projects say, before any publish_branch, every word that stops publishing now, each with its one fixed
// sentence and the console's page where a person settles it. The words come from the publisher's own gate (publish.Publisher.Whys, the function that refuses), never from a second list; what
// asks GitHub (the repository's visibility) is asked only where it was asked before (create_session) and never by list_projects.

// PublishReason is one word that stops publishing: the publisher's closed word, its fixed sentence and the console page where it is settled ("" when only the operator can: the Bridge's configuration).
type PublishReason struct {
	Word     string `json:"word"`
	Sentence string `json:"sentence"`
	Page     string `json:"page,omitempty"`
}

// PublishWhySource is what a Publisher says besides publishing: the reasons for a project, ok false when it cannot say. cacheOnly never contacts GitHub; unsure is true when the answer would need the
// repository's visibility and it was not known.
type PublishWhySource interface {
	PublishWhys(ctx context.Context, project string, cacheOnly bool) (reasons []PublishReason, unsure, ok bool)
}

// publishWhyWords are the only words a reason can carry: the person's and the credential's (the words of the publisher's gate).
var publishWhyWords = map[string]bool{"publish_no_credential": true, "publish_off": true, "publish_project_off": true, "publish_public_repository": true, "publish_credential_exposed": true}

// publishPageOK: the settings page, or a project's page under a name the registry itself accepts (projects.ValidName: one rule, not a second pattern).
func publishPageOK(p string) bool {
	if p == "/settings/publishing" {
		return true
	}
	n, ok := strings.CutPrefix(p, "/projects/")
	return ok && projects.ValidName(n) == nil
}

const maxPublishSentence = 400

// cleanPublishReasons keeps a source's reasons within their closed words, a one-line sentence of bounded length and a page of the closed shapes; anything else is dropped.
func cleanPublishReasons(in []PublishReason) []PublishReason {
	var out []PublishReason
	seen := map[string]bool{}
	for _, r := range in {
		if !publishWhyWords[r.Word] || seen[r.Word] || r.Sentence == "" || len(r.Sentence) > maxPublishSentence || strings.ContainsAny(r.Sentence, "\x00\r\n\t") {
			continue
		}
		if r.Page != "" && !publishPageOK(r.Page) {
			r.Page = ""
		}
		seen[r.Word] = true
		out = append(out, r)
	}
	return out
}

// EncodePublishReasons and decodePublishReasons carry reasons through the comparable WorkspaceView as one string (one line each: word, sentence, page, tab separated).
func EncodePublishReasons(in []PublishReason) string {
	var b []string
	for _, r := range cleanPublishReasons(in) {
		b = append(b, r.Word+"\t"+r.Sentence+"\t"+r.Page)
	}
	return strings.Join(b, "\n")
}

func decodePublishReasons(s string) []PublishReason {
	if s == "" {
		return nil
	}
	var out []PublishReason
	for _, line := range strings.Split(s, "\n") {
		p := strings.Split(line, "\t")
		if len(p) == 3 {
			out = append(out, PublishReason{Word: p[0], Sentence: p[1], Page: p[2]})
		}
	}
	return cleanPublishReasons(out)
}

// publishWhysOf asks the Publisher for a project's reasons; ok is false when it cannot say.
func (s *Server) publishWhysOf(ctx context.Context, project string, cacheOnly bool) (reasons []PublishReason, unsure, ok bool) {
	if s.Projects == nil || s.Projects.Publisher == nil {
		return nil, false, false
	}
	src, is := s.Projects.Publisher.(PublishWhySource)
	if !is {
		return nil, false, false
	}
	r, unsure, ok := src.PublishWhys(ctx, project, cacheOnly)
	return cleanPublishReasons(r), unsure, ok
}
