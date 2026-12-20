package claudewire

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

var testDeny = []string{"Indeed", "Expedia"}

func seedExt(t *testing.T, st ExtensionStore, approved, observed *claudecode.ExtensionSet) {
	t.Helper()
	if approved != nil {
		if err := st.Save("w", false, *approved); err != nil {
			t.Fatal(err)
		}
	}
	if observed != nil {
		if err := st.Save("w", true, *observed); err != nil {
			t.Fatal(err)
		}
	}
}

func states(v ExtensionView) string {
	var out []string
	for _, r := range v.Rows {
		out = append(out, r.Kind+":"+r.Name+"="+r.State)
	}
	return strings.Join(out, ",")
}

func set(p, m []string) *claudecode.ExtensionSet {
	return &claudecode.ExtensionSet{Version: 1, Plugins: p, MCP: m}
}

func TestExtensionViewClassifiesEveryName(t *testing.T) {
	st := extStore(t)
	seedExt(t, st, set([]string{"old", "keep"}, []string{"claude.ai Slack", "claude.ai Gone"}),
		set([]string{"keep", "fresh"}, []string{"claude.ai Slack", "claude.ai Indeed", "claude.ai Notion", "CIRAK MCP"}))
	v, err := st.ExtensionView("w", true, testDeny)
	if err != nil {
		t.Fatal(err)
	}
	want := "plugin:fresh=new,plugin:keep=approved,plugin:old=removed," +
		"mcp:CIRAK MCP=denied,mcp:claude.ai Indeed=denied,mcp:claude.ai Notion=new,mcp:claude.ai Slack=approved,mcp:claude.ai Gone=removed"
	if got := states(v); got != want {
		t.Fatalf("rows\n got: %s\nwant: %s", got, want)
	}
	if v.New != 2 || v.Removed != 2 || !v.Approvable || !v.Found || !v.Seen || len(v.Digest) != 64 {
		t.Errorf("view: %+v", v)
	}
}

func TestExtensionViewApprovableOnlyWhenSomethingChangesAndTheOptInIsOn(t *testing.T) {
	st := extStore(t)
	seedExt(t, st, set([]string{"a"}, nil), set([]string{"a"}, nil))
	if v, _ := st.ExtensionView("w", true, testDeny); v.Approvable {
		t.Error("equal sets are approvable")
	}
	seedExt(t, st, nil, set([]string{"a", "b"}, nil))
	if v, _ := st.ExtensionView("w", false, testDeny); v.Approvable {
		t.Error("approvable with the opt-in off")
	}
	if v, _ := st.ExtensionView("w", true, testDeny); !v.Approvable {
		t.Error("a new name is not approvable")
	}
	// only a denied name is new: nothing to write
	seedExt(t, st, set([]string{"a"}, nil), set([]string{"a"}, []string{"claude.ai Indeed"}))
	if v, _ := st.ExtensionView("w", true, testDeny); v.Approvable || v.New != 0 {
		t.Errorf("a denied name made the view approvable: %+v", v)
	}
	// no observed file
	st2 := extStore(t)
	if v, err := st2.ExtensionView("w", true, testDeny); err != nil || v.Seen || v.Approvable || len(v.Rows) != 0 {
		t.Errorf("empty store: %+v %v", v, err)
	}
	if _, err := st.ExtensionView("../x", true, nil); !errors.Is(err, ErrExtBadWorker) {
		t.Errorf("bad worker: %v", err)
	}
}

// The deny list is about connectors: a plugin whose name merely contains a denied word is an ordinary new plugin, as in the CLI.
func TestAPluginNameIsNeverDenied(t *testing.T) {
	st := extStore(t)
	seedExt(t, st, nil, set([]string{"indeed-helper"}, nil))
	v, _ := st.ExtensionView("w", true, testDeny)
	if states(v) != "plugin:indeed-helper=new" {
		t.Errorf("rows: %s", states(v))
	}
}

func TestApproveObservedWritesExactlyTheShownNamesWithoutDenied(t *testing.T) {
	st := extStore(t)
	seedExt(t, st, set([]string{"old"}, nil), set([]string{"p"}, []string{"claude.ai Slack", "claude.ai Indeed", "CIRAK MCP"}))
	v, _ := st.ExtensionView("w", true, testDeny)
	got, err := st.ApproveObserved("w", true, testDeny, v.Digest)
	if err != nil || got.New != 2 || got.Removed != 1 {
		t.Fatalf("approve: %+v %v", got, err)
	}
	a, found, err := st.Load("w", false)
	if err != nil || !found || strings.Join(a.Plugins, ",") != "p" || strings.Join(a.MCP, ",") != "claude.ai Slack" {
		t.Fatalf("approved after: %+v %v", a, err)
	}
	if ents, _ := os.ReadDir(st.Dir); len(ents) != 2 {
		t.Errorf("files left: %v", ents)
	}
	// the same digest again: the sets are now equal, nothing to approve
	if _, err := st.ApproveObserved("w", true, testDeny, v.Digest); !errors.Is(err, ErrExtStale) {
		t.Errorf("replay of the same digest: %v", err)
	}
}

