#!/bin/sh
# release-gate.sh - check that a release is fit to reach a channel (ADR-026 section 3.1, D37 and the tap contract).
#
#   GITHUB_REPOSITORY=owner/repo sh scripts/release-gate.sh <tag> <commit-sha>
#
# The Homebrew tap contract asks that a channel is updated only after the release workflow of EXACTLY this tag and
# this commit concluded `success`, the independent rebuild included. This script asks the GitHub API (read-only,
# `actions: read` of the workflow's own GITHUB_TOKEN is enough) for the runs of release.yml with that head SHA and
# accepts only a completed push run of that tag whose jobs "Build, gate, sign and draft" and "Independent rebuild"
# both concluded `success`. Anything else (no run, a failed or still-running run, a run of another tag or commit,
# a run without the rebuild job) is an error. It prints run ids only, never a token.
set -eu

die() {
	printf 'release-gate.sh: %s\n' "$*" >&2
	exit 1
}

[ "$#" -eq 2 ] || die 'usage: release-gate.sh <tag> <commit-sha>'
tag=$1
sha=$2
repo=${GITHUB_REPOSITORY:-}
[ -n "$repo" ] || die 'GITHUB_REPOSITORY is not set'
case "$tag" in
v[0-9]*.[0-9]*.[0-9]*) ;;
*) die "not a release tag: $tag" ;;
esac
case "$sha" in
*[!0-9a-f]* | '') die "not a commit sha: $sha" ;;
esac
[ "${#sha}" = 40 ] || die "not a 40-character commit sha: $sha"

runs=$(gh api "repos/$repo/actions/workflows/release.yml/runs?head_sha=$sha&per_page=50") || die 'cannot list the release workflow runs'
ids=$(printf '%s' "$runs" | jq -r --arg tag "$tag" --arg sha "$sha" '
	.workflow_runs[]
	| select(.event == "push" and .head_branch == $tag and .head_sha == $sha and .status == "completed" and .conclusion == "success")
	| .id') || die 'cannot read the release workflow runs'
[ -n "$ids" ] || die "no successful release.yml run for $tag at $sha"

for id in $ids; do
	jobs=$(gh api "repos/$repo/actions/runs/$id/jobs?per_page=100") || die "cannot list the jobs of run $id"
	ok=$(printf '%s' "$jobs" | jq -r '
		[.jobs[] | select(.name == "Build, gate, sign and draft")] as $b
		| [.jobs[] | select(.name == "Independent rebuild")] as $r
		| (($b | length) == 1 and ($r | length) == 1 and $b[0].conclusion == "success" and $r[0].conclusion == "success")') || die "cannot read the jobs of run $id"
	if [ "$ok" = true ]; then
		printf 'release gate: run %s of release.yml succeeded for %s at %s, independent rebuild included\n' "$id" "$tag" "$sha"
		exit 0
	fi
done
die "release.yml run(s) for $tag at $sha lack a successful independent rebuild"
