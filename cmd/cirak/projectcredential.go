package main

import (
	"io"
	"path/filepath"
	"regexp"
	"time"

	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/publish"
)

var projectRepoShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)

// runProjectCredential is `cirak project-credential --dir <registry dir> --project <name> --repo <org/repo> get` (PROJECT-KEY, D211): git's credential helper protocol over stdin and stdout for ONE
// project's own publishing key. It answers only for https://github.com/<org>/<repo> of its arguments and only while the key is usable; it never fails git (a request it does not answer gets nothing)
// and prints nothing but the answer, to nobody but git or the Bridge's own call.
func runProjectCredential(args []string, in io.Reader, out io.Writer, now time.Time) int {
	var dir, project, repo, verb string
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--dir" && i+1 < len(args):
			dir = args[i+1]
			i++
		case args[i] == "--project" && i+1 < len(args):
			project = args[i+1]
			i++
		case args[i] == "--repo" && i+1 < len(args):
			repo = args[i+1]
			i++
		case i == len(args)-1:
			verb = args[i]
		default:
			return 0
		}
	}
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || projects.ValidName(project) != nil || !projectRepoShape.MatchString(repo) {
		return 0
	}
	publish.ServeProjectCredential(verb, in, out, dir, project, repo, now)
	return 0
}
