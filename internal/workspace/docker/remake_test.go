package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// WS-UPGRADE slice 2 (task #2017, ADR-038 A15 section 4): a stopped work workspace whose container another release made is re-made at its next start, from the record, the
// configuration and the template exactly like a create; a running one, a read one and one that somebody else changed are never touched; and a failure at every step ends, at the next
// start, with exactly one container under the workspace's name and none under the transitional ones.

var mainName, newName, oldName = ContainerName(wsA), ContainerName(wsA) + "-new", ContainerName(wsA) + "-old"

// bodyOf is the create body of the running container as JSON-decoded data, a copy.
func bodyOf(t *testing.T, r *execRig) map[string]any {
	t.Helper()
	b, err := json.Marshal(r.container().Body)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// makeItOld stops the workspace and makes its container what rc.22 made: the parts under another path, the /tmp of before D127 and no git configuration mount.
func makeItOld(t *testing.T, r *execRig) {
	t.Helper()
	if err := r.p.Stop(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	setMountSource(r, AppsMount, oldParts("rc22"))
	hostCfg(r.container())["Tmpfs"] = map[string]any{"/tmp": "size=1g"}
	dropMount(r, GitConfigPath)
	delete(r.fs.written, r.dir+"/"+string(wsA)+"/claude/"+gitConfigFile) // rc.22 never wrote the git configuration file: the replacement must
	delete(r.fs.files, r.dir+"/"+string(wsA)+"/claude/"+gitConfigFile)   // nor had it made: the file does not exist, with the access list the container needs
}

func (r *execRig) names() []string {
	var out []string
	for n := range r.d.Containers {
		if strings.HasPrefix(n, "cirak-ws-") {
			out = append(out, n)
		}
	}
	return out
}

func (r *execRig) since(n int) []string {
	var out []string
	for _, q := range r.d.Requests()[n:] {
		if q.Method == "DELETE" || strings.HasSuffix(q.Path, "/rename") || strings.HasSuffix(q.Path, "/containers/create") {
			out = append(out, q.Method+" "+strings.TrimPrefix(q.Path, "/"+APIVersion+"/containers/cirak-ws-"+string(wsA))+"?"+q.Query)
		}
	}
	return out
}

func TestAStoppedWorkspaceWhoseContainerAnotherReleaseMadeIsRemadeLikeACreate(t *testing.T) {
	r := newWorkRig(t, "work")
	var told []string
	r.p.cfg.OnRemake = func(_ workspace.ID, o string, _ bool) { told = append(told, o) }
	want := bodyOf(t, r)
	makeItOld(t, r)
	n := len(r.d.Requests())
	if err := r.p.Start(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if got := bodyOf(t, r); !reflect.DeepEqual(got, want) {
		t.Errorf("the replacement is not the body a create makes:\n got %v\nwant %v", got, want)
	}
	if _, ok := r.fs.written[r.dir+"/"+string(wsA)+"/claude/"+gitConfigFile]; !ok {
		t.Error("the git configuration file the new container mounts was not written")
	}
	if i, ok := r.fs.files[r.dir+"/"+string(wsA)+"/claude/"+gitConfigFile]; !ok || !i.Mode.IsRegular() {
		t.Errorf("the git configuration file was not made with its access list: %+v %v", i, ok)
	}
	if ns := r.names(); len(ns) != 1 {
		t.Errorf("containers after: %v", ns)
	}
	steps := r.since(n)
	wantSteps := []string{"POST /create?name=" + newName, "POST /rename?name=" + oldName, "POST -new/rename?name=" + mainName, "DELETE -old?"}
	for i := range wantSteps { // the create's own path has no workspace in it
		wantSteps[i] = strings.Replace(wantSteps[i], "POST /create", "POST /containers/create", 1)
	}
	if len(steps) != 4 || !strings.HasSuffix(steps[0], "create?name="+newName) || steps[1] != wantSteps[1] || steps[2] != wantSteps[2] || steps[3] != wantSteps[3] {
		t.Errorf("the steps %q", steps)
	}
	if !reflect.DeepEqual(told, []string{RemakeMade}) {
		t.Errorf("told %v", told)
	}
	if _, err := r.p.ClaudeSpawner(wsA); err != nil {
		t.Errorf("the re-made container is refused: %v", err)
	}
	if r.container().State != "running" {
		t.Errorf("state %q", r.container().State)
	}
}

// Review #2015 P3-1: a container whose parts source is a directory somebody mounted by hand is "changed by somebody else": never re-made, so the evidence stays.
func TestAContainerWithAPartsSourceNobodyInstalledIsNeverReplaced(t *testing.T) {
	r := newWorkRig(t, "work")
	if err := r.p.Stop(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	setMountSource(r, AppsMount, "/home/x/bin")
	n := len(r.d.Requests())
	if err := r.p.Start(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if s := r.since(n); len(s) != 0 {
		t.Errorf("a hand-mounted parts source was replaced: %q", s)
	}
}

// The audit line says whether the old parts source was another directory, yes or no, never which.
func TestTheRemadeOutcomeSaysWhetherTheOldPartsSourceDiffered(t *testing.T) {
	for _, tc := range []struct {
		name string
		old  bool
	}{{"another parts directory", true}, {"only the /tmp and the git mount", false}} {
		r := newWorkRig(t, "work")
		var yn []bool
		r.p.cfg.OnRemake = func(_ workspace.ID, o string, parts bool) {
			if o == RemakeMade {
				yn = append(yn, parts)
			}
		}
		makeItOld(t, r)
		if !tc.old {
			setMountSource(r, AppsMount, appsDir) // the current parts: only /tmp and the git mount are old
		}
		if err := r.p.Start(context.Background(), wsA); err != nil {
			t.Fatal(err)
		}
		if len(yn) != 1 || yn[0] != tc.old {
			t.Errorf("%s: %v", tc.name, yn)
		}
	}
}

func TestARunningWorkspaceIsNeverReplacedAndASecondStartChangesNothing(t *testing.T) {
	r := newWorkRig(t, "work")
	setMountSource(r, AppsMount, oldParts("rc22")) // an old parts folder, and the workspace is running
	n := len(r.d.Requests())
	if err := r.p.Start(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if s := r.since(n); len(s) != 0 {
		t.Errorf("a running workspace was touched: %q", s)
	}
	if got := refusalOf(t, r); got != reasonOld {
		t.Errorf("a running old container: %q", got)
	}
}

func TestAContainerSomebodyElseChangedIsNeverReplaced(t *testing.T) {
	r := newWorkRig(t, "work")
	if err := r.p.Stop(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	setMountSource(r, AppsMount, oldParts("rc22"))
	hostCfg(r.container())["CapAdd"] = []any{"SYS_ADMIN"}
	n := len(r.d.Requests())
	if err := r.p.Start(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if s := r.since(n); len(s) != 0 {
		t.Errorf("a changed container was replaced: %q", s)
	}
	if got := refusalOf(t, r); got != workspace.ReasonWorkBody {
		t.Errorf("%q", got)
	}
}

func TestAReadWorkspaceIsNotReplaced(t *testing.T) {
	r := newWorkRig(t, "read")
	if err := r.p.Stop(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	setMountSource(r, AppsMount, oldParts("rc22"))
	n := len(r.d.Requests())
	if err := r.p.Start(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if s := r.since(n); len(s) != 0 {
		t.Errorf("a read workspace was touched: %q", s)
	}
}

// A failure at every one of the four daemon calls of a replacement: the state it leaves (the table of ADR-038 A15 section 4) and the next start's repair.
func TestAFailureAtEveryStepOfAReplacementIsRepairedAtTheNextStart(t *testing.T) {
	steps := []struct {
		name     string
		failOn   string
		left     []string // the harness container's names after the failure
		wantTold string   // what the repairing start reports
	}{
		{"the new container is not made", "POST /containers/create", []string{mainName}, RemakeMade},
		{"the old one is not renamed away", "POST /containers/" + mainName + "/rename", []string{mainName, newName}, RemakeMade},
		{"the new one is not renamed in", "POST /containers/" + newName + "/rename", []string{oldName, newName}, RemakeForward},
		{"the old one is not removed", "DELETE /containers/" + oldName, []string{mainName, oldName}, RemakeStrayGone},
	}
	for _, s := range steps {
		t.Run(s.name, func(t *testing.T) {
			r := newWorkRig(t, "work")
			want := bodyOf(t, r)
			makeItOld(t, r)
			r.p.cfg.OnRemake = nil
			r.d.FailOn = s.failOn
			if s.failOn == "POST /containers/create" { // the proxy's and the cleaner's creates are not in this path: only the harness'
				r.d.FailOn = "POST /containers/create"
			}
			if err := r.p.Start(context.Background(), wsA); err == nil {
				t.Fatal("the start did not fail")
			}
			var left []string
			for _, n := range r.names() {
				if !strings.Contains(n, "-px-") && !strings.HasPrefix(n, "cirak-ws-") {
					continue
				}
				left = append(left, n)
			}
			var harness []string
			for _, n := range left {
				if strings.HasPrefix(n, mainName) {
					harness = append(harness, n)
				}
			}
			if !sameNames(harness, s.left) {
				t.Errorf("after the failure: %v, want %v", harness, s.left)
			}
			var told []string
			r.p.cfg.OnRemake = func(_ workspace.ID, o string, _ bool) { told = append(told, o) }
			r.d.FailOn = ""
			if err := r.p.Start(context.Background(), wsA); err != nil {
				t.Fatalf("the repairing start: %v", err)
			}
			var after []string
			for _, n := range r.names() {
				if strings.HasPrefix(n, mainName) {
					after = append(after, n)
				}
			}
			if !sameNames(after, []string{mainName}) {
				t.Errorf("after the repair: %v", after)
			}
			if got := bodyOf(t, r); !reflect.DeepEqual(got, want) {
				t.Errorf("after the repair the body is not the create's")
			}
			if len(told) == 0 || told[0] != s.wantTold {
				t.Errorf("told %v, want first %q", told, s.wantTold)
			}
			if _, err := r.p.ClaudeSpawner(wsA); err != nil {
				t.Errorf("the repaired container is refused: %v", err)
			}
		})
	}
}

func sameNames(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	m := map[string]bool{}
	for _, x := range a {
		m[x] = true
	}
	for _, x := range b {
		if !m[x] {
			return false
		}
	}
	return true
}

// No complete new container and the old one under its transitional name: back, and the main name is the workspace's again (and, being old, it is then re-made in the same start).
func TestAReplacementWithNoCompleteNewContainerIsRolledBack(t *testing.T) {
	r := newWorkRig(t, "work")
	want := bodyOf(t, r)
	makeItOld(t, r)
	c := r.container()
	delete(r.d.Containers, mainName) // cut short after the old one was renamed away, with a -new that is not what this release makes
	c.Name = oldName
	r.d.Containers[oldName] = c
	r.d.Plant(newName, string(wsA), r.p.cfg.BridgeID, "created") // labelled, but with no body at all: not the pinned one
	var told []string
	r.p.cfg.OnRemake = func(_ workspace.ID, o string, _ bool) { told = append(told, o) }
	if err := r.p.Start(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if ns := r.names(); len(ns) != 1 {
		t.Errorf("containers %v", ns)
	}
	if got := bodyOf(t, r); !reflect.DeepEqual(got, want) {
		t.Error("after the rollback and the re-make the body is not the create's")
	}
	if !reflect.DeepEqual(told, []string{RemakeBack, RemakeMade}) {
		t.Errorf("told %v", told)
	}
}

// Somebody else's container under a transitional name is never removed: the start refuses and nothing is deleted.
func TestATransitionalNameOfAnotherBridgeIsNeverRemoved(t *testing.T) {
	for _, suffix := range []string{"-old", "-new"} {
		r := newWorkRig(t, "work")
		makeItOld(t, r)
		r.d.Plant(mainName+suffix, string(wsA), "somebody-else", "exited")
		n := len(r.d.Requests())
		if err := r.p.Start(context.Background(), wsA); err == nil {
			t.Errorf("%s: the start went on over a container that is not ours", suffix)
		}
		for _, s := range r.since(n) {
			if strings.HasPrefix(s, "DELETE") || strings.Contains(s, "create") {
				t.Errorf("%s: %q", suffix, s)
			}
		}
		if r.d.Containers[mainName+suffix] == nil {
			t.Errorf("%s: it was removed", suffix)
		}
	}
}

// The replacement carries the profile's files like a create does: the record's files, bound read-only from the workspace's own directory.
func TestTheReplacementBodyBindsTheRecordsProfileFilesLikeACreate(t *testing.T) {
	r := newWorkRig(t, "work")
	tpl, _ := r.p.cfg.Templates.Lookup("claude-ws")
	rec := workspace.Record{ID: wsA, Template: "claude-ws", ProfileFiles: []string{"github_token"}}
	b, err := r.p.replacementBody(context.Background(), wsA, rec, tpl)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range b.HostConfig.Mounts {
		if m.Target == "/run/secrets/github_token" {
			found = m.ReadOnly && m.Source == r.dir+"/"+string(wsA)+"/profile/secrets/github_token"
		}
	}
	if !found {
		t.Errorf("mounts %+v", b.HostConfig.Mounts)
	}
}

// A workspace that has lived is not pinned again from the top: its directories hold what the person made, and a re-make verifies only that they are there and the Bridge's (the real daemon
// refused the first form of this case with workspace_ownership before the new container was made). A directory whose mode is no longer the create-time one does not stop the re-make.
func TestTheReMakeDoesNotPinTheLivedInDirectoriesAgain(t *testing.T) {
	r := newWorkRig(t, "work")
	makeItOld(t, r)
	dir := r.dir + "/" + string(wsA) + "/work"
	i, ok := r.fs.files[dir]
	if !ok {
		t.Fatalf("the fake file system has no %s", dir)
	}
	i.Mode = i.Mode&^0o777 | 0o750 // not the create-time 0770
	r.fs.files[dir] = i
	if err := r.p.Start(context.Background(), wsA); err != nil {
		t.Fatalf("the start: %v", err)
	}
	if _, err := r.p.ClaudeSpawner(wsA); err != nil {
		t.Errorf("the re-made container is refused: %v", err)
	}
}

// A directory that is not the Bridge's own (or is a link) is still refused before a container is made.
func TestTheReMakeRefusesADirectoryThatIsNotTheBridgesBeforeAnythingIsMade(t *testing.T) {
	r := newWorkRig(t, "work")
	makeItOld(t, r)
	dir := r.dir + "/" + string(wsA) + "/claude"
	i := r.fs.files[dir]
	i.UID = 4242
	r.fs.files[dir] = i
	n := len(r.d.Requests())
	if err := r.p.Start(context.Background(), wsA); err == nil {
		t.Fatal("the start went on")
	}
	for _, s := range r.since(n) {
		t.Errorf("a call was made after the refusal: %q", s)
	}
}

// A directory of the workspace that is not there is refused too (a re-make never makes the workspace's directories: they hold what the person made).
func TestTheReMakeRefusesAMissingDirectoryBeforeAnythingIsMade(t *testing.T) {
	r := newWorkRig(t, "work")
	makeItOld(t, r)
	delete(r.fs.files, r.dir+"/"+string(wsA)+"/cache")
	n := len(r.d.Requests())
	if err := r.p.Start(context.Background(), wsA); err == nil {
		t.Fatal("the start went on")
	}
	for _, s := range r.since(n) {
		t.Errorf("a call was made after the refusal: %q", s)
	}
}

// Review #2018 P3-1: a source named as an install names it but in ANOTHER directory is somebody's own mount: never replaced, no call at all.
func TestAPartsSourceWithAnInstallsNameInAnotherDirectoryIsNeverReplaced(t *testing.T) {
	for _, src := range []string{"/home/x/apps-rc22", "/opt/other/apps", "/srv/sub/apps-rc22"} {
		r := newWorkRig(t, "work")
		if err := r.p.Stop(context.Background(), wsA); err != nil {
			t.Fatal(err)
		}
		setMountSource(r, AppsMount, src)
		n := len(r.d.Requests())
		if err := r.p.Start(context.Background(), wsA); err != nil {
			t.Fatal(err)
		}
		if s := r.since(n); len(s) != 0 {
			t.Errorf("%s: replaced: %q", src, s)
		}
		if got := refusalOf(t, r); got != workspace.ReasonWorkBody {
			t.Errorf("%s: %q", src, got)
		}
	}
}

// Review #2018 P3-2 (R4): the roll back renames `-old` to the main name only when it is this Bridge's own for this workspace: another Bridge's container under the name is left alone.
func TestARollBackNeverTakesAnOldContainerThatIsNotOurs(t *testing.T) {
	r := newWorkRig(t, "work")
	makeItOld(t, r)
	c := r.container()
	delete(r.d.Containers, mainName) // the main name is free, as after the first rename of a swap
	r.d.Containers[oldName] = c
	c.Name = oldName
	c.Labels["cirak.bridge"] = "somebody-else"
	n := len(r.d.Requests())
	_ = r.p.Start(context.Background(), wsA) // fails: there is no container under the main name
	for _, s := range r.since(n) {
		if strings.Contains(s, "rename") || strings.HasPrefix(s, "DELETE") {
			t.Errorf("a container that is not ours was handled: %q", s)
		}
	}
	if r.d.Containers[oldName] == nil || r.d.Containers[mainName] != nil {
		t.Errorf("the names moved: %v", r.names())
	}
}

// Review #2018 P3-2 (R5): a leftover `-old` of a current container is removed only when it is not running; a running one is never removed (the start refuses).
func TestARunningLeftoverIsNeverRemoved(t *testing.T) {
	r := newWorkRig(t, "work")
	if err := r.p.Stop(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	r.d.Plant(oldName, string(wsA), r.p.cfg.BridgeID, "running") // ours, labelled so, and running
	n := len(r.d.Requests())
	if err := r.p.Start(context.Background(), wsA); err == nil {
		t.Error("the start went on over a running leftover")
	}
	for _, s := range r.since(n) {
		if strings.HasPrefix(s, "DELETE") {
			t.Errorf("a running container was removed: %q", s)
		}
	}
	if r.d.Containers[oldName] == nil {
		t.Error("it is gone")
	}
}

// Review #2018 P3-3: a re-make refused with workspace_ownership tells the audit hook WHICH check refused (a closed word, never a path), and makes nothing.
func TestARemakeRefusedForOwnershipNamesTheCheckAndMakesNothing(t *testing.T) {
	root := func(r *execRig) string { return r.dir + "/" + string(wsA) }
	file := func(r *execRig, rel string, f func(i FileInfo) FileInfo) {
		p := root(r) + "/" + rel
		r.fs.files[p] = f(r.fs.files[p])
	}
	cases := []struct {
		name, want string
		spoil      func(r *execRig)
	}{
		{"work owned by another", "dir_work_owner", func(r *execRig) { file(r, "work", func(i FileInfo) FileInfo { i.UID = 4242; return i }) }},
		{"claude a link", "dir_claude_link", func(r *execRig) { file(r, "claude", func(i FileInfo) FileInfo { i.Mode |= os.ModeSymlink; return i }) }},
		{"opencode a file", "dir_opencode_not_dir", func(r *execRig) { file(r, "opencode", func(i FileInfo) FileInfo { i.Mode = 0o600; return i }) }},
		{"code gone", "dir_code_missing", func(r *execRig) { delete(r.fs.files, root(r)+"/code") }},
		{"cache owned by another", "dir_cache_owner", func(r *execRig) { file(r, CacheDirName, func(i FileInfo) FileInfo { i.UID = 4242; return i }) }},
		{"settings file of another owner", "settings_file", func(r *execRig) {
			file(r, "claude/settings.json", func(i FileInfo) FileInfo { i.UID = 4242; return i })
		}},
		{"a secret outside the workspace", "secret_path", func(r *execRig) {
			r.p.cfg.SecretPath = func(workspace.ID) (string, bool) { return "/etc/elsewhere/secret", true }
		}},
		{"git file of another mode", "git_file", func(r *execRig) {
			file(r, "claude/"+gitConfigFile, func(i FileInfo) FileInfo { i.Mode = 0o666; return i })
		}},
	}
	for _, c := range cases {
		r := newWorkRig(t, "work")
		var told []string
		r.p.cfg.OnRemake = func(_ workspace.ID, o string, _ bool) { told = append(told, o) }
		makeItOld(t, r)
		c.spoil(r)
		n := len(r.d.Requests())
		err := r.p.Start(context.Background(), wsA)
		var we *workspace.Error
		if !errors.As(err, &we) || we.Reason != workspace.ReasonOwnership {
			t.Errorf("%s: %v, want workspace_ownership", c.name, err)
		}
		if len(told) != 1 || told[0] != RemakeRefusedPrefix+c.want {
			t.Errorf("%s: told %q, want one %q", c.name, told, RemakeRefusedPrefix+c.want)
		}
		if s := r.since(n); len(s) != 0 {
			t.Errorf("%s: something was made: %q", c.name, s)
		}
		for _, o := range told {
			if strings.ContainsAny(o, "/ ") || strings.Contains(o, r.dir) {
				t.Errorf("%s: the word is not closed: %q", c.name, o)
			}
		}
	}
}

// FIX-2022-2 (LIMITS-1 and WS-UPGRADE meet): the container is pinned to, and re-made with, the limits the record says, and with the swap the daemon of this host stores.
func TestTheReMakeKeepsTheRecordsOwnLimitsAndAsksForTheSwapOfTheHost(t *testing.T) {
	for _, noSwap := range []bool{false, true} {
		r := newWorkRig(t, "work")
		own := workspace.Limits{MemoryMiB: 3072, CPUs: 1, PIDs: 256, DiskGiB: 10}
		rec := r.st.recs[wsA]
		rec.Limits = own
		r.st.recs[wsA] = rec
		swap := float64(own.MemoryMiB) * (1 << 20)
		if noSwap {
			r.d.NoSwapLimit = true
			r.p.mu.Lock()
			r.p.ok = false
			r.p.mu.Unlock()
			swap = -1
		}
		h := hostCfg(r.container()) // the container as made under the record's own limits
		h["Memory"], h["MemorySwap"], h["NanoCpus"], h["PidsLimit"] = float64(own.MemoryMiB)*(1<<20), swap, float64(1_000_000_000), float64(256)
		makeItOld(t, r)
		n := len(r.d.Requests())
		if err := r.p.Start(context.Background(), wsA); err != nil {
			t.Fatalf("noSwap=%v: %v", noSwap, err)
		}
		got := hostCfg(r.container())
		if got["Memory"] != float64(own.MemoryMiB)*(1<<20) || got["MemorySwap"] != swap || got["NanoCpus"] != float64(1_000_000_000) || got["PidsLimit"] != float64(256) {
			t.Errorf("noSwap=%v: the re-made container's limits %v %v %v %v", noSwap, got["Memory"], got["MemorySwap"], got["NanoCpus"], got["PidsLimit"])
		}
		var asked string
		for _, q := range r.d.Requests()[n:] {
			if strings.HasSuffix(q.Path, "/containers/create") {
				asked = string(q.Body)
			}
		}
		if want := fmt.Sprintf(`"MemorySwap":%d`, int64(swap)); !strings.Contains(asked, want) {
			t.Errorf("noSwap=%v: the create body does not carry %s: %s", noSwap, want, asked)
		}
		if _, err := r.p.ClaudeSpawner(wsA); err != nil {
			t.Errorf("noSwap=%v: the re-made container is refused: %v", noSwap, err)
		}
	}
}

// TRIAL-FIX-10 (P3-1 of #3152): the re-made container's image that would run as root is the root word, not "missing": a person is told the right thing at the start that re-makes it.
func TestAReplacementWhoseImageWouldRunAsRootIsTheRootWordAndNothingIsReplaced(t *testing.T) {
	r := newWorkRig(t, "work")
	makeItOld(t, r)
	r.d.Mu.Lock()
	r.d.ImageUser = "0"
	r.d.Mu.Unlock()
	err := r.p.Start(context.Background(), wsA)
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonImageRoot)
	if ns := r.names(); len(ns) != 1 {
		t.Errorf("containers after: %v", ns)
	}
}
