//go:build linux

package main

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/nevzatcirak/cirak/internal/unixsock"
)

// FIX-2308 (review #2347 P2-1): the keys the start probes are the socket keys of the schema (by their _SOCKET suffix) minus the one that is only DIALLED
// (console.socket is the dashboard's path again), so the list of liveSocketKeys is checked against the rule and not against a second hand-made list; and a live
// socket on each of them stops a second start.
func TestEverySocketKeyOfTheSchemaIsProbedAndALiveOneStopsASecondStart(t *testing.T) {
	probed := map[string]bool{}
	for _, k := range liveSocketKeys {
		probed[k] = true
	}
	keys := socketEnvKeys()
	if len(keys) < 10 {
		t.Fatalf("the schema has %d socket keys: %v", len(keys), keys)
	}
	dir, err := os.MkdirTemp("", "ls")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	for i, k := range keys {
		if k == "CIRAK_CONSOLE_SOCKET" { // dialled by the console gate, it is the dashboard's socket: not a socket this Bridge opens
			if probed[k] {
				t.Errorf("%s is probed: it is only dialled, and equals the dashboard's path", k)
			}
			continue
		}
		if !probed[k] {
			t.Errorf("%s is a socket key of the schema and is not in liveSocketKeys: a live socket on it would not stop a second start", k)
			continue
		}
		p := filepath.Join(dir, string(rune('a'+i))+".sock")
		ln, err := net.Listen("unix", p)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				c.Close()
			}
		}()
		got := refuseLiveSockets(func(name string) string {
			if name == k {
				return p
			}
			return ""
		})
		ln.Close()
		if !errors.Is(got, unixsock.ErrInUse) {
			t.Errorf("a live socket on %s does not stop a second start: %v", k, got)
		}
	}
}
