package main

import (
	"errors"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// LIMITS-1 (ADR-022 A2 section 5.4): the host memory bound is the key, or three quarters of the kernel's MemTotal; unreadable is the smallest bound, never none.

func TestMemTotalIsReadInMiBAndAnythingElseIsZero(t *testing.T) {
	for _, c := range []struct {
		in   string
		want int
	}{
		{"MemTotal:       16384000 kB\nMemFree: 1 kB\n", 16000},
		{"MemFree: 1 kB\nMemTotal: 2048 kB\n", 2},
		{"MemTotal: 12 MB\n", 0},
		{"MemTotal: x kB\n", 0},
		{"MemTotal: -5 kB\n", 0},
		{"", 0},
	} {
		if got := memTotalMiB([]byte(c.in)); got != c.want {
			t.Errorf("%q: %d, want %d", c.in, got, c.want)
		}
	}
}

func TestTheHostMemoryBoundIsTheKeyElseThreeQuartersOfTheHostElseTheSmallestBound(t *testing.T) {
	host := func() ([]byte, error) { return []byte("MemTotal: 16777216 kB\n"), nil } // 16 GiB
	if got := hostMemoryBound(workspace.Settings{HostMemoryMiB: 5000}, host); got != 5000 {
		t.Errorf("the key: %d", got)
	}
	if got := hostMemoryBound(workspace.Settings{}, host); got != 12288 {
		t.Errorf("three quarters of 16 GiB: %d", got)
	}
	if got := hostMemoryBound(workspace.Settings{}, func() ([]byte, error) { return nil, errors.New("no /proc") }); got != workspace.MinHostMemoryMiB {
		t.Errorf("unreadable: %d", got)
	}
	if got := hostMemoryBound(workspace.Settings{}, func() ([]byte, error) { return []byte("nonsense"), nil }); got != workspace.MinHostMemoryMiB {
		t.Errorf("unparsable: %d", got)
	}
}
