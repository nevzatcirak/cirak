package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/oauthstore"
)

// ADR-039 S1 (as amended by A1): `cirak oauth client|list|revoke|unlock`, the commands that need no running Bridge. They work on the grant store file only. `cirak oauth pair` (S2, oauthpair.go)
// is the other kind: it talks to the running Bridge over the admin socket. The store path and the owner of the file commands stay flags.

const oauthUsage = `usage: cirak oauth <client|list|revoke|unlock> --store <file> --owner <name> [options]
       cirak oauth pair [--socket <path>] [<fingerprint>]

  client --redirect <uri> [--redirect <uri>]   register a confidential client; prints its id and its secret ONCE (only a hash is kept); https or loopback URIs only
  client --delete <client-id>                  retire a client (a leaked secret) and revoke every grant of it
  list                                         grants: id, owner, client, times and live|expired|revoked (never a token or a hash)
  revoke <grant-id>                            end one grant; a running Bridge sees it on its next request
  unlock                                       clear the lockout of /authorize (three invalidated pairing codes within an hour)
  pair [<fingerprint>]                         (the running Bridge, over the admin socket) list the waiting authorization requests, or print the pairing code of the one with that fingerprint

Options come before the grant id. --store is the absolute path of the grant store (0600, in a directory only you can write); --owner is the principal the grants belong to.
`

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

// runOAuth is the `oauth` command. Exit codes: 0 done, 1 refused or failed, 2 usage error.
func runOAuth(args []string, stdout, stderr io.Writer, now func() time.Time) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(stdout, oauthUsage)
		return 0
	}
	sub := args[0]
	if sub == "pair" { // the Bridge's memory, over the admin socket: no store file, no owner
		return runOAuthPair(args[1:], os.Getenv, adminConfigSocket(os.Getenv), admin.Call, stdout, stderr)
	}
	fs := flag.NewFlagSet("oauth "+sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	store := fs.String("store", "", "absolute path of the grant store")
	owner := fs.String("owner", "", "the principal the grants belong to")
	var redirects multiFlag
	var del string
	if sub == "client" {
		fs.Var(&redirects, "redirect", "an exact redirect URI of the client (repeatable)")
		fs.StringVar(&del, "delete", "", "retire the client with this id and revoke its grants")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if *store == "" || *owner == "" {
		fmt.Fprintln(stderr, "oauth: --store and --owner are required")
		return 2
	}
	s, err := oauthstore.Open(*store, []string{*owner}, oauthstore.WithClock(now))
	if err != nil {
		fmt.Fprintln(stderr, "oauth:", err)
		if errors.Is(err, oauthstore.ErrNoOwner) { // the store's sentence is about the configuration, which these commands do not read
			fmt.Fprintln(stderr, "oauth: --owner must be the Bridge's server.principal (CIRAK_PRINCIPAL), the owner the grants were made for")
		}
		return 1
	}
	switch sub {
	case "client":
		if del != "" {
			if fs.NArg() != 0 || len(redirects) != 0 {
				fmt.Fprintln(stderr, "oauth client --delete: give the client id and nothing else")
				return 2
			}
			if err := s.DeleteClient(del); err != nil {
				fmt.Fprintln(stderr, "oauth client --delete:", err)
				return 1
			}
			fmt.Fprintln(stdout, "client deleted and its grants revoked:", del)
			return 0
		}
		if fs.NArg() != 0 || len(redirects) == 0 {
			fmt.Fprintln(stderr, "oauth client: give at least one --redirect and no other argument")
			return 2
		}
		id, secret, err := s.CreateClient(redirects)
		if err != nil {
			fmt.Fprintln(stderr, "oauth client:", err)
			return 1
		}
		fmt.Fprintf(stdout, "client id:     %s\nclient secret: %s\n(the secret is shown once; only its hash is kept. Paste both into the connector's \"Your own OAuth client\".)\n", id, secret)
	case "list":
		gs, err := s.List()
		if err != nil {
			fmt.Fprintln(stderr, "oauth list:", err)
			return 1
		}
		at := now()
		for _, g := range gs {
			// ids, owner, client and times and the state, never a token, a hash or a secret (ADR-039 A1 section 1, S5)
			state := "live"
			switch {
			case g.Revoked:
				state = "revoked"
			case !at.Before(g.IdleExpires) || !at.Before(g.AbsExpires):
				state = "expired"
			}
			fmt.Fprintf(stdout, "%s owner=%s client=%s created=%s last_used=%s idle_ends=%s ends=%s %s\n", g.ID, g.Owner, g.ClientID, g.Created.Format(time.RFC3339), g.LastUsed.Format(time.RFC3339),
				g.IdleExpires.Format(time.RFC3339), g.AbsExpires.Format(time.RFC3339), state)
		}
	case "revoke":
		if fs.NArg() != 1 {
			fmt.Fprintln(stderr, "oauth revoke: give one grant id")
			return 2
		}
		id := fs.Arg(0)
		gs, err := s.List()
		if err != nil {
			fmt.Fprintln(stderr, "oauth revoke:", err)
			return 1
		}
		var found *oauthstore.GrantInfo
		for i := range gs {
			if gs[i].ID == id {
				found = &gs[i]
			}
		}
		if found != nil && found.Revoked {
			fmt.Fprintf(stdout, "already revoked %s\n", id)
			return 0
		}
		if err := s.Revoke(id); err != nil {
			fmt.Fprintln(stderr, "oauth revoke:", err)
			return 1
		}
		if found == nil { // made by another process between the listing and the revoke
			fmt.Fprintf(stdout, "revoked %s; a running Bridge refuses its tokens on its next request\n", id)
			return 0
		}
		fmt.Fprintf(stdout, "revoked %s owner=%s client=%s; a running Bridge refuses its tokens on its next request\n", id, found.Owner, found.ClientID)
	case "unlock":
		if err := s.Unlock(); err != nil {
			fmt.Fprintln(stderr, "oauth unlock:", err)
			return 1
		}
		fmt.Fprintln(stdout, "/authorize unlocked")
	default:
		fmt.Fprintf(stderr, "oauth: unknown command %q\n%s", sub, oauthUsage)
		return 2
	}
	return 0
}
