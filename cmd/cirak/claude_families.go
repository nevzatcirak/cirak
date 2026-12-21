package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// versionName is an installed Claude Code version as the native installer names it in its versions directory.
var versionName = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+([.+-][0-9A-Za-z.+-]*)?$`)

// checkClaudeHolderFamilies reports the holder-scan families of harness.claude.command (D93 item 3) and warns when a family directory holds an
// executable file other than the resolved binary and other installed versions: such a process whose working directory is related to a worker session
// is taken for an interactive claude (ADR-035 section 4). Only names and modes are read, never a file's content; subdirectories are not listed.
func checkClaudeHolderFamilies(rep *report, cmd string) {
	fams := claudeHolderFamilies(cmd)
	if len(fams) == 0 {
		return
	}
	real, err := filepath.EvalSymlinks(cmd)
	if err != nil {
		real = filepath.Clean(cmd)
	}
	for _, fam := range fams {
		if st, err := os.Stat(fam); err != nil || !st.IsDir() {
			continue
		}
		ents, err := os.ReadDir(fam)
		if err != nil {
			rep.warn("harness.claude.command: the holder scan family %s cannot be listed: %v", fam, unwrapErr(err))
			continue
		}
		other := 0
		for _, e := range ents {
			p := filepath.Join(fam, e.Name())
			if p == real || versionName.MatchString(e.Name()) {
				continue
			}
			info, err := os.Lstat(p)
			if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
				continue
			}
			other++
		}
		if other > 0 {
			rep.warn("harness.claude.command: the holder scan family %s holds %d other executable file(s); any of them running in or above a worker session's directory is taken for an interactive claude and stops the run (ADR-035 section 4, D93)", fam, other)
		}
	}
	rep.ok("harness.claude.command: holder scan families %s (never a general bin directory, D93)", strings.Join(fams, ", "))
}
