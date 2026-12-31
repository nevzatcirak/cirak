package main

import (
	"time"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// LIMITS-IN-CONSOLE (D228): how long agents work, as the console set it. The runner asks it at the start of each run that works, with the project of the run's workspace, so a change counts
// from the next run and nothing is restarted.

// workOfProject is the registry as workLimitsFor reads it (*projects.Registry).
type workOfProject interface {
	WorkOf(project string) projects.WorkLimits
}

// workLimitsFor is the console's value of how long agents work in a project: the most steps and the longest time; a zero field is "not set" and the configured value stays. nil without a registry.
func workLimitsFor(reg workOfProject) func(project string) (int, time.Duration) {
	if reg == nil {
		return nil
	}
	return func(project string) (int, time.Duration) {
		w := reg.WorkOf(project)
		return w.Steps, time.Duration(w.Hours) * time.Hour
	}
}
