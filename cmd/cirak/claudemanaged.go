package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"syscall"
)

// Task #1294 (live S4 finding, rc.12): Claude Code's managed settings sit above every other settings source. With
// "allowManagedPermissionRulesOnly": true, the CLI ignores every allow rule from --allowedTools, --settings and the user scope, so a worker under
// dontAsk can neither write nor run a non-read-only Bash. The doctor reads the documented managed-settings files (read-only) and reports:
//
//   - allowManagedPermissionRulesOnly true: REFUSED for the worker profile, a warning for single_user without workers;
//   - allowManagedMcpServersOnly and allowManagedHooksOnly: informational lines (what they change for D81);
//   - a managed permissions.deny and the keys of a managed sandbox block: names only, informational.
//
// Nothing but key names and booleans is printed: a managed file may carry env values (keys) and rules. A file that cannot be read or parsed is a
// warning naming the file, never fatal to the doctor.
//
// Locations and merge order: https://code.claude.com/docs/en/managed-settings (the system directory per platform; managed-settings.json first,
// then every *.json file of managed-settings.d/ in alphabetical order, hidden files and files without .json ignored; a later file's single value
// replaces an earlier one). The keys: https://code.claude.com/docs/en/settings-reference.

// managedSettingsFS is the read-only file system of the check: the system directory and two readers. nil in doctorDeps turns the check off.
type managedSettingsFS struct {
	dir      string
	readFile func(name string) ([]byte, error) // at most maxManagedSettingsBytes+1 bytes
	readDir  func(dir string) ([]string, error)
}

// maxManagedSettingsBytes bounds one managed file; a larger one is reported, not parsed.
const maxManagedSettingsBytes = 1 << 20

const (
	managedPermissionRulesOnly = "allowManagedPermissionRulesOnly"
	managedMcpServersOnly      = "allowManagedMcpServersOnly"
	managedHooksOnly           = "allowManagedHooksOnly"
)

// managedSettingsDir is the documented system directory of the managed settings for a platform.
func managedSettingsDir(goos string) string {
	switch goos {
	case "darwin":
		return "/Library/Application Support/ClaudeCode"
	case "windows":
		return `C:\Program Files\ClaudeCode`
	}
	return "/etc/claude-code" // Linux and WSL
}

func prodManagedSettingsFS() *managedSettingsFS {
	return &managedSettingsFS{dir: managedSettingsDir(runtime.GOOS), readFile: readManagedFile, readDir: readManagedDir}
}

// errManagedNotRegular and errManagedNotDir are a managed path of the wrong type (review #1298 N1): a FIFO, a device or a socket is never read.
var (
	errManagedNotRegular = errors.New("not a regular file")
	errManagedNotDir     = errors.New("not a directory")
)

// openManaged opens a managed path without blocking: O_NONBLOCK, so a FIFO in place of a file or of the drop-in directory returns at once (and the
// type check on the descriptor refuses it) instead of hanging the doctor. A symbolic link is followed, like an ordinary open: whether Claude Code
// follows one is not documented (UNVERIFIED), and following it reads what an ordinary reader of the path would read.
func openManaged(name string) (*os.File, os.FileInfo, error) {
	f, err := os.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return f, fi, nil
}

