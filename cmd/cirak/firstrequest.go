package main

import (
	"context"
	"log"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nevzatcirak/cirak/internal/archives"
	"github.com/nevzatcirak/cirak/internal/claudewire"
	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/overlay"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/seed"
)

// maxFirstRequest is the most characters of the first request the record keeps (HOME-WORDS, #2884, D237 (3)); the overlay store refuses more.
const maxFirstRequest = 200

// firstRequestText is what is kept of the prompt a person gave an agent first: the first line that holds a word, with the control characters taken out, the masking of secrets the Bridge
// already has applied to it, white space made single spaces and cut at a word to at most maxFirstRequest characters (the cut is marked by "…"). "" when nothing is left.
func firstRequestText(prompt string, red *dashboard.Redactor) string {
	if !utf8.ValidString(prompt) {
		prompt = strings.ToValidUTF8(prompt, "")
	}
	for _, line := range strings.Split(prompt, "\n") {
		line = strings.Map(func(r rune) rune {
			switch {
			case unicode.IsControl(r):
				return ' '
			case unicode.Is(unicode.Cf, r):
				return -1 // bidi controls, zero-width characters and the BOM are dropped, not turned into a space
			}
			return r
		}, line)
		line = strings.Join(strings.Fields(line), " ")
		if line == "" {
			continue
		}
		if red != nil {
			line, _ = red.Redact(line)
		}
		return cutFirstRequest(line)
	}
	return ""
}

// cutFirstRequest cuts a line at a word so that the line and its mark are at most maxFirstRequest characters.
func cutFirstRequest(s string) string {
	r := []rune(s)
	if len(r) <= maxFirstRequest {
		return s
	}
	cut := maxFirstRequest - 1
	for cut > 0 && !unicode.IsSpace(r[cut]) {
		cut--
	}
	if cut < maxFirstRequest/2 { // a word longer than half the room is cut where it stands
		cut = maxFirstRequest - 1
	}
	return strings.TrimSpace(string(r[:cut])) + "…"
}

// firstRequests is the mcp.FirstRequestSink over the overlay store: the directory of a Claude session of an agent is <state>/<workspace id>/work/<agent>[/…] (layout 2), and the first
// request is kept in that workspace's record under that agent, once. A directory of any other shape (a root of a templated lifecycle path, a layout 1 workspace whose one agent is work/ itself)
// keeps nothing. Nothing is logged with the text.
type firstRequests struct {
	store *overlay.Store
	state string
	red   *dashboard.Redactor
}

func (f firstRequests) RecordFirstRequest(ctx context.Context, dir, prompt string) {
	id, agent, ok := f.agentOf(dir)
	if !ok {
		return
	}
	text := firstRequestText(prompt, f.red)
	if text == "" {
		return
	}
	if _, err := f.store.RecordFirstRequest(ctx, id, agent, text); err != nil {
		log.Printf("first request: %s/%s not kept: %v", id, agent, err)
	}
}

// agentOf is the workspace ID and the agent a session directory names, "" and false for any other directory.
func (f firstRequests) agentOf(dir string) (string, string, bool) {
	if f.state == "" || f.store == nil {
		return "", "", false
	}
	rel, err := filepath.Rel(f.state, filepath.Clean(dir))
	if err != nil {
		return "", "", false
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) < 3 || parts[1] != "work" || !workspace.ValidID(parts[0]) || !seed.ValidAgent(parts[2]) {
		return "", "", false
	}
	return parts[0], parts[2], true
}

var _ mcp.FirstRequestSink = firstRequests{}
var _ mcp.AgentModelRecord = firstRequests{}

// AgentModel is the model the agent of this session directory was last asked to use, "" when none is kept or the directory is no agent's (MODEL-PER-AGENT-2).
func (f firstRequests) AgentModel(dir string) string {
	return f.modelOf(dir, func(r overlay.WorkspaceRecord) map[string]string { return r.AgentModels })
}

// RanModel is the model the agent's last run really used, "" when it is not known.
func (f firstRequests) RanModel(dir string) string {
	return f.modelOf(dir, func(r overlay.WorkspaceRecord) map[string]string { return r.RanModels })
}

func (f firstRequests) modelOf(dir string, of func(overlay.WorkspaceRecord) map[string]string) string {
	id, agent, ok := f.agentOf(dir)
	if !ok || f.store == nil {
		return ""
	}
	recs, err := f.store.WorkspaceRecords()
	if err != nil {
		return ""
	}
	for _, r := range recs {
		if r.ID == id {
			return of(r)[agent]
		}
	}
	return ""
}

// KeepAgentModel keeps the model a request named as the agent's; a directory that is no agent's keeps nothing. Only the Bridge calls it, after a request was accepted.
func (f firstRequests) KeepAgentModel(ctx context.Context, dir, model string) bool {
	id, agent, ok := f.agentOf(dir)
	if !ok || f.store == nil {
		return false
	}
	if err := f.store.SetAgentModel(ctx, id, agent, model); err != nil {
		log.Printf("model: %s/%s not kept: %v", id, agent, err)
		return false
	}
	return true
}

