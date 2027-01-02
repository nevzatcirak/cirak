package releasecheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TRIAL-FIX-7 (#3143): Cirak never pulls an image, and nothing else brought the workspace image and the egress proxy's into the rootless daemon ("the worker image is missing"). The script pulls exactly
// these two, by digest, as the daemon's own user, and asks the daemon for the user of each with the Bridge's rule.

const (
	tfWS    = "ghcr.io/example/ws@sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	tfProxy = "ghcr.io/example/proxy@sha256:abcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcd"
)

func (f *fi) sock() string { return "unix://" + filepath.Join(f.dir, "sockdir", "docker.sock") }

func TestTheScriptPullsTheTwoImagesIntoTheDaemonsUserAndSaysSoInThePlan(t *testing.T) {
	f := newFI(t)
	code, out := f.run("y\n", args()...)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if !strings.Contains(out, "pull, as cirakws into its daemon, exactly these two images by their digests: the workspace image "+tfWS) || !strings.Contains(out, "the egress proxy's ") {
		t.Errorf("the plan does not name the two images:\n%s", out)
	}
	calls := f.calls()
	for _, img := range []string{tfWS, tfProxy} {
		want := "docker -H " + f.sock() + " pull -q " + img
		if !strings.Contains(calls, want) {
			t.Errorf("the calls lack %q:\n%s", want, calls)
		}
	}
	// as the daemon's own user, from a clean environment, and before the stack is started
	if strings.Contains(calls, "\nsudo docker ") || strings.Index(calls, "pull -q") > strings.Index(calls, " up -d") {
		t.Errorf("a pull not as the daemon's user, or after the start:\n%s", calls)
	}
	for _, l := range strings.Split(calls, "\n") {
		if strings.Contains(l, " pull ") && !strings.HasPrefix(l, "sudo -u cirakws env -i ") {
			t.Errorf("a pull that is not the daemon user's with a clean environment: %s", l)
		}
	}
}

func TestAnImageThatIsInTheDaemonAlreadyIsNotPulledAgain(t *testing.T) {
	f := newFI(t)
	f.state("have", tfWS+"\n"+tfProxy+"\n")
	code, out := f.run("y\n", args()...)
	if code != 0 || strings.Contains(f.calls(), " pull ") || !strings.Contains(out, "is in cirakws's daemon already") {
		t.Errorf("exit %d, calls:\n%s\n%s", code, f.calls(), out)
	}
}

func TestAnImageThatWouldRunAsRootIsSaidInAPlainSentenceAndNothingIsStarted(t *testing.T) {
	for name, user := range map[string]string{"empty": "\n", "root": "root\n", "zero": "0\n", "a name": "ws\n", "zero and a group": "0:1000\n", "a payload": "1000;x\n"} {
		f := newFI(t)
		f.state("imageuser", user)
		code, out := f.run("y\n", args()...)
		if code == 0 || !strings.Contains(out, "is in cirakws's daemon but would run as") || !strings.Contains(out, "a number that is not 0") || strings.Contains(f.calls(), " up -d") {
			t.Errorf("%s: exit %d:\n%s", name, code, out)
		}
	}
	f := newFI(t)
	f.state("imageuser", "10001:10001\n")
	if code, out := f.run("y\n", args()...); code != 0 {
		t.Errorf("a numeric user and group was refused: %d\n%s", code, out)
	}
}

func TestAPullThatFailsStopsAtThatStepAndSaysHowToPullByHand(t *testing.T) {
	f := newFI(t)
	f.state("pullfails", "x")
	code, out := f.run("y\n", args()...)
	if code == 0 || !strings.Contains(out, "the pull of "+tfWS+" into cirakws's daemon failed") || !strings.Contains(out, "sudo -u cirakws docker -H "+f.sock()+" pull "+tfWS) || !strings.Contains(out, "STOPPED at the step: the two images in cirakws's daemon") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	if strings.Contains(f.calls(), " up -d") {
		t.Error("the stack was started after a failed pull")
	}
}

func TestAnUpgradeLooksAtTheWorkspacesImagesAgainAndPullsTheOnesThatAreGone(t *testing.T) {
	f := firstInstalled(t)
	// the daemon was pruned: nothing is in it
	_ = os.Remove(filepath.Join(f.bin, "state.have"))
	f.state("imageversion", "cirak v0.9.1\n")
	code, out := f.run("y\n", "upgrade", "--image", newImage)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if !strings.Contains(out, "look, as cirakws, whether the images the workspaces are made from") {
		t.Errorf("the upgrade's plan does not say it:\n%s", out)
	}
	calls := f.calls()
	for _, img := range []string{tfWS, tfProxy} {
		if !strings.Contains(calls, "pull -q "+img) {
			t.Errorf("the upgrade did not pull %s:\n%s", img, calls)
		}
	}
	if strings.Contains(calls, "pull -q "+newImage) {
		t.Error("the new Bridge image was pulled into the workspaces' daemon")
	}
}

func TestUndoSaysThatTheImagesStayAndTakesTheCopyOfClaudeCodeWithTheParts(t *testing.T) {
	f := newFI(t)
	bin := f.withClaude(t)
	if code, out := f.run("y\n", args("--claude-binary", bin, "--claude-version", "2.1.4")...); code != 0 {
		t.Fatalf("install: %d\n%s", code, out)
	}
	_ = os.Remove(f.log)
	code, out := f.run("y\n", "undo")
	if code != 0 || !strings.Contains(out, "The images this script pulled into cirakws's daemon") || !strings.Contains(out, "docker image rm") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	if !strings.Contains(f.calls(), "/bin/cirak-ws-agent "+f.apps()+"/bin/claude") {
		t.Errorf("undo leaves the person's copy in the parts directory:\n%s", f.calls())
	}
}

// the rootless daemon refuses a container made with a CPU limit unless the cpu controller is delegated to its user's manager ("NanoCPUs can not be set"): the script writes the drop-in (host-wide,
// said in the plan, recorded with its sum, removed by undo only while it is still what was written) and stops with a plain sentence when the daemon still cannot limit CPU
func (f *fi) dropIn() string {
	return filepath.Join(f.dir, "delegate.d", "cirak-first-install-delegate.conf")
}

func TestTheScriptDelegatesTheCgroupControllersAndUndoTakesThatFileBackOnlyWhileItIsTheirs(t *testing.T) {
	f := newFI(t)
	code, out := f.run("y\n", args()...)
	if code != 0 || !strings.Contains(out, "It is HOST-WIDE") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if got := read2(t, f.dropIn()); got != "[Service]\nDelegate=cpu cpuset io memory pids\n" {
		t.Errorf("the drop-in is %q", got)
	}
	calls := f.calls()
	if !strings.Contains(calls, "systemctl daemon-reload") {
		t.Errorf("the drop-in was not loaded:\n%s", calls)
	}
	if !strings.Contains(read2(t, filepath.Join(f.dir, ".first-install-made")), "delegate "+f.dropIn()+" ") {
		t.Errorf("the record lacks the drop-in with its sum")
	}
	// the delegation comes before the daemon's user's manager is started, and the daemon's CPU is asked after it runs
	if strings.Index(calls, "daemon-reload") > strings.Index(calls, "loginctl enable-linger") || strings.Index(calls, "docker -H "+f.sock()+" info") < strings.Index(calls, "loginctl enable-linger") {
		t.Errorf("the order of the delegation, the manager and the question:\n%s", calls)
	}
	if code, out := f.run("y\n", "undo"); code != 0 {
		t.Fatalf("undo: %d\n%s", code, out)
	}
	if _, err := os.Stat(f.dropIn()); err == nil {
		t.Error("undo left the drop-in it wrote")
	}
}

func TestUndoLeavesADropInThatIsNotWhatTheScriptWrote(t *testing.T) {
	f := newFI(t)
	if code, out := f.run("y\n", args()...); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if err := os.WriteFile(f.dropIn(), []byte("[Service]\nDelegate=memory pids\n# the person's own\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out := f.run("y\n", "undo")
	if code != 0 || !strings.Contains(out, "left "+f.dropIn()+": it is not what this script wrote") {
		t.Errorf("exit %d\n%s", code, out)
	}
	if _, err := os.Stat(f.dropIn()); err != nil {
		t.Error("undo removed a drop-in that is the person's now")
	}
}

func TestADaemonThatCannotLimitCPUStopsTheScriptWithAPlainSentenceBeforeAnyImageIsPulled(t *testing.T) {
	f := newFI(t)
	f.state("cpuquota", "false\n")
	code, out := f.run("y\n", args()...)
	if code == 0 || !strings.Contains(out, "cannot limit CPU") || !strings.Contains(out, "systemctl restart user@") || strings.Contains(f.calls(), " pull ") || strings.Contains(f.calls(), " up -d") {
		t.Errorf("exit %d, calls:\n%s\n%s", code, f.calls(), out)
	}
}

func TestADropInThatIsThereAlreadyIsNotWrittenAgainAndNotRecorded(t *testing.T) {
	f := newFI(t)
	if err := os.MkdirAll(filepath.Dir(f.dropIn()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.dropIn(), []byte("[Service]\nDelegate=cpu cpuset io memory pids\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out := f.run("y\n", args()...)
	if code != 0 || strings.Contains(read2(t, filepath.Join(f.dir, ".first-install-made")), "delegate ") || !strings.Contains(out, "the cgroup delegation: already there") {
		t.Errorf("exit %d\n%s", code, out)
	}
}

// the desk's run of #3109 had stages 8 and 9 not ok and the verdict did not say why: a stage that is stopped by a command (set -e) with no line of its own writes one, with the command; the verdict
// names a stage that wrote nothing
func TestEveryStageOfTheTrialWritesItsOwnLineWhenACommandStopsIt(t *testing.T) {
	src := read(t, trialText)
	for _, st := range []string{"4 sign-in", "5 project", "6 workspace", "7 console", "8 upgrade", "9 undo"} {
		n, name, _ := strings.Cut(st, " ")
		if !strings.Contains(src, n+" "+name+": BLOCKED: a command stopped the stage") {
			t.Errorf("stage %s has no line of its own for a command that stops it", st)
		}
	}
	if strings.Count(src, "trap 'last=\"$BASH_COMMAND (line $LINENO)\"' ERR") != 6 || strings.Count(src, "set -eEu") != 6 {
		t.Error("the six stages do not all keep the command that stopped them")
	}
	if !strings.Contains(src, `echo "stage $st wrote no line" >&2`) {
		t.Error("the verdict does not name a stage that wrote no line")
	}
}

// D256 (TRIAL-FIX-8): the script reads the daemon's user map from its own process and states it in .env, for the Bridge in its container, which cannot read it
func TestTheScriptStatesTheDaemonsUserMapInTheEnvFile(t *testing.T) {
	f := newFI(t)
	code, out := f.run("y\n", args()...)
	if code != 0 || !strings.Contains(out, "read the daemon's user map from its own process") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if env := read2(t, filepath.Join(f.dir, ".env")); !strings.Contains(env, "\nCIRAK_UID_MAP=0 1005 1;1 100000 65536\n") {
		t.Errorf(".env does not state the map:\n%s", env)
	}
}

func TestADaemonsMapThatIsNotUnderstoodStopsTheScriptBeforeTheImagesAndTheStack(t *testing.T) {
	for name, m := range map[string]string{
		"it is not the daemon's (id 0 is another user's)": "0 1006 1\n1 100000 65536\n",
		"no id 0":               "1 100000 65536\n",
		"four fields":           "0 1005 1 9\n",
		"a word":                "0 1005 x\n",
		"a leading zero":        "0 1005 1\n1 0100000 5\n", // the kernel prints none; the Bridge's parser refuses it (P3-5 of #3152)
		"a number past 32 bits": "0 1005 1\n1 4294967296 1\n",
		"a sign":                "0 +1005 1\n",
		"a payload":             "0 1005 1;touch /tmp/x\n",
		"nothing":               "",
		"more than 340 lines":   strings.Repeat("1 100000 1\n", 341) + "0 1005 1\n",
	} {
		f := newFI(t)
		if err := os.WriteFile(filepath.Join(f.bin, "uidmap"), []byte(m), 0o644); err != nil {
			t.Fatal(err)
		}
		code, out := f.run("y\n", args()...)
		if code == 0 || !strings.Contains(out, "STOPPED at the step: the daemon's user map") || strings.Contains(f.calls(), " pull ") || strings.Contains(f.calls(), " up -d") {
			t.Errorf("%s: exit %d, calls:\n%s\n%s", name, code, f.calls(), out)
		}
	}
}

func TestTheComposeFileAndTheEnvExampleCarryTheUserMap(t *testing.T) {
	if !strings.Contains(read(t, "deploy/cirak-container/compose.workspaces.yaml"), "      - --uid-map\n      - ${CIRAK_UID_MAP:-}\n") {
		t.Error("cirak-init is not given CIRAK_UID_MAP (empty: the map is read from /proc)")
	}
	if !strings.Contains(read(t, "deploy/cirak-container/.env.example"), "\n# CIRAK_UID_MAP=\n") {
		t.Error(".env.example has no CIRAK_UID_MAP line for the script to set")
	}
}

// the desk's run of #3109 (80f4454b): "commands by hand: 9 to install" (it was 2) and stage 8's before/after not equal. The first was the verdict step's own loop variable clobbering the count; the
// second was the comparison, which took the adapter's command line (it follows the parts by design) for a change of the configuration.
func TestTheVerdictsLoopDoesNotUseTheCountOfCommandsAndTheUpgradeComparesWhatMustStay(t *testing.T) {
	src := read(t, trialText)
	if strings.Contains(src, "for n in 1 2 3 4 5 6 7 8 9") || !strings.Contains(src, "for st in 1 2 3 4 5 6 7 8 9 10; do") {
		t.Error("the verdict's loop uses n, the count of commands by hand")
	}
	if !strings.Contains(src, `grep -v -e '"apps_dir"' -e '"command": ".*/apps.*/bin/claude"'`) {
		t.Error("the upgrade's comparison of the configuration takes the adapter's command for a change")
	}
	if !strings.Contains(src, `grep -q '"command": ".*/apps-v.*/bin/claude"'`) {
		t.Error("the trial does not check that the adapter's command followed the parts")
	}
}

// D259 (TRIAL-FIX-9): /run/cirak-ws-sock is ONE set's at a time. The script stops, before it writes anything, when the directory is there and is not its own.
func (f *fi) sockdir() string { return filepath.Join(f.dir, "sockdir") }

func TestTheScriptStopsBeforeItWritesAnythingWhenTheSocketDirectoryIsSomebodyElses(t *testing.T) {
	for name, set := range map[string]func(f *fi){
		"another owner": func(f *fi) {
			f.state("exists", f.sockdir()+"\n")
			f.env = append(f.env, "CIRAK_FIRST_INSTALL_SOCKDIR_OWNER=cirak-ws")
		},
		"a live socket this script did not make": func(f *fi) {
			f.state("exists", f.sockdir()+"\n")
			f.state("daemon", "x")
			f.env = append(f.env, "CIRAK_FIRST_INSTALL_SOCKDIR_OWNER=cirakws")
		},
		"another tmpfiles file that names it": func(f *fi) {
			d := filepath.Join(f.dir, "tmpfiles.d")
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(d, "cirak-ws-sock.conf"), []byte("d "+f.sockdir()+" 0700 cirak-ws cirak-ws -\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
	} {
		f := newFI(t)
		set(f)
		code, out := f.run("y\n", args()...)
		if code == 0 || !f.nothingRan() || strings.Contains(out, "Do this?") {
			t.Errorf("%s: exit %d, calls %q:\n%s", name, code, f.calls(), out)
		}
		if _, err := os.Stat(filepath.Join(f.dir, ".first-install-made")); err == nil {
			t.Errorf("%s: a record was written", name)
		}
		if !strings.Contains(out, "Nothing was changed") && !strings.Contains(out, "Nothing was changed.") {
			t.Errorf("%s: the sentence does not say that nothing was changed:\n%s", name, out)
		}
	}
}

func TestTheScriptTakesASocketDirectoryThatIsItsOwn(t *testing.T) {
	f := newFI(t) // nothing there: the first install
	if code, out := f.run("y\n", args()...); code != 0 {
		t.Fatalf("first: %d\n%s", code, out)
	}
	// the second run: the directory is there, it is the daemon user's, its socket is live and the record names the tmpfiles file
	f.state("exists", f.sockdir()+"\n")
	f.state("daemon", "x")
	f.env = append(f.env, "CIRAK_FIRST_INSTALL_SOCKDIR_OWNER=cirakws")
	if code, out := f.run("y\n", args()...); code != 0 {
		t.Errorf("second (its own): %d\n%s", code, out)
	}
	g := newFI(t) // an empty directory of the same user, no socket: taken
	g.state("exists", g.sockdir()+"\n")
	g.env = append(g.env, "CIRAK_FIRST_INSTALL_SOCKDIR_OWNER=cirakws")
	if code, out := g.run("y\n", args()...); code != 0 {
		t.Errorf("an empty directory of the daemon's user: %d\n%s", code, out)
	}
}

// TRIAL-FIX-9: nothing in any log said why stage 6 was blocked. A run that is not ok prints, once each before the next stage changes the containers, the last lines of the logs of Cirak, the console, the filter
// and the workspace daemon, with the lines that could hold a secret taken out.
func TestARunThatIsNotOkPrintsTheLogsOfCirakTheConsoleTheFilterAndTheDaemonWithoutSecrets(t *testing.T) {
	src := read(t, trialText)
	if strings.Count(src, "the last lines of the log of $s") != 2 || strings.Count(src, "for s in cirak cirak-console docker-filter; do") != 2 {
		t.Error("the two steps do not print the logs of Cirak, the console and the filter")
	}
	if strings.Count(src, `"_UID=$(id -u cirakws`) != 2 {
		t.Error("the two steps do not print the workspace daemon's journal")
	}
	if strings.Count(src, `filt() { allow | grep -viE 'token|setup code|password|secret|authorization|bearer|credential|api[_-]?key'; }`) != 2 || strings.Count(src, "allow() { grep -iE '") != 2 {
		t.Error("the logs are not an allow list first, and then filtered for the token, the setup code, a password or a key")
	}
	i7, i8, i9 := strings.Index(src, "- name: Logs, once, when a stage up to 7 is not ok"), strings.Index(src, "- name: Logs, once, when stage 8 is not ok"), strings.Index(src, "- name: Stage 9")
	s8 := strings.Index(src, "- name: Stage 8")
	if !(strings.Index(src, "- name: Stage 7") < i7 && i7 < s8 && s8 < i8 && i8 < i9) {
		t.Error("the log steps are not where the containers are still the ones that failed (after stage 7, after stage 8)")
	}
	for _, bad := range []string{"docker compose config", "compose config", "printenv", "env |", "cat \"$TRIAL/token\"", "docker inspect"} {
		for _, blk := range []string{src[i7:s8], src[i8:i9]} {
			if strings.Contains(blk, bad) {
				t.Errorf("a log step prints %q", bad)
			}
		}
	}
}

// TRIAL-FIX-10 (P3-4 of #3165): the trial prints only the lines of an allow list, and of those none that could hold a secret. The two filters of the text are run on lines a log holds.
func TestTheTrialsLogFilterPrintsOnlyWhatItKnowsAndNeverASecret(t *testing.T) {
	src := read(t, trialText)
	i := strings.Index(src, "allow() { ")
	j := strings.Index(src[i:], "\n          filt() {")
	k := strings.Index(src[i+j+1:], "\n")
	script := strings.TrimSpace(src[i:i+j]) + "\n" + strings.TrimSpace(src[i+j+1:i+j+1+k]) + "\n"
	in := strings.Join([]string{
		"2027/01/01 filter: refused POST /containers/create (rule mount-unseen)",
		"workspace: the filter refused POST /containers/create (status 403)",
		"setup code: ABCD EFGH IJKL MNOP QRST",                    // not on the allow list, and a secret
		"listening on 10.30.0.2:8443",                             // allowed
		"some line nobody knows that holds a value: 9f8e7d6c5b4a", // not on the allow list: not printed
		"the token ends 2027-01-08; workspace started",            // on the allow list but a secret word: not printed
		"error: password file unreadable",                         // allowed by error, dropped by password
		"level=warn msg=\"cannot reach the daemon\"",
	}, "\n") + "\n"
	cmd := exec.Command("bash", "-c", script+"filt")
	cmd.Stdin = strings.NewReader(in)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v\n%s", err, script)
	}
	got := strings.Split(strings.TrimSpace(string(out)), "\n")
	want := []string{"2027/01/01 filter: refused POST /containers/create (rule mount-unseen)", "workspace: the filter refused POST /containers/create (status 403)", "listening on 10.30.0.2:8443", "level=warn msg=\"cannot reach the daemon\""}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("printed:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TRIAL-FIX-10 (#3171, P2-1 of #3165): an installation an EARLIER release made (no filter user in the state tree's list, no map in .env or the configuration, workspace folders made before) gets what
// this release's Bridge asks of it from the script's own upgrade, and does not stop the Bridge.
func olderInstall(t *testing.T) (*fi, []string) {
	f := firstInstalled(t)
	env := read2(t, filepath.Join(f.dir, ".env"))
	var kept []string
	for _, l := range strings.Split(env, "\n") { // an .env made before the map: no such line
		if !strings.HasPrefix(l, "CIRAK_UID_MAP=") && !strings.HasPrefix(l, "# CIRAK_UID_MAP=") {
			kept = append(kept, l)
		}
	}
	if err := os.WriteFile(filepath.Join(f.dir, ".env"), []byte(strings.Join(kept, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	ids := []string{"ws_" + strings.Repeat("a", 26), "ws_" + strings.Repeat("b", 26)}
	f.state("wsdirs", strings.Join(append(ids, "not-a-workspace", "ws_SHORT"), "\n")+"\n")
	for _, id := range ids {
		f.state("exists", read2Exists(f)+filepath.Join(f.data, id, "claude")+"\n")
	}
	f.state("imageversion", "cirak v0.9.1\n")
	return f, ids
}

func read2Exists(f *fi) string {
	b, _ := os.ReadFile(filepath.Join(f.bin, "state.exists"))
	return string(b)
}

func TestAnUpgradeOfAnOlderInstallationGivesTheFilterItsSearchEntryAndStatesTheDaemonsMap(t *testing.T) {
	f, ids := olderInstall(t)
	code, out := f.run("y\n", "upgrade", "--image", newImage)
	if code != 0 || !strings.Contains(out, "give what this release's Bridge asks of an older installation") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	calls := f.calls()
	lines := strings.Split(calls, "\n")
	has := func(want string) bool { // a whole call, so that the folder's line is not taken for its subfolder's
		for _, l := range lines {
			if l == want {
				return true
			}
		}
		return false
	}
	for _, want := range []string{
		"sudo setfacl -m u:1005:x,u:65533:x,g::--- " + f.data,
		"sudo setfacl -m u:65533:x " + filepath.Join(f.data, ids[0]),
		"sudo setfacl -m u:65533:x " + filepath.Join(f.data, ids[0], "claude"),
		"sudo setfacl -m u:65533:x " + filepath.Join(f.data, ids[1]),
		"sudo setfacl -m u:65533:x " + filepath.Join(f.data, ids[1], "claude"),
	} {
		if !has(want) {
			t.Errorf("the calls lack the whole line %q:\n%s", want, calls)
		}
	}
	if !strings.Contains(calls, `--set-uid-map 0 1005 1;1 100000 65536`) {
		t.Errorf("the configuration is not given the map:\n%s", calls)
	}
	if strings.Contains(calls, "not-a-workspace") || strings.Contains(calls, "ws_SHORT") {
		t.Error("a folder that is no workspace's was given an entry")
	}
	set, up := strings.Index(calls, "--set-uid-map"), strings.Index(calls, " up -d")
	acl := strings.Index(calls, "setfacl -m u:1005:x,u:65533:x")
	if acl < 0 || set < acl || up < set {
		t.Errorf("the order is the access list, the configuration, then the stack:\n%s", calls)
	}
	if env := read2(t, filepath.Join(f.dir, ".env")); !strings.Contains(env, "\nCIRAK_UID_MAP=0 1005 1;1 100000 65536\n") && !strings.HasSuffix(env, "\nCIRAK_UID_MAP=0 1005 1;1 100000 65536\n") {
		t.Errorf(".env does not state the map:\n%s", env)
	}
}

func TestAnUpgradeWhoseDaemonMapCannotBeReadStopsBeforeAnythingIsChanged(t *testing.T) {
	f, _ := olderInstall(t)
	if err := os.WriteFile(filepath.Join(f.bin, "uidmap"), []byte("0 1006 1\n"), 0o644); err != nil { // not the daemon's map
		t.Fatal(err)
	}
	envBefore := read2(t, filepath.Join(f.dir, ".env"))
	code, out := f.run("y\n", "upgrade", "--image", newImage)
	calls := f.calls() // what it looked at (the template, the image's release) is not a change
	if code == 0 || read2(t, filepath.Join(f.dir, ".env")) != envBefore || strings.Contains(calls, "setfacl") || strings.Contains(calls, "--set-") || strings.Contains(calls, " up -d") || strings.Contains(calls, "apps build") || f.exists(".first-install-upgrading") {
		t.Errorf("exit %d, calls %q:\n%s", code, calls, out)
	}
}

func TestAStoppedUpgradeIsFinishedWithTheSameMending(t *testing.T) {
	f, _ := olderInstall(t)
	f.state("fail", "--set-apps-dir")
	if code, out := f.run("y\n", "upgrade", "--image", newImage); code == 0 {
		t.Fatalf("the stop did not stop:\n%s", out)
	}
	_ = os.Remove(filepath.Join(f.bin, "state.fail"))
	_ = os.Remove(f.log)
	code, out := f.run("y\n", "upgrade", "--image", newImage)
	calls := f.calls()
	if code != 0 || !strings.Contains(calls, "setfacl -m u:1005:x,u:65533:x,g::--- "+f.data) || !strings.Contains(calls, "--set-uid-map") {
		t.Errorf("exit %d, calls:\n%s\n%s", code, calls, out)
	}
}

func TestTheConsolePortIsTheFlagsWhenItIsGiven(t *testing.T) {
	f := newFI(t)
	var p int
	for try := 1; ; try++ { // TEST-PORT: the port the test names is free when it is taken; another port only for the script's refusal naming exactly it, at most portTries times
		p = freeLoopbackPort(t)
		code, out := f.run("y\n", args("--console-port", strconv.Itoa(p))...)
		if code == 0 && strings.Contains(out, "https://localhost:"+strconv.Itoa(p)) {
			break
		}
		if try == portTries || !portTaken(out, p) {
			t.Fatalf("exit %d\n%s", code, out)
		}
	}
	if env := read2(t, filepath.Join(f.dir, ".env")); !strings.Contains(env, "\nCIRAK_CONSOLE_PORT="+strconv.Itoa(p)+"\n") {
		t.Errorf(".env does not carry the port:\n%s", env)
	}
	for _, bad := range []string{"0", "65536", "x", "443;x", "-1", "08080"} {
		g := newFI(t)
		if code, _ := g.run("y\n", args("--console-port", bad)...); code == 0 || !g.nothingRan() {
			t.Errorf("--console-port %q: exit %d", bad, code)
		}
	}
}