func TestApproveObservedRefusals(t *testing.T) {
	st := extStore(t)
	if _, err := st.ApproveObserved("w", true, testDeny, strings.Repeat("0", 64)); !errors.Is(err, ErrExtNothing) {
		t.Errorf("no observed file: %v", err)
	}
	seedExt(t, st, set([]string{"a"}, nil), set([]string{"a", "b"}, nil))
	v, _ := st.ExtensionView("w", true, testDeny)
	if _, err := st.ApproveObserved("w", false, testDeny, v.Digest); !errors.Is(err, ErrExtOff) {
		t.Errorf("opt-in off: %v", err)
	}
	if _, err := st.ApproveObserved("w", true, testDeny, strings.Repeat("0", 64)); !errors.Is(err, ErrExtStale) {
		t.Errorf("wrong digest: %v", err)
	}
	// the observed file changes after the page loaded
	seedExt(t, st, nil, set([]string{"a", "b", "c"}, nil))
	if _, err := st.ApproveObserved("w", true, testDeny, v.Digest); !errors.Is(err, ErrExtStale) {
		t.Errorf("observed changed: %v", err)
	}
	// the approved file changes after the page loaded
	seedExt(t, st, nil, set([]string{"a", "b"}, nil))
	v2, _ := st.ExtensionView("w", true, testDeny)
	seedExt(t, st, set([]string{"a", "b"}, nil), nil)
	if _, err := st.ApproveObserved("w", true, testDeny, v2.Digest); !errors.Is(err, ErrExtStale) {
		t.Errorf("approved changed: %v", err)
	}
	// only an observed MCP name changes after the page loaded
	seedExt(t, st, nil, set([]string{"a", "b"}, []string{"m1"}))
	v5, _ := st.ExtensionView("w", true, testDeny)
	seedExt(t, st, nil, set([]string{"a", "b"}, []string{"m2"}))
	if _, err := st.ApproveObserved("w", true, testDeny, v5.Digest); !errors.Is(err, ErrExtStale) {
		t.Errorf("observed mcp changed: %v", err)
	}
	seedExt(t, st, nil, set([]string{"a", "b"}, nil))
	// only an approved MCP name changes after the page loaded
	seedExt(t, st, set([]string{"a", "b"}, []string{"x"}), nil)
	v4, _ := st.ExtensionView("w", true, testDeny)
	seedExt(t, st, set([]string{"a", "b"}, []string{"y"}), nil)
	if _, err := st.ApproveObserved("w", true, testDeny, v4.Digest); !errors.Is(err, ErrExtStale) {
		t.Errorf("approved mcp changed: %v", err)
	}
	seedExt(t, st, set([]string{"a", "b"}, nil), nil)
	// equal sets with the right digest
	v3, _ := st.ExtensionView("w", true, testDeny)
	if _, err := st.ApproveObserved("w", true, testDeny, v3.Digest); !errors.Is(err, ErrExtUnchanged) {
		t.Errorf("unchanged: %v", err)
	}
	// nothing was written by any refusal
	a, _, _ := st.Load("w", false)
	if strings.Join(a.Plugins, ",") != "a,b" {
		t.Errorf("a refusal wrote: %v", a)
	}
	if _, err := st.ApproveObserved("../x", true, nil, ""); !errors.Is(err, ErrExtBadWorker) {
		t.Errorf("bad worker: %v", err)
	}
}

