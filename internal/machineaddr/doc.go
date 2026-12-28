// Package machineaddr is slice M1.3 of ADR-042 (section 14.7): the approval of a new address of a paired machine (sections 14.4 and 14.5),
// the `machine.address_*` audit lines, and the reading of the PROXY protocol header with its bounds and its trusted peers (section 14.6).
//
// It is a library with no caller in the running program: nothing here is switched on, it opens no listener, and no configuration key takes
// effect. Every number in Policy is the record's PROPOSAL (section 14, "proposed by this record, for the maintainer's yes"), not a decision;
// ProposedPolicy names them in one place so that a decision changes one value.
//
// The listener of M1.1 (built separately) is expected to use it like this, per connection, and nothing more:
//
//	br := bufio.NewReaderSize(conn, 512)
//	src, err := machineaddr.ReadProxy(br, conn.RemoteAddr(), trust) // before the TLS handshake, inside section 3's 10 seconds (the caller sets the deadline)
//	if err != nil { close the connection; the reason is ReasonOf(err) }
//	... the TLS handshake over br, the signature that proves the machine's key ...
//	d := gate.Admit(machineaddr.Attempt{Owner: ..., MachineID: ..., MachineName: ..., Addr: src.Addr(), Proven: ..., Paired: ...})
//	if d.Outcome != machineaddr.Admitted { close with the closed reason d.Reason: no work and no secret }
//	defer gate.End(d.Conn)
//
// What the caller owes (reviews #2256 and #2257, NITS-26): Owner, MachineID and MachineName come from the registry of paired machines, never from anything the machine
// sent (a `hello` included), or a key holder could name itself; an Owner or MachineID that is not the shape of a name is treated as unpaired. The audit lines are queued
// inside each call and written after the lock is released, so the order of the lines of different goroutines is not the order of their decisions: a reader that needs an
// order uses the times, not the position.
//
// The two seams the listener depends on are the function ReadProxy and the interface Admitter, which *Approvals implements.
package machineaddr
