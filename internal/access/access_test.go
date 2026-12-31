package access

import (
	"os"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/owner"
)

// The test is made from the table of ADR-044 section 2: every cell of the record is a cell of Allow, and nothing else is allowed.

var relCols = map[string]Relation{"its owner": Owner, "their manager": Manager, "the administrator": Administrator, "anyone else": Anyone}
var verdicts = map[string]Verdict{"yes": Yes, "logged": Logged, "write": Write, "no": No}

func adrRows(t *testing.T) map[string]map[Relation]Verdict {
	t.Helper()
	b, err := os.ReadFile("../../docs/adr/ADR-044-several-users.md")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	i, j := strings.Index(src, "<!-- who-table:begin -->"), strings.Index(src, "<!-- who-table:end -->")
	if i < 0 || j < i {
		t.Fatal("the who-table markers are missing")
	}
	var cols []string
	out := map[string]map[Relation]Verdict{}
	for _, ln := range strings.Split(src[i:j], "\n") {
		if !strings.HasPrefix(ln, "|") || strings.HasPrefix(ln, "|---") {
			continue
		}
		parts := strings.Split(strings.Trim(ln, "| "), "|")
		for k := range parts {
			parts[k] = strings.TrimSpace(strings.Trim(strings.TrimSpace(parts[k]), "`"))
		}
		if cols == nil {
			cols = parts
			continue
		}
		row := map[Relation]Verdict{}
		for k := 1; k < len(parts); k++ {
			rel, ok := relCols[cols[k]]
			v, ok2 := verdicts[parts[k]]
			if !ok || !ok2 {
				t.Fatalf("row %q: column %q cell %q is not known", parts[0], cols[k], parts[k])
			}
			row[rel] = v
		}
		out[parts[0]] = row
	}
	return out
}

func TestAllowIsTheTableOfTheRecordCellForCell(t *testing.T) {
	table := adrRows(t)
	if len(table) != len(Rows) {
		t.Fatalf("the record has %d rows, the code %d", len(table), len(Rows))
	}
	for _, row := range Rows {
		want, ok := table[string(row)]
		if !ok {
			t.Errorf("row %q is not in the record", row)
			continue
		}
		for rel, v := range want {
			if got := Allow(rel, row); got != v {
				t.Errorf("%q for %v: got %v, the record says %v", row, rel, got, v)
			}
		}
	}
}

func TestClosedByDefault(t *testing.T) {
	for _, rel := range []Relation{Owner, Manager, Administrator, Anyone, Relation(0), Relation(99), Relation(-1)} {
		if Allow(rel, Row("see: something new")) != No || Allow(rel, "") != No {
			t.Errorf("a row the table does not name is allowed for %v", rel)
		}
	}
	for _, row := range Rows {
		if Allow(Relation(99), row) != No || Allow(Relation(-1), row) != No {
			t.Errorf("an unknown relation may %q", row)
		}
		if Allow(Anyone, row) != No {
			t.Errorf("anyone else may %q", row)
		}
	}
	if Allow(Relation(0), RowSeeState) != No {
		t.Error("the zero relation is not closed")
	}
}

func TestTheRulesOfTheRecordHold(t *testing.T) {
	for _, rel := range []Relation{Manager, Administrator, Anyone} {
		for _, row := range []Row{RowActSend, RowActMerge, RowActStart} {
			if Allow(rel, row) != No {
				t.Errorf("only the owner acts: %v may %q", rel, row)
			}
		}
		if Allow(rel, RowSeeSecrets) != No {
			t.Errorf("%v reads a secret", rel)
		}
	}
	if Allow(Owner, RowSeeSecrets) != Write {
		t.Error("the owner may set a secret and never read it")
	}
	for _, rel := range []Relation{Manager, Administrator} {
		if Allow(rel, RowSeeConversation) != Logged || Allow(rel, RowSeeChanges) != Logged {
			t.Errorf("an opening by %v is not logged", rel)
		}
	}
	if Allow(Administrator, RowActStop) != Logged || Allow(Manager, RowActStop) != No {
		t.Error("only the administrator may stop, and it is logged")
	}
	for _, rel := range []Relation{Owner, Manager, Administrator, Anyone} {
		if Allow(rel, RowActWhoManages) != No {
			t.Errorf("%v changes who manages whom", rel)
		}
	}
}

