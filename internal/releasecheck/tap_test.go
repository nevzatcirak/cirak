package releasecheck

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Tests of the tap channel against the contract of nevzatcirak/homebrew-tap (maintainer decision D37): the update
// script (scripts/tap-update.sh) and the rebuild gate (scripts/release-gate.sh) run against a FAKE `gh` that answers
// from files, so no network, no token and no tap are involved. The fake logs every call; the assertions look at the
// calls (a refusal must not PUT, a retry must be bounded, nothing may force).

// fakeGHScript answers `gh api` calls from the scenario files in $FAKE_DIR:
//
//	get_<n> / get_last  the n-th GET of the tap formula: a JSON body, or the word HTTP404 or HTTP500
//	put_<n> / put_last  the n-th PUT: OK, HTTP409, HTTP422 or HTTP500
//	runs.json           the answer to the release.yml runs query
//	jobs_<id>.json      the answer to the jobs query of run <id>
const fakeGHScript = `#!/bin/sh
printf '%s\n' "$*" >> "$FAKE_DIR/calls.log"
next() { # counter-name -> n
	n=$(cat "$FAKE_DIR/$1_n" 2>/dev/null || echo 0)
	n=$((n + 1))
	echo "$n" > "$FAKE_DIR/$1_n"
	printf '%s' "$n"
}
pick() { # prefix n -> file
	if [ -f "$FAKE_DIR/$1_$2" ]; then printf '%s' "$FAKE_DIR/$1_$2"; else printf '%s' "$FAKE_DIR/$1_last"; fi
}
case "$*" in
"api -X PUT "*)
	f=$(pick put "$(next put)")
	case "$(cat "$f")" in
	OK) exit 0 ;;
	*) echo "gh: error ($(cat "$f"))" | sed 's/HTTP\([0-9]*\)/HTTP \1/' >&2; exit 1 ;;
	esac
	;;
"api repos/"*"/contents/"*)
	f=$(pick get "$(next get)")
	case "$(cat "$f")" in
	HTTP404) echo "gh: Not Found (HTTP 404)" >&2; exit 1 ;;
	HTTP500) echo "gh: Server Error (HTTP 500)" >&2; exit 1 ;;
	*) cat "$f" ;;
	esac
	;;
"api repos/"*"/actions/workflows/release.yml/runs"*)
	cat "$FAKE_DIR/runs.json"
	;;
"api repos/"*"/actions/runs/"*"/jobs"*)
	id=$(printf '%s' "$2" | sed 's|.*/actions/runs/\([0-9]*\)/jobs.*|\1|')
	cat "$FAKE_DIR/jobs_$id.json"
	;;
*)
	echo "fake gh: unexpected call: $*" >&2
	exit 2
	;;
esac
`

type fakeGH struct {
	dir  string
	path string
}

func newFakeGH(t *testing.T, files map[string]string) *fakeGH {
	t.Helper()
	needTools(t, "sh", "jq", "base64", "awk", "sed", "cmp", "mktemp", "tr", "head", "grep")
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(fakeGHScript), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return &fakeGH{dir: dir, path: bin}
}

// run executes a script of the repository with the fake gh first on the PATH. The token is a sentinel that must
// never be printed.
func (f *fakeGH) run(t *testing.T, script string, args ...string) (out string, code int) {
	t.Helper()
	cmd := exec.Command("sh", append([]string{filepath.Join(repoRoot(t), "scripts", script)}, args...)...)
	cmd.Env = []string{
		"PATH=" + f.path + ":" + os.Getenv("PATH"), "HOME=" + f.dir, "TMPDIR=" + f.dir, "LANG=C",
		"FAKE_DIR=" + f.dir, "GH_TOKEN=" + tapTokenSentinel, "TAP_RETRY_DELAY=0",
		"GITHUB_REPOSITORY=nevzatcirak/cirak",
	}
	var b bytes.Buffer
	cmd.Stdout, cmd.Stderr = &b, &b
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return b.String(), code
}

