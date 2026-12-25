//go:build linux

package wsrun

import (
	"os"
	"os/signal"
	"syscall"
	"time"
)

// ADR-038 7.3 (IDLE-MAIN, D118): `cirak-ws-run idle` is the main process of a workspace's container. The provider names it as the container's command, so no image has to have a
// long-lived one (a Debian image's own `bash` ends at once without a terminal). It takes no argument, reads nothing, prints nothing and runs nothing. It is PID 1 of the container:
// it reaps every process that is reparented to it (an orphan of a run, a code-server, a relay) so that no zombie of the workspace stays; it ends at once with 0 on SIGTERM and
// SIGINT (a stop); every other signal is ignored, as PID 1 does by default.

// idleReapEvery is the backstop of the reaper: SIGCHLD is the trigger, a coalesced signal is never lost to a pass that runs anyway.
const idleReapEvery = time.Second

func idle(argv []string, o Options) int {
	if len(argv) != 1 {
		return refuse(o)
	}
	// PR_SET_CHILD_SUBREAPER = 36: where the wrapper is not PID 1 (a daemon that runs its own init), an orphaned descendant still comes here. A refusal changes nothing: as PID 1 it reaps anyway.
	_, _, _ = syscall.RawSyscall(syscall.SYS_PRCTL, 36, 1, 0)
	// as PID 1 the kernel drops a signal that has no handler; where the wrapper is not PID 1 the default would end it, so the ones a stop does not use are ignored by name
	signal.Ignore(syscall.SIGHUP, syscall.SIGQUIT, syscall.SIGUSR1, syscall.SIGUSR2, syscall.SIGPIPE, syscall.SIGALRM)
	sig := make(chan os.Signal, 8)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT, syscall.SIGCHLD)
	defer signal.Stop(sig)
	if o.IdleReady != nil {
		o.IdleReady()
	}
	tick := time.NewTicker(idleReapEvery)
	defer tick.Stop()
	for {
		reapAll()
		select {
		case s := <-sig:
			if s == syscall.SIGTERM || s == syscall.SIGINT {
				reapAll()
				return 0
			}
		case <-tick.C:
		}
	}
}

// reapAll collects every child that has ended, without waiting for one that has not.
func reapAll() {
	for {
		var ws syscall.WaitStatus
		pid, err := syscall.Wait4(-1, &ws, syscall.WNOHANG, nil)
		if err == syscall.EINTR {
			continue
		}
		if err != nil || pid <= 0 {
			return
		}
	}
}
