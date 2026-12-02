package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"os"

	"github.com/nevzatcirak/cirak/internal/console"
)

// ADR-031 S1: `cirak console serve` runs the console gate, a separate process of the same binary. It reads the console.*
// keys through the same effective configuration as the daemon (flag, environment, file), refuses to start on any gap
// (invariant 3), and never prints a secret: the gate secret is only ever a file reference.

const consoleUsage = "usage: cirak console serve [--config path]\n\nRuns the ADR-031 gate: TLS on console.listen, the shared secret and the identity pair, in front of the dashboard\nsocket (console.socket). Every setting is a console.* key (CIRAK_CONSOLE_* names); secrets are file references.\n"

// consoleServer is the part of console.Server the command needs (a fake in the tests).
type consoleServer interface {
	Addr() string
	Listen() (net.Listener, error)
	Serve(context.Context, net.Listener) error
}

type consoleDeps struct {
	ctx            context.Context
	env            func(string) string // the process environment after the ADR-026 conflict rule
	uid            uint32              // the service user: owner of the secret file
	home           func() (string, error)
	open           func(console.Config, uint32) (consoleServer, error)
	stdout, stderr io.Writer
}

func productionConsoleDeps(ctx context.Context, env func(string) string, stdout, stderr io.Writer) consoleDeps {
	return consoleDeps{ctx: ctx, env: env, uid: uint32(os.Geteuid()), home: processHome, stdout: stdout, stderr: stderr,
		open: func(c console.Config, uid uint32) (consoleServer, error) { return console.Open(c, uid) }}
}

func runConsole(args []string, d consoleDeps) int {
	if len(args) == 0 || args[0] != "serve" {
		fmt.Fprint(d.stderr, consoleUsage)
		return 2
	}
	fs := flag.NewFlagSet("console serve", flag.ContinueOnError)
	fs.SetOutput(d.stderr)
	fs.Usage = func() { fmt.Fprint(d.stderr, consoleUsage) }
	cfgPath := fs.String("config", "", "path of the config file (it must exist)")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprint(d.stderr, consoleUsage)
		return 2
	}
	loaded, err := loadEffective(serveFlags{config: *cfgPath}, d.env, d.uid, d.home)
	if err != nil {
		fmt.Fprintf(d.stderr, "cirak console: %v\n", err)
		return 1
	}
	fmt.Fprintln(d.stdout, loaded.describePath())
	if u := loaded.res.SortedUnresolved(); len(u) > 0 {
		fmt.Fprintf(d.stderr, "cirak console: config key %s names a systemd credential but CREDENTIALS_DIRECTORY is not set\n", u[0])
		return 1
	}
	cfg, err := console.ConfigFromEnv(loaded.res.Get)
	if err == nil {
		err = cfg.Validate()
	}
	if err != nil {
		fmt.Fprintf(d.stderr, "cirak console: refusing to start: %v\n", err)
		return 1
	}
	srv, err := d.open(cfg, d.uid)
	if err != nil {
		fmt.Fprintf(d.stderr, "cirak console: refusing to start: %v\n", err)
		return 1
	}
	ln, err := srv.Listen()
	if err != nil {
		fmt.Fprintf(d.stderr, "cirak console: %v\n", err)
		return 1
	}
	fmt.Fprintf(d.stdout, "console gate listening on %s (TLS only) in front of the dashboard socket\n", srv.Addr())
	if err := srv.Serve(d.ctx, ln); err != nil {
		fmt.Fprintf(d.stderr, "cirak console: %v\n", err)
		return 1
	}
	return 0
}
