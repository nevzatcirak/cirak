package main

// ADR-042 M1.1 (task #2240): the Bridge's half of the machines' link, behind two guarded keys. `machines.listen` is a loopback address and port; `machines.registry_file` is the private file of the
// machines it lets in (a key provisioned by hand: there is no pairing yet). Both unset: nothing is opened and the Bridge is byte for byte what it was. Nothing in the Bridge asks a machine for
// anything yet: the hub is the listener and the two calls (Call, OpenRun) that a later slice wires to the scheduler.

import (
	"errors"
	"log"
	"os"
	"path/filepath"

	"github.com/nevzatcirak/cirak/internal/machine"
	"github.com/nevzatcirak/cirak/internal/owner"
	"github.com/nevzatcirak/cirak/internal/projects"
)

const (
	envMachinesListen   = "CIRAK_MACHINES_LISTEN"
	envMachinesRegistry = "CIRAK_MACHINES_REGISTRY_FILE"
	// ADR-042 M1.2b (task #2300): the three keys of pairing
	envMachinesServerKey  = "CIRAK_MACHINES_SERVER_KEY_FILE"
	envMachinesHost       = "CIRAK_MACHINES_HOST"
	envMachinesPairSocket = "CIRAK_MACHINES_PAIR_SOCKET"
)

// machinesPlan is what the keys say, checked: the registry the hub reads, and, with pairing (ADR-042 M1.2b), the file registry that an approval writes, the server key, the host name of the join
// command and the pair socket's path.
type machinesPlan struct {
	reg    machine.Registry
	file   *machine.FileRegistry // pairing only; nil before the registry file exists and create is false
	key    *machine.ServerKey    // pairing only; nil before the key file exists and create is false
	host   string
	socket string
	pair   bool
}

// pairingKeysSet says whether any of the three pairing keys is set: then all of them must be.
func pairingKeysSet(env func(string) string) bool {
	return env(envMachinesServerKey) != "" || env(envMachinesHost) != "" || env(envMachinesPairSocket) != ""
}

// machinesCheck says what is wrong with the keys, or "" when they are fine or all unset. Used by the start and by `cirak config check`. It makes no file.
func machinesCheck(env func(string) string) (machine.Registry, string, string) {
	p, key, msg := machinesPlanOf(env, false)
	return p.reg, key, msg
}

// machinesPlanOf is machinesCheck with the plan; create makes the server key and the registry file that pairing needs when they do not exist (the start does, the check never does).
func machinesPlanOf(env func(string) string, create bool) (machinesPlan, string, string) {
	listen, file := env(envMachinesListen), env(envMachinesRegistry)
	if listen == "" && file == "" && !pairingKeysSet(env) {
		return machinesPlan{}, "", ""
	}
	if listen == "" {
		if file == "" {
			return machinesPlan{}, "machines.listen", "the pairing keys are set but machines.listen is not"
		}
		return machinesPlan{}, "machines.listen", "machines.registry_file is set but machines.listen is not"
	}
	if _, err := machine.ListenAddr(listen); err != nil {
		return machinesPlan{}, "machines.listen", "must be a loopback IP address and a port (" + err.Error() + "): this release has no TLS and listens on loopback only"
	}
	if file == "" {
		return machinesPlan{}, "machines.registry_file", "machines.listen is set but machines.registry_file is not: nobody could connect"
	}
	if !pairingKeysSet(env) {
		reg, err := machine.LoadRegistry(file)
		if err != nil {
			return machinesPlan{}, "machines.registry_file", err.Error()
		}
		return machinesPlan{reg: reg}, "", ""
	}
	return pairingPlan(env, listen, file, create)
}

