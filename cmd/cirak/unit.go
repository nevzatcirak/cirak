package main

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Service files of `cirak init --install-service` (ADR-027 section 2 item 5): the systemd unit (a full unit, or a
// drop-in over the packaged one) and the launchd plists. Everything here is pure text; nothing is written,
// installed, started or loaded by this file.

const (
	// defaultUnitBinary is the ExecStart of the unit: bare `cirak` and `cirak serve` are the same command.
	defaultUnitBinary = "/usr/bin/cirak"
	unitName          = "cirak.service"
	dropInName        = "zz-cirak-init.conf"
	// credentialName is the ADR-026 section 4.4 credential name: LoadCredential=token:<file> delivers it, and the
	// config spells it token.credential: "token".
	credentialName = "token"
	agentLabel     = "dev.cirak.agent"
	daemonLabel    = "dev.cirak.daemon"
	// rootDaemonLabel is the LaunchDaemon root's own `cirak start` writes (D40): it never collides with the
	// daemonLabel of `init --install-service`.
	rootDaemonLabel = "com.nevzatcirak.cirak.root"
)

// systemUnitUserPattern is a user name that may be part of a unit name: a letter, digit or underscore first, then
// letters, digits and . _ -, at most 64 characters. Anything else (a space, a slash, a leading dash or dot) is
// refused, never escaped.
var systemUnitUserPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,63}$`)

// systemUnitFor is the name of the per-user SYSTEM unit `cirak start` falls back to when there is no user manager
// (D40): cirak-<user>.service, so two users never share a unit name and the unit of `init --install-service`
// (cirak.service) and of any other deployment is never the same file.
func systemUnitFor(user string) (string, error) {
	if !systemUnitUserPattern.MatchString(user) {
		return "", fmt.Errorf("the user name %q cannot be part of a unit name", user)
	}
	return "cirak-" + user + ".service", nil
}

// systemUnitName is the system unit of the invoking user: uid 0 is always cirak-root.service, whatever the
// account database says; another uid uses its own name (or its number when the name is unusable).
func systemUnitName(uid int, user string) string {
	if uid == 0 {
		return "cirak-root.service"
	}
	if n, err := systemUnitFor(user); err == nil {
		return n
	}
	return fmt.Sprintf("cirak-uid%d.service", uid)
}

var (
	// systemUnitDir, packagedUnitPath and the launchd directories are variables only so tests can use temp
	// directories; production never changes them.
	systemUnitDir    = "/etc/systemd/system"
	packagedUnitPath = "/usr/lib/systemd/system/cirak.service"
	launchDaemonDir  = "/Library/LaunchDaemons"
)

// unitSafe is the set of characters a value may hold to be written into a unit without quoting rules: a path or
// a user name with a space, a quote, a backslash, a % specifier or a $ expansion is refused, never escaped.
var unitSafe = regexp.MustCompile(`^[A-Za-z0-9._/+@:,=-]+$`)

type unitOptions struct {
	User, Group string
	ConfigPath  string // CIRAK_CONFIG
	TokenPath   string // the file LoadCredential= reads
	Binary      string // ExecStart; defaults to /usr/bin/cirak
	// ClaudeAdapter is true when the Claude Code adapter runs: its child runs under `sudo -u hbclaude`, sudo is
	// setuid, and NoNewPrivileges=yes would break every run. ClaudeHome is the adapter's HOME (optional).
	ClaudeAdapter bool
	ClaudeHome    string
}

func (o unitOptions) check() error {
	for name, v := range map[string]string{"user": o.User, "group": o.Group, "config path": o.ConfigPath, "token path": o.TokenPath} {
		if !unitSafe.MatchString(v) {
			return fmt.Errorf("the %s cannot be written into a unit file (letters, digits and . _ / + @ : , = - only)", name)
		}
	}
	if o.Binary != "" && !unitSafe.MatchString(o.Binary) {
		return errors.New("the binary path cannot be written into a unit file")
	}
	if o.ClaudeHome != "" && !unitSafe.MatchString(o.ClaudeHome) {
		return errors.New("the Claude home path cannot be written into a unit file")
	}
	return nil
}

func (o unitOptions) binary() string {
	if o.Binary != "" {
		return o.Binary
	}
	return defaultUnitBinary
}

// privilegeLines is the hardening that depends on the Claude adapter, with the reason written next to it. With
// the adapter off: NoNewPrivileges=yes. With it on: no NoNewPrivileges (a drop-in sets it to no, to override the
// packaged unit), and ProtectHome=off, plus ReadWritePaths= for the adapter's HOME when it is known.
func (o unitOptions) privilegeLines(dropIn bool) []string {
	if !o.ClaudeAdapter {
		if dropIn {
			return nil
		}
		return []string{"NoNewPrivileges=yes"}
	}
	lines := []string{
		"# Claude Code adapter ON: its child runs under sudo -u hbclaude, sudo is setuid and NoNewPrivileges=yes would",
		"# break every run, so it is not set. ProtectHome=off is the chosen form (ReadWritePaths= names the adapter HOME).",
	}
	if dropIn {
		lines = append(lines, "NoNewPrivileges=no")
	}
	lines = append(lines, "ProtectHome=off")
	if o.ClaudeHome != "" {
		lines = append(lines, "ReadWritePaths="+o.ClaudeHome)
	}
	return lines
}

const unitHeader = `# Written by "cirak init" (ADR-027 section 2 item 5). Nothing in it is a secret.
# Proven live on the H5 host (F-H5-3): LoadCredential=, RuntimeDirectory=, StateDirectory=.
# Proposed hardening, NOT yet verified on a live host: ProtectSystem=, PrivateTmp=, RestrictAddressFamilies=,
# NoNewPrivileges=.
`

// renderFullUnit is /etc/systemd/system/cirak.service for a host with no packaged unit.
func renderFullUnit(o unitOptions) (string, error) {
	if err := o.check(); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(unitHeader)
	b.WriteString("\n[Unit]\nDescription=Cirak: the MCP bridge to existing OpenCode sessions\nAfter=network.target\n\n[Service]\n")
	fmt.Fprintf(&b, "User=%s\nGroup=%s\nExecStart=%s\n", o.User, o.Group, o.binary())
	fmt.Fprintf(&b, "Environment=CIRAK_CONFIG=%s\n", o.ConfigPath)
	fmt.Fprintf(&b, "# SETTINGS-S1 (D202): before a start, put the previous console settings back when the new ones would be refused.\nExecStartPre=-%s %s\n", o.binary(), overlayGuardLine)
	b.WriteString("# proven live:\n")
	b.WriteString("StateDirectory=cirak cirak/writer-locks cirak/overlay\nStateDirectory=cirak/settings\nStateDirectoryMode=0700\n")
	b.WriteString("RuntimeDirectory=cirak-admin cirak-dashboard\nRuntimeDirectoryMode=0700\n")
	fmt.Fprintf(&b, "LoadCredential=%s:%s\n", credentialName, o.TokenPath)
	b.WriteString("# proposed:\n")
	b.WriteString("ProtectSystem=strict\nPrivateTmp=yes\nRestrictAddressFamilies=AF_UNIX AF_INET AF_INET6\n")
	for _, l := range o.privilegeLines(false) {
		b.WriteString(l + "\n")
	}
	b.WriteString("\n[Install]\nWantedBy=multi-user.target\n")
	return b.String(), nil
}

// renderDropIn is /etc/systemd/system/cirak.service.d/zz-cirak-init.conf over the packaged unit
// (/usr/lib/systemd/system/cirak.service): it adds or overrides only what this install needs.
func renderDropIn(o unitOptions) (string, error) {
	if err := o.check(); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(unitHeader)
	b.WriteString("# A drop-in over the packaged unit: only what this install needs. The packaged unit already runs as the\n# cirak user and reads the credential below as its token file.\n")
	b.WriteString("\n[Service]\n")
	fmt.Fprintf(&b, "Environment=CIRAK_CONFIG=%s\n", o.ConfigPath)
	b.WriteString("# the credential list is reset, then this host's token file is the source of the credential \"token\"\n")
	fmt.Fprintf(&b, "LoadCredential=\nLoadCredential=%s:%s\n", credentialName, o.TokenPath)
	for _, l := range o.privilegeLines(true) {
		b.WriteString(l + "\n")
	}
	return b.String(), nil
}

// userServiceMarker is the line every user service file written by `cirak start` carries; initServiceMarker is
// the one `cirak init --install-service` writes. `uninstall` accepts both (review #652 P3-5), and `start` refuses
// a service file that carries neither (P3-1).
const (
	userServiceMarker = `Written by "cirak start"`
	initServiceMarker = `Written by "cirak init"`
)

// hasServiceMarker reports whether data carries a marker in its HEADER: the first lines, where the renderers write
// it, and as the start of a comment line (or the line itself). A marker anywhere else, for example a trailing
// comment of somebody else's unit, is not ours (R672-FIX-1, #674 F2).
func hasServiceMarker(data []byte) bool {
	lines := bytes.SplitN(data, []byte("\n"), headerLines+1)
	if len(lines) > headerLines {
		lines = lines[:headerLines]
	}
	for _, l := range lines {
		t := bytes.TrimSpace(l)
		t = bytes.TrimSpace(bytes.TrimPrefix(bytes.TrimPrefix(t, []byte("<!--")), []byte("#")))
		if bytes.HasPrefix(t, []byte(userServiceMarker)) || bytes.HasPrefix(t, []byte(initServiceMarker)) {
			return true
		}
	}
	return false
}

// headerLines is how many leading lines a service file's header may span (an XML declaration and a DOCTYPE come
// before the comment of a property list).
const headerLines = 4

// userUnitHeader is the comment of the systemd user unit (ADR-029 S3).
const userUnitHeader = "# " + userServiceMarker + " (ADR-029 S3). Nothing in it is a secret.\n"

// userUnitOptions is the systemd --user unit of `cirak start`: the same binary and config as the operator's own
// service, but no User=/Group= (a user unit runs as its owner) and no LoadCredential (the token is the user's 0600
// file named by the config).
type userUnitOptions struct {
	Binary     string
	ConfigPath string
}

// renderUserUnit is ~/.config/systemd/user/cirak.service. It is pure text: nothing is written, installed or started
// here.
func renderUserUnit(o userUnitOptions) (string, error) {
	for name, v := range map[string]string{"binary": o.Binary, "config path": o.ConfigPath} {
		if !unitSafe.MatchString(v) {
			return "", fmt.Errorf("the %s cannot be written into a user unit (letters, digits and . _ / + @ : , = - only)", name)
		}
	}
	var b strings.Builder
	b.WriteString(userUnitHeader)
	b.WriteString("\n[Unit]\nDescription=Cirak: the MCP bridge to existing OpenCode sessions\nAfter=network.target\n\n[Service]\n")
	fmt.Fprintf(&b, "ExecStartPre=-%s %s\n", o.Binary, overlayGuardLine)
	fmt.Fprintf(&b, "ExecStart=%s serve\n", o.Binary)
	fmt.Fprintf(&b, "Environment=CIRAK_CONFIG=%s\n", o.ConfigPath)
	b.WriteString("# ADR-010 deployment item 4 / QUICKSTART section 1.4: no automatic restart. A crash restart would\n")
	b.WriteString("# start a new writer lifetime without the ADR-010 writer fence.\nRestart=no\n")
	b.WriteString("# The per-user admin socket (writer.admin_socket) lives in $XDG_RUNTIME_DIR/cirak, which the user manager\n")
	b.WriteString("# creates (0700) before every start, because the runtime directory is wiped at logout and at reboot.\n")
	b.WriteString("RuntimeDirectory=cirak\nRuntimeDirectoryMode=0700\n\n[Install]\nWantedBy=default.target\n")
	return b.String(), nil
}

// renderRootSystemUnit is /etc/systemd/system/cirak-root.service, the fallback of root's own `cirak start` when root
// has no user manager (D40). Pure text; it carries the same marker as the user unit, so only `cirak` removes it.
func renderRootSystemUnit(o userUnitOptions) (string, error) {
	for name, v := range map[string]string{"binary": o.Binary, "config path": o.ConfigPath} {
		if !unitSafe.MatchString(v) {
			return "", fmt.Errorf("the %s cannot be written into a unit (letters, digits and . _ / + @ : , = - only)", name)
		}
	}
	var b strings.Builder
	b.WriteString("# " + userServiceMarker + " (D40, root's own Bridge). Nothing in it is a secret.\n")
	b.WriteString("\n[Unit]\nDescription=Cirak: the MCP bridge to existing OpenCode sessions (root's own)\nAfter=network.target\n\n[Service]\n")
	b.WriteString("User=root\n")
	fmt.Fprintf(&b, "ExecStartPre=-%s %s\n", o.Binary, overlayGuardLine)
	fmt.Fprintf(&b, "ExecStart=%s serve\n", o.Binary)
	fmt.Fprintf(&b, "Environment=CIRAK_CONFIG=%s\n", o.ConfigPath)
	b.WriteString("# ADR-010 deployment item 4: no automatic restart (a crash restart would start a new writer lifetime\n")
	b.WriteString("# without the ADR-010 writer fence).\nRestart=no\n\n[Install]\nWantedBy=multi-user.target\n")
	return b.String(), nil
}

type plistOptions struct {
	Label      string
	Binary     string
	ConfigPath string
	LogDir     string
	UserName   string // LaunchDaemon only: the run user
	WrittenBy  string // the writer in the comment; empty means "cirak init"
	// KeepAlive is nil for the init --install-service plist (D30/ADR-027 section 2 item 5 keeps its existing
	// KeepAlive=true); `cirak start` passes false, because an automatic restart would start a new writer lifetime
	// without the ADR-010 fence (deployment item 4, QUICKSTART section 1.4).
	KeepAlive *bool
}

// renderPlist is a launchd property list: KeepAlive, RunAtLoad, logs under LogDir and CIRAK_CONFIG in the
// environment. There is no LoadCredential equivalent on macOS: the token is a 0600 file of the run user.
func renderPlist(o plistOptions) (string, error) {
	for name, v := range map[string]string{"label": o.Label, "binary": o.Binary, "config path": o.ConfigPath, "log directory": o.LogDir} {
		if v == "" || strings.ContainsAny(v, "\n\r\x00") {
			return "", fmt.Errorf("the %s cannot be written into a property list", name)
		}
	}
	esc := func(s string) string {
		var buf bytes.Buffer
		_ = xml.EscapeText(&buf, []byte(s))
		return buf.String()
	}
	by := o.WrittenBy
	if by == "" {
		by = "cirak init"
	}
	keepAlive := true
	if o.KeepAlive != nil {
		keepAlive = *o.KeepAlive
	}
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
	b.WriteString("<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n")
	fmt.Fprintf(&b, "<!-- Written by %q (ADR-027 section 2 item 5). Nothing in it is a secret. -->\n<plist version=\"1.0\">\n<dict>\n", by)
	fmt.Fprintf(&b, "\t<key>Label</key>\n\t<string>%s</string>\n", esc(o.Label))
	if o.UserName != "" {
		fmt.Fprintf(&b, "\t<key>UserName</key>\n\t<string>%s</string>\n", esc(o.UserName))
	}
	fmt.Fprintf(&b, "\t<key>ProgramArguments</key>\n\t<array>\n\t\t<string>%s</string>\n\t</array>\n", esc(o.Binary))
	fmt.Fprintf(&b, "\t<key>EnvironmentVariables</key>\n\t<dict>\n\t\t<key>CIRAK_CONFIG</key>\n\t\t<string>%s</string>\n\t</dict>\n", esc(o.ConfigPath))
	b.WriteString("\t<key>RunAtLoad</key>\n\t<true/>\n")
	if keepAlive {
		b.WriteString("\t<key>KeepAlive</key>\n\t<true/>\n")
	} else {
		b.WriteString("\t<!-- ADR-010 deployment item 4 / QUICKSTART section 1.4: cirak start does not restart the agent after exit. -->\n")
		b.WriteString("\t<key>KeepAlive</key>\n\t<false/>\n")
	}
	fmt.Fprintf(&b, "\t<key>StandardOutPath</key>\n\t<string>%s/cirak.log</string>\n", esc(strings.TrimSuffix(o.LogDir, "/")))
	fmt.Fprintf(&b, "\t<key>StandardErrorPath</key>\n\t<string>%s/cirak.err.log</string>\n", esc(strings.TrimSuffix(o.LogDir, "/")))
	b.WriteString("</dict>\n</plist>\n")
	return b.String(), nil
}