// KeepRanModel keeps the model the stream said a run in this directory uses: the runner's own hook, with the same shape rules.
func (f firstRequests) KeepRanModel(dir, model string) {
	if id, agent, ok := f.agentOf(dir); ok && f.store != nil {
		if err := f.store.SetRanModel(context.Background(), id, agent, model); err != nil {
			log.Printf("model: %s/%s ran-model not kept: %v", id, agent, err)
		}
	}
}

// wireFirstRequests keeps the first request of an agent in the record of its workspace (HOME-WORDS). Only a Bridge with a workspace runtime has such a record.
func wireFirstRequests(s *mcp.Server, wsrt *workspaceRuntime, env func(string) string, claude *claudewire.Harness) {
	if s == nil || wsrt == nil || wsrt.store == nil || wsrt.state == "" {
		return
	}
	red, err := dashboard.RedactorFromEnv(env)
	if err != nil {
		red = dashboard.DefaultRedactor() // the dashboard's own start refuses a bad value; the shipped list still masks here
	}
	fr := firstRequests{store: wsrt.store, state: wsrt.state, red: red}
	s.FirstRequests, s.AgentModels = fr, fr
	if claude != nil {
		claude.SetModelRan(fr.KeepRanModel) // MODEL-PER-AGENT-2: the model a run really used, as the stream said it, kept with the agent
	}
	archives.SetAfterDelete(forgetAfterArchiveDelete(wsrt.store, archiveRemains(wsrt.artifactDir))) // the record goes when the agent's archive is deleted, and stays while there is one
}

// forgetAfterArchiveDelete is the function the archives package tells of each deleted archive: what the workspace's record kept of that agent goes with it.
func forgetAfterArchiveDelete(st *overlay.Store, remains func(workspace, agent string) bool) func(archives.Archive) {
	return func(a archives.Archive) {
		if (a.Kind != "" && a.Kind != archives.KindAgent) || a.Agent == "" { // a workspace's or a project's export has no agent of its own: a removed workspace's record keeps no text already (its tombstone drops them), and nothing is asked of the store for a name that is not there
			return
		}
		if remains != nil && remains(a.Workspace, a.Agent) { // a name used again: an older archive going does not take what a newer archive or the live agent of that name still needs
			return
		}
		if err := st.ForgetAgent(context.Background(), a.Workspace, a.Agent); err != nil {
			log.Printf("first request: %s/%s not forgotten: %v", a.Workspace, a.Agent, err)
		}
	}
}

// firstRequestsOf reads, in one pass over the registry file, the first request kept for each agent of each workspace, by workspace ID. A store that cannot be read gives none: the page
// then shows what it showed before.
func firstRequestsOf(st *overlay.Store) map[string]map[string]string {
	recs, err := st.WorkspaceRecords()
	if err != nil {
		return nil
	}
	out := map[string]map[string]string{}
	for _, r := range recs {
		if len(r.FirstRequests) > 0 {
			out[r.ID] = r.FirstRequests
		}
	}
	return out
}

// modelsOf reads the asked and the ran model of every agent of every workspace, by workspace ID then agent name.
func modelsOf(st *overlay.Store) (asked, ran map[string]map[string]string) {
	recs, err := st.WorkspaceRecords()
	if err != nil {
		return nil, nil
	}
	asked, ran = map[string]map[string]string{}, map[string]map[string]string{}
	for _, r := range recs {
		if len(r.AgentModels) > 0 {
			asked[r.ID] = r.AgentModels
		}
		if len(r.RanModels) > 0 {
			ran[r.ID] = r.RanModels
		}
	}
	return asked, ran
}

// shortJobsOf reads, in one pass, the short job kept for each agent of each workspace, by workspace ID (STORE-3041: the one store of the agent's words). None when it cannot be read.
func shortJobsOf(st *overlay.Store) map[string]map[string]string {
	recs, err := st.WorkspaceRecords()
	if err != nil {
		return nil
	}
	out := map[string]map[string]string{}
	for _, r := range recs {
		if len(r.ShortJobs) > 0 {
			out[r.ID] = r.ShortJobs
		}
	}
	return out
}

// archiveRemains says whether an archive of this workspace and agent is still listed. A list that cannot be read, or has an unreadable entry, says yes: nothing is forgotten on a doubt.
func archiveRemains(artifactDir string) func(workspace, agent string) bool {
	return func(ws, agent string) bool {
		if artifactDir == "" {
			return false
		}
		all, unreadable, err := archives.ListArchives(artifactDir)
		if err != nil || unreadable > 0 {
			return true
		}
		for _, a := range all {
			if a.Workspace == ws && a.Agent == agent {
				return true
			}
		}
		return false
	}
}
