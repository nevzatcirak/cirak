//go:build unix

package machineaddr

import (
	"errors"
	"testing"
)

// FLAKY-3 (#2859): the port the real-Traefik case asks for was free when it was looked at and taken when Traefik bound it ("address already in use"). That one error, and no other, makes the
// case choose another port and start Traefik again, a few times; any other error ends it at once, and when every start fails the last error stands.
func TestAStartThatFindsItsPortTakenIsTriedAgainWithAnotherAndNothingElseIs(t *testing.T) {
	var ports []int
	err := retryOnAddressInUse(4, func(attempt int) error {
		ports = append(ports, 20000+attempt)
		if attempt < 3 {
			return errAddressInUse
		}
		return nil
	})
	if err != nil || len(ports) != 3 || ports[0] == ports[1] || ports[1] == ports[2] {
		t.Errorf("err %v ports %v: two starts failed on the port, the third starts, each with its own attempt", err, ports)
	}

	other := errors.New("the handshake failed")
	calls := 0
	if err := retryOnAddressInUse(4, func(int) error { calls++; return other }); !errors.Is(err, other) || calls != 1 {
		t.Errorf("another error: err %v after %d starts, want it at once", err, calls)
	}

	calls = 0
	if err := retryOnAddressInUse(4, func(int) error { calls++; return errAddressInUse }); !errors.Is(err, errAddressInUse) || calls != 4 {
		t.Errorf("a port that is always taken: err %v after %d starts, want 4 and the error", err, calls)
	}
	if err := retryOnAddressInUse(4, func(int) error { return nil }); err != nil {
		t.Errorf("a start that works: %v", err)
	}
}

func TestTheLogOfATraefikThatCouldNotBindSaysSo(t *testing.T) {
	for log, want := range map[string]bool{
		`time="..." level=error msg="error while building entryPoint web: error preparing server: error opening listener: listen tcp4 10.0.0.5:34567: bind: address already in use"`: true,
		"listen tcp 0.0.0.0:80: bind: Address already in use": true,
		"level=info msg=\"Configuration loaded\"":             false,
		"":                                false,
		"the address is in use by nobody": false,
	} {
		if got := logSaysAddressInUse(log); got != want {
			t.Errorf("%q: %v, want %v", log, got, want)
		}
	}
}
