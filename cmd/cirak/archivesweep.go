package main

import (
	"fmt"
	"log"
	"time"

	"github.com/nevzatcirak/cirak/internal/archives"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// ARCHIVE-POLICY (task #2723, D214 "Delete by itself"): the Bridge deletes an archived export that is older than the owner's choice (90 days or a year; default never) and, a week before an export
// is due, says so in the Home status through a notice. Both read the one private policy file under workspace.artifact_dir.

const archiveSweepEvery = time.Hour

// startArchiveSweep runs the sweep an hour apart (the first a minute after the start). A read-only process and a Bridge without workspace.artifact_dir run none. It returns the stop.
func startArchiveSweep(env func(string) string, readOnly bool, now func() time.Time) func() {
	dir := env("CIRAK_WORKSPACE_ARTIFACT_DIR")
	if dir == "" || readOnly {
		return func() {}
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTimer(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				if n := archives.Sweep(dir, now()); n > 0 {
					log.Printf("archives: %d archived export(s) deleted by themselves (the owner's choice)", n)
				}
				t.Reset(archiveSweepEvery)
			}
		}
	}()
	return func() { close(stop); <-done }
}

// archiveNotice is the one Home notice of "Delete by itself": the exports that become due within a week. Nil when the choice is never, nothing is due or the files cannot be read.
func archiveNotice(env func(string) string, now func() time.Time) func() []dashboard.DataNotice {
	dir := env("CIRAK_WORKSPACE_ARTIFACT_DIR")
	if dir == "" {
		return nil
	}
	return func() []dashboard.DataNotice {
		days, also, err := archives.ReadPolicyFull(dir)
		if err != nil || days == 0 {
			return nil
		}
		all, _, err := archives.ListArchives(dir)
		if err != nil {
			return nil
		}
		_, soon := archives.Due(archives.Covered(all, also), days, now())
		if len(soon) == 0 {
			return nil
		}
		label, one, many := "Archived agents", "1 archived agent is", "%d archived agents are"
		for _, a := range soon {
			if a.Kind != archives.KindAgent { // the person chose workspaces or projects too: they are told as archives
				label, one, many = "Archives", "1 archive is", "%d archives are"
				break
			}
		}
		what := one
		if len(soon) > 1 {
			what = fmt.Sprintf(many, len(soon))
		}
		return []dashboard.DataNotice{{Label: label, Level: "warn", Text: what + " deleted within a week, as you chose. Download what you want to keep from Archives (/archived)."}}
	}
}
