package publish

import (
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// MRG-1 (task #2424, ADR-022 A4 sections 4 and 14): the guard is one pure function over what GitHub answered. Every rule has its word, the first failing rule gives it, nothing is read and nothing is called.

const (
	mHead  = "0123456789abcdef0123456789abcdef01234567"
	mOther = "89abcdef0123456789abcdef0123456789abcdef"
)

func greenFacts() MergeFacts {
	yes := true
	f := MergeFacts{
		Remote:         projects.Remote{Org: "org", Repo: "repo"},
		Recorded:       RecordedPR{PR: 7, Branch: "cirak/main/a1", Commit: mHead},
		ExpectedHead:   mHead,
		DefaultBranch:  "main",
		Method:         "squash",
		Files:          FilesFacts{Names: []string{"internal/x.go", "README.md"}, Complete: true},
		Rules:          RulesFacts{Types: []string{"deletion", "non_fast_forward", "pull_request", "required_status_checks"}, Required: []string{"Go checks"}, Readable: true, Complete: true},
		Checks:         ChecksFacts{Runs: []RunFact{{Name: "Go checks", Status: "completed", Conclusion: "success"}, {Name: "GoReleaser snapshot", Status: "completed", Conclusion: "success"}}, Readable: true, Complete: true},
		StatusReadable: true,
		Settings:       RepoFacts{AllowSquash: true, AllowMerge: true, AllowRebase: true, Readable: true},
	}
	f.Pull = PullFacts{Number: 7, State: "open", Mergeable: &yes, MergeableState: "clean", ChangedFiles: 2, HeadRef: "cirak/main/a1", HeadSHA: mHead, HeadRepo: "org/repo", BaseRef: "main", BaseRepo: "org/repo"}
	return f
}

func TestAGreenPullRequestOfOursIsAYes(t *testing.T) {
	if w := GuardMerge(greenFacts()); w != "" {
		t.Fatalf("a green, own, clean pull request is refused: %s", w)
	}
}

func TestEveryRuleHasItsWord(t *testing.T) {
	no := false
	cases := []struct {
		name string
		mut  func(*MergeFacts)
		want string
	}{
		// rule 1: only a pull request the Bridge opened (the record, never the name)
		{"the record has no such number", func(f *MergeFacts) { f.Recorded.PR = 9 }, WordMergeNotOurs},
		{"the record has no pull request", func(f *MergeFacts) { f.Recorded.PR = 0; f.Pull.Number = 0 }, WordMergeNotOurs},
		{"another branch", func(f *MergeFacts) { f.Pull.HeadRef = "cirak/main/a2" }, WordMergeNotOurs},
		{"a fork's head", func(f *MergeFacts) { f.Pull.HeadRepo = "someone/repo" }, WordMergeNotOurs},
		{"no head repository (a deleted fork)", func(f *MergeFacts) { f.Pull.HeadRepo = "" }, WordMergeNotOurs},
		{"another base repository", func(f *MergeFacts) { f.Pull.BaseRepo = "org/other" }, WordMergeNotOurs},
		{"a branch the record does not name", func(f *MergeFacts) { f.Recorded.Branch = "" }, WordMergeNotOurs},
		{"merged already", func(f *MergeFacts) { f.Pull.Merged = true; f.Pull.State = "closed" }, WordMergeAlreadyMerged},
		{"closed, not merged", func(f *MergeFacts) { f.Pull.State = "closed" }, WordMergeClosed},
		// rule 2: the exact head, and only what the Bridge pushed
		{"chat names another head", func(f *MergeFacts) { f.ExpectedHead = mOther }, WordMergeHeadMismatch},
		{"chat names no head", func(f *MergeFacts) { f.ExpectedHead = "" }, WordMergeHeadMismatch},
		{"chat names a short head", func(f *MergeFacts) { f.ExpectedHead = mHead[:12] }, WordMergeHeadMismatch},
		{"chat names the head in capitals", func(f *MergeFacts) { f.ExpectedHead = strings.ToUpper(mHead) }, WordMergeHeadMismatch},
		{"a commit of somebody else on the branch", func(f *MergeFacts) { f.Recorded.Commit = mOther }, WordMergeHeadNotPushed},
		{"a tip that was written before a push and never recorded", func(f *MergeFacts) { f.Recorded.Commit = mOther; f.Recorded.Pending = mHead }, WordMergeHeadNotPushed},
		// rule 6: a draft
		{"a draft", func(f *MergeFacts) { f.Pull.Draft = true }, WordMergeDraft},
		// rule 8: only the default branch
		{"another base", func(f *MergeFacts) { f.Pull.BaseRef = "release" }, WordMergeBaseNotDefault},
		{"no default branch known", func(f *MergeFacts) { f.DefaultBranch = "" }, WordMergeBaseNotDefault},
		// rule 7: the method
		{"squash is not allowed", func(f *MergeFacts) { f.Settings.AllowSquash = false }, WordMergeMethodNotAllowed},
		{"a method nobody knows", func(f *MergeFacts) { f.Method = "fast-forward" }, WordMergeMethodNotAllowed},
		{"a merge commit under a linear history", func(f *MergeFacts) {
			f.Method = "merge"
			f.Rules.Types = append(f.Rules.Types, "required_linear_history")
		}, WordMergeMethodNotAllowed},
		{"the repository's settings are unreadable", func(f *MergeFacts) { f.Settings.Readable = false }, WordMergeUnavailable},
		// rule 5b: a rule the Bridge does not know, a queue
		{"a rule type nobody here knows", func(f *MergeFacts) { f.Rules.Types = append(f.Rules.Types, "commit_message_pattern") }, WordMergeRuleUnknown},
		{"a merge queue", func(f *MergeFacts) { f.Rules.Types = append(f.Rules.Types, "merge_queue") }, WordMergeQueueRequired},
		// rule 3: the checks
		{"a required check failed", func(f *MergeFacts) { f.Checks.Runs[0].Conclusion = "failure" }, WordMergeChecksFailed},
		{"another check failed", func(f *MergeFacts) { f.Checks.Runs[1].Conclusion = "cancelled" }, WordMergeChecksFailed},
		{"a check timed out", func(f *MergeFacts) { f.Checks.Runs[1].Conclusion = "timed_out" }, WordMergeChecksFailed},
		{"a required check is only neutral", func(f *MergeFacts) { f.Checks.Runs[0].Conclusion = "neutral" }, WordMergeChecksFailed},
		{"a required check is skipped", func(f *MergeFacts) { f.Checks.Runs[0].Conclusion = "skipped" }, WordMergeChecksFailed},
		{"a conclusion nobody knows", func(f *MergeFacts) { f.Checks.Runs[1].Conclusion = "mystery" }, WordMergeChecksFailed},
		{"a required check is running", func(f *MergeFacts) { f.Checks.Runs[0] = RunFact{Name: "Go checks", Status: "in_progress"} }, WordMergeChecksPending},
		{"another check is queued", func(f *MergeFacts) { f.Checks.Runs[1] = RunFact{Name: "GoReleaser snapshot", Status: "queued"} }, WordMergeChecksPending},
		{"the required check was renamed and never reports", func(f *MergeFacts) { f.Checks.Runs[0].Name = "Go checks (1.25)" }, WordMergeChecksPending},
		{"a status failed", func(f *MergeFacts) { f.Statuses = []StatusFact{{Context: "ci/legacy", State: "failure"}} }, WordMergeChecksFailed},
		{"a status is pending", func(f *MergeFacts) { f.Statuses = []StatusFact{{Context: "ci/legacy", State: "pending"}} }, WordMergeChecksPending},
		{"a required check passed once and failed again under the same name", func(f *MergeFacts) {
			f.Checks.Runs = append(f.Checks.Runs, RunFact{Name: "Go checks", Status: "completed", Conclusion: "failure"})
		}, WordMergeChecksFailed},
		{"the same name as a run and a status, the status failed", func(f *MergeFacts) { f.Statuses = []StatusFact{{Context: "Go checks", State: "error"}} }, WordMergeChecksFailed},
		{"no check at all", func(f *MergeFacts) { f.Checks.Runs = nil; f.Rules.Required = nil }, WordMergeChecksNone},
		{"the runs cannot be read", func(f *MergeFacts) { f.Checks.Readable = false }, WordMergeChecksUnreadable},
		{"a second page of check runs is not read", func(f *MergeFacts) { f.Checks.Complete = false }, WordMergeChecksUnreadable},
		{"the statuses cannot be read", func(f *MergeFacts) { f.StatusReadable = false }, WordMergeChecksUnreadable},
		{"the rules cannot be read", func(f *MergeFacts) { f.Rules.Readable = false }, WordMergeChecksUnreadable},
		{"a further page of rules is not read", func(f *MergeFacts) { f.Rules.Complete = false }, WordMergeChecksUnreadable},
		// rule 4: never .github/ or CODEOWNERS, never a list that is cut
		{"a workflow", func(f *MergeFacts) { f.Files.Names = append(f.Files.Names, ".github/workflows/ci.yml") }, WordMergeProtectedPath},
		{"a file renamed out of .github", func(f *MergeFacts) { f.Files.Names = append(f.Files.Names, "tools/ci.yml", ".github/workflows/ci.yml") }, WordMergeProtectedPath},
		{"the same in capitals", func(f *MergeFacts) { f.Files.Names = append(f.Files.Names, ".GitHub/Workflows/ci.yml") }, WordMergeProtectedPath},
		{"CODEOWNERS", func(f *MergeFacts) { f.Files.Names = append(f.Files.Names, "CODEOWNERS") }, WordMergeProtectedPath},
		{"docs/CODEOWNERS", func(f *MergeFacts) { f.Files.Names = append(f.Files.Names, "docs/CODEOWNERS") }, WordMergeProtectedPath},
		{"a list that is not complete", func(f *MergeFacts) { f.Files.Complete = false }, WordMergeFilesUnreadable},
		{"a list shorter than changed_files", func(f *MergeFacts) { f.Pull.ChangedFiles = 3 }, WordMergeFilesUnreadable},
		// rule 5a: GitHub's own verdict
		{"mergeable is false", func(f *MergeFacts) { f.Pull.Mergeable = &no }, WordMergeBlocked},
		{"mergeable is still being computed", func(f *MergeFacts) { f.Pull.Mergeable = nil }, WordMergeBlocked},
		{"blocked", func(f *MergeFacts) { f.Pull.MergeableState = "blocked" }, WordMergeBlocked},
		{"behind", func(f *MergeFacts) { f.Pull.MergeableState = "behind" }, WordMergeBlocked},
		{"dirty", func(f *MergeFacts) { f.Pull.MergeableState = "dirty" }, WordMergeBlocked},
		{"unstable", func(f *MergeFacts) { f.Pull.MergeableState = "unstable" }, WordMergeBlocked},
		{"has_hooks", func(f *MergeFacts) { f.Pull.MergeableState = "has_hooks" }, WordMergeBlocked},
		{"unknown", func(f *MergeFacts) { f.Pull.MergeableState = "unknown" }, WordMergeBlocked},
		{"empty", func(f *MergeFacts) { f.Pull.MergeableState = "" }, WordMergeBlocked},
	}
	for _, c := range cases {
		f := greenFacts()
		c.mut(&f)
		if got := GuardMerge(f); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestWhatIsAllowedThatLooksLikeWhatIsNot(t *testing.T) {
	for name, mut := range map[string]func(*MergeFacts){
		"a non-required check that is neutral":     func(f *MergeFacts) { f.Checks.Runs[1].Conclusion = "neutral" },
		"a non-required check that is skipped":     func(f *MergeFacts) { f.Checks.Runs[1].Conclusion = "skipped" },
		"a combined status with no context":        func(f *MergeFacts) { f.Statuses = nil },
		"a status that passed":                     func(f *MergeFacts) { f.Statuses = []StatusFact{{Context: "ci/legacy", State: "success"}} },
		"the repository has no checks and says so": func(f *MergeFacts) { f.Checks.Runs = nil; f.Rules.Required = nil; f.NoChecksOK = true },
		"a file named like .github but not under it": func(f *MergeFacts) {
			f.Files.Names = append(f.Files.Names, "docs/github-actions.md", "src/.githubish/x.go", "codeowners-notes.md")
		},
		"a branch of the same name in the same repository, capitals in the repository's name": func(f *MergeFacts) { f.Pull.HeadRepo, f.Pull.BaseRepo = "ORG/Repo", "Org/REPO" },
		"a merge method that the repository allows":                                           func(f *MergeFacts) { f.Method = "rebase" },
		"no method named is a squash":                                                         func(f *MergeFacts) { f.Method = "" },
		"required check passed by a status": func(f *MergeFacts) {
			f.Checks.Runs[0].Name = "x"
			f.Statuses = []StatusFact{{Context: "Go checks", State: "success"}}
		},
	} {
		f := greenFacts()
		mut(&f)
		if got := GuardMerge(f); got != "" {
			t.Errorf("%s: refused with %q", name, got)
		}
	}
}

func TestTheFirstFailingRuleGivesTheWord(t *testing.T) {
	f := greenFacts()
	f.Recorded.PR = 9                                  // rule 1
	f.ExpectedHead = mOther                            // rule 2
	f.Pull.Draft = true                                // rule 6
	f.Checks.Runs[0].Conclusion = "failure"            // rule 3
	f.Files.Names = append(f.Files.Names, ".github/x") // rule 4
	if got := GuardMerge(f); got != WordMergeNotOurs {
		t.Errorf("everything wrong: %q, want the first rule's word", got)
	}
}

func TestEveryMergeWordHasOneFixedSentenceAndNoneCarriesGitHubsText(t *testing.T) {
	if len(mergeWords) < 20 {
		t.Fatalf("%d words", len(mergeWords))
	}
	seen := map[string]bool{}
	for _, w := range mergeWords {
		if seen[w] {
			t.Errorf("the word %s is listed twice", w)
		}
		seen[w] = true
		if !strings.HasPrefix(w, "merge_") {
			t.Errorf("%s is not a merge word", w)
		}
		s := mergeSentences[w]
		if s == "" || strings.ContainsAny(s, "<>{}") || strings.Contains(strings.ToLower(s), "try again") {
			t.Errorf("%s: sentence %q", w, s)
		}
	}
	if len(mergeSentences) != len(mergeWords) {
		t.Errorf("%d sentences for %d words", len(mergeSentences), len(mergeWords))
	}
}
