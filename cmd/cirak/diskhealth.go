package main

import (
	"fmt"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// START-SPACE (task #2505, ADR-038 7.6): the Health page's row "Disk for workspaces". A Start of an existing workspace needs a little free space (2 GiB unless workspace.start_min_free_gib), a
// Create needs 10 GiB (or twice the workspace's disk): a person learns before pressing Start that the disk holding the workspaces is too full, instead of after a refusal.
const diskNoticeLabel = "Disk for workspaces"

// diskNoticeFunc is the row for the real file system and the real environment: only with the docker provider, nothing under an xfs project quota (the quota is the bound), cached for 30 s.
func diskNoticeFunc(env func(string) string, now func() time.Time) func() []dashboard.DataNotice {
	fs := docker.OSFS()
	return diskNoticeFuncWith(env, now, func(p string) (uint64, error) { return fs.FreeBytes(p) }, func(p string) bool { return docker.DiskBound(fs, p) == "quota" })
}

func diskNoticeFuncWith(env func(string) string, now func() time.Time, free func(string) (uint64, error), quota func(string) bool) func() []dashboard.DataNotice {
	var mu sync.Mutex
	var at time.Time
	var cached []dashboard.DataNotice
	return func() []dashboard.DataNotice {
		mu.Lock()
		defer mu.Unlock()
		if !at.IsZero() && now().Sub(at) < 30*time.Second {
			return cached
		}
		cached, at = diskNotice(env, free, quota), now()
		return cached
	}
}

func diskNotice(env func(string) string, free func(string) (uint64, error), quota func(string) bool) []dashboard.DataNotice {
	s, err := workspace.SettingsFromEnv(env)
	if err != nil || s.Provider != "docker" || s.StateDir == "" || quota(s.StateDir) {
		return nil
	}
	b, err := free(s.StateDir)
	if err != nil {
		return []dashboard.DataNotice{{Label: diskNoticeLabel, Level: "unverified", Text: "the free space of the disk that holds the workspaces could not be read"}}
	}
	gb := int64(b >> 30)
	start := int64(s.StartMinFreeGiB)
	if start <= 0 {
		start = docker.DefaultStartMinFreeGiB
	}
	const create = 10
	switch {
	case gb < start:
		return []dashboard.DataNotice{{Label: diskNoticeLabel, Level: "refuse", Text: fmt.Sprintf("%d GiB free: no workspace can start (a start needs %d GiB) and no workspace can be made (a new one needs %d GiB or more). Free space on that disk, or delete a workspace you no longer need", gb, start, create)}}
	case gb < create:
		return []dashboard.DataNotice{{Label: diskNoticeLabel, Level: "warn", Text: fmt.Sprintf("%d GiB free: a stopped workspace can start (it needs %d GiB), but a new workspace cannot be made (it needs %d GiB or more). Free space on that disk to make one", gb, start, create)}}
	}
	return []dashboard.DataNotice{{Label: diskNoticeLabel, Level: "ok", Text: fmt.Sprintf("%d GiB free", gb)}}
}

// withDiskNotice is the notices of f followed by those of disk; either may be nil.
func withDiskNotice(f, disk func() []dashboard.DataNotice) func() []dashboard.DataNotice {
	if disk == nil {
		return f
	}
	return func() []dashboard.DataNotice {
		var out []dashboard.DataNotice
		if f != nil {
			out = append(out, f()...)
		}
		return append(out, disk()...)
	}
}
