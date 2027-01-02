package dashboard

import (
	"bytes"
	"context"
	"html/template"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// CONSOLE-MACHINES (the approved screens `E-Machines` and `E-Machine`, and the machine rows of `D-Machines`): the pages of a person's own machines on the main console, in the frame of CONSOLE-FIT.
// They READ a source that the second-machine slice (NODE-N2) fills; nothing of the machine registry is read here. Nil source: both routes answer 404 and Settings has no Machines row, so the pages
// stay hidden until something can tell them. The pages show what the source says and offer no button yet: Add a machine, Keep it, Remove, Save and Remove now are writes, and the dashboard has no
// write method (they go through the console gate to a socket of their own, which is N2's).

// MachineRow is one machine as the list tells it. Every text is capped and escaped by the template.
type MachineRow struct {
	ID, Name string
	// OS is a word ("Linux", "Mac"). Cores is what agents may use; CoresTotal the machine's (0: not known); with both set and Cores below the total the page says "4 of 16 cores".
	OS            string
	Cores         int
	CoresTotal    int
	State         string // "on", "busy", "away" (not seen), "waiting" (asks for your yes)
	AwayDays      int    // for "away": whole days since it was last seen
	MemUsedGB     float64
	MemForAgentGB float64 // what agents may use there (0: not known)
	Agents        []string
	NewWork       string // closed sentence from the source, e.g. "Yes, one more agent fits"
	RemoveInDays  int    // days until a machine that stays away is removed (0: not set)
}

// MachineHeld is work that exists only on a machine: the agent and how many changed files are not published.
type MachineHeld struct {
	Agent string
	Files int
}

// MachineDetail is the page of one machine.
type MachineDetail struct {
	MachineRow
	// RemoveAfterDays is the setting "Remove it when it stays away for": 7, 30, 90 or 0 (never).
	RemoveAfterDays int
	Held            []MachineHeld
}

// MachinesSource is the read-only reader of the machine pages. Nil: the routes answer 404 and Settings has no Machines row. It carries no write method.
// A source returns only the machines the operator of the request (operatorFrom(ctx)) may see: for an administrator, only their own; the page shows what it is given and filters nothing.
type MachinesSource interface {
	Machines(ctx context.Context) ([]MachineRow, error)
	Machine(ctx context.Context, id string) (MachineDetail, bool, error)
}

const (
	machinesRoute  = "/machines"
	machinesPrefix = "/machines/"
	maxMachines    = 16 // the registry's own bound
)

type machineAgentView struct{ FaceSrc, Letter, Name string }

type machineRowView struct {
	Href, Name, Sub, State, StateClass, Mem string
	MemPct                                  int
	HasMem                                  bool
	Agents                                  []machineAgentView
	NewWork                                 string
}

type machinesPage struct {
	Title string
	topBar
	Rows       []machineRowView
	Problem    bool
	One        bool
	Name, Sub  string
	StateText  string
	StateClass string
	Options    []machineOption
	Mem        string
	Cores      string
	RemoveNote string
	Held       []machineHeldView
}

type machineOption struct {
	Label   string
	Current bool
}

type machineHeldView struct{ Title, Text string }

func machineSub(r MachineRow) string {
	os := capText(r.OS, 20)
	switch {
	case r.Cores > 0 && r.CoresTotal > r.Cores:
		return strings.TrimPrefix(os+", "+strconv.Itoa(r.Cores)+" of "+strconv.Itoa(r.CoresTotal)+" cores", ", ")
	case r.Cores > 0:
		return strings.TrimPrefix(os+", "+plural(r.Cores, "core", "cores"), ", ")
	}
	return os
}

func machineState(r MachineRow) (text, class string) {
	switch r.State {
	case "on":
		return "On", "on"
	case "busy":
		return "Busy", "busy"
	case "waiting":
		return "Waiting for your yes", "busy"
	case "away":
		if r.AwayDays <= 0 {
			return "Not seen just now", "away"
		}
		return "Not seen for " + plural(r.AwayDays, "day", "days"), "away"
	}
	return "Unknown", "away"
}

// machineIDRE is the shape of a machine's id, the same pattern as machine.ValidMachineID. It is a copy because this package cannot import internal/machine (that reaches internal/audit,
// whose test imports the dashboard: an import cycle); TestTheMachineIDPatternIsTheRegistrys pins the two together.
var machineIDRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

func validMachineID(s string) bool { return machineIDRE.MatchString(s) }

// finite says a number is a number a person can read: not NaN, not infinite.
func finite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }

