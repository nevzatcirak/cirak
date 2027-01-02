package dashboard

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ONE-AGENT-2 (#3257, D267 points 2, 3, 5; DQ-3213-1): the page of an OpenCode agent. The page is built from the session's row and its timeline, drawn by the templates of an agent's page (V6-2b);
// the project agents' page is not touched. /session/opencode/<id> answers with it (the page is the session's main view, as the transcript is a Claude session's); what only the session page holds is
// under "Technical details" there, at /session/opencode/<id>/details. The state is D267's four words, never "Unknown".

// timelineReadPages bounds the timeline read for the page: 100 items a page, at most three pages.
const (
	timelineReadItems = 100
	timelineReadPages = 3
)

// openCodeToolName is the name of the Claude Code tool an OpenCode tool is, for the one classifier the steps use (steps.Classify): the closed table of OpenCode's registry.
func openCodeToolName(tool string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(tool)) {
	case "read":
		return "Read", true
	case "glob", "grep", "list", "ls":
		return "Glob", false
	case "edit", "multiedit", "patch", "apply_patch":
		return "Edit", true
	case "write":
		return "Write", true
	case "webfetch", "fetch", "websearch", "search", "codesearch":
		return "WebFetch", false
	case "task":
		return "Task", false
	case "todowrite", "todoread", "todo":
		return "TodoWrite", false
	}
	return "Bash", false // a shell, an MCP tool and an unknown tool work as a command
}

// transcriptFromTimeline makes the model the agent's page reads from the timeline's native messages (newest first in tl): a user message begins a run (its text is the prompt), the assistant's
// text is prose and each tool part is a tool step. The command and the output stay behind the session's own expand route: the model carries neither.
func transcriptFromTimeline(tl []TimelineItem, partial bool) TranscriptModel {
	m := TranscriptModel{State: TranscriptOK, Partial: partial}
	var run *TranscriptRun
	for i := len(tl) - 1; i >= 0; i-- { // oldest first
		it := tl[i]
		if it.Source != SourceNative || it.Message == nil {
			continue
		}
		switch it.Message.Role {
		case "user":
			var prompt []string
			for _, p := range it.Message.Parts {
				if p.Type == "text" && strings.TrimSpace(p.Text) != "" {
					prompt = append(prompt, p.Text)
				}
			}
			m.Runs = append(m.Runs, TranscriptRun{ExecutionID: "oc" + strconv.Itoa(len(m.Runs)+1), Started: it.Time, Prompt: strings.Join(prompt, "\n")})
			run = &m.Runs[len(m.Runs)-1]
		case "assistant":
			if run == nil { // the window begins in the middle of a turn: the steps of it belong to a run of no known start
				m.Runs = append(m.Runs, TranscriptRun{ExecutionID: "oc" + strconv.Itoa(len(m.Runs)+1)})
				run = &m.Runs[len(m.Runs)-1]
				m.Partial = true
			}
			for _, p := range it.Message.Parts {
				switch p.Type {
				case "text", "reasoning":
					if p.Type == "text" && strings.TrimSpace(p.Text) != "" {
						run.Items = append(run.Items, TranscriptItem{Kind: ItemProse, At: it.Time, Text: p.Text})
					}
				case "tool":
					name, file := openCodeToolName(p.Tool)
					ti := TranscriptItem{Kind: ItemTool, At: it.Time, Tool: name}
					if file {
						ti.Path = p.Title
					}
					if p.Status == "error" {
						ti.Outcome = OutcomeError
					}
					run.Items = append(run.Items, ti)
				}
			}
			run.Ended = it.Time
		}
	}
	return m
}

// readOpenCodeTimeline reads up to timelineReadPages pages of the timeline; partial says older items were left out.
func (d *dash) readOpenCodeTimeline(ctx context.Context, id string) (items []TimelineItem, partial bool) {
	before := ""
	for n := 0; n < timelineReadPages; n++ {
		tl, err := d.readTimeline(ctx, harnessOpenCode, id, TimelinePage{Before: before, Limit: timelineReadItems})
		if err != nil {
			return items, len(items) > 0 || n > 0
		}
		items = append(items, tl.Items...)
		if tl.Next == "" {
			return items, false
		}
		before = tl.Next
	}
	return items, true
}

