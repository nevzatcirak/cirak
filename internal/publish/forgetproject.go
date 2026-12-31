package publish

import (
	"errors"
	"io/fs"
	"os"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// ForgetProject (PROJECT-REMOVE, D219 (8)) drops what the Bridge keeps of one project in publishing, after the project is off the list: its own switch and merge setting in
// publish_switches.json and, in <registry_dir>/<project>/, the three files of its record (published.json, merge_requests.json, merge_asks.json), then that folder when nothing else is in it.
// Nothing else, ever: not the key, not the operator's switch, not another project, not a file the Bridge does not know. What was published stays at GitHub.
func (s *Switches) ForgetProject(name string) error {
	if projects.ValidName(name) != nil {
		return &Refusal{ReasonUnknownPrj}
	}
	mu := lockFor(s.dir, name)
	mu.Lock()
	defer mu.Unlock()
	s.mu.Lock()
	state, err := s.load()
	if err == nil {
		if _, ok := state.Projects[name]; ok {
			delete(state.Projects, name)
			err = s.save(state)
		}
	}
	s.mu.Unlock()
	var first error
	if err != nil {
		first = &Refusal{ReasonStore}
	}
	root, rerr := os.OpenRoot(s.dir)
	if rerr != nil {
		return errors.Join(first, rerr)
	}
	defer root.Close()
	fi, lerr := root.Lstat(name)
	if lerr != nil || !fi.IsDir() { // a link or a file of that name is not the project's folder: never followed
		if lerr != nil && !errors.Is(lerr, fs.ErrNotExist) {
			first = errors.Join(first, lerr)
		}
		return first
	}
	dir, derr := root.OpenRoot(name)
	if derr != nil {
		return errors.Join(first, derr)
	}
	for _, f := range []string{recordFile, ledgerFile, asksFile} {
		if err := dir.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
			first = errors.Join(first, err)
		}
	}
	dir.Close()
	_ = root.Remove(name) // only an empty folder goes (rmdir)
	return first
}
