package releasecheck

import (
	"strings"
	"testing"
)

// DOCKER-6 part 2 (task #2639, D198): the Bridge runs `git clone` in its own container, so the image has git. The way chosen (and why the others were not): the runtime base is an Alpine image and the
// runtime stage installs `git` from its own repositories at build time, after `apk upgrade`; the base is still pinned by digest, and the way to update is to build again (a newer base digest, or the
// same one: the build takes what Alpine ships). Not chosen: copying git and its libraries from a second pinned image (a list of files that drifts with every Alpine release), and a helper container
// of the workspace runtime that clones (it needs the rootless daemon and the filter, which a Cirak with no workspaces does not have, and the seed runs git in the Bridge as well).

func runtimeStage(t *testing.T) []ctrLine {
	t.Helper()
	ins := containerInstructions(read(t, containerFile))
	from := -1
	for i, l := range ins {
		if l.op == "FROM" && strings.Contains(l.args, "RUNTIME_IMAGE") {
			from = i
		}
	}
	if from < 0 {
		t.Fatal("no runtime stage")
	}
	return ins[from:]
}

func TestTheRuntimeStageInstallsGitFromItsOwnRepositoriesBeforeTheUserIsSet(t *testing.T) {
	st := runtimeStage(t)
	run, user := -1, -1
	for i, l := range st {
		if l.op == "RUN" && strings.Contains(l.args, "apk add --no-cache git") {
			run = i
		}
		if l.op == "USER" {
			user = i
		}
	}
	if run < 0 {
		t.Fatal("the runtime stage does not install git")
	}
	if user < 0 || run > user {
		t.Errorf("git is installed after the user is set: run %d, user %d", run, user)
	}
	r := st[run].args
	for _, want := range []string{"apk upgrade --no-cache", "test -x /sbin/apk", "RUNTIME_IMAGE must be an Alpine image", "git --version", "/usr/libexec/git-core/git-remote-https"} {
		if !strings.Contains(r, want) {
			t.Errorf("the git step lacks %q", want)
		}
	}
	// nothing else is installed by it, and the fetch stage (which holds the verified download) never gets a package
	if strings.Contains(r, "apk add --no-cache git ") && !strings.Contains(r, "apk add --no-cache git;") {
		t.Errorf("the git step installs more than git: %q", r)
	}
	for _, l := range containerInstructions(read(t, containerFile)) {
		if l.op == "RUN" && strings.Contains(l.args, "apk ") && !strings.Contains(l.args, "RUNTIME_IMAGE must be an Alpine image") {
			t.Errorf("line %d installs a package outside the runtime stage's git step: %q", l.n, l.args)
		}
	}
}

func TestTheDocsSayWhereGitComesFromAndHowToUpdateIt(t *testing.T) {
	doc := strings.Join(strings.Fields(read(t, "docs/deploy/CIRAK_CONTAINER.md")), " ")
	for _, want := range []string{"## Git in the image (DOCKER-6)", "an Alpine image", "`apk add --no-cache git`", "`docker run --rm --entrypoint git", "build the image again", "a helper container of the workspace runtime"} {
		if !strings.Contains(doc, want) {
			t.Errorf("CIRAK_CONTAINER.md lacks %q", want)
		}
	}
	if strings.Contains(doc, "the image has no shell and no curl") {
		t.Error("the page still says the image has no shell: an Alpine base has one")
	}
}