// openCodeAgentPage serves GET /session/opencode/<id> (not an archived session's: that stays the old page).
func (d *dash) openCodeAgentPage(w http.ResponseWriter, r *http.Request, id string) {
	ctx, cancel := context.WithTimeout(r.Context(), requestBound)
	defer cancel()
	det, err := d.src.SessionDetail(ctx, harnessOpenCode, id)
	switch {
	case errors.Is(err, ErrNotFound):
		http.Error(w, notFoundText, http.StatusNotFound)
		return
	case err != nil:
		w.Header().Set("Retry-After", "5")
		http.Error(w, unavailableText, http.StatusServiceUnavailable)
		return
	case det.Harness != harnessOpenCode || det.ID != id:
		http.Error(w, notFoundText, http.StatusNotFound)
		return
	}
	s := det.Session
	v := projPage{topBar: d.topBarFor(ctx, "projects")}
	l := v.Lang
	now := d.now()
	names := d.sessionNames(ctx, d.projectAgentNames(ctx))
	name := nameOf(names, s.ID, s.Title)
	ap := &agentPageView{Name: displayName(name), Lang: l, Href: sessionHref(harnessOpenCode, id), ProjectHref: "/", Project: l.T("menu.home"), DetailsHref: sessionHref(harnessOpenCode, id) + "/" + detailsSegment}
	ap.FaceSrc, ap.Letter = agentFace(name)
	if p := sessionPlace(s.Root); p != "" {
		ap.Project = p
	} else {
		ap.Project = l.T("v6.nowhere")
	}
	items, partial := d.readOpenCodeTimeline(ctx, id)
	model := transcriptFromTimeline(items, partial)
	if len(model.Runs) > 0 {
		ap.Work = d.agentWorkFrom(l, model, s.Root)
	} else {
		ap.Work = &agentWork{}
	}
	ap.Work.Title = s.Title
	ap.Work.Story = d.agentStoryOf(l, model, harnessOpenCode, id)
	ap.Work.Story.Whole, ap.Work.Story.Older = "", ""
	switch {
	case ap.Work.First != "":
		ap.Job = ap.Work.First
	case ap.Work.Asked != "":
		ap.Job = ap.Work.Asked
	default:
		ap.Job = cleanJobTitle(s.Title)
	}
	at := s.LastActivity
	st := stateOfSession(l, sessionRow{State: s.State, Archived: s.Archived}, at, now)
	ap.State = st.Word
	if st.Kind != StateWorks && !at.IsZero() {
		ap.LastRan, ap.LastISO = at.UTC().Format("2006-01-02 15:04 UTC"), at.UTC().Format(time.RFC3339)
	}
	ap.Facts = agentToolFacts(l, liveAgent{Tool: liveToolOpenCode, Model: d.openCodeModelOf(id), Machine: d.liveMachine})
	ap.Live = true
	v.Agent, v.Title = ap, ap.Name+" - Cirak"
	v.Script, v.ScriptName, v.LiveScript, v.StoryScript, v.TimeScript = true, scriptCore, true, true, true
	var buf bytes.Buffer
	if projectsTemplate.Execute(&buf, v) != nil {
		http.Error(w, "page unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// projectAgentNames are the raw names of the project agents: a session is named apart from them (the same list Home and the map give to sessionNames).
func (d *dash) projectAgentNames(ctx context.Context) []string {
	if d.projects == nil {
		return nil
	}
	m, err := d.projects.ProjectPages(ctx)
	if err != nil {
		return nil
	}
	var out []string
	for _, p := range m.Rows {
		if !projectName(p.Name) {
			continue
		}
		for _, ws := range projectWorkspaceViewsRaw(p.Workspaces) {
			for _, a := range ws.Agents {
				out = append(out, a.Name)
			}
		}
	}
	return out
}

// openCodeModelOf is the model the execution monitor saw the session use ("" when it did not watch it).
func (d *dash) openCodeModelOf(id string) string {
	if d.liveOC == nil {
		return ""
	}
	if snap, ok := d.liveOC.SessionLive(id); ok {
		return snap.Model
	}
	return ""
}
