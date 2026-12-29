package docker

import (
	"strings"

	"github.com/nevzatcirak/cirak/internal/reasontext"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

const gib = uint64(1) << 30

// DiskBound says which bound ADR-038 7.6 gives the workspaces: "quota" when the file system holding state_dir is xfs mounted with project quotas (the maintainer's setup:
// one project per workspace directory), else "watermark" (the Bridge-side fallback of U1). The watermark is soft, and says so.
func DiskBound(fs FS, stateDir string) string {
	t, opts, err := fs.Backing(stateDir)
	if err != nil || t != "xfs" {
		return "watermark"
	}
	for _, o := range opts {
		if o == "prjquota" || o == "pquota" || strings.HasPrefix(o, "prjquota=") {
			return "quota"
		}
	}
	return "watermark"
}

// CheckSpace is the watermark: Create and Start refuse when the file system holding state_dir has less than max(10 GiB, 2 x disk_gib) free. Under a project quota it is not
// applied (the quota is the bound). A file system that cannot be read is a refusal (fail closed).
func CheckSpace(fs FS, stateDir string, diskGiB int) error {
	need := uint64(diskGiB) * 2 * gib
	if need < 10*gib {
		need = 10 * gib
	}
	return checkFree(fs, stateDir, need, false)
}

// DefaultStartMinFreeGiB is the free space a Start of an existing workspace needs when workspace.start_min_free_gib is not set (START-SPACE, task #2505): starting what already exists
// writes little (a container, its logs, the tools a first open installs), so it needs far less than a Create, which copies a repository and may fill the workspace's whole disk.
const DefaultStartMinFreeGiB = 2

// CheckSpaceStart is the watermark of a Start of an existing workspace: minGiB of free space (DefaultStartMinFreeGiB when it is zero), never the Create's 10 GiB or twice the disk.
// Under a project quota the quota is the bound, as for a Create. The refusal says it is a start's bound, with the numbers.
func CheckSpaceStart(fs FS, stateDir string, diskGiB, minGiB int) error {
	if minGiB <= 0 {
		minGiB = DefaultStartMinFreeGiB
	}
	return checkFree(fs, stateDir, uint64(minGiB)*gib, true)
}

// checkFree is the watermark itself: need bytes free on the file system that holds state_dir, or a refusal workspace_quota with the numbers (forStart says which bound it was).
func checkFree(fs FS, stateDir string, need uint64, forStart bool) error {
	if DiskBound(fs, stateDir) == "quota" {
		return nil
	}
	free, err := fs.FreeBytes(stateDir)
	if err != nil {
		return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonQuota}
	}
	if free < need { // LIVE-1 (task #2120): the sentence says how much is free and how much is needed, in whole GiB (free rounded down)
		return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonQuota,
			Detail: &reasontext.Detail{Quota: reasontext.QuotaFree, FreeGiB: int64(free / gib), NeedGiB: int64(need / gib), ForStart: forStart}}
	}
	return nil
}