func TestRelateTodayIsOwnerOrAnyone(t *testing.T) {
	if Relate("default", "default") != Owner || Relate("default", "elif") != Administrator || Relate("elif", "default") != Anyone || Relate("", "") != Anyone || Relate("elif", "elif") != Owner {
		t.Error("Relate")
	}
	if Relate("default", "") != Owner {
		t.Error("a record with no owner stored is the fixed owner's")
	}
}

func TestCheckHidesWhatTheTableRefuses(t *testing.T) {
	if _, err := Check("default", "default", RowSeeState); err != nil {
		t.Errorf("the one person is refused their own: %v", err)
	}
	if _, err := Check("elif", "default", RowSeeState); err != ErrNotFound {
		t.Errorf("another's record: %v, want ErrNotFound (as if it did not exist)", err)
	}
	if _, err := Check("default", "elif", RowActSend); err != ErrNotFound {
		t.Errorf("the administrator sends to another's agent: %v", err)
	}
	if !Visible("default", "", RowSeeState) || !Visible("default", "elif", RowSeeState) || Visible("elif", "default", RowSeeState) || Visible("", "default", RowSeeState) {
		t.Error("Visible: the administrator sees, a stranger and nobody do not")
	}
	got := Filter("elif", RowSeeState, []string{"a", "b", "c"}, func(s string) string {
		if s == "b" {
			return "elif"
		}
		return ""
	})
	if len(got) != 1 || got[0] != "b" {
		t.Errorf("Filter = %v", got)
	}
}

func TestTheFixedOwnerIsTheOwnerPackages(t *testing.T) {
	if fixed != owner.Fixed {
		t.Errorf("fixed = %q, owner.Fixed = %q", fixed, owner.Fixed)
	}
}

func TestEveryToolAndRouteNamesARowOrIsOpenAndNothingElseIsAllowed(t *testing.T) {
	for name, row := range ToolRows {
		found := false
		for _, r := range Rows {
			found = found || r == row
		}
		if !found {
			t.Errorf("tool %q names an unknown row %q", name, row)
		}
	}
	for name := range OpenTools {
		if _, both := ToolRows[name]; both {
			t.Errorf("tool %q is both open and in a row", name)
		}
	}
	if _, ok := ToolRow("no_such_tool"); ok || ToolAllowed("default", "default", "no_such_tool") {
		t.Error("an unknown tool is allowed")
	}
	if !ToolAllowed("default", "default", "list_catalog") || ToolAllowed("elif", "default", "send_prompt") || ToolAllowed("default", "elif", "send_prompt") || ToolAllowed("", "default", "list_catalog") {
		t.Error("ToolAllowed")
	}
	if RouteAllowed("default", "default", "/no/such/route") || !RouteAllowed("default", "default", "/") || WriteAllowed("default", "default", "/") || !WriteAllowed("default", "default", "/projects") || RouteAllowed("elif", "default", "/") || !RouteAllowed("elif", "default", "/health") || WriteAllowed("default", "default", "/dashboard-merge.js") {
		t.Error("RouteAllowed")
	}
}

// R2509-A P2-3: the closed defaults the doc comments promise.
func TestTheClosedDefaultsAreRefused(t *testing.T) {
	if Allow(Owner, "no such row") != No || Allow(Relation(0), RowSeeState) != No || Allow(Relation(99), RowSeeState) != No || Allow(Relation(-1), RowSeeState) != No {
		t.Error("Allow is open for an unknown row or relation")
	}
	if RouteAllowed("", "", "/") || WriteAllowed("", "", "/projects") || ToolAllowed("", "", "list_projects") || ToolAllowed("", "", "list_catalog") {
		t.Error("an empty person is allowed")
	}
}

// R2509-A P2-1: "logged" promises a line that nothing writes, so it is refused until the line is written.
func TestLoggedIsRefusedUntilALineIsWritten(t *testing.T) {
	if Allow(Administrator, RowSeeConversation) != Logged {
		t.Fatal("the table changed")
	}
	if Visible("default", "elif", RowSeeConversation) || Visible("default", "elif", RowSeeChanges) || Visible("default", "elif", RowActStop) {
		t.Error("the administrator reads another's conversation or stops their agent with no line written")
	}
	if !Visible("default", "", RowSeeConversation) || !Visible("default", "default", RowActStop) {
		t.Error("the owner is refused their own")
	}
	if RouteAllowed("default", "elif", "/session/{harness}/{id}") {
		t.Error("a route of another's conversation is allowed")
	}
}