func readManagedFile(name string) ([]byte, error) {
	f, fi, err := openManaged(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if !fi.Mode().IsRegular() {
		return nil, errManagedNotRegular
	}
	return io.ReadAll(io.LimitReader(f, maxManagedSettingsBytes+1))
}

func readManagedDir(dir string) ([]string, error) {
	f, fi, err := openManaged(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if !fi.IsDir() {
		return nil, errManagedNotDir
	}
	entries, err := f.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names, nil
}

// managedValue is the effective value of one boolean key: the file that set it last and whether it is true, false or not a boolean.
type managedValue struct {
	file    string
	set     bool
	isBool  bool
	enabled bool
}

// managedView is the merged reading of the managed files: only what the report needs.
type managedView struct {
	files    []string
	keys     map[string]managedValue
	deny     bool
	sandbox  []string
	problems []string
}

// managedKeyName is a key name safe to print (the sandbox keys are schema names; anything else is only counted).
var managedKeyName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)

// loadManagedSettings reads managed-settings.json, then the *.json files of managed-settings.d in alphabetical order, merging the three booleans
// (a later file replaces an earlier value), whether any file sets permissions.deny, and the names of the sandbox keys.
func loadManagedSettings(m *managedSettingsFS) managedView {
	v := managedView{keys: map[string]managedValue{}}
	paths := []string{filepath.Join(m.dir, "managed-settings.json")}
	dropIn := filepath.Join(m.dir, "managed-settings.d")
	names, err := m.readDir(dropIn)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case errors.Is(err, errManagedNotDir):
		v.problems = append(v.problems, fmt.Sprintf("%q is not a directory", dropIn))
	case err != nil:
		v.problems = append(v.problems, fmt.Sprintf("%q cannot be listed", dropIn))
	default:
		sort.Strings(names)
		for _, n := range names {
			if strings.HasPrefix(n, ".") || !strings.HasSuffix(n, ".json") {
				continue
			}
			paths = append(paths, filepath.Join(dropIn, n))
		}
	}
	sandbox := map[string]bool{}
	others := 0
	for _, p := range paths {
		data, err := m.readFile(p)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case errors.Is(err, errManagedNotRegular):
			v.problems = append(v.problems, fmt.Sprintf("%q is not a regular file", p))
			continue
		case err != nil:
			v.problems = append(v.problems, fmt.Sprintf("%q cannot be read", p))
			continue
		case len(data) > maxManagedSettingsBytes:
			v.problems = append(v.problems, fmt.Sprintf("%q is larger than %d bytes and was not parsed", p, maxManagedSettingsBytes))
			continue
		}
		var top map[string]json.RawMessage
		if err := json.Unmarshal(data, &top); err != nil || top == nil {
			v.problems = append(v.problems, fmt.Sprintf("%q is not a valid JSON object", p))
			continue
		}
		v.files = append(v.files, p)
		for _, k := range []string{managedPermissionRulesOnly, managedMcpServersOnly, managedHooksOnly} {
			raw, ok := top[k]
			if !ok {
				continue
			}
			var b bool
			isBool := json.Unmarshal(raw, &b) == nil && strings.TrimSpace(string(raw)) != "null"
			v.keys[k] = managedValue{file: p, set: true, isBool: isBool, enabled: isBool && b}
		}
		if raw, ok := top["permissions"]; ok {
			var perms map[string]json.RawMessage
			if json.Unmarshal(raw, &perms) == nil {
				if _, ok := perms["deny"]; ok {
					v.deny = true
				}
			}
		}
		if raw, ok := top["sandbox"]; ok {
			var sb map[string]json.RawMessage
			if json.Unmarshal(raw, &sb) == nil {
				for k := range sb {
					if managedKeyName.MatchString(k) {
						sandbox[k] = true
					} else {
						others++
					}
				}
			}
		}
	}
	for k := range sandbox {
		v.sandbox = append(v.sandbox, k)
	}
	sort.Strings(v.sandbox)
	if others > 0 {
		v.sandbox = append(v.sandbox, fmt.Sprintf("%d other key(s)", others))
	}
	return v
}

// checkClaudeManagedSettings reports the managed settings for single_user; worker is true when harness.claude.worker_roots is set.
func checkClaudeManagedSettings(rep *report, m *managedSettingsFS, worker bool) {
	if m == nil {
		return
	}
	v := loadManagedSettings(m)
	for _, p := range v.problems {
		rep.warn("claude managed settings: %s; whether Claude Code applies it is unknown (fix or remove it)", p)
	}
	if len(v.files) == 0 {
		if len(v.problems) == 0 {
			rep.ok("claude managed settings: no managed settings file in %q (file sources only: macOS MDM and Windows registry policies are not read)", m.dir)
		}
		return
	}
	rules := v.keys[managedPermissionRulesOnly]
	switch {
	case rules.set && !rules.isBool:
		rep.warn("claude managed settings: %s in %q is not a boolean; Claude Code's reading of it is unknown (remove it or set false)", managedPermissionRulesOnly, rules.file)
	case rules.enabled && worker:
		rep.refuse("claude managed settings: the worker cannot write: managed settings allow only managed permission rules (%s true in %q), so Claude Code ignores "+
			"the worker's --allowedTools and --settings allow rules; remove the key (%s section 5)", managedPermissionRulesOnly, rules.file, workerRunbook)
		rep.block(fixManagedRulesOnly(rules.file))
	case rules.enabled:
		rep.warn("claude managed settings: %s true in %q: Claude Code applies only managed permission rules, never those of the CLI or --settings", managedPermissionRulesOnly, rules.file)
	default:
		rep.ok("claude managed settings: %d file(s); %s is not true, so the allow rules of the CLI and --settings apply", len(v.files), managedPermissionRulesOnly)
	}
	if mcp := v.keys[managedMcpServersOnly]; mcp.set {
		if mcp.enabled {
			rep.ok("claude managed settings: %s true in %q (informational): only the managed MCP allowlist applies; deniedMcpServers, the worker's D81 deny list, "+
				"still merges from every source", managedMcpServersOnly, mcp.file)
		} else if !mcp.isBool {
			rep.warn("claude managed settings: %s in %q is not a boolean", managedMcpServersOnly, mcp.file)
		}
	}
	if hooks := v.keys[managedHooksOnly]; hooks.set {
		if hooks.enabled {
			rep.ok("claude managed settings: %s true in %q (informational): only the hooks the managed settings deploy run", managedHooksOnly, hooks.file)
		} else if !hooks.isBool {
			rep.warn("claude managed settings: %s in %q is not a boolean", managedHooksOnly, hooks.file)
		}
	}
	if v.deny {
		rep.ok("claude managed settings: permissions.deny is set (informational, names only): its rules apply to every run as well")
	}
	if len(v.sandbox) > 0 {
		rep.ok("claude managed settings: sandbox keys %s (informational, names only)", strings.Join(v.sandbox, ", "))
	}
}
