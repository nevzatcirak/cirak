package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// opencodeUnitSecrets reads the caller's OWN OpenCode user-unit files (R3-LIVE, #809 R3-2): the unit `opencode*.service` and its
// drop-ins `opencode*.service.d/*.conf` under ~/.config/systemd/user, read-only and nothing else, and returns every source of a
// secret they name: `EnvironmentFile=` and the path of `LoadCredential=` / `LoadCredentialEncrypted=`. Those files hold the
// provider key of the OpenCode service, so the inline deny rules of the Claude mode must cover them.
//
// It follows systemd's own rules where they matter: an empty EnvironmentFile= resets that list, but only within ONE unit (its unit
// file and its own drop-ins; the scoping sentence is not in systemd.unit(5), so it is UNVERIFIED against the pages and the fail-safe
// reading of the union over units is used) and an empty LoadCredential[Encrypted]= is not documented, so it is not honoured; a
// LoadCredential id without a path is protected at the credstore candidates of the user manager; a leading `-` of an
// EnvironmentFile is "optional" and dropped; the specifiers %h %E %S %C %t %U %% are expanded and any other specifier is not guessed
// at. A path that is not absolute and clean, or has a glob, quote, backslash or control character, is not taken and is reported as a
// note, never dropped silently. A symlinked, non-regular or oversized (over 64 KiB) unit file is not read and is named in a note.
func opencodeUnitSecrets(home string, uid int, runtimeDir string) (paths, notes []string) {
	r := scanOpenCodeUnits(unitEnv{home: home, uid: uid, runtimeDir: runtimeDir})
	return r.Paths, append(append([]string(nil), r.Skipped...), r.Info...)
}

// unitEnv is what the unit scan needs from the caller's environment: the home, the uid, and the XDG directories the user manager
// itself uses (systemd.unit: $XDG_CONFIG_HOME is used if set, ~/.config otherwise; likewise state and cache for %S and %C).
type unitEnv struct {
	home                          string
	uid                           int
	runtimeDir                    string
	xdgConfig, xdgState, xdgCache string
}

// unitEnvFrom builds the scan environment from a getenv; an XDG value that is not an absolute clean path is ignored (the
// default under home applies).
func unitEnvFrom(home string, uid int, getenv func(string) string) unitEnv {
	abs := func(k string) string {
		if v := getenv(k); v != "" && filepath.IsAbs(v) && filepath.Clean(v) == v {
			return v
		}
		return ""
	}
	return unitEnv{home: home, uid: uid, runtimeDir: getenv("XDG_RUNTIME_DIR"), xdgConfig: abs("XDG_CONFIG_HOME"), xdgState: abs("XDG_STATE_HOME"), xdgCache: abs("XDG_CACHE_HOME")}
}

// unitScan is the result of the scan: the secret sources, the informational notes (something was handled: nothing was lost) and
// the skipped sources (something could NOT be taken: the protection is incomplete).
type unitScan struct {
	Paths, Info, Skipped []string
}

func (e unitEnv) configDir() string {
	if e.xdgConfig != "" {
		return e.xdgConfig
	}
	return filepath.Join(e.home, ".config")
}

