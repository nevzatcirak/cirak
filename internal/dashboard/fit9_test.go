package dashboard

import (
	"strings"
	"testing"
	"time"
)

// CONSOLE-FIT-9 (task #2588): the seven small differences the desk found after FIT-8. Their numbers are rows of the same table as FIT-8's (fit8Table), so the table test asks for them and the
// spacing test allows a raw px only where the table has it.
func init() {
	fit8Table = append(fit8Table,
		// 2: framed buttons are in the action colour with the approved thin frame
		fit8Row{fit8Base, ".btn", "color", "var(--primary)", "Main, A-Agent: framed buttons #0B5A5E"},
		fit8Row{fit8Base, ".btn", "font-weight", "500", "Main: framed buttons 500"},
		// 3: an agent's rows are 43px, its files 52px
		fit8Row{fit8Base, ".agent-rows .hrow", "min-height", "43px", "A-Agent: What it did rows 43px"},
		fit8Row{fit8Base, ".agent-files .hrow", "min-height", "52px", "C-Changes: file rows 52px"},
		// 4: the yellow block
		fit8Row{fit8Base, ".soon", "padding", "14px var(--space-4)", "C-Settings: 14px 16px"},
		fit8Row{fit8Base, ".soon", "border-radius", "0", "C-Settings: square corners"},
		fit8Row{fit8Base, ".soon h2", "font-size", "1rem", "C-Settings: title 16px"},
		// 5: faces of what needs a yes, and the right column
		fit8Row{fit8Base, ".need .face", "width", "52px", "Main: 52px"},
		fit8Row{fit8Desk, ".home--two .need .face", "width", "84px", "A-Desktop: 84px"},
		fit8Row{fit8Desk, ".home--two", "grid-template-columns", "minmax(0, 1fr) 340px", "A-Desktop: flex 999 1 560px, aside 1 1 340px"},
		fit8Row{fit8Desk, ".home--two", "column-gap", "72px", "A-Desktop: gap 48px 72px"},
		fit8Row{fit8Desk, ".home--two", "row-gap", "48px", "A-Desktop: gap 48px 72px"},
		fit8Row{fit8Desk, ".home--two .home-side", "padding-top", "8px", "A-Desktop: aside padding-top 8px"},
		fit8Row{fit8Desk, ".home--two .home-side", "gap", "32px", "A-Desktop: aside gap 32px"},
		// 6: History on a desktop
		fit8Row{fit8Base, ".hlane", "grid-template-columns", "48px 11rem 1fr", "C-History: face 48px"},
		fit8Row{fit8Base, ".hlane", "gap", "14px", "C-History: lane gap"},
		fit8Row{fit8Base, ".hlane-bar", "height", "40px", "C-History: bars 40px"},
		fit8Row{fit8Base, ".hevents", "margin", "28px 0 0", "C-History: 28px before the list"},
		fit8Row{fit8Desk, ".hist-top", "margin-bottom", "28px", "C-History: 28px before the list"},
		fit8Row{fit8Base, ".hevents li", "gap", "24px", "C-History: list rows gap 24px"},
		// 7: a project
		fit8Row{fit8Base, ".ws", "margin-top", "22px", "C-Project: 22px between workspaces"},
	)
}

func TestFit9AStoppedWorkspaceSaysWhyWhenTheSourceKnows(t *testing.T) {
	for _, c := range []struct {
		min  int
		want string
	}{{60, "Stopped after an hour without work. Nothing is lost."}, {120, "Stopped after 2 hours without work. Nothing is lost."}, {90, "Stopped after 90 minutes without work. Nothing is lost."}, {0, "Nothing is lost; it starts again when an agent is asked to work in it."}, {5, "Nothing is lost; it starts again"}, {99999, "Nothing is lost; it starts again"}} {
		m := fitProjects(time.Date(2026, 1, 5, 20, 0, 0, 0, time.UTC))
		for i := range m.Rows {
			for j := range m.Rows[i].Workspaces {
				if m.Rows[i].Workspaces[j].State == "stopped" {
					m.Rows[i].Workspaces[j].IdleStopMinutes = c.min
				}
			}
		}
		_, body := getProjects(t, m, "/projects/cirak")
		if !strings.Contains(body, c.want) {
			t.Errorf("idle stop %d: the page lacks %q", c.min, c.want)
		}
	}
}
