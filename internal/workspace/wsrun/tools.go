package wsrun

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/nevzatcirak/cirak/internal/workspace/toolinstall"
)

// ImageToolsDir is where the polyglot image carries its toolchains (deploy/cirak-worker/Containerfile.polyglot); ToolsDirEnv is the kept directory the container's environment names
// (HOME-CACHE, ADR-038 A10).
const (
	ImageToolsDir = "/opt/toolchains"
	ToolsDirEnv   = "CIRAK_TOOLS_DIR"
)

// prepareTools is `cirak-ws-run prepare-tools <abs repo dir>` (ADR-038 A11 sections 3 and 4): it reads the version files of the repository, installs what the image lacks into the kept
// directory through the egress proxy, and prints the result as one JSON line. It exits 0 whatever it found, because a workspace opens anyway; only a command line it refuses is 125.
func prepareTools(argv []string, o Options) int {
	if len(argv) != 2 || !filepath.IsAbs(argv[1]) {
		return refuse(o)
	}
	to := toolOptions(o)
	res := toolinstall.Prepare(context.Background(), argv[1], to)
	if o.Stdout != nil {
		_, _ = o.Stdout.Write(append(res.JSON(), '\n'))
	}
	return 0
}

// toolOptions is the installer's world as this process has it: the Options' own (tests), or the image's directory and the kept directory the environment names.
func toolOptions(o Options) toolinstall.Options {
	var to toolinstall.Options
	if o.Tools != nil {
		to = *o.Tools
	} else {
		to = toolinstall.Options{ImageDirs: []string{ImageToolsDir}, ImageRoot: "/"}
		for _, kv := range o.Env {
			if v, ok := strings.CutPrefix(kv, ToolsDirEnv+"="); ok {
				to.ToolsDir = v
			}
		}
	}
	if to.Env == nil {
		to.Env = o.Env
	}
	return to
}

// RepoDir is the repository's directory in the container: the version files are read there for every run, whatever directory the run is in.
const RepoDir = "/work"

// withTools is the environment of a run with the kept toolchains first on PATH (ADR-038 A11 slice 2 (c); ToolEnv). It changes PATH and JAVA_HOME and nothing else, only when the
// repository asked for a toolchain the image lacks and an earlier start installed it.
func withTools(o Options) []string {
	repo := RepoDir
	if o.ToolRepo != "" {
		repo = o.ToolRepo
	}
	return toolinstall.ToolEnv(repo, toolOptions(o), o.Env)
}