func gbText(f float64) string {
	s := strconv.FormatFloat(f, 'f', 1, 64)
	return strings.TrimSuffix(s, ".0")
}

func machineMem(r MachineRow) (text string, pct int, ok bool) {
	if !finite(r.MemForAgentGB) || !finite(r.MemUsedGB) || r.MemForAgentGB <= 0 || r.MemUsedGB < 0 {
		return "Unknown", 0, false
	}
	pct = int(r.MemUsedGB / r.MemForAgentGB * 100)
	if pct > 100 {
		pct = 100
	}
	if pct < 0 {
		pct = 0
	}
	return gbText(r.MemUsedGB) + " of " + gbText(r.MemForAgentGB) + " GB", pct, true
}

func machineAgents(names []string) []machineAgentView {
	var out []machineAgentView
	for _, n := range names {
		if len(out) == 4 {
			break
		}
		src, letter := agentFace(n)
		out = append(out, machineAgentView{FaceSrc: src, Letter: letter, Name: displayName(capText(n, 32))})
	}
	return out
}

func machineRemoveNote(r MachineRow) string {
	if r.State != "away" || r.RemoveInDays <= 0 {
		return ""
	}
	return "Removed in " + plural(r.RemoveInDays, "day", "days") + " if it stays away."
}

func (d *dash) machinesHandler(one bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d.machines == nil {
			http.NotFound(w, r)
			return
		}
		v := machinesPage{Title: "Machines - Cirak", topBar: d.topBarIn(r.Context(), "machines", machinesRoute), One: one}
		status := http.StatusOK
		if one {
			id := strings.TrimPrefix(r.URL.Path, machinesPrefix)
			if !validMachineID(id) { // the page checks the id itself: a source is never asked with a path
				http.NotFound(w, r)
				return
			}
			m, ok, err := d.machines.Machine(r.Context(), id)
			switch {
			case err != nil:
				v.Problem, status = true, http.StatusServiceUnavailable
			case !ok:
				http.NotFound(w, r)
				return
			default:
				v.fillMachine(m)
			}
		} else {
			rows, err := d.machines.Machines(r.Context())
			if err != nil {
				v.Problem, status = true, http.StatusServiceUnavailable
			}
			if len(rows) > maxMachines {
				rows = rows[:maxMachines]
			}
			for _, m := range rows {
				text, class := machineState(m)
				mem, pct, has := machineMem(m)
				note := machineRemoveNote(m)
				nw := capText(m.NewWork, 80)
				if note != "" {
					nw = strings.TrimSuffix(nw, ".") + ". " + note
				}
				v.Rows = append(v.Rows, machineRowView{Href: machinesPrefix + m.ID, Name: capText(m.Name, 40), Sub: machineSub(m), State: text, StateClass: class,
					Mem: mem, MemPct: pct, HasMem: has, Agents: machineAgents(m.Agents), NewWork: nw})
			}
		}
		var buf bytes.Buffer
		if machinesTemplate.Execute(&buf, v) != nil {
			http.Error(w, "page unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_, _ = w.Write(buf.Bytes())
	})
}

