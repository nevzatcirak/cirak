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
	res := toolinstall.Prepare(context.Background(), argv[1], to)
	if o.Stdout != nil {
		_, _ = o.Stdout.Write(append(res.JSON(), '\n'))
	}
	return 0
}
