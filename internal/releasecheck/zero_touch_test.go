package releasecheck

import (
	"regexp"
	"strings"
	"testing"
)

// Task #1308 (D85 item 1): a tag matching v*-rc.* is published automatically, only by a final job that needs every gate; a final tag stays a draft for the maintainer.
// release.yml still starts only on a tag push, uses no secret but the built-in token and creates no tag, environment or repository setting.

func publishJob(t *testing.T) string {
	t.Helper()
	job := jobBlock(read(t, ".github/workflows/release.yml"), "publish")
	if job == "" {
		t.Fatal("release.yml has no `publish` job")
	}
	return job
}

func TestThePublishJobWaitsForEveryGateAndIsTheLastJob(t *testing.T) {
	src := read(t, ".github/workflows/release.yml")
	job := publishJob(t)
	needs := regexp.MustCompile(`(?m)^    needs:\s*(.+)$`).FindStringSubmatch(job)
	if needs == nil || !strings.Contains(needs[1], "build") || !strings.Contains(needs[1], "reproduce") {
		t.Errorf("publish must need build and reproduce: %v", needs)
	}
	for _, other := range []string{"build", "reproduce"} {
		if strings.Contains(jobBlock(src, other), "needs: publish") || strings.Contains(jobBlock(src, other), "publish]") {
			t.Errorf("the %s job depends on publish", other)
		}
	}
	// a workflow-level failure of either gate leaves the draft: nothing publishes on `if: always()` or `failure()`
	for _, bad := range []string{"always()", "failure()", "cancelled()", "continue-on-error"} {
		if strings.Contains(job, bad) {
			t.Errorf("the publish job uses %s", bad)
		}
	}
}

func TestOnlyAnRCTagIsPublishedAndOnlyAfterTheSignatureIsVerified(t *testing.T) {
	job := publishJob(t)
	if !regexp.MustCompile(`(?m)^    if:.*-rc\.`).MatchString(job) {
		t.Errorf("the publish job has no job-level condition on an -rc. tag:\n%s", job)
	}
	// the shape is checked again in the shell, strictly: a final tag, a tag with another prerelease word or a branch can never pass
	if !strings.Contains(job, `^v[0-9]+\.[0-9]+\.[0-9]+-rc\.[0-9]+$`) {
		t.Error("the publish job does not re-check the strict rc tag shape in the shell")
	}
	if !strings.Contains(job, "GITHUB_REF_TYPE") {
		t.Error("the publish job does not check that the ref is a tag")
	}
	for _, want := range []string{
		"isDraft",                  // the release it publishes is still a draft
		"cirak_linux_amd64.tar.gz", // every platform archive and the rest are listed before publication
		"cirak_linux_arm64.tar.gz",
		"cirak_darwin_amd64.tar.gz",
		"cirak_darwin_arm64.tar.gz",
		"checksums.txt.sigstore.json",
		"cirak-attach-",
		"install.sh",
		"cosign verify-blob",                       // the signature is verified, not only present
		"checksums.txt.sigstore.json",              // over the published checksums
		".github/workflows/release.yml@refs/tags/", // the identity pin of cirak upgrade
		"https://token.actions.githubusercontent.com",
	} {
		if !strings.Contains(job, want) {
			t.Errorf("the publish job lacks %q", want)
		}
	}
	// verification comes before the publication
	verify, edit := strings.Index(job, "cosign verify-blob"), strings.Index(job, "gh release edit")
	if verify < 0 || edit < 0 || verify > edit {
		t.Errorf("the signature check (at %d) must come before `gh release edit` (at %d)", verify, edit)
	}
}

func TestThePublishJobRunsOnlyTheOneEditAndKeepsAnRCAPrerelease(t *testing.T) {
	job := publishJob(t)
	ghCalls := regexp.MustCompile(`gh release [a-z]+`).FindAllString(job, -1)
	for _, c := range ghCalls {
		switch c {
		case "gh release view", "gh release download", "gh release edit":
		default:
			t.Errorf("the publish job runs %q", c)
		}
	}
	if n := strings.Count(job, "gh release edit"); n != 1 {
		t.Fatalf("the publish job must edit the release exactly once, found %d", n)
	}
	edit := regexp.MustCompile(`gh release edit[^\n]*`).FindString(job)
	for _, want := range []string{`--draft=false`, `--prerelease`, `--latest=false`} {
		if !strings.Contains(edit, want) {
			t.Errorf("the edit %q lacks %s: a published rc must stay a prerelease and never become latest", edit, want)
		}
	}
	for _, bad := range []string{"gh release create", "gh release delete", "git tag", "git push", "gh api", "--target", "--tag "} {
		if strings.Contains(job, bad) {
			t.Errorf("the publish job contains %q", bad)
		}
	}
	// the job holds the one write permission it needs, and no signing permission
	if !strings.Contains(job, "contents: write") || strings.Contains(job, "id-token") || strings.Contains(job, "attestations") || strings.Contains(job, "packages: write") {
		t.Errorf("the publish job permissions:\n%s", job)
	}
	for _, m := range regexp.MustCompile(`secrets\.([A-Za-z0-9_]+)`).FindAllStringSubmatch(job, -1) {
		if m[1] != "GITHUB_TOKEN" {
			t.Errorf("the publish job uses the secret %s", m[1])
		}
	}
	if strings.Contains(job, "environment:") {
		t.Error("the publish job defines an environment")
	}
}

func TestAFinalTagStaysADraft(t *testing.T) {
	src := read(t, ".github/workflows/release.yml")
	if !strings.Contains(src, "'v*'") {
		t.Fatal("the trigger changed")
	}
	g := read(t, ".goreleaser.yaml")
	if !strings.Contains(g, "draft: true") || !strings.Contains(g, "prerelease: auto") {
		t.Error(".goreleaser.yaml must keep `draft: true` (every release starts as a draft) and `prerelease: auto`")
	}
	// the only place a release stops being a draft is the publish job, and it is conditional on an rc tag
	for _, job := range []string{"build", "reproduce"} {
		if strings.Contains(jobBlock(src, job), "--draft=false") {
			t.Errorf("the %s job publishes", job)
		}
	}
}

func TestTheReleaseADRRecordsTheRCAutoPublish(t *testing.T) {
	src := read(t, "docs/adr/ADR-026-cirak-name-and-distribution.md")
	for _, want := range []string{"D85", "As built (task #1308", "rc tag", "stays a draft", "`publish`", "GITHUB_TOKEN"} {
		if !strings.Contains(src, want) {
			t.Errorf("ADR-026 lacks %q", want)
		}
	}
}