func (v *machinesPage) fillMachine(m MachineDetail) {
	v.Name, v.Sub = capText(m.Name, 40), machineSub(m.MachineRow)
	v.StateText, v.StateClass = machineState(m.MachineRow)
	for _, o := range []struct {
		label string
		days  int
	}{{"7 days", 7}, {"30 days", 30}, {"90 days", 90}, {"Never", 0}} {
		v.Options = append(v.Options, machineOption{Label: o.label, Current: o.days == m.RemoveAfterDays})
	}
	v.RemoveNote = machineRemoveNote(m.MachineRow)
	if v.RemoveNote != "" {
		v.RemoveNote = "In " + plural(m.RemoveInDays, "day", "days") + ". You are told a week before."
	}
	v.Mem, _, _ = machineMem(m.MachineRow)
	v.Cores = machineSub(m.MachineRow)
	n := 0
	for _, h := range m.Held {
		if h.Files > 0 {
			n++
		}
	}
	if n > 0 {
		title := "One agent has work there"
		if n > 1 {
			title = strconv.Itoa(n) + " agents have work there"
		}
		for _, h := range m.Held {
			if h.Files > 0 {
				v.Held = append(v.Held, machineHeldView{Title: title, Text: displayName(capText(h.Agent, 32)) + " changed " + plural(h.Files, "file", "files") + " that are not published. They stay on that computer, also after it is removed."})
				title = ""
			}
		}
	}
}

var machinesTemplate = template.Must(template.New("machines").Funcs(langFuncs).Parse(`<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<title>{{.Title}}</title>
<link rel="stylesheet" href="/dashboard.css">
<script src="/theme.js"></script>
<link rel="stylesheet" href="/look.css">
</head>
<body>
<a class="skip" href="#content">{{t .Lang "frame.skip"}}</a>
` + siteHeader + sideOpen + `<main id="content" tabindex="-1" class="wrap machines"{{with .ContentEN}} lang="{{.}}"{{end}}>
<section aria-labelledby="h-main" class="cards">
{{if .One}}<p class="back"><a href="/machines">Machines</a></p>
<h1 id="h-main">{{.Name}}</h1>
<p class="label pj-sub">{{.StateText}}</p>
{{if .Problem}}<p class="state state--error">This machine could not be read just now. Nothing was changed.</p>
{{else}}<h2>Remove it when it stays away for</h2>
<ul class="mopts" aria-label="Remove it when it stays away for">{{range .Options}}<li class="btn{{if .Current}} btn--primary" aria-current="true{{end}}">{{.Label}}</li>{{end}}</ul>
{{if .RemoveNote}}<p class="label">{{.RemoveNote}}</p>
{{end}}<div class="mfacts"><div><span class="sname">Memory for agents</span><span>{{.Mem}}</span></div><div><span class="sname">Processor</span><span>{{.Cores}}</span></div></div>
{{range .Held}}<section class="mheld">{{if .Title}}<strong>{{.Title}}</strong>{{end}}<p>{{.Text}}</p></section>
{{end}}{{end}}{{else}}<h1 id="h-main">Machines</h1>
<p class="label pj-sub">New work goes to the machine that has room and already knows the project.</p>
{{if .Problem}}<p class="state state--error">The machines could not be read just now. Nothing was changed.</p>
{{else if not .Rows}}<p class="state">No machine yet.</p>
{{else}}<div class="table-wrap"><table class="mtable"><thead><tr><th scope="col">Machine</th><th scope="col">State</th><th scope="col">Memory for agents</th><th scope="col">Working now</th><th scope="col">New work</th></tr></thead>
<tbody>{{range .Rows}}<tr><td><a class="sname" href="{{.Href}}">{{.Name}}</a><br><span class="label">{{.Sub}}</span></td>
<td><span class="mstate mstate--{{.StateClass}}">{{.State}}</span></td>
<td>{{if .HasMem}}<progress class="mbar" max="100" value="{{.MemPct}}"></progress><br>{{end}}<span class="label">{{.Mem}}</span></td>
<td>{{if .Agents}}<span class="mfaces">{{range .Agents}}<span class="magent">{{if .FaceSrc}}<img class="face" src="{{.FaceSrc}}" alt="{{.Name}}" width="34" height="34">{{else}}<span class="face face--letter" role="img" aria-label="{{.Name}}">{{.Letter}}</span>{{end}}</span>{{end}}</span>{{else}}<span class="label">None</span>{{end}}</td>
<td>{{.NewWork}}</td></tr>
{{end}}</tbody></table></div>
<p class="label">A removed machine can come back: it asks again, and works after your yes. Files that were not published stay on that computer until its owner deletes them.</p>
{{end}}{{end}}</section>
</main>` + sideClose + `
</body>
</html>
`))
