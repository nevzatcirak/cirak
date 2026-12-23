package docker

import (
	"errors"
	"strconv"
	"strings"
)

// ConnectBody is the create body of the login helper (ADR-038 A4 3.2, CN2), and nothing else. Its host config has no field for a mount, a bind, a port, a device, an added capability, a
// privileged flag or a namespace: a body cannot carry them. The container's own process is an idle one and its log driver is `none`, so the daemon keeps no log of what the exec prints.
type ConnectBody struct {
	Image      string            `json:"Image"`
	User       string            `json:"User"`
	Labels     map[string]string `json:"Labels"`
	Cmd        []string          `json:"Cmd"`
	HostConfig connectHostConfig `json:"HostConfig"`
}

type connectHostConfig struct {
	NetworkMode    string            `json:"NetworkMode"`
	CapDrop        []string          `json:"CapDrop"`
	SecurityOpt    []string          `json:"SecurityOpt"`
	ReadonlyRootfs bool              `json:"ReadonlyRootfs"`
	Tmpfs          map[string]string `json:"Tmpfs"`
	PidsLimit      int               `json:"PidsLimit"`
	Memory         int64             `json:"Memory"`
	NanoCpus       int64             `json:"NanoCpus"`
	RestartPolicy  restartPolicy     `json:"RestartPolicy"`
	AutoRemove     bool              `json:"AutoRemove"`
	LogConfig      connectLogConfig  `json:"LogConfig"`
}

type connectLogConfig struct {
	Type string `json:"Type"`
}

// The helper's fixed paths and limits.
const (
	connectHome      = "/home/cn"
	connectConfigDir = "/home/cn/cfg"
	connectPidsLimit = 64
	connectMemory    = 256 << 20
)

// connectEnv is the whole environment of the helper's exec (A4 3.2): nothing else, and no credential. The browser is a no-op (that the CLI honours BROWSER is UNVERIFIED).
var connectEnv = []string{"HOME=" + connectHome, "CLAUDE_CONFIG_DIR=" + connectConfigDir, "PATH=/usr/local/bin:/usr/bin:/bin", "TERM=dumb", "NO_COLOR=1",
	"DISABLE_AUTOUPDATER=1", "DISABLE_UPDATES=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "BROWSER=/bin/true"}

// connectCmd is the exec's fixed argv: the terminal's echo off and no more than 200 columns before the CLI starts (the exec API's own console size needs a newer API than the pinned
// one), then the CLI replaces the shell.
var connectCmd = []string{"sh", "-c", "stty -echo cols 200 2>/dev/null; exec claude setup-token"}

var errConnectConfig = errors.New("connect_config")

// BuildConnectBody makes the helper's create body. user is the image's own numeric `uid[:gid]` (never root); network is the workspace egress network the helper joins; idle is the
// container's own no-op process (default `sleep infinity`).
func BuildConnectBody(image, user, bridgeID, network string, idle []string) (ConnectBody, error) {
	uid, gid, _ := strings.Cut(user, ":")
	if gid == "" {
		gid = uid
	}
	if n, err := strconv.Atoi(uid); err != nil || n <= 0 {
		return ConnectBody{}, errConnectConfig
	}
	if n, err := strconv.Atoi(gid); err != nil || n < 0 {
		return ConnectBody{}, errConnectConfig
	}
	if image == "" || network == "" || bridgeID == "" {
		return ConnectBody{}, errConnectConfig
	}
	if len(idle) == 0 {
		idle = []string{"sleep", "infinity"}
	}
	own := ",mode=0700,uid=" + uid + ",gid=" + gid
	return ConnectBody{
		Image: image, User: user, Cmd: idle,
		Labels: map[string]string{"cirak.connect": "1", "cirak.bridge": bridgeID},
		HostConfig: connectHostConfig{
			NetworkMode: network, CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges"}, ReadonlyRootfs: true,
			Tmpfs:     map[string]string{connectHome: "size=16m" + own, connectConfigDir: "size=8m" + own},
			PidsLimit: connectPidsLimit, Memory: connectMemory, NanoCpus: 1_000_000_000, RestartPolicy: restartPolicy{Name: "no"},
			AutoRemove: true, LogConfig: connectLogConfig{Type: "none"},
		},
	}, nil
}
