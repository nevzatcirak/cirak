package toolinstall

import (
	"os"
	"path/filepath"
	"strings"
)

// defaultPath is the PATH a child gets when the environment names none (Debian's).
const defaultPath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// ToolEnv is the environment of a run in a workspace once the first-open step has installed toolchains (ADR-038 A11 slice 2 (c)): the bin directory of every toolchain the repository asks
// for that the image does not have and that an earlier start installed (`<tools>/<tool>/<version>/bin`, found by its marker, exactly as Prepare finds it) goes first on PATH, in Detect's fixed order of tools, and JAVA_HOME names the kept Java. It reads the same version files as Detect and nothing else, runs nothing and makes no request. A bin that is not a real directory
// (a link, a file) is not used. Nothing kept: env is returned as it is. The caller's slice is never changed.
func ToolEnv(repo string, o Options, env []string) []string {
	if o.ToolsDir == "" {
		return env
	}
	wants, _ := Detect(repo)
	var bins []string
	javaHome := ""
	seen := map[string]bool{}
	for _, w := range wants {
		if _, ok := presentInImage(w, o); ok {
			continue
		}
		it, ok := kept(w, o.ToolsDir)
		if !ok {
			continue
		}
		bin := filepath.Join(it.Dir, "bin")
		if fi, err := os.Lstat(bin); err != nil || !fi.IsDir() {
			continue
		}
		if !seen[bin] {
			seen[bin] = true
			bins = append(bins, bin)
		}
		if w.Tool == "java" {
			javaHome = it.Dir
		}
	}
	if len(bins) == 0 {
		return env
	}
	out := make([]string, 0, len(env)+2)
	path := ""
	for _, kv := range env {
		switch {
		case strings.HasPrefix(kv, "PATH="):
			if path == "" {
				path = strings.TrimPrefix(kv, "PATH=")
			}
		case strings.HasPrefix(kv, "JAVA_HOME=") && javaHome != "":
		default:
			out = append(out, kv)
		}
	}
	if path == "" {
		path = defaultPath
	}
	out = append(out, "PATH="+strings.Join(bins, ":")+":"+path)
	if javaHome != "" {
		out = append(out, "JAVA_HOME="+javaHome)
	}
	return out
}
