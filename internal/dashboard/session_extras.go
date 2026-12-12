package dashboard

import (
	"context"
	"regexp"
)

// ADR-031 slice S5: what the session page adds when the console's deep link is configured (Options.CodeLink): the "Open in VS
// Code" link and the terminal commands, as text to copy (no button executes anything). Both exist only for a session the
// Source LISTS; the link is built by the injected builder from that session's own root; a command line is built only from an
// ID that passes its strict pattern, never from a title or a path.

var (
	strictClaudeID   = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	strictOpenCodeID = regexp.MustCompile(`^ses_[A-Za-z0-9]+$`)
)

// termLine is one copyable terminal command and the sentence that belongs next to it.
type termLine struct {
	Line, Note string
}

const (
	// openCodeAttachNote is the note of the OpenCode terminal hint. The per-session form is the client of the pinned OpenCode 1.19.x (`attach <url> --session
	// <id>`, ADR-037 S1: read from the v1.19.6 source, not run): it still says UNVERIFIED because no live install was asked. The URL is the operator's
	// harness.opencode.url (a loopback address), never a literal of this page.
	openCodeAttachNote = "UNVERIFIED: this form was read from the OpenCode v1.19.6 source (the per-session flag --session), not run against your install; replace <harness.opencode.url> with your harness.opencode.url, and check `opencode attach --help` first."
	claudeResumeNote   = "Do not resume a session in a terminal while Cirak is running a prompt in it: Cirak does not prevent it (ADR-021 D14 Q1, a residual risk the operator accepts)."
)

// terminalLines returns the commands for a session ID, or nil when the ID is not in its strict form.
func terminalLines(harness, id string) []termLine {
	switch {
	case harness == harnessClaudeCode && strictClaudeID.MatchString(id):
		return []termLine{{Line: "claude --resume " + id, Note: claudeResumeNote}}
	case harness == harnessOpenCode && strictOpenCodeID.MatchString(id):
		return []termLine{{Line: "opencode attach <harness.opencode.url> --session " + id, Note: openCodeAttachNote}}
	}
	return nil
}

// sessionExtras fills the deep link and the terminal commands of the session page. It makes one read of the session list: the
// session must be in it (same harness and ID), and its root is then the one handed to the builder with every listed root. A
// list that cannot be read, a session that is not in it or a builder that refuses leaves the page without the extras; the
// request supplies nothing to either.
func (d *dash) sessionExtras(ctx context.Context, harness, id string, p *page) {
	if d.codeLink == nil {
		return
	}
	rows, err := d.src.Sessions(ctx)
	if err != nil {
		return
	}
	var self *Session
	roots := make([]string, 0, len(rows))
	for i := range rows {
		roots = append(roots, rows[i].Root)
		if rows[i].Harness == harness && rows[i].ID == id {
			self = &rows[i]
		}
	}
	if self == nil {
		return
	}
	if href, ok := d.codeLink(roots, self.Root); ok {
		p.CodeHref = href
		// ADR-037 S1 and S2: an OpenCode or a Claude Code session's link also carries its harness and qualified ID, from the listed row only.
		if d.sessionLink != nil && (harness == harnessOpenCode || harness == harnessClaudeCode) {
			if sh, sok := d.sessionLink(roots, self.Root, harness, harness+":"+id); sok {
				p.CodeHref = sh
			}
		}
	}
	p.Terminal = terminalLines(harness, id)
}
