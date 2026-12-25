package wsrun

import (
	"strconv"
)

// ADR-038 A1 CS2: `cirak-ws-run serve-code <idle-seconds>` starts code-server in the workspace's container, supervises it, and stops it when nothing has been connected to its port
// for the idle time. The Bridge starts it as an exec of its own on the first connection (docker.Provider), reads one line, `ready`, and from then on only the exec's end matters. The
// command line has one input, the idle time; the program, its arguments and its environment are fixed here, never the Bridge's or a caller's.

const (
	// CodeServerBin is where the read-only volume puts code-server in the container (docker.CodeServerPath is the same string; a test pins it).
	CodeServerBin = "/opt/cirak/bin/code-server"
	// CodeServerListenPort is the port code-server listens on, on the container's own loopback.
	CodeServerListenPort = 8080
	// CodeDataDir is the workspace's own writable directory for code-server's settings and extensions: a bind of `<state_dir>/<id>/code`, so they survive a restart of the container.
	CodeDataDir = "/home/ws/.cirak-code"
	// CodeReady is the one line the wrapper prints when code-server answers on its port.
	CodeReady = "ready\n"
	// MinCodeIdle and MaxCodeIdle bound the idle time the command line may name (seconds): 5 minutes to 8 hours, the template's range.
	MinCodeIdle = 5 * 60
	MaxCodeIdle = 480 * 60
)

// CodeServerArgs are the arguments of code-server: on the container's loopback only, no password (the only way in is the Bridge-owned 0600 socket behind the console gate, and there
// is no network address for a password to guard), no telemetry, no update check, no downloads, its settings and extensions in CodeDataDir, the workspace's /work as the folder.
func CodeServerArgs() []string {
	return []string{"--bind-addr", "127.0.0.1:" + strconv.Itoa(CodeServerListenPort), "--auth", "none", "--disable-telemetry", "--disable-update-check", "--disable-file-downloads",
		"--user-data-dir", CodeDataDir + "/data", "--extensions-dir", CodeDataDir + "/extensions", "/work"}
}

// codeEnv is the whole environment of code-server: a closed list, plus the proxy's two variables when the exec carried them. No profile secret, no token, nothing else of the exec's.
func codeEnv(in []string) []string {
	// the root filesystem is read-only: the XDG directories (code-server's own state and config) sit in the same bind as its settings and extensions, so they survive a restart too
	out := []string{"PATH=/usr/bin:/bin", "HOME=/home/ws", "LANG=C.UTF-8", "XDG_CONFIG_HOME=" + CodeDataDir + "/config", "XDG_DATA_HOME=" + CodeDataDir + "/share"}
	for _, kv := range in {
		for _, k := range [...]string{"HTTPS_PROXY=", "https_proxy="} {
			if len(kv) > len(k) && kv[:len(k)] == k {
				out = append(out, kv)
			}
		}
	}
	return out
}

// codeIdleSeconds parses the command line `serve-code <seconds>`: exactly that, the seconds a plain decimal in the closed range.
func codeIdleSeconds(argv []string) (int, bool) {
	if len(argv) != 2 || argv[0] != "serve-code" {
		return 0, false
	}
	n, err := strconv.Atoi(argv[1])
	if err != nil || strconv.Itoa(n) != argv[1] || n < MinCodeIdle || n > MaxCodeIdle {
		return 0, false
	}
	return n, true
}
