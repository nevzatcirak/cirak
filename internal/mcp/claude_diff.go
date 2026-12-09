package mcp

// DASH-CLAUDE-DETAIL (#999): the working-tree diff of an admitted Claude Code session. The Bridge runs a read-only, bounded
// `git diff --numstat` in the session's directory: no shell, no hook, no external diff driver, no network, a fixed
// environment and an output cap. The summary (the per-file additions/deletions) is the contract; a per-file patch would need
// a second, larger read and is a follow-up.

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// maxClaudeDiffBytes bounds the numstat output of one Claude working-tree diff.
const maxClaudeDiffBytes = 1 << 20 // 1 MiB

// claudeWorkingDiff returns the working-tree diff of an admitted Claude session's directory, or ErrUnavailable on any
// failure (missing git, a directory that is not its own git repository, an oversized answer): never a partial list.
func claudeWorkingDiff(ctx context.Context, root string) (dashboard.DiffResult, error) {
	if root == "" {
		return dashboard.DiffResult{}, dashboard.ErrUnavailable
	}
	// The directory must be its own git repository: without this check git would walk up to a parent .git (the worker
	// workspace) and diff the wrong tree.
	if _, err := os.Lstat(filepath.Join(root, ".git")); err != nil {
		return dashboard.DiffResult{}, dashboard.ErrUnavailable
	}
	out, err := runGit(ctx, root, "diff", "--no-ext-diff", "--no-color", "--no-renames", "--numstat", "-z")
	if err != nil {
		return dashboard.DiffResult{}, dashboard.ErrUnavailable
	}
	files, err := parseNumstat(out)
	if err != nil {
		return dashboard.DiffResult{}, dashboard.ErrUnavailable
	}
	return dashboard.DiffResult{Files: files}, nil
}

// runGit runs one git read in root under a fixed environment and a bounded output. The process inherits nothing but the
// fixed PATH; there is no shell, so a path or a flag with a metacharacter cannot be interpreted.
func runGit(ctx context.Context, root string, args ...string) ([]byte, error) {
	full := append([]string{"-C", root}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=/nonexistent", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0"}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	defer func() { _ = cmd.Process.Kill() }()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(io.LimitReader(stdout, maxClaudeDiffBytes+1)); err != nil {
		_ = cmd.Wait()
		return nil, err
	}
	if buf.Len() > maxClaudeDiffBytes {
		_ = cmd.Wait()
		return nil, dashboard.ErrUnavailable
	}
	if err := cmd.Wait(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// parseNumstat parses `git diff --numstat -z`: NUL-separated records of "additions\tdeletions\tpath". A binary file reports
// "-" for both counts and is skipped, never guessed; a malformed record fails the whole read (fail closed).
func parseNumstat(b []byte) ([]dashboard.DiffFile, error) {
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, nil
	}
	var files []dashboard.DiffFile
	for _, rec := range bytes.Split(b, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		parts := bytes.SplitN(rec, []byte{'\t'}, 3)
		if len(parts) != 3 {
			return nil, dashboard.ErrUnavailable
		}
		add, aok := parseCount(parts[0])
		del, dok := parseCount(parts[1])
		if !aok || !dok {
			continue
		}
		// `git diff` (unstaged) shows tracked changes only, so a file is deleted or modified, never added: an untracked
		// file is not in the diff, and a staged add is not in the unstaged diff.
		status := "modified"
		if add == 0 && del > 0 {
			status = "deleted"
		}
		files = append(files, dashboard.DiffFile{Path: string(parts[2]), HasPath: true, Status: status, Additions: add, Deletions: del})
	}
	return files, nil
}

func parseCount(b []byte) (float64, bool) {
	n, err := strconv.Atoi(string(b))
	if err != nil || n < 0 {
		return 0, false
	}
	return float64(n), true
}
