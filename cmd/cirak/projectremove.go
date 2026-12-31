package main

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/lifecycle"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/publish"
	"github.com/nevzatcirak/cirak/internal/workspace/projectarchive"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

// projectRemover is the removal of a project for the projects socket (PROJECT-REMOVE, D219 (8)): nil in a process that cannot write the registry. A project that still has a workspace is refused
// by name (an agent lives in a workspace); the publishing records of the project go once its entry is gone.
func projectRemover(env func(string) string, pw *projectsWiring, rt *workspaceRuntime) projects.ProjectRemover {
	if pw == nil || pw.reg == nil || !pw.reg.Writable() {
		return nil
	}
	git, _ := exec.LookPath("git") // an absent git leaves every clone in place: it cannot be read
	rm := projects.NewRemover(pw.cfg, pw.reg, &projects.ExecRunner{Path: git})
	if rt != nil && rt.Registry() != nil {
		rm.InUse = workspacesOfProject(rt.Registry().List)
	}
	if rt != nil && rt.artifactDir != "" { // D230: the clone is archived where the workspaces' exports are, with the same bound
		max := lifecycle.DefaultArtifactMaxBytes
		if lc, _, err := lifecycleConfig(env, os.Geteuid()); err == nil && lc != nil && lc.ArtifactMaxBytes > 0 {
			max = lc.ArtifactMaxBytes
		}
		rm.Archive = projectArchiver(rt.artifactDir, max, time.Now)
	}
	rm.ForgetKey = forgetOwnKeyOf(pw.cfg) // PROJECT-KEY (D211): a key of its own does not outlive the project
	if sw := newPublishSwitches(env, pw.cfg); sw != nil {
		rm.Forget = func(name string) {
			if err := sw.ForgetProject(name); err != nil {
				log.Printf("project remove: the publishing records of %s could not all be removed", name)
			}
		}
	}
	return rm
}

// projectArchiver writes the archive of a project's clone into `<artifact_dir>/projects/<name>/<stamp>/` (projectarchive.Export: the layout and the hygiene of a workspace's export, every file read
// back) and then has git restore its bundle into a scratch repository; an archive whose bundle does not restore is removed again (it is this function's own directory) and the archive fails.
func projectArchiver(dir string, max int64, now func() time.Time) projects.Archiver {
	return func(ctx context.Context, name string, produce func(emit projects.ArchiveEmit) (int, error), verify func(context.Context, string) error) (string, error) {
		res, err := projectarchive.Export(ctx, dir, name, func(emit func(wslife.Item) error) (int, error) {
			return produce(func(n string, r io.Reader) error { return emit(wslife.Item{Name: n, Data: r}) })
		}, max, now())
		if err != nil {
			if errors.Is(err, wslife.ErrOverBound) {
				return "", projects.ErrArchiveOverBound
			}
			return "", err
		}
		bundle := filepath.Join(res.Dir, "repo.bundle")
		if fi, serr := os.Lstat(bundle); serr == nil && fi.Mode().IsRegular() {
			if verr := verify(ctx, bundle); verr != nil {
				if strings.HasPrefix(res.Dir, filepath.Join(dir, "projects")+string(filepath.Separator)) {
					_ = os.RemoveAll(res.Dir)
				}
				return "", verr
			}
		}
		return res.Stamp, nil
	}
}

// forgetOwnKeyOf removes one project's own publishing key, its record and its choice from the registry directory and says whether there was a key (PROJECT-KEY, D211). It needs no publishing
// switch to be on: a key that an earlier project of the name left stays bound to its repository, but is never left behind unsaid. A failure is logged and answers "there was one" only when the
// key's file was there.
func forgetOwnKeyOf(pcfg *projects.Config) func(string) bool {
	if pcfg == nil || pcfg.RegistryDir == "" {
		return nil
	}
	sw := publish.NewSwitches(pcfg.RegistryDir, "", false)
	return func(name string) bool {
		had, err := sw.ForgetProjectKey(name)
		if err != nil {
			log.Printf("project key: the own key of %s could not all be removed", name)
		}
		if had {
			log.Printf("project key: the own key of %s was removed with the project", name)
		}
		return had
	}
}
