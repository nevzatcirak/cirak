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
// It follows systemd's own rules where they matter: an empty assignment resets the list of that key; a leading `-` of an
// EnvironmentFile is "optional" and dropped; the specifiers %h %E %S %C %t %U %% are expanded and any other specifier is not guessed
// at. A path that is not absolute and clean, or has a glob, quote, backslash or control character, is not taken and is reported as a
// note, never dropped silently. A symlinked, non-regular or oversized (over 64 KiB) unit file is not read and is named in a note.
func opencodeUnitSecrets(home string, uid int, runtimeDir string) (paths, notes []string) {
	dir := filepath.Join(home, ".config", "systemd", "user")
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil
	}
	var files []string
	for _, e := range ents {
		n := e.Name()
		if !strings.HasPrefix(n, "opencode") {
			continue
		}
		switch {
		case strings.HasSuffix(n, ".service"):
			files = append(files, filepath.Join(dir, n))
		case strings.HasSuffix(n, ".service.d"):
			sub, err := os.ReadDir(filepath.Join(dir, n))
			if err != nil {
				notes = append(notes, "the OpenCode unit directory "+n+" cannot be read")
				continue
			}
			for _, s := range sub {
				if strings.HasSuffix(s.Name(), ".conf") {
					files = append(files, filepath.Join(dir, n, s.Name()))
				}
			}
		}
	}
	sort.Strings(files)
	// the unit file before its drop-ins, per unit (systemd reads the unit, then the drop-ins in name order)
	sort.SliceStable(files, func(i, j int) bool { return unitOrder(files[i]) < unitOrder(files[j]) })
	state := map[string][]string{} // key -> paths of the files read so far (so a reset clears them)
	for _, f := range files {
		info, err := os.Lstat(f)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			notes = append(notes, "the OpenCode unit file "+filepath.Base(f)+" is not a regular file (a symlink or another type) and was not read")
			continue
		}
		if info.Size() > 64<<10 {
			notes = append(notes, "the OpenCode unit file "+filepath.Base(f)+" is over 64 KiB and was not read")
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			notes = append(notes, "the OpenCode unit file "+filepath.Base(f)+" cannot be read")
			continue
		}
		for _, raw := range strings.Split(string(data), "\n") {
			line := strings.TrimSpace(raw)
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
			if val == "" {
				state[key] = nil // systemd: an empty assignment resets the list
				continue
			}
			if key == "EnvironmentFile" {
				val = strings.TrimPrefix(val, "-")
			} else if _, p, ok := strings.Cut(val, ":"); ok {
				val = p
			} else {
				notes = append(notes, "a "+key+" entry of "+filepath.Base(f)+" has no path and was not taken")
				continue
			}
			abs, why := expandUnitPath(val, home, uid, runtimeDir)
			if why != "" {
				notes = append(notes, fmt.Sprintf("a %s path of %s was not taken: %s", key, filepath.Base(f), why))
				continue
			}
			state[key] = append(state[key], abs)
		}
	}
	seen := map[string]bool{}
	for _, list := range state {
		for _, p := range list {
			if !seen[p] {
				seen[p] = true
				paths = append(paths, p)
			}
		}
	}
	sort.Strings(paths)
	return paths, notes
}

func unitOrder(p string) string {
	// "<dir>/opencode.service" sorts before "<dir>/opencode.service.d/…": key by the unit name, unit file first
	base := filepath.Base(p)
	if filepath.Base(filepath.Dir(p)) != "user" {
		return strings.TrimSuffix(filepath.Base(filepath.Dir(p)), ".d") + "\x01" + base
	}
	return base + "\x00"
}

func expandUnitPath(v, home string, uid int, runtimeDir string) (string, string) {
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
			b.WriteString(filepath.Join(home, ".config"))
		case 'S':
			b.WriteString(filepath.Join(home, ".local", "state"))
		case 'C':
			b.WriteString(filepath.Join(home, ".cache"))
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
