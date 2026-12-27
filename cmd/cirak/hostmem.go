package main

import (
	"bufio"
	"bytes"
	"os"
	"strconv"
	"strings"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// LIMITS-1 (ADR-022 A2 section 5.4): the bound on the sum of the memory limits of the running workspaces. workspace.host_memory_mib when set; otherwise three quarters of the host's
// memory, read once at start-up from the kernel's own total (MemTotal of /proc/meminfo). A host whose total cannot be read gets the smallest bound a key may name, which refuses
// every start that would not fit it: unreadable is never "no limit".

// memTotalMiB is MemTotal of a /proc/meminfo text, in MiB; 0 when the line is absent or not a whole number of kB.
func memTotalMiB(meminfo []byte) int {
	sc := bufio.NewScanner(bytes.NewReader(meminfo))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 3 && f[0] == "MemTotal:" && f[2] == "kB" {
			kb, err := strconv.ParseInt(f[1], 10, 64)
			if err != nil || kb < 0 || kb > 1<<40 {
				return 0
			}
			return int(kb / 1024)
		}
	}
	return 0
}

// hostDiskBound is the disk bound the provider is given (SPLIT-1, ADR-022 A2 section 5.4): workspace.host_disk_gib when set, else HostDiskDefault of the state directory's file system
// size. A size that cannot be read gets the smallest bound a key may name, which refuses every create: unreadable is never "no limit".
func hostDiskBound(s workspace.Settings, total func(string) (uint64, error)) int {
	if s.HostDiskGiB > 0 {
		return s.HostDiskGiB
	}
	if total == nil {
		total = docker.TotalBytes
	}
	b, err := total(s.StateDir)
	if err != nil || b>>30 > 1<<40 {
		return workspace.MinHostDiskGiB
	}
	return workspace.HostDiskDefault(int(b >> 30))
}

// hostMemoryBound is the bound the provider is given: the key when it is set, else HostMemoryDefault of the host's total.
func hostMemoryBound(s workspace.Settings, read func() ([]byte, error)) int {
	if s.HostMemoryMiB > 0 {
		return s.HostMemoryMiB
	}
	if read == nil {
		read = func() ([]byte, error) { return os.ReadFile("/proc/meminfo") }
	}
	b, err := read()
	if err != nil {
		return workspace.MinHostMemoryMiB
	}
	return workspace.HostMemoryDefault(memTotalMiB(b))
}