// pairingPlan checks the three pairing keys (all of them, or none), and opens the two files they name.
func pairingPlan(env func(string) string, listen, file string, create bool) (machinesPlan, string, string) {
	keyFile, host, sock := env(envMachinesServerKey), env(envMachinesHost), env(envMachinesPairSocket)
	for _, k := range []struct{ v, name string }{{keyFile, "machines.server_key_file"}, {host, "machines.host"}, {sock, "machines.pair_socket"}} {
		if k.v == "" {
			return machinesPlan{}, k.name, k.name + " is not set: pairing needs machines.server_key_file, machines.host and machines.pair_socket together"
		}
	}
	if !machine.ValidJoinHost(host) {
		return machinesPlan{}, "machines.host", "must be the name (and port, if it has one) that the join command carries: letters, digits, dots, dashes and a port, no scheme and no path"
	}
	for name, p := range map[string]string{"machines.server_key_file": keyFile, "machines.pair_socket": sock} {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p {
			return machinesPlan{}, name, "must be an absolute, clean path"
		}
	}
	if sock == keyFile || sock == file || keyFile == file {
		return machinesPlan{}, "machines.pair_socket", "the server key, the registry and the pair socket are three different paths"
	}
	if other := sharedSocket(env, envMachinesPairSocket); other != "" { // FIX-2308: every socket key of the schema, not a list written by hand
		return machinesPlan{}, "machines.pair_socket", "must not be another socket of the Bridge (" + other + "): the pairing surface never shares one"
	}
	plan := machinesPlan{host: host, socket: sock, pair: true}
	if _, err := os.Lstat(keyFile); err == nil || create {
		k, err := machine.LoadServerKey(keyFile, create)
		if err != nil {
			return machinesPlan{}, "machines.server_key_file", err.Error()
		}
		plan.key = k
	} else if err := projects.CheckCredentialDir(keyFile, "machines.server_key_file"); err != nil {
		return machinesPlan{}, "machines.server_key_file", err.Error()
	}
	if _, err := os.Lstat(file); err == nil || create {
		r, err := machine.OpenFileRegistry(file, create)
		if err != nil {
			return machinesPlan{}, "machines.registry_file", err.Error()
		}
		plan.file, plan.reg = r, r
	} else if err := projects.CheckCredentialDir(file, "machines.registry_file"); err != nil {
		return machinesPlan{}, "machines.registry_file", err.Error()
	}
	return plan, "", ""
}

// checkMachines is the `cirak config check` rule of the two keys.
func checkMachines(rep *report, env func(string) string, uid int) {
	if env(envMachinesListen) == "" && env(envMachinesRegistry) == "" && !pairingKeysSet(env) {
		return
	}
	p, key, msg := machinesPlanOf(env, false)
	if msg != "" {
		rep.refuse("%s: %s", key, msg)
		return
	}
	if p.pair {
		rep.ok("machines: the loopback listener, the registry, the server key, the host name and the pair socket are valid (nothing is switched on or made by the check)")
		return
	}
	rep.ok("machines: the loopback listener and the registry of machines are valid (nothing is switched on by the check)")
}

// machineHub is what main holds: the hub and, with pairing, the pair socket; both closed at the end.
type machineHub struct {
	h    *machine.Hub
	sock *pairSocket
	addr string // the address the listener bound (a test dials it)
}

// Close stops the pair socket, then the listener. Safe on nil.
func (m *machineHub) Close() {
	if m != nil {
		m.sock.Close()
		m.h.Close()
	}
}

// openMachineHub starts the loopback listener when machines.listen is set, and with the three pairing keys the pairing routes and the pair socket. A read-only process opens none. A bad key is an
// error: the Bridge does not start with a half switched on link.
func openMachineHub(env func(string) string, readOnly bool) (*machineHub, error) {
	if env(envMachinesListen) == "" && env(envMachinesRegistry) == "" && !pairingKeysSet(env) {
		return nil, nil
	}
	if readOnly {
		// not an error (this process uses no key), but the same refusal `cirak config check` gives is said, so a wrong pair is not silent until the first writing start (review #2248 P3-12)
		if _, key, msg := machinesPlanOf(env, false); msg != "" {
			log.Printf("machines: %s: %s (a read-only process opens no listener; `cirak config check` refuses this)", key, msg)
		} else {
			log.Printf("machines.listen ignored: a read-only process opens no listener")
		}
		return nil, nil
	}
	plan, key, msg := machinesPlanOf(env, true)
	if msg != "" {
		return nil, errors.New(key + ": " + msg)
	}
	h := machine.NewHub(plan.reg, func(event, mach, detail string) {
		log.Printf("machine audit: event=%s machine=%s detail=%s %s=%s", event, mach, detail, owner.Key, owner.Fixed)
	})
	var sock *pairSocket
	if plan.pair {
		p, err := h.EnablePairing(plan.key, plan.file, plan.host)
		if err != nil {
			h.Close() // FIX-2308 (#2321 P3-4): the pairing the hub was given is ended on every refusal after it
			return nil, errors.New("machines.registry_file: " + err.Error())
		}
		if sock, err = openPairSocket(plan.socket, &pairService{p: p, host: plan.host, serverKey: plan.key.Fingerprint()}); err != nil {
			h.Close()
			return nil, errors.New("machines.pair_socket: " + err.Error())
		}
	}
	addr, err := h.Serve(env(envMachinesListen))
	if err != nil {
		sock.Close()
		h.Close()
		return nil, errors.New("machines.listen: " + err.Error())
	}
	log.Printf("machines listener (ADR-042 M1.1, loopback only, no TLS) on %s", addr)
	if sock != nil {
		log.Printf("machines pairing (ADR-042 M1.2b): the join routes are on; the pair socket is %s", plan.socket)
	}
	return &machineHub{h: h, sock: sock, addr: addr}, nil
}
