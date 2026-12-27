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
	if DiskBound(fs, stateDir) == "quota" {
		return nil
	}
	need := uint64(diskGiB) * 2 * gib
	if need < 10*gib {
		need = 10 * gib
	}
	free, err := fs.FreeBytes(stateDir)
	if err != nil {
		return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonQuota}
	}
	if free < need { // LIVE-1 (task #2120): the sentence says how much is free and how much is needed, in whole GiB (free rounded down)
		return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonQuota,
			Detail: &reasontext.Detail{Quota: reasontext.QuotaFree, FreeGiB: int64(free / gib), NeedGiB: int64(need / gib)}}
	}
	return nil
}
