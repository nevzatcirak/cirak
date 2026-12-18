package claudewire

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// Task #1237: the listing by root carries the admitted chain of every session it lists (the transcript path and its modification time, from the same lstat the listing
// already makes), so the console and the listing tools show a terminal-run session's last activity and can read its tail. Before, only AdmitByRoot did, and a listed
// session had a last activity of "-".
const hostListUUID = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"

func TestListByRootCarriesTheAdmittedChainOfHostAndWorkerSessions(t *testing.T) {
	base := realTemp(t)
	home := filepath.Join(base, "home")
	hostDir := filepath.Join(base, "srv", "host")
	root := filepath.Join(base, "srv", "workers", "b")
	cfgDir := filepath.Join(base, "state", "claude-worker", "b")
	wdir := filepath.Join(root, "repo")
	for _, p := range []string{hostDir, wdir} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	enc := func(d string) string {
		return strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
				return r
			}
			return '-'
		}, d)
	}
	hd := mkPrivate(t, filepath.Join(home, ".claude", "projects", enc(hostDir)))
	wd := mkPrivate(t, filepath.Join(cfgDir, "projects", enc(wdir)))
	want := time.Date(2026, 12, 17, 20, 51, 48, 0, time.UTC)
	hostT, workT := filepath.Join(hd, hostListUUID+".jsonl"), filepath.Join(wd, hostUUID+".jsonl")
	for _, p := range []string{hostT, workT} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, want, want); err != nil {
			t.Fatal(err)
		}
	}
	rec := claudecode.WorkerRecord{Dir: filepath.Join(base, "created"), UID: uint32(os.Getuid())}
	if err := (OSWorkerHost{}).Record(rec, hostUUID); err != nil {
		t.Fatal(err)
	}
	h := &Harness{disc: &claudecode.Discovery{FS: claudecode.OSTree{}, Home: home, Roots: []string{filepath.Join(base, "srv")}},
		workers: map[string]*claudecode.Discovery{root: {FS: claudecode.OSTree{}, Home: home, Roots: []string{root}, ConfigRoot: cfgDir}},
		record:  rec}
	list, err := h.ListByRoot(context.Background())
	if err != nil || len(list) != 2 {
		t.Fatalf("listing %v %v", list, err)
	}
	byID := map[string]claudecode.Session{}
	for _, s := range list {
		byID[s.ID] = s
	}
	for id, tr := range map[string]string{"claudecode:" + hostListUUID: hostT, "claudecode:" + hostUUID: workT} {
		s, ok := byID[id]
		if !ok || s.Admitted == nil {
			t.Fatalf("%s: listed %v with no admitted chain: %+v", id, ok, s)
		}
		if s.Admitted.Transcript != tr || !s.Admitted.MTime.Equal(want) || s.Admitted.ID != id {
			t.Errorf("%s: admitted %+v, want transcript %s mtime %v", id, *s.Admitted, tr, want)
		}
	}
	if byID["claudecode:"+hostListUUID].Admitted == byID["claudecode:"+hostUUID].Admitted {
		t.Error("two sessions share one admitted value")
	}
}
