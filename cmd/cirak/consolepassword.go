package main

import (
	"flag"
	"fmt"

	"github.com/nevzatcirak/cirak/internal/console"
	"github.com/nevzatcirak/cirak/internal/passauth"
)

// FIRST-LOGIN (D188, ADR-031 A5): `cirak console password` is what a person with a shell does about the console's password sign-in: print the setup code again, or reset (delete the
// password, end every session, make a new code). It reads the same effective configuration as `cirak console serve`, acts on the files at once (a running console reads them at each
// request) and never prints a password or a hash.

const consolePasswordUsage = `usage: cirak console password code  [--config path]   print the one-time setup code again (only while no password is set)
       cirak console password reset [--config path]   delete the password, sign everybody out and print a new setup code
`

func runConsolePassword(args []string, d consoleDeps) int {
	if len(args) == 0 || (args[0] != "code" && args[0] != "reset") {
		fmt.Fprint(d.stderr, consolePasswordUsage)
		return 2
	}
	sub := args[0]
	fs := flag.NewFlagSet("console password "+sub, flag.ContinueOnError)
	fs.SetOutput(d.stderr)
	fs.Usage = func() { fmt.Fprint(d.stderr, consolePasswordUsage) }
	cfgPath := fs.String("config", "", "path of the config file (it must exist)")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 {
		return 2
	}
	if d.uid == 0 {
		fmt.Fprintln(d.stderr, "cirak console password: run it as the service user, not as root (a file written by root cannot be read by the console)")
		return 1
	}
	loaded, err := loadEffective(serveFlags{config: *cfgPath}, d.env, d.uid, d.home)
	if err != nil {
		fmt.Fprintf(d.stderr, "cirak console password: %v\n", err)
		return 1
	}
	cfg, err := console.ConfigFromEnv(loaded.res.Get)
	if err != nil {
		fmt.Fprintf(d.stderr, "cirak console password: %v\n", err)
		return 1
	}
	if cfg.PasswordDir == "" {
		fmt.Fprintln(d.stderr, "cirak console password: console.password_dir is not set; this console has no password sign-in")
		return 1
	}
	s, err := passauth.Open(passauth.Options{Dir: cfg.PasswordDir})
	if err != nil {
		fmt.Fprintf(d.stderr, "cirak console password: %v\n", err)
		return 1
	}
	switch sub {
	case "code":
		c, err := s.Code()
		if err != nil {
			fmt.Fprintln(d.stderr, "cirak console password: there is no setup code: a password is set (run `cirak console password reset` to start again), or the console has not started yet")
			return 1
		}
		fmt.Fprintln(d.stdout, c)
	case "reset":
		c, err := s.Reset()
		if err != nil {
			fmt.Fprintf(d.stderr, "cirak console password: %v\n", err)
			return 1
		}
		fmt.Fprintln(d.stdout, "The password is deleted and everybody is signed out. The new setup code:")
		fmt.Fprintln(d.stdout, c)
	}
	return 0
}
