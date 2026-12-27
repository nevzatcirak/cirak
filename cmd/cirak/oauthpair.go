package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/admin"
)

// ADR-039 S2: `cirak oauth pair`, the operator's half of the consent. It talks to the running Bridge over the admin socket (the pending requests and the pairing key live in its memory),
// never to the store file.

const oauthPairUsage = `usage: cirak oauth pair [--socket <path>] [<fingerprint>]
       cirak oauth pair [--socket <path>] --drop <fingerprint>

  (no argument)   list the authorization requests the Bridge is holding: id, fingerprint, client, redirect, expiry
  <fingerprint>   print the pairing code of the request whose fingerprint (the 8 characters on the consent page) is given
  --drop <fp>     end the waiting request(s) with that fingerprint at once (a request nobody paired ends by itself after two minutes)

The code is shown once, works once, belongs to that one request and ends with it (ten minutes after the request began, at the latest). Type it into the consent page in the browser.
`

type oauthPairCaller func(ctx context.Context, socket string, req admin.Request) (admin.Response, error)

func runOAuthPair(args []string, env func(string) string, fromConfig func() (string, string, error), call oauthPairCaller, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("oauth pair", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, oauthPairUsage) }
	drop := fs.Bool("drop", false, "end the waiting request(s) with the given fingerprint instead of pairing it")
	socketFlag := fs.String("socket", "", "admin socket path (default: CIRAK_ADMIN_SOCKET, then writer.admin_socket of the configuration)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 1 || *drop && fs.NArg() != 1 {
		fmt.Fprint(stderr, oauthPairUsage)
		return 2
	}
	socket, tried := resolveAdminSocket(*socketFlag, env, fromConfig)
	if socket == "" {
		fmt.Fprintf(stderr, "oauth pair: no admin socket: tried %s\n", tried)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	list, err := call(ctx, socket, admin.Request{Op: admin.OpOAuthPending})
	if err != nil {
		fmt.Fprintln(stderr, "oauth pair:", err)
		return 1
	}
	if list.Outcome != "ok" {
		fmt.Fprintln(stderr, "oauth pair: the Bridge does not serve authorization requests (auth.mode is bearer, or it is an older Bridge)")
		return 1
	}
	if fs.NArg() == 0 {
		if len(list.OAuthPending) == 0 {
			fmt.Fprintln(stdout, "no authorization request is waiting")
			return 0
		}
		for _, r := range list.OAuthPending {
			fmt.Fprintf(stdout, "%s  fingerprint=%s  client=%s  redirect=%s  expires=%s\n", r.ID, r.Fingerprint, r.ClientID, r.Redirect, r.ExpiresAt)
		}
		return 0
	}
	want := strings.ToUpper(strings.TrimSpace(fs.Arg(0)))
	var hit []admin.PendingRequest
	for _, r := range list.OAuthPending {
		if r.Fingerprint == want {
			hit = append(hit, r)
		}
	}
	if *drop {
		if len(hit) == 0 {
			fmt.Fprintln(stderr, "oauth pair: no waiting request has that fingerprint")
			return 1
		}
		for _, h := range hit {
			r, err := call(ctx, socket, admin.Request{Op: admin.OpOAuthDrop, RequestID: h.ID})
			if err != nil {
				fmt.Fprintln(stderr, "oauth pair:", err)
				return 1
			}
			if r.Outcome != "dropped" {
				msg := "refused"
				if r.Error != nil {
					msg = r.Error.Message
				}
				fmt.Fprintln(stderr, "oauth pair:", msg)
				return 1
			}
		}
		fmt.Fprintf(stdout, "dropped %d request(s) with fingerprint %s\n", len(hit), want)
		return 0
	}
	if len(hit) != 1 {
		if len(hit) == 0 {
			fmt.Fprintln(stderr, "oauth pair: no waiting request has that fingerprint")
		} else {
			fmt.Fprintln(stderr, "oauth pair: more than one waiting request has that fingerprint; wait for one to end")
		}
		return 1
	}
	r, err := call(ctx, socket, admin.Request{Op: admin.OpOAuthPair, RequestID: hit[0].ID})
	if err != nil {
		fmt.Fprintln(stderr, "oauth pair:", err)
		return 1
	}
	if r.Outcome != "paired" || r.PairingCode == "" {
		msg := "refused"
		if r.Error != nil {
			msg = r.Error.Message
		}
		fmt.Fprintln(stderr, "oauth pair:", msg)
		return 1
	}
	fmt.Fprintf(stdout, "pairing code for %s (client %s, redirect %s): %s\nType it into the consent page. It works once and ends with the request, ten minutes after the request began at the latest.\n", hit[0].Fingerprint, hit[0].ClientID, hit[0].Redirect, r.PairingCode)
	return 0
}
