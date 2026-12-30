package main

import (
	"log"
	"os/exec"

	"github.com/nevzatcirak/cirak/internal/projects"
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
	if sw := newPublishSwitches(env, pw.cfg); sw != nil {
		rm.Forget = func(name string) {
			if err := sw.ForgetProject(name); err != nil {
				log.Printf("project remove: the publishing records of %s could not all be removed", name)
			}
		}
	}
	return rm
}
