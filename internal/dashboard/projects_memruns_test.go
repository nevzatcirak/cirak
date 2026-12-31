package dashboard

import (
	"regexp"
	"strings"
	"testing"
)

// MEMORY-GATE (D224 (2), task #2774): the default of "agents at once" follows the workspace's memory; the limits page says so beside the value and beside the form's field.
func TestAgentsAtOnceThatFollowsTheMemorySaysSoBesideTheValueAndTheField(t *testing.T) {
	m := projectModel()
	m.Rows[0].Limits[0] = ProjectLimit{Value: 2048, Ceiling: 8192}
	m.Rows[0].Limits[4] = ProjectLimit{Value: 2, Ceiling: 16, MemoryDefault: 2}                    // no max_runs anywhere: the memory's default
	m.Rows[1].Limits[4] = ProjectLimit{Value: 3, Ceiling: 16, FromProject: true, MemoryDefault: 4} // the project's own value stays; the field still says the default
	_, a := getProjects(t, m, "/projects/api")
	_, b := getProjects(t, m, "/projects/db")
	row := regexp.MustCompile(`<span class="sname">Agents at once</span><span class="sval">([^<]*)<span class="label"> · ([^<]*)</span></span>`)
	if g := row.FindStringSubmatch(a); g == nil || strings.TrimSpace(g[1]) != "2 of 16" || strings.TrimSpace(g[2]) != "the default for 2 GB of memory" {
		t.Errorf("api row: %v", g)
	}
	if g := row.FindStringSubmatch(b); g == nil || strings.TrimSpace(g[2]) != "set for this project" {
		t.Errorf("db row: %v", g)
	}
	hint := `<p class="label" id="pl-runs-hint">Empty: one agent per GB of the workspace&#39;s memory, at most 4 (`
	if !strings.Contains(a, hint+"2 for 2 GB).</p>") || !strings.Contains(b, hint+"4 for 4 GB).</p>") {
		t.Errorf("the field's hint is missing or wrong:\n%s", a)
	}
	if !regexp.MustCompile(`id="pl-runs"[^>]*aria-describedby="pl-runs-hint"`).MatchString(a) {
		t.Error("the field is not described by its hint")
	}
	if strings.Count(a, `aria-describedby=`) != 1 {
		t.Error("a field other than agents at once has a hint")
	}
	m.Rows[0].Limits[4] = ProjectLimit{Value: 4, Ceiling: 16} // the template says max_runs: no memory default, no hint
	if _, c := getProjects(t, m, "/projects/api"); strings.Contains(c, "pl-runs-hint") || strings.Contains(c, "the default for") {
		t.Error("a template's own max_runs is told as the memory's default")
	}
}