func TestApproveObservedRefusesAnUnusableStoreFile(t *testing.T) {
	st := extStore(t)
	seedExt(t, st, nil, set([]string{"a"}, nil))
	if err := os.Chmod(filepath.Join(st.Dir, "w.observed.json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApproveObserved("w", true, nil, strings.Repeat("0", 64)); !errors.Is(err, claudecode.ErrExtensionStore) {
		t.Errorf("unusable observed file: %v", err)
	}
	if _, err := st.ExtensionView("w", true, nil); !errors.Is(err, claudecode.ErrExtensionStore) {
		t.Errorf("view of an unusable file: %v", err)
	}
}

// The digest must tell apart name lists that concatenate alike, and sets that move a name between the approved and the observed side.
func TestExtensionDigestIsInjective(t *testing.T) {
	d := func(ap, ob claudecode.ExtensionSet) string { return extensionDigest(ap, ob, true, nil) }
	e := claudecode.ExtensionSet{Version: 1}
	ab := claudecode.ExtensionSet{Version: 1, Plugins: []string{"ab", "c"}}
	a_bc := claudecode.ExtensionSet{Version: 1, Plugins: []string{"a", "bc"}}
	if d(e, ab) == d(e, a_bc) {
		t.Error("length-prefix boundary not covered")
	}
	if d(ab, e) == d(e, ab) {
		t.Error("approved and observed side not distinguished")
	}
	mcp := claudecode.ExtensionSet{Version: 1, MCP: []string{"ab", "c"}}
	if d(e, ab) == d(e, mcp) {
		t.Error("plugin and mcp lists not distinguished")
	}
	if d(e, claudecode.ExtensionSet{Version: 1, Plugins: []string{"b", "a"}}) != d(e, claudecode.ExtensionSet{Version: 1, Plugins: []string{"a", "b"}}) {
		t.Error("order changes the digest")
	}
}

// F2 of the review of #1349: the digest binds the effective deny list and the opt-in as well, so a deny list that changed between the page load and the click makes
// the approval stale instead of writing a connector the page showed as "denied".
func TestTheDigestBindsTheDenyListAndTheOptIn(t *testing.T) {
	st := extStore(t)
	seedExt(t, st, set([]string{"a"}, nil), set([]string{"a", "b"}, []string{"claude.ai Indeed", "claude.ai Slack"}))
	digest := func(account bool, deny []string) string {
		v, err := st.ExtensionView("w", account, deny)
		if err != nil {
			t.Fatal(err)
		}
		return v.Digest
	}
	base := digest(true, []string{"Indeed"})
	if digest(true, []string{"Indeed", "Slack"}) == base {
		t.Error("a longer deny list does not change the digest")
	}
	if digest(true, []string{"Slack"}) == base {
		t.Error("a different deny list does not change the digest")
	}
	if digest(true, nil) == base {
		t.Error("an empty deny list does not change the digest")
	}
	if digest(false, []string{"Indeed"}) == base {
		t.Error("the opt-in does not change the digest")
	}
	// the order and the case of the list are not part of its meaning
	if digest(true, []string{"Slack", "indeed"}) != digest(true, []string{"INDEED", "slack"}) || digest(true, []string{"Slack", "Indeed"}) != digest(true, []string{"Indeed", "Slack"}) {
		t.Error("the order or the case of the deny list changes the digest")
	}
	if digest(true, []string{"Indeed", "Indeed"}) != digest(true, []string{"Indeed"}) {
		t.Error("a repeated entry changes the digest")
	}
	// a name of the list that merely contains another does not collide with it
	if digest(true, []string{"ab", "c"}) == digest(true, []string{"a", "bc"}) || digest(true, []string{"a b"}) == digest(true, []string{"a", "b"}) {
		t.Error("two different lists collide")
	}
	// the approval itself: the page was built with one list, the Bridge now runs with another
	if _, err := st.ApproveObserved("w", true, []string{"Slack"}, base); !errors.Is(err, ErrExtStale) {
		t.Errorf("a deny list that changed since the page: %v", err)
	}
	if _, err := st.ApproveObserved("w", false, []string{"Indeed"}, base); !errors.Is(err, ErrExtStale) && !errors.Is(err, ErrExtOff) {
		t.Errorf("the opt-in that changed since the page: %v", err)
	}
	if a, found, _ := st.Load("w", false); !found || strings.Join(a.Plugins, ",") != "a" || len(a.MCP) != 0 {
		t.Errorf("a refusal wrote: %v", a)
	}
	if _, err := st.ApproveObserved("w", true, []string{"Indeed"}, base); err != nil {
		t.Errorf("the unchanged configuration: %v", err)
	}
}

// Live S4 (rc.14): the six builtin plugins every start reports are not "new": the view shows them as builtin, they never make an approval necessary, and an approval
// still writes the observed names (the approved file keeps them, as the CLI always did).
func TestBuiltinPluginsAreNeitherNewNorAReasonToApprove(t *testing.T) {
	st := extStore(t)
	builtin := append([]string{}, claudecode.BuiltinBaseline...)
	seedExt(t, st, set(nil, nil), set(builtin, nil))
	v, err := st.ExtensionView("w", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if v.New != 0 || v.Approvable {
		t.Fatalf("builtins only: new %d approvable %v", v.New, v.Approvable)
	}
	for _, r := range v.Rows {
		if r.State != ExtBuiltin {
			t.Errorf("%s is %q, want builtin", r.Name, r.State)
		}
	}
	// beside a real new plugin they stay builtin, and the approval writes them with it
	seedExt(t, st, set(nil, nil), set(append(append([]string{}, builtin...), "design"), nil))
	v, _ = st.ExtensionView("w", true, nil)
	rows := map[string]string{}
	for _, r := range v.Rows {
		rows[r.Name] = r.State
	}
	if v.New != 1 || rows["design"] != ExtNew || rows[builtin[0]] != ExtBuiltin || !v.Approvable {
		t.Fatalf("mixed: new %d states %v", v.New, rows)
	}
	if _, err := st.ApproveObserved("w", true, nil, v.Digest); err != nil {
		t.Fatal(err)
	}
	got, _, _ := st.Load("w", false)
	if len(got.Plugins) != len(builtin)+1 {
		t.Errorf("the approval wrote %v", got.Plugins)
	}
	// a builtin the CLI no longer reports is not a removal
	seedExt(t, st, set(builtin, nil), set(builtin[1:], nil))
	if v, _ = st.ExtensionView("w", true, nil); v.Removed != 0 || v.Approvable {
		t.Errorf("a vanished builtin: removed %d approvable %v", v.Removed, v.Approvable)
	}
}
