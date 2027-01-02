package dashboard

import (
	"html/template"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
	"github.com/nevzatcirak/cirak/internal/steps"
)

// V6-2 (#3180, D265): "What it did" of the agent's page, as the drawing has it: the steps of the agent in the order they happened, newest first, each with a time, the words of what it did
// and, when it spoke, its own sentence. They come from what the Bridge already reads, the transcript model of the agent's newest Claude Code session (agentWorkOf reads it once; this file reads
// nothing). The model carries no command, no output and no line of a change (ADR-041 invariant 8), so a step says what kind of thing it did and never what was in it: the person opens a
// step and the page asks the existing per-item route (transcript/output/<execution>:<seq>/{input,output}: cleaned, redacted, cut at 4 KiB) on demand; that text is never in the page's own answer.
// Reads beside each other fold into one step ("Read 12 files"). Thirty steps are shown; the rest is one link to the whole conversation.

const (
	storyMax      = 30   // the steps shown, newest first
	storyMaxScan  = 2000 // the items walked: a very long history costs this much and no more
	storySentence = 240  // runes of the agent's own sentence
)

// The eight stations of the map: a step belongs to one (reads and writes are "files"; a helper is the eighth).
func stationOf(k steps.Kind) string {
	if k == steps.Read || k == steps.Write {
		return "files"
	}
	return string(k)
}

type asStep struct {
	Station  string // the map's station: the filter of the list
	Kind     string
	Title    string
	Sentence string // the agent's own sentence (a think step), or the person's words (a message step): cleaned, redacted, cut
	Dur      string
	Failed   bool
	InHref   string // the per-item routes; "" when the call has no sequence number
	OutHref  string
	When     string // HH:MM UTC; the page's script writes it in the person's own zone
	WhenISO  string
	Fold     int    // > 1: that many reads folded into this step
	Item     string // the id of the step in the list (the script keeps an open step by it)
	at       time.Time
}

type agentStory struct {
	Steps    []asStep
	Total    int    // all the steps read, folded ones counted once
	Older    string // the whole conversation: "" when nothing is left out
	Whole    string // the address of the transcript page, "" when unknown
	Partial  bool   // the history begins in the middle: the older steps are not in the record
	Added    int    // the agent's own lines, from the calls of its own Edit and Write (never the lines that came with a branch change: #3176 point 2)
	Removed  int
	Unread   int // edits whose lines could not be counted
	HasLines bool
	Marks    []struct{} // one mark for each of the newest steps, at most twelve: the strip under the card
}

// agentStoryOf builds the list from a model of a readable session. harness and id name the session for the links.
func (d *dash) agentStoryOf(l i18n.Lang, m TranscriptModel, harness, id string) *agentStory {
	st := &agentStory{Partial: m.Partial}
	if id != "" && harness == "claudecode" {
		st.Whole = transcriptHref(harness, id)
	}
	for _, c := range m.Changes {
		st.Added += clampInt(c.Added, 0, 1<<30)
		st.Removed += clampInt(c.Removed, 0, 1<<30)
		st.Unread += clampInt(c.Unreadable, 0, 1<<30)
	}
	st.HasLines = len(m.Changes) > 0
	var all []asStep
	scanned, firstJob := 0, true
	for ri, r := range m.Runs {
		if scanned > storyMaxScan {
			break
		}
		if !r.Started.IsZero() || strings.TrimSpace(r.Prompt) != "" {
			switch {
			case r.Bootstrap:
			case strings.TrimSpace(r.Prompt) != "":
				s := asStep{Station: "message", Kind: string(steps.Message), at: r.Started}
				s.Sentence, _ = d.transcriptText(r.Prompt, storySentence)
				s.Title = l.T("as.asked")
				if firstJob {
					s.Title, firstJob = l.T("as.job"), false
				}
				all = append(all, s)
			}
		}
		for i, it := range r.Items {
			scanned++
			var s asStep
			switch it.Kind {
			case ItemProse:
				t, _ := d.transcriptText(it.Text, storySentence)
				if strings.TrimSpace(t) == "" {
					continue
				}
				s = asStep{Station: "think", Kind: string(steps.Think), Sentence: t, Title: l.T("as.said")}
			case ItemSubagent:
				s = asStep{Station: "helper", Kind: string(steps.Helper), Title: l.T("as.helper", l.N("count.step", clampInt(it.Count, 0, 1<<20)))}
			case ItemTool:
				k, _ := steps.Classify(it.Tool, "")
				s = asStep{Station: stationOf(k), Kind: string(k)}
				switch k {
				case steps.Read:
					s.Title = l.T("as.read.one")
					if it.Path != "" {
						name, _ := d.transcriptText(path.Base(it.Path), agentPathRunes)
						s.Title = l.T("as.read", name)
					}
					s.Fold = 1
				case steps.Write:
					s.Title = l.T("as.wrote.files")
					if it.Path != "" {
						name, _ := d.transcriptText(path.Base(it.Path), agentPathRunes)
						s.Title = l.T("as.wrote", name)
					}
				case steps.Net:
					s.Title = l.T("as.net")
				case steps.Think:
					s.Title = l.T("as.planned")
				default:
					s.Title = l.T("as.command")
				}
				if it.Outcome == OutcomeError || it.Outcome == OutcomeDenied {
					s.Failed = true
					s.Title += l.T("as.failed")
				}
				if it.HasDur && it.DurMS >= 0 {
					s.Dur = durWords(l, it.DurMS)
				}
				s.InHref, s.OutHref = itemHrefs(transcriptHref(harness, id), r.ExecutionID, it.Seq)
				if id == "" || harness != "claudecode" {
					s.InHref, s.OutHref = "", ""
				}
			default:
				continue
			}
			s.at = it.At
			s.Item = "s" + strconv.Itoa(ri) + "-" + strconv.Itoa(i)
			all = append(all, s)
		}
	}
	// reads beside each other are one step: the time of the last, the calls counted, the links dropped (a fold opens nothing)
	var folded []asStep
	for _, s := range all {
		if n := len(folded); n > 0 && s.Fold == 1 && folded[n-1].Fold >= 1 && folded[n-1].Kind == string(steps.Read) && !folded[n-1].Failed && !s.Failed {
			p := &folded[n-1]
			p.Fold++
			p.Title = l.T("as.read.n", l.N("count.file", p.Fold))
			p.InHref, p.OutHref, p.Dur, p.at = "", "", "", s.at
			p.Item = s.Item
			continue
		}
		folded = append(folded, s)
	}
	st.Total = len(folded)
	st.Marks = make([]struct{}, min(len(folded), 12))
	for i := len(folded) - 1; i >= 0 && len(st.Steps) < storyMax; i-- { // newest first
		s := folded[i]
		if !s.at.IsZero() {
			s.When, s.WhenISO = s.at.UTC().Format("15:04"), s.at.UTC().Format(time.RFC3339)
		}
		st.Steps = append(st.Steps, s)
	}
	if st.Total > len(st.Steps) || m.Partial {
		st.Older = st.Whole
	}
	return st
}

