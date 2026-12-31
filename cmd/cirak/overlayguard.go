package main

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/nevzatcirak/cirak/internal/config"
)

// overlayGuardLine is the line of the units' ExecStartPre (SETTINGS-S1 3/3, D202 section 7.5 case 1). The leading "-" lets systemd go on when the guard itself fails: a broken guard must not keep the Bridge down.
const overlayGuardLine = "config overlay-guard"

// runOverlayGuard runs before the Bridge starts. With a change pending (settings.dir/pending.json) it asks the same check `cirak config check` is; when that refuses, the previous overlay is put back and
// the start goes on with it. Without a change pending, or when the operator's own configuration cannot be read (not the overlay's doing), it does nothing and exits 0.
func runOverlayGuard(args []string, d doctorDeps) int {
	if len(args) != 0 {
		fmt.Fprintln(d.stderr, "usage: cirak config overlay-guard")
		return 2
	}
	base, err := loadEffectiveOverlay(serveFlags{}, d.getenv, uint32(d.uid), processHome, false)
	if err != nil {
		return 0
	}
	dir := base.res.Get("CIRAK_SETTINGS_DIR")
	if dir == "" {
		return 0
	}
	p, err := config.ReadPending(dir)
	if err != nil {
		fmt.Fprintln(d.stderr, "overlay-guard: the change record cannot be read; going on")
		return 0
	}
	if p == nil {
		return 0
	}
	var out bytes.Buffer
	cd := d
	cd.stdout = &out
	if runConfigCheck(nil, cd) != 2 {
		return 0
	}
	if ok, err := config.PutBack(dir); err != nil {
		fmt.Fprintln(d.stderr, "overlay-guard: the previous settings could not be put back:", err)
		return 0
	} else if ok {
		fmt.Fprintln(d.stdout, "overlay-guard: the new settings were refused by the check (rolled_back: start_refused); the previous ones are back")
		for _, l := range strings.Split(out.String(), "\n") {
			if strings.HasPrefix(l, "REFUSED") {
				fmt.Fprintln(d.stdout, l)
			}
		}
	}
	return 0
}

// unitHasOverlayGuard reports whether a unit's text runs the guard before the start. A host whose unit does not is told so, and the console refuses to change settings there (nothing could put them back).
func unitHasOverlayGuard(unit string) bool {
	for _, l := range strings.Split(unit, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "ExecStartPre=") && strings.HasSuffix(l, " "+overlayGuardLine) {
			return true
		}
	}
	return false
}
