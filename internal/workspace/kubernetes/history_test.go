package kubernetes

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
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
	out := `"/cirak/history/claude" 40755 1 2 3 0 1 1000` + "\n" + `"/cirak/history/claude/projects/-work/s.jsonl" 100600 1 5 7 0 1 1000` + "\n" + `"/cirak/history/work" missing` + "\nend complete\n"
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
		"no end":           `"/cirak/history/claude" 40755 1 2 3 0 1 1000` + "\n",
		"outside":          `"/etc/passwd" 100644 1 2 3 0 1 1000` + "\nend complete\n",
		"the mount itself": `"/cirak/history" 40755 1 2 3 0 1 1000` + "\nend complete\n",
		"a bad line":       "x\nend complete\n",
		"after the end":    "end complete\n" + `"/cirak/history/claude" 40755 1 2 3 0 1 1000` + "\n",
		"too long":         strings.Repeat(`"/cirak/history/claude" 40755 1 2 3 0 1 1000`+"\n", maxHistoryTree/44+1) + "end complete\n",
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
	b, err := r.p.HistoryRead(ctx, wsA, "claude/projects/-work/s.jsonl", 5, 10, nil)
	if err != nil || string(b) != body || strings.Join(argv, " ") != "/opt/cirak/bin/cirak-ws-run read /cirak/history claude/projects/-work/s.jsonl 5 10" {
		t.Errorf("%q %v %q", b, err, argv)
	}
	if _, err := r.p.HistoryRead(ctx, wsA, "claude/x", 0, 4, nil); err == nil {
		t.Error("an answer longer than asked was read")
	}
	n := r.f.count(http.MethodGet, "/exec")
	for _, c := range []struct {
		rel     string
		off, mx int64
	}{{"home/x", 0, 1}, {"/claude/x", 0, 1}, {"claude/../work/x", 0, 1}, {"claude", 0, 1}, {"", 0, 1}, {"claude/x", -1, 1}, {"claude/x", 0, 0}, {"claude/x", 0, 5 << 20}} {
		if _, err := r.p.HistoryRead(ctx, wsA, c.rel, c.off, c.mx, nil); reason(err) != workspace.ReasonInvalidSpec {
			t.Errorf("%+v: %v", c, err)
		}
	}
	if r.f.count(http.MethodGet, "/exec") != n {
		t.Error("a refused read reached the pod")
	}
}

// K8S-7b: a read pinned to a file passes its device and inode to the wrapper, which reads only that file.
func TestHistoryReadPinnedPassesTheIdentity(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec(wsA, "offline")); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	var argv []string
	r.f.exec = func(pod string, a []string) (string, string, string) {
		argv = a
		return "ab", "", histOK
	}
	if b, err := r.p.HistoryRead(ctx, wsA, "claude/s.jsonl", 0, 2, &wsrun.FileID{Dev: 7, Ino: 8}); err != nil || string(b) != "ab" ||
		strings.Join(argv, " ") != "/opt/cirak/bin/cirak-ws-run read /cirak/history claude/s.jsonl 0 2 7 8" {
		t.Errorf("%q %v %q", b, err, argv)
	}
}

// HistoryStat is the one entry of one path of the claim (the wrapper's tree of that path alone): a directory, whose tree has more than its own line, is no answer.
func TestHistoryStatIsTheEntryOfOnePath(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec(wsA, "offline")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.p.HistoryStat(ctx, wsA, "claude/s.jsonl"); reason(err) != workspace.ReasonUnavailable {
		t.Errorf("a stopped workspace: %v", err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	var argv []string
	out := `"/cirak/history/claude/s.jsonl" 100600 7 8 9 10 1 1000` + "\nend complete\n"
	r.f.exec = func(pod string, a []string) (string, string, string) {
		argv = a
		return out, "", histOK
	}
	e, err := r.p.HistoryStat(ctx, wsA, "claude/s.jsonl")
	if err != nil || e.Size != 10 || e.Dev != 7 || e.Ino != 8 || e.Nlink != 1 || e.UID != 1000 || strings.Join(argv, " ") != "/opt/cirak/bin/cirak-ws-run tree /cirak/history/claude/s.jsonl" {
		t.Fatalf("%+v %v %q", e, err, argv)
	}
	for name, bad := range map[string]string{
		"a directory":  `"/cirak/history/claude/s.jsonl" 40755 7 8 9 10 1 1000` + "\n" + `"/cirak/history/claude/s.jsonl/x" 100600 7 9 9 1 1 1000` + "\nend complete\n",
		"another path": `"/cirak/history/claude/t.jsonl" 100600 7 8 9 10 1 1000` + "\nend complete\n",
		"missing":      `"/cirak/history/claude/s.jsonl" missing` + "\nend complete\n",
		"truncated":    `"/cirak/history/claude/s.jsonl" 100600 7 8 9 10 1 1000` + "\nend truncated\n",
		"too long":     strings.Repeat("x", maxHistoryStat+1),
	} {
		out = bad
		if _, err := r.p.HistoryStat(ctx, wsA, "claude/s.jsonl"); err == nil {
			t.Errorf("%s: read", name)
		}
	}
	long := "claude/" + strings.Repeat("a", maxHistoryStat) // a whole, well-formed answer past the bound is still no answer
	out = `"` + HistoryDir + "/" + long + `" 100600 7 8 9 10 1 1000` + "\nend complete\n"
	if _, err := r.p.HistoryStat(ctx, wsA, long); err == nil {
		t.Error("an answer past the bound was read")
	}
	if _, err := r.p.HistoryStat(ctx, wsA, "home/x"); reason(err) != workspace.ReasonInvalidSpec {
		t.Errorf("outside: %v", err)
	}
}