func scanOpenCodeUnits(e unitEnv) (res unitScan) {
	home, runtimeDir := e.home, e.runtimeDir
	notes := &res.Skipped
	var files []string
	// ~/.config/systemd/user and, when XDG_CONFIG_HOME is set elsewhere, $XDG_CONFIG_HOME/systemd/user (systemd.unit, user load path)
	dirs := []string{filepath.Join(home, ".config", "systemd", "user")}
	if d := filepath.Join(e.configDir(), "systemd", "user"); d != dirs[0] {
		dirs = append(dirs, d)
	}
	for _, dir := range dirs {
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, de := range ents {
			n := de.Name()
			// the OpenCode units, and the top-level per-type drop-in service.d, which applies to every service (systemd.unit)
			if !strings.HasPrefix(n, "opencode") && n != "service.d" {
				continue
			}
			switch {
			case strings.HasSuffix(n, ".service") && n != "service.d":
				files = append(files, filepath.Join(dir, n))
			case strings.HasSuffix(n, ".service.d") || n == "service.d":
				// lstat first: a symlinked drop-in directory is not followed, exactly like a symlinked unit file (#818 P3-5)
				if li, err := os.Lstat(filepath.Join(dir, n)); err != nil || li.Mode()&os.ModeSymlink != 0 || !li.IsDir() {
					*notes = append(*notes, "the OpenCode unit directory "+n+" is not a plain directory (a symlink or another type) and was not read")
					continue
				}
				sub, err := os.ReadDir(filepath.Join(dir, n))
				if err != nil {
					*notes = append(*notes, "the OpenCode unit directory "+n+" cannot be read")
					continue
				}
				for _, s := range sub {
					if strings.HasSuffix(s.Name(), ".conf") {
						files = append(files, filepath.Join(dir, n, s.Name()))
					}
				}
			}
		}
	}
	sort.Strings(files)
	// the unit file before its drop-ins, per unit (systemd reads the unit, then the drop-ins in name order)
	sort.SliceStable(files, func(i, j int) bool { return unitOrder(files[i]) < unitOrder(files[j]) })
	// unit -> key -> paths read so far for that unit: a reset clears only the list of the SAME unit (its unit file and its own
	// drop-ins), never the sources another unit named (#818 P2-1). The result is the union over all units.
	state := map[string]map[string][]string{}
	for _, f := range files {
		unit := secretUnitOf(f)
		if state[unit] == nil {
			state[unit] = map[string][]string{}
		}
		info, err := os.Lstat(f)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			*notes = append(*notes, "the OpenCode unit file "+filepath.Base(f)+" is not a regular file (a symlink or another type) and was not read")
			continue
		}
		if info.Size() > 64<<10 {
			*notes = append(*notes, "the OpenCode unit file "+filepath.Base(f)+" is over 64 KiB and was not read")
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			*notes = append(*notes, "the OpenCode unit file "+filepath.Base(f)+" cannot be read")
			continue
		}
		for _, ll := range logicalLines(string(data)) {
			line := strings.TrimSpace(ll.text)
			if line == "" || line[0] == '#' || line[0] == ';' {
				continue
			}
			key, val, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			key, val = strings.TrimSpace(key), strings.TrimSpace(val)
			switch key {
			case "EnvironmentFile", "LoadCredential", "LoadCredentialEncrypted":
			default:
				continue
			}
			if ll.continued {
				// a line continued with a trailing backslash is not followed: never a silent gap (#818 P3-2)
				*notes = append(*notes, "a "+key+" entry of "+filepath.Base(f)+" is a continued line (trailing backslash) and was not taken")
				continue
			}
			if val == "" {
				// systemd.exec documents the reset for EnvironmentFile= only; for LoadCredential[Encrypted]= it is not documented,
				// so it is NOT honoured (the list stays: over-protecting is the safe side)
				if key == "EnvironmentFile" {
					state[unit][key] = nil
				}
				continue
			}
			if key == "EnvironmentFile" {
				val = strings.TrimPrefix(val, "-")
			} else if id, p, ok := strings.Cut(val, ":"); ok {
				_ = id
				val = p
			} else {
				// no path: systemd looks the id up in the credstore directories of the user manager (systemd.exec, Credentials)
				cands, why := credstoreCandidates(val, key == "LoadCredentialEncrypted", home, runtimeDir)
				if why != "" {
					*notes = append(*notes, fmt.Sprintf("a %s entry of %s was not taken: %s", key, filepath.Base(f), why))
					continue
				}
				res.Info = append(res.Info, fmt.Sprintf("a %s entry of %s names no path: the credstore candidate paths of the user manager were protected", key, filepath.Base(f)))
				state[unit][key] = append(state[unit][key], cands...)
				continue
			}
			abs, why := expandUnitPath(val, e)
			if why != "" {
				*notes = append(*notes, fmt.Sprintf("a %s path of %s was not taken: %s", key, filepath.Base(f), why))
				continue
			}
			state[unit][key] = append(state[unit][key], abs)
		}
	}
	seen := map[string]bool{}
	for _, byKey := range state {
		for _, list := range byKey {
			for _, p := range list {
				if !seen[p] {
					seen[p] = true
					res.Paths = append(res.Paths, p)
				}
			}
		}
	}
	sort.Strings(res.Paths)
	return res
}

func unitOrder(p string) string {
	// "<dir>/opencode.service" sorts before "<dir>/opencode.service.d/…": key by the unit name, unit file first
	base := filepath.Base(p)
	if filepath.Base(filepath.Dir(p)) != "user" {
		return strings.TrimSuffix(filepath.Base(filepath.Dir(p)), ".d") + "\x01" + base
	}
	return base + "\x00"
}

