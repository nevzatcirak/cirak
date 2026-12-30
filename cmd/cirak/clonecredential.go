package main

import (
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/projects"
)

var cloneOrgShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}$`)

// runCloneCredential is `cirak clone-credential --dir <registry dir> --orgs <a,b> get` (CLONE-KEY, D210): git's credential helper protocol over stdin and stdout. It never fails git: a request it does
// not answer gets nothing, and git goes on as with no helper. It prints nothing but the answer, to nobody but git.
func runCloneCredential(args []string, in io.Reader, out io.Writer, now time.Time) int {
	var dir, orgs, verb string
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--dir" && i+1 < len(args):
			dir = args[i+1]
			i++
		case args[i] == "--orgs" && i+1 < len(args):
			orgs = args[i+1]
			i++
		case i == len(args)-1:
			verb = args[i]
		default:
			return 0
		}
	}
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || orgs == "" {
		return 0
	}
	var allowed []string
	for _, o := range strings.Split(orgs, ",") {
		if !cloneOrgShape.MatchString(o) {
			return 0
		}
		allowed = append(allowed, o)
	}
	projects.ServeCloneCredential(verb, in, out, dir, allowed, now)
	return 0
}