func init() { template.Must(projectsTemplate.Parse(agentStoryTemplates)) }

// agentStoryTemplates are the parts of the agent's page that V6-2 draws when the page has a story: the live map panel (also used by the old page), the card of what it does now with the strip of its
// steps, the list "What it did", and the result with the technical details folded.
const agentStoryTemplates = `{{define "astory"}}{{with .Story}}{{if or $.Job $.Work.Now}}<section class="anow" aria-label="{{t $.Lang "as.now"}}">{{with $.Job}}<b>{{.}}</b>{{end}}{{with $.Work.Now}}<p class="act">{{.}}</p>{{end}}{{if .Marks}}<span class="strip" aria-hidden="true">{{range .Marks}}<i></i>{{end}}</span>{{end}}</section>{{end}}
<section class="asteps" id="asteps" data-w-j="{{t $.Lang "as.job"}}" aria-labelledby="h-did"><div class="sec"><h2 id="h-did">{{t $.Lang "as.h"}}</h2><span>{{tn $.Lang "as.count" .Total}}</span><button class="act" type="button" id="as-all" hidden>{{t $.Lang "as.all"}}</button></div>
{{if .Steps}}<ol id="as-list"{{with index .Steps 0}}{{if .WhenISO}} data-newest="{{.WhenISO}}"{{end}}{{end}}>
{{range .Steps}}<li data-st="{{.Station}}" data-item="{{.Item}}"{{if .Failed}} class="bad"{{end}}>{{if .WhenISO}}<time datetime="{{.WhenISO}}" data-loc="">{{.When}}</time>{{else}}<span></span>{{end}}<div class="as-m"><span class="as-t">{{.Title}}</span>{{with .Sentence}}<p class="as-say">{{.}}</p>{{end}}</div><span class="as-d">{{.Dur}}</span>{{if .InHref}}<span class="as-io"><a href="{{.InHref}}" data-sheet="{{t $.Lang "sheet.close"}}">{{t $.Lang "as.in"}}</a> <a href="{{.OutHref}}" data-sheet="{{t $.Lang "sheet.close"}}">{{t $.Lang "as.out"}}</a></span>{{end}}</li>
{{end}}</ol><button type="button" class="act" id="as-new" role="status" hidden data-new="{{t $.Lang "as.new"}}" data-new1="{{t $.Lang "as.new.one"}}"></button>{{else}}<p class="soft">{{t $.Lang "as.none"}}</p>{{end}}
{{if .Partial}}<p class="label">{{t $.Lang "as.partial"}}</p>{{end}}{{with .Older}}<p><a class="act" href="{{.}}">{{t $.Lang "as.whole"}}</a></p>{{end}}</section>{{end}}{{end}}
{{define "aresult"}}{{with .Story}}<section class="aresult" aria-labelledby="h-res"><h2 id="h-res" class="agent-h">{{t $.Lang "as.result"}}</h2><dl class="agent-dl">
<div><dt>{{t $.Lang "as.lines"}}</dt><dd>{{if .HasLines}}<span class="plus">+{{.Added}}</span> <span class="minus">−{{.Removed}}</span>{{if .Unread}} <span class="soft">{{t $.Lang "as.unread" .Unread}}</span>{{end}}{{else}}{{t $.Lang "as.nolines"}}{{end}}</dd></div>
{{with $.Branch}}<div><dt>{{t $.Lang "agent.fact.branch"}}</dt><dd>{{.}}</dd></div>{{end}}
</dl></section>{{end}}{{end}}`