func (f *fakeGH) calls(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.dir, "calls.log"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func (f *fakeGH) puts(t *testing.T) []string {
	var out []string
	for _, c := range f.calls(t) {
		if strings.HasPrefix(c, "api -X PUT ") {
			out = append(out, c)
		}
	}
	return out
}

const tapTokenSentinel = "TOKEN-SENTINEL-must-never-be-printed"

// formulaFile writes the formula rendered for a tag and returns its path and text.
func formulaFile(t *testing.T, tag string) (string, string) {
	t.Helper()
	sums, _ := goodChecksums()
	out, errOut, code := renderFormula(t, tag, sums)
	if code != 0 {
		t.Fatalf("render %s: %s", tag, errOut)
	}
	p := filepath.Join(t.TempDir(), "cirak.rb")
	if err := os.WriteFile(p, []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
	return p, out
}

// tapAnswer is the Contents API answer for a formula text and a file sha (the content wrapped like GitHub does).
func tapAnswer(sha, formula string) string {
	enc := base64.StdEncoding.EncodeToString([]byte(formula))
	var wrapped []string
	for len(enc) > 60 {
		wrapped = append(wrapped, enc[:60])
		enc = enc[60:]
	}
	wrapped = append(wrapped, enc)
	b, _ := json.Marshal(map[string]string{"sha": sha, "content": strings.Join(wrapped, "\n") + "\n", "path": "Formula/cirak.rb"})
	return string(b)
}

func TestTapUpdateCreatesTheFormulaWhenTheTapHasNone(t *testing.T) {
	formula, _ := formulaFile(t, "v0.1.0")
	g := newFakeGH(t, map[string]string{"get_last": "HTTP404", "put_last": "OK"})
	out, code := g.run(t, "tap-update.sh", formula)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	puts := g.puts(t)
	if len(puts) != 1 || strings.Contains(puts[0], "-f sha=") || !strings.Contains(puts[0], "-f branch=main") || !strings.Contains(puts[0], "contents/Formula/cirak.rb") {
		t.Errorf("a first creation is one PUT of Formula/cirak.rb on main without a sha, got %v", puts)
	}
	if strings.Contains(out, tapTokenSentinel) {
		t.Errorf("the token was printed:\n%s", out)
	}
}

func TestTapUpdateWritesOnlyTheOwnedFileWithTheCurrentShaWhenTheTapIsOlder(t *testing.T) {
	formula, _ := formulaFile(t, "v0.2.0")
	_, old := formulaFile(t, "v0.1.0")
	g := newFakeGH(t, map[string]string{"get_last": tapAnswer("sha-current-1", old), "put_last": "OK"})
	out, code := g.run(t, "tap-update.sh", formula)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	puts := g.puts(t)
	if len(puts) != 1 || !strings.Contains(puts[0], "-f sha=sha-current-1") || !strings.Contains(puts[0], "-f message=cirak v0.2.0") {
		t.Errorf("an update is one PUT with the current file sha, got %v", puts)
	}
	for _, c := range g.calls(t) {
		if !strings.Contains(c, "contents/Formula/cirak.rb") {
			t.Errorf("a call outside the owned file: %s", c)
		}
		for _, bad := range []string{"--force", "DELETE", "git/refs", "-f force"} {
			if strings.Contains(c, bad) {
				t.Errorf("a forbidden call %q: %s", bad, c)
			}
		}
	}
}

func TestTapUpdateRefusesADowngradeAndWritesNothing(t *testing.T) {
	formula, _ := formulaFile(t, "v0.2.0")
	_, newer := formulaFile(t, "v0.10.0") // 0.10.0 > 0.2.0 by semver, not by text
	g := newFakeGH(t, map[string]string{"get_last": tapAnswer("sha-newer", newer), "put_last": "OK"})
	out, code := g.run(t, "tap-update.sh", formula)
	if code == 0 || !strings.Contains(out, "downgrade") {
		t.Fatalf("a downgrade was accepted (exit %d):\n%s", code, out)
	}
	if n := len(g.puts(t)); n != 0 {
		t.Errorf("a refused downgrade must write nothing, got %d PUT", n)
	}
}

func TestTapUpdateIsANoOpForAnIdenticalFormula(t *testing.T) {
	formula, text := formulaFile(t, "v0.3.0")
	g := newFakeGH(t, map[string]string{"get_last": tapAnswer("sha-same", text), "put_last": "OK"})
	out, code := g.run(t, "tap-update.sh", formula)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if n := len(g.puts(t)); n != 0 {
		t.Errorf("an identical formula must not be written again, got %d PUT", n)
	}
}

func TestTapUpdateRefetchesAndRetriesAConflictWithTheNewSha(t *testing.T) {
	formula, _ := formulaFile(t, "v0.2.0")
	_, old := formulaFile(t, "v0.1.0")
	g := newFakeGH(t, map[string]string{
		"get_1": tapAnswer("sha-first", old), "get_last": tapAnswer("sha-second", old),
		"put_1": "HTTP409", "put_last": "OK",
	})
	out, code := g.run(t, "tap-update.sh", formula)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	puts := g.puts(t)
	if len(puts) != 2 || !strings.Contains(puts[0], "sha=sha-first") || !strings.Contains(puts[1], "sha=sha-second") {
		t.Errorf("a conflict must refetch and retry with the new sha, got %v", puts)
	}
}

func TestTapUpdateRechecksTheDowngradeGuardAfterAConflict(t *testing.T) {
	formula, _ := formulaFile(t, "v0.2.0")
	_, old := formulaFile(t, "v0.1.0")
	_, newer := formulaFile(t, "v0.3.0")
	g := newFakeGH(t, map[string]string{
		"get_1": tapAnswer("sha-first", old), "get_last": tapAnswer("sha-second", newer),
		"put_1": "HTTP409", "put_last": "OK",
	})
	out, code := g.run(t, "tap-update.sh", formula)
	if code == 0 || !strings.Contains(out, "downgrade") {
		t.Fatalf("a newer release published during the conflict must stop the update (exit %d):\n%s", code, out)
	}
	if n := len(g.puts(t)); n != 1 {
		t.Errorf("only the first (conflicting) PUT may have happened, got %d", n)
	}
}

func TestTapUpdateRetriesAreBoundedAndNeverForce(t *testing.T) {
	formula, _ := formulaFile(t, "v0.2.0")
	_, old := formulaFile(t, "v0.1.0")
	g := newFakeGH(t, map[string]string{"get_last": tapAnswer("sha-x", old), "put_last": "HTTP409"})
	out, code := g.run(t, "tap-update.sh", formula)
	if code == 0 {
		t.Fatalf("a permanent conflict was reported as success:\n%s", out)
	}
	if n := len(g.puts(t)); n != 3 {
		t.Errorf("the default is 3 attempts, got %d PUT", n)
	}
	for _, c := range g.calls(t) {
		if strings.Contains(c, "force") {
			t.Errorf("forced call: %s", c)
		}
	}
}

func TestTapUpdateDoesNotRetryAnotherError(t *testing.T) {
	formula, _ := formulaFile(t, "v0.2.0")
	_, old := formulaFile(t, "v0.1.0")
	g := newFakeGH(t, map[string]string{"get_last": tapAnswer("sha-x", old), "put_last": "HTTP500"})
	if out, code := g.run(t, "tap-update.sh", formula); code == 0 {
		t.Fatalf("a server error was reported as success:\n%s", out)
	}
	if n := len(g.puts(t)); n != 1 {
		t.Errorf("only a 409 or 422 is retried, got %d PUT", n)
	}
	// an unreadable tap (not a 404) is an error, not a first creation
	g2 := newFakeGH(t, map[string]string{"get_last": "HTTP500", "put_last": "OK"})
	if out, code := g2.run(t, "tap-update.sh", formula); code == 0 {
		t.Fatalf("an unreadable tap was treated as empty:\n%s", out)
	}
	if n := len(g2.puts(t)); n != 0 {
		t.Errorf("nothing may be written when the tap cannot be read, got %d PUT", n)
	}
}

func TestTapUpdateRefusesAFileThatIsNotTheCirakFormula(t *testing.T) {
	g := newFakeGH(t, map[string]string{"get_last": "HTTP404", "put_last": "OK"})
	bad := filepath.Join(t.TempDir(), "x.rb")
	_ = os.WriteFile(bad, []byte("class Evil < Formula\n  url \"https://github.com/nevzatcirak/cirak/releases/download/v0.1.0/x\"\nend\n"), 0o644)
	if out, code := g.run(t, "tap-update.sh", bad); code == 0 {
		t.Fatalf("a foreign formula was accepted:\n%s", out)
	}
	nover := filepath.Join(t.TempDir(), "y.rb")
	_ = os.WriteFile(nover, []byte("class Cirak < Formula\nend\n"), 0o644)
	if out, code := g.run(t, "tap-update.sh", nover); code == 0 {
		t.Fatalf("a formula without a release url was accepted:\n%s", out)
	}
	if n := len(g.puts(t)); n != 0 {
		t.Errorf("nothing may be written, got %d PUT", n)
	}
}

func TestTapUpdateScriptUsesNoGitAndNoForce(t *testing.T) {
	src := read(t, "scripts/tap-update.sh")
	for _, line := range strings.Split(src, "\n") {
		code := line
		if i := strings.Index(code, "#"); i >= 0 && !strings.Contains(code[:i], `"`) {
			code = code[:i]
		}
		for _, bad := range []string{"git ", "--force", "force-with-lease", "DELETE", "curl ", "wget ", "eval ", "set -x"} {
			if strings.Contains(code, bad) {
				t.Errorf("tap-update.sh contains %q: %s", bad, line)
			}
		}
	}
	if !strings.Contains(src, "set -eu") || !strings.Contains(src, "contents/$path") {
		t.Error("tap-update.sh must be strict and use the contents path")
	}
}

// ---- the rebuild gate ---------------------------------------------------------------------------------------------

const gateSHA = "0123456789abcdef0123456789abcdef01234567"

func runsJSON(event, branch, sha, status, conclusion string) string {
	return fmt.Sprintf(`{"workflow_runs":[{"id":777,"event":%q,"head_branch":%q,"head_sha":%q,"status":%q,"conclusion":%q}]}`, event, branch, sha, status, conclusion)
}

func jobsJSON(build, reproduce string) string {
	jobs := []string{}
	if build != "" {
		jobs = append(jobs, fmt.Sprintf(`{"name":"Build, gate, sign and draft","conclusion":%q}`, build))
	}
	if reproduce != "" {
		jobs = append(jobs, fmt.Sprintf(`{"name":"Independent rebuild","conclusion":%q}`, reproduce))
	}
	return `{"jobs":[` + strings.Join(jobs, ",") + `]}`
}

func TestReleaseGateAcceptsOnlyASuccessfulRunOfThisTagAndCommitWithTheRebuild(t *testing.T) {
	ok := func(files map[string]string) (string, int) {
		g := newFakeGH(t, files)
		return g.run(t, "release-gate.sh", "v0.1.0", gateSHA)
	}
	good := map[string]string{"runs.json": runsJSON("push", "v0.1.0", gateSHA, "completed", "success"), "jobs_777.json": jobsJSON("success", "success")}
	if out, code := ok(good); code != 0 {
		t.Fatalf("a successful run was refused (exit %d):\n%s", code, out)
	}
	bad := map[string]map[string]string{
		"no run at all":              {"runs.json": `{"workflow_runs":[]}`},
		"a run of another tag":       {"runs.json": runsJSON("push", "v0.0.9", gateSHA, "completed", "success"), "jobs_777.json": jobsJSON("success", "success")},
		"a run of another commit":    {"runs.json": runsJSON("push", "v0.1.0", strings.Repeat("a", 40), "completed", "success"), "jobs_777.json": jobsJSON("success", "success")},
		"a failed run":               {"runs.json": runsJSON("push", "v0.1.0", gateSHA, "completed", "failure"), "jobs_777.json": jobsJSON("success", "failure")},
		"a run still in progress":    {"runs.json": runsJSON("push", "v0.1.0", gateSHA, "in_progress", ""), "jobs_777.json": jobsJSON("success", "")},
		"a run of another event":     {"runs.json": runsJSON("workflow_dispatch", "v0.1.0", gateSHA, "completed", "success"), "jobs_777.json": jobsJSON("success", "success")},
		"a run without the rebuild":  {"runs.json": runsJSON("push", "v0.1.0", gateSHA, "completed", "success"), "jobs_777.json": jobsJSON("success", "")},
		"a skipped rebuild":          {"runs.json": runsJSON("push", "v0.1.0", gateSHA, "completed", "success"), "jobs_777.json": jobsJSON("success", "skipped")},
		"a run without the build":    {"runs.json": runsJSON("push", "v0.1.0", gateSHA, "completed", "success"), "jobs_777.json": jobsJSON("", "success")},
		"a failed rebuild in a run":  {"runs.json": runsJSON("push", "v0.1.0", gateSHA, "completed", "success"), "jobs_777.json": jobsJSON("success", "failure")},
		"a cancelled rebuild in run": {"runs.json": runsJSON("push", "v0.1.0", gateSHA, "completed", "success"), "jobs_777.json": jobsJSON("success", "cancelled")},
	}
	for name, files := range bad {
		if out, code := ok(files); code == 0 {
			t.Errorf("%s was accepted:\n%s", name, out)
		}
	}
	g := newFakeGH(t, good)
	for _, args := range [][]string{{"v0.1.0"}, {"latest", gateSHA}, {"v0.1.0", "abc"}, {"v0.1.0", strings.Repeat("G", 40)}, {}} {
		if out, code := g.run(t, "release-gate.sh", args...); code == 0 {
			t.Errorf("arguments %v were accepted:\n%s", args, out)
		}
	}
}

// ---- the PR-only formula audit (D37) -------------------------------------------------------------------------------

func TestFormulaAuditWorkflowRunsOnPullRequestsOnLinuxAndMacOSWithoutInstalling(t *testing.T) {
	src := read(t, ".github/workflows/formula.yml")
	on := compact(topBlock(src, "on:"))
	if on != "pull_request:\n" {
		t.Errorf("formula.yml must run on pull_request only, got:\n%s", on)
	}
	if top := compact(topBlock(src, "permissions:")); top != "contents: read\n" {
		t.Errorf("formula.yml permissions must be exactly `contents: read`, got %q", top)
	}
	for _, want := range []string{"ubuntu-24.04", "macos-15", "scripts/render-formula.sh", "brew tap-new", "brew style", "brew audit --strict --formula", "brew ruby -- -c"} {
		if !strings.Contains(src, want) {
			t.Errorf("formula.yml lacks %q", want)
		}
	}
	// the fixture is rendered from the template of this tree, never from a downloaded or published formula
	if strings.Contains(src, "gh ") || strings.Contains(src, "releases/download") {
		t.Error("formula.yml must render the fixture only from the template: no download, no gh")
	}
}

func TestRunbookStatesTheTapContractAndTheMaintainerPrerequisites(t *testing.T) {
	rb := read(t, "docs/deploy/CHANNELS_RUNBOOK.md")
	for _, want := range []string{
		"D37", "nevzatcirak/homebrew-tap", "CONTRIBUTING.md", "Publishing\ncontract", "channels-tap", "scripts/tap-update.sh",
		"scripts/release-gate.sh", "Independent rebuild", "actions: read", "still missing", "pre-release", "release candidate",
		"UNVERIFIED", "caveats", "formula.yml", "Contents API", "downgrade",
	} {
		if !strings.Contains(rb, want) {
			t.Errorf("the runbook lacks %q", want)
		}
	}
}
