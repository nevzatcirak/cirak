package kubernetes

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

const histOK = `{"metadata":{},"status":"Success"}`

// K8S-7a (task #2684): the workspace container sees the whole claim a second time, read-only, at HistoryDir; the Bridge's reads of a session's history go there and nowhere else, so
// nothing they run can write the claim (the kernel refuses it, whatever the command).
func TestTheWorkspaceContainerSeesTheClaimReadOnlyForTheHistory(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec(wsA, "offline")); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	m := mountAt(containerNamed(r.f.object("pods", podName(wsA)), "containers", "workspace"), HistoryDir)
	if m == nil || dig(m, "name") != "work" || dig(m, "readOnly") != true || dig(m, "subPath") != nil {
		t.Errorf("the history mount: %v", m)
	}
}

// HistoryTree asks the wrapper in the running workspace container for the snapshot of the claim's two trees under HistoryDir and reads it back; an answer that is not a whole
// snapshot of those trees, or past its bound, is no answer.
func TestHistoryTreeReadsTheSnapshotOfTheClaimsTrees(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec(wsA, "offline")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.p.HistoryTree(ctx, wsA); reason(err) != workspace.ReasonUnavailable || r.f.count(http.MethodGet, "/exec") != 0 {
		t.Errorf("a stopped workspace: %v", err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	var argv []string
	out := `"/cirak/history/claude" 40755 1 2 3` + "\n" + `"/cirak/history/claude/projects/-work/s.jsonl" 100600 1 5 7` + "\n" + `"/cirak/history/work" missing` + "\nend complete\n"
	r.f.exec = func(pod string, a []string) (string, string, string) {
		argv = a
		return out, "", histOK
	}
	tr, err := r.p.HistoryTree(ctx, wsA)
	if err != nil || !tr.Complete || len(tr.Entries) != 3 || tr.Entries[1].Path != "/cirak/history/claude/projects/-work/s.jsonl" || !tr.Entries[1].Mode.IsRegular() || !tr.Entries[2].Missing {
		t.Fatalf("%+v %v", tr, err)
	}
	if strings.Join(argv, " ") != "/opt/cirak/bin/cirak-ws-run tree /cirak/history/claude /cirak/history/work" {
		t.Errorf("asked %q", argv)
	}
	out = strings.Replace(out, "end complete", "end truncated", 1)
	if tr, err := r.p.HistoryTree(ctx, wsA); err != nil || tr.Complete {
		t.Errorf("truncated: %+v %v", tr, err)
	}
	for name, bad := range map[string]string{
		"no end":           `"/cirak/history/claude" 40755 1 2 3` + "\n",
		"outside":          `"/etc/passwd" 100644 1 2 3` + "\nend complete\n",
		"the mount itself": `"/cirak/history" 40755 1 2 3` + "\nend complete\n",
		"a bad line":       "x\nend complete\n",
		"after the end":    "end complete\n" + `"/cirak/history/claude" 40755 1 2 3` + "\n",
		"too long":         strings.Repeat(`"/cirak/history/claude" 40755 1 2 3`+"\n", maxHistoryTree/36+1) + "end complete\n",
	} {
		out = bad
		if _, err := r.p.HistoryTree(ctx, wsA); err == nil {
			t.Errorf("%s: read", name)
		}
	}
	r.f.exec = func(string, []string) (string, string, string) {
		return "end complete\n", "", `{"status":"Failure","reason":"NonZeroExitCode","details":{"causes":[{"reason":"ExitCode","message":"1"}]}}`
	}
	if _, err := r.p.HistoryTree(ctx, wsA); err == nil {
		t.Error("a failed wrapper read")
	}
}

// HistoryRead gives a bounded part of one file of the claim's CLI directory or work tree, through the wrapper's read under HistoryDir; any other path is refused before an exec.
func TestHistoryReadGivesABoundedPartOfOneFile(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec(wsA, "offline")); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	var argv []string
	body := "0123456789"
	r.f.exec = func(pod string, a []string) (string, string, string) {
		argv = a
		return body, "", histOK
	}
	b, err := r.p.HistoryRead(ctx, wsA, "claude/projects/-work/s.jsonl", 5, 10)
	if err != nil || string(b) != body || strings.Join(argv, " ") != "/opt/cirak/bin/cirak-ws-run read /cirak/history claude/projects/-work/s.jsonl 5 10" {
		t.Errorf("%q %v %q", b, err, argv)
	}
	if _, err := r.p.HistoryRead(ctx, wsA, "claude/x", 0, 4); err == nil {
		t.Error("an answer longer than asked was read")
	}
	n := r.f.count(http.MethodGet, "/exec")
	for _, c := range []struct {
		rel     string
		off, mx int64
	}{{"home/x", 0, 1}, {"/claude/x", 0, 1}, {"claude/../work/x", 0, 1}, {"claude", 0, 1}, {"", 0, 1}, {"claude/x", -1, 1}, {"claude/x", 0, 0}, {"claude/x", 0, 5 << 20}} {
		if _, err := r.p.HistoryRead(ctx, wsA, c.rel, c.off, c.mx); reason(err) != workspace.ReasonInvalidSpec {
			t.Errorf("%+v: %v", c, err)
		}
	}
	if r.f.count(http.MethodGet, "/exec") != n {
		t.Error("a refused read reached the pod")
	}
}