// R2509-A P1-1: nothing that shows sessions is open: every tool and every route of the tables is refused to a person who owns nothing, but the ones named open on purpose.
func TestEveryToolAndRouteIsRefusedToAPersonWhoOwnsNothingExceptTheOpenOnes(t *testing.T) {
	for name := range ToolRows {
		if ToolAllowed("elif", "", name) {
			t.Errorf("tool %q is open to a person who owns nothing", name)
		}
	}
	for _, name := range []string{"list_catalog", "get_harness_capabilities"} {
		if OpenTools[name] || !ToolAllowed("default", "", name) || ToolAllowed("elif", "", name) {
			t.Errorf("%s must be a row (see: state), not open", name)
		}
	}
	for tm := range RouteRows {
		if RouteAllowed("elif", "", tm) {
			t.Errorf("route %q is open to a person who owns nothing", tm)
		}
	}
	for tm := range WriteRows {
		if WriteAllowed("elif", "", tm) {
			t.Errorf("write %q is open to a person who owns nothing", tm)
		}
	}
	for _, tm := range []string{"/catalog", "/api/state/catalog", "/history"} {
		if OpenRoutes[tm] || !RouteAllowed("default", "", tm) || RouteAllowed("elif", "", tm) {
			t.Errorf("%s", tm)
		}
	}
	if row := RouteRows["/history"]; row != RowSeeJob {
		t.Errorf("/history is %q, D189 says see: job", row)
	}
	for tm := range OpenRoutes {
		if RouteAllowed("", "", tm) {
			t.Errorf("an empty person is allowed %q", tm)
		}
	}
}

// R2509-D P2-1 and P3-1: which row a tool and a write has is pinned, not only that a second person is refused (a manager would differ).
func TestTheRowOfEveryToolAndWriteIsPinned(t *testing.T) {
	want := map[string]Row{
		"list_repositories": RowSeeState, "get_repository": RowSeeState, "find_sessions": RowSeeState, "list_sessions": RowSeeState, "get_session": RowSeeState,
		"list_projects": RowSeeState, "get_execution_status": RowSeeState, "wait_execution": RowSeeState, "list_catalog": RowSeeState, "get_harness_capabilities": RowSeeState,
		"read_session_history": RowSeeConversation, "get_execution_result": RowSeeConversation,
		"send_prompt": RowActSend, "send_message": RowActSend, "resolve_message": RowActSend, "reply_permission": RowActSend,
		"interrupt_execution": RowActStop, "create_session": RowActStart, "onboard_repository": RowActStart,
		"archive_session": RowActStart, "unarchive_session": RowActStart, "close_session": RowActStart, "delete_session": RowActStart,
		"publish_branch": RowActMerge, "catch_up_branch": RowActMerge, "set_workspace_resources": RowActStart, "get_agent_diff": RowSeeConversation, "request_cleanup": RowActStart, "get_cleanup_request": RowSeeState, // RESOURCES-BY-JOB part 2: as create_session
	}
	for name, row := range want {
		if got, ok := ToolRow(name); !ok || got != row {
			t.Errorf("tool %s: row %q, want %q", name, got, row)
		}
	}
	for name := range ToolRows {
		if _, ok := want[name]; !ok {
			t.Errorf("tool %s has a row and no pin here: say which row it is", name)
		}
	}
	for _, tm := range []string{"/publish/token", "/clone-key", "/publish/switch", "/projects/{name}/publish", "/projects/{name}/publish/forget", "/projects/{name}/publish/merge", "/projects/{name}/publish/key"} {
		if WriteRows[tm] != RowActMerge {
			t.Errorf("write %s: row %q, want act: merge", tm, WriteRows[tm])
		}
	}
	if WriteRows["/projects/{name}/remove"] != RowActRemoveProject {
		t.Errorf("write /projects/{name}/remove: row %q, want act: remove a project (D230 (2))", WriteRows["/projects/{name}/remove"])
	}
	if !WriteAllowed("default", "", "/projects/{name}/publish/merge") || WriteAllowed("elif", "", "/projects/{name}/publish/merge") {
		t.Error("the merge button: the one person is refused it, or a second is not")
	}
}

// CLONE-KEY: the page of the key for reading private projects is a page of Settings like the publishing key's: the same row.
func TestTheReadingKeyPageHasTheRowOfTheOtherKeyPages(t *testing.T) {
	for _, p := range []string{"/settings/publishing/key", "/settings/publishing/readkey"} {
		if RouteRows[p] != RowSeeLimits {
			t.Errorf("%s: row %v", p, RouteRows[p])
		}
	}
}