func expandUnitPath(v string, e unitEnv) (string, string) {
	home, uid, runtimeDir := e.home, e.uid, e.runtimeDir
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		if v[i] != '%' {
			b.WriteByte(v[i])
			continue
		}
		i++
		if i >= len(v) {
			return "", "a trailing %"
		}
		switch v[i] {
		case '%':
			b.WriteByte('%')
		case 'h':
			b.WriteString(home)
		case 'E':
			b.WriteString(e.configDir())
		case 'S':
			if e.xdgState != "" {
				b.WriteString(e.xdgState)
			} else {
				b.WriteString(filepath.Join(home, ".local", "state"))
			}
		case 'C':
			if e.xdgCache != "" {
				b.WriteString(e.xdgCache)
			} else {
				b.WriteString(filepath.Join(home, ".cache"))
			}
		case 'U':
			b.WriteString(strconv.Itoa(uid))
		case 't':
			if runtimeDir == "" {
				return "", "the runtime directory (%t) is unknown here"
			}
			b.WriteString(runtimeDir)
		default:
			return "", "the specifier %" + string(v[i]) + " is not expanded"
		}
	}
	p := b.String()
	if !validDenyPath(p) {
		return "", "it is not an absolute clean path without glob, quote or control characters"
	}
	return p, ""
}

// secretUnitOf is the unit a file belongs to: the unit file's own name, or the unit of a drop-in directory ("x.service.d" -> "x.service").
func secretUnitOf(p string) string {
	if filepath.Base(filepath.Dir(p)) != "user" {
		return strings.TrimSuffix(filepath.Base(filepath.Dir(p)), ".d")
	}
	return filepath.Base(p)
}

type logicalLine struct {
	text      string
	continued bool // the line was joined from several physical lines
}

// logicalLines joins lines that end with an ODD run of backslashes (systemd.syntax: a trailing backslash merges the line with the
// next one; an even run is escaped backslashes, not a continuation), marking the joined line. Comment lines (first non-blank
// character # or ;) never start a continuation, and a comment block inside a continuation is dropped while the continuation goes
// on with what follows (systemd.syntax). The even-run and comment-never-continues rules are those of systemd's own parser
// (conf-parser.c, reported by the reviewer); the man page states the comment-inside-continuation rule only, so they are UNVERIFIED
// against the pages. The safe direction is kept: a doubtful line is a note, never a silent gap.
func logicalLines(data string) []logicalLine {
	var out []logicalLine
	var cur strings.Builder
	joined := false
	for _, raw := range strings.Split(data, "\n") {
		if t := strings.TrimSpace(raw); t != "" && (t[0] == '#' || t[0] == ';') {
			if !joined {
				out = append(out, logicalLine{text: raw}) // a comment line: kept as is (the caller skips it); never continued
			}
			continue // inside a continuation: dropped, the continuation goes on
		}
		if n := trailingBackslashes(raw); n%2 == 1 {
			cur.WriteString(raw[:len(raw)-1])
			cur.WriteByte(' ')
			joined = true
			continue
		}
		cur.WriteString(raw)
		out = append(out, logicalLine{text: cur.String(), continued: joined})
		cur.Reset()
		joined = false
	}
	if cur.Len() > 0 {
		out = append(out, logicalLine{text: cur.String(), continued: true})
	}
	return out
}

func trailingBackslashes(s string) int {
	n := 0
	for i := len(s) - 1; i >= 0 && s[i] == '\\'; i-- {
		n++
	}
	return n
}

// credstoreCandidates are the paths where the user manager looks up a credential id given without a path (systemd.exec,
// "Credentials": $XDG_CONFIG_HOME/credstore, $XDG_RUNTIME_DIR/credstore, $HOME/.local/lib/credstore, and for the Encrypted variant
// the .encrypted directories). The id must be a plain file name. The candidates are assumed under ~/.config for XDG_CONFIG_HOME.
func credstoreCandidates(id string, encrypted bool, home, runtimeDir string) ([]string, string) {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, "/%\x00\\\"*?[") || strings.IndexFunc(id, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return nil, "the credential id is not a plain file name"
	}
	dirs := []string{filepath.Join(home, ".config", "credstore"), filepath.Join(home, ".local", "lib", "credstore")}
	if encrypted {
		dirs = append(dirs, filepath.Join(home, ".config", "credstore.encrypted"), filepath.Join(home, ".local", "lib", "credstore.encrypted"))
	}
	if runtimeDir != "" {
		dirs = append(dirs, filepath.Join(runtimeDir, "credstore"))
		if encrypted {
			dirs = append(dirs, filepath.Join(runtimeDir, "credstore.encrypted"))
		}
	}
	var out []string
	for _, d := range dirs {
		if p := filepath.Join(d, id); validDenyPath(p) {
			out = append(out, p)
		}
	}
	return out, ""
}
