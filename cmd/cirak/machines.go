package main

// ADR-042 M1.1 (task #2240): the Bridge's half of the machines' link, behind two guarded keys. `machines.listen` is a loopback address and port; `machines.registry_file` is the private file of the
// machines it lets in (a key provisioned by hand: there is no pairing yet). Both unset: nothing is opened and the Bridge is byte for byte what it was. Nothing in the Bridge asks a machine for
// anything yet: the hub is the listener and the two calls (Call, OpenRun) that a later slice wires to the scheduler.

import (
	"errors"
	"log"

	"github.com/nevzatcirak/cirak/internal/machine"
	"github.com/nevzatcirak/cirak/internal/owner"
)

const (
	envMachinesListen   = "CIRAK_MACHINES_LISTEN"
	envMachinesRegistry = "CIRAK_MACHINES_REGISTRY_FILE"
)

// machinesCheck says what is wrong with the two keys, or "" when they are fine or both unset. Used by the start and by `cirak config check`.
func machinesCheck(env func(string) string) (machine.Registry, string, string) {
	listen, file := env(envMachinesListen), env(envMachinesRegistry)
	if listen == "" && file == "" {
		return nil, "", ""
	}
	if listen == "" {
		return nil, "machines.listen", "machines.registry_file is set but machines.listen is not"
	}
	addr, err := machine.ListenAddr(listen)
	if err != nil {
		return nil, "machines.listen", "must be a loopback IP address and a port (" + err.Error() + "): this release has no TLS and listens on loopback only"
	}
	if file == "" {
		return nil, "machines.registry_file", "machines.listen is set but machines.registry_file is not: nobody could connect"
	}
	reg, err := machine.LoadRegistry(file)
	if err != nil {
		return nil, "machines.registry_file", err.Error()
	}
	_ = addr
	return reg, "", ""
}

// checkMachines is the `cirak config check` rule of the two keys.
func checkMachines(rep *report, env func(string) string, uid int) {
	if env(envMachinesListen) == "" && env(envMachinesRegistry) == "" {
		return
	}
	if _, key, msg := machinesCheck(env); msg != "" {
		rep.refuse("%s: %s", key, msg)
		return
	}
	rep.ok("machines: the loopback listener and the registry of machines are valid (nothing is switched on by the check)")
}

// machineHub is what main holds: the hub, closed at the end.
type machineHub struct{ h *machine.Hub }

// Close stops the listener. Safe on nil.
func (m *machineHub) Close() {
	if m != nil {
		m.h.Close()
	}
}

// openMachineHub starts the loopback listener when machines.listen is set. A read-only process opens none. A bad key is an error: the Bridge does not start with a half switched on link.
func openMachineHub(env func(string) string, readOnly bool) (*machineHub, error) {
	if env(envMachinesListen) == "" && env(envMachinesRegistry) == "" {
		return nil, nil
	}
	reg, key, msg := machinesCheck(env)
	if readOnly {
		// not an error (this process uses neither key), but the same refusal `cirak config check` gives is said, so a wrong pair is not silent until the first writing start (review #2248 P3-12)
		if msg != "" {
			log.Printf("machines: %s: %s (a read-only process opens no listener; `cirak config check` refuses this)", key, msg)
		} else {
			log.Printf("machines.listen ignored: a read-only process opens no listener")
		}
		return nil, nil
	}
	if msg != "" {
		return nil, errors.New(key + ": " + msg)
	}
	h := machine.NewHub(reg, func(event, mach, detail string) {
		log.Printf("machine audit: event=%s machine=%s detail=%s %s=%s", event, mach, detail, owner.Key, owner.Fixed)
	})
	addr, err := h.Serve(env(envMachinesListen))
	if err != nil {
		return nil, errors.New("machines.listen: " + err.Error())
	}
	log.Printf("machines listener (ADR-042 M1.1, loopback only, no TLS) on %s", addr)
	return &machineHub{h: h}, nil
}
