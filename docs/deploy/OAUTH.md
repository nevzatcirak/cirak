# OAuth for the claude.ai connector: the change-over, one command per step

**Experimental, off by default.** The static token does the same job and is the main way; this has never been tried against claude.ai, and there is no approval page in the console yet. What is missing is in [the README](../../README.md#experimental-off-by-default).

`auth.mode` has three values. **`bearer` is the default and stays exactly what it was**: one static token in the connector's header. **`both`** accepts that token **or** an OAuth access token, so the two connectors can run side by side. **`oauth`** accepts access tokens only; the static token is refused.

Everything here is a command you run as the **service user** on the Bridge's host. A block names the one command of the step, and what you should see after it. The whole path has not been tried against claude.ai from start to end yet ([notes for developers](../internal/OAUTH.md)).

Fixed values used below (change them to yours):

- the store: `/var/lib/cirak/oauth.json` (`auth.oauth_store`), in a directory only the service user can write (`0700`);
- the owner: the Bridge's `server.principal`, here `me`;
- the redirect: `https://claude.ai/api/mcp/auth_callback` (the only one the hosted claude.ai apps use);
- the Bridge must be in **remote mode** with **your own host and certificate** (`server.public_origin`, TLS). A Cloudflare quick tunnel is refused by `cirak connect --tunnel` in `oauth` mode: its address changes at every start, and an OAuth grant is bound to the address it was made for (`resource` is the origin and `/mcp`).

## 0. Where you are

```sh
cirak config check
```

Expect `result: clean` (or the warnings below). In `bearer` the output is the same as before OAuth came: no line names OAuth.

## 1. From `bearer` to `both`

1. Make the store's directory (once):

   ```sh
   install -d -m 0700 /var/lib/cirak
   ```

2. Set the two keys in the config file (`auth.mode`, `auth.oauth_store`; the guarded keys of the schema) to:

   ```json
   "auth": { "mode": "both", "oauth_store": "/var/lib/cirak/oauth.json" }
   ```

3. Check it:

   ```sh
   cirak config check
   ```

   Expect `auth.mode=both: /mcp takes the static token or an OAuth access token` and a warning `oauth store: no store file yet`. The static token keeps working: nothing breaks. **Run it as the service user.** Run as another user, `config check` cannot see a corrupt store file or one that another user owns, and it can exit 0 for a store the Bridge would refuse to start with; a host script that swaps a configuration in when `config check` exits 0 must run it as the service user too.

4. Register the connector's client (it prints its id and secret **once**; only a hash is kept):

   ```sh
   cirak oauth client --store /var/lib/cirak/oauth.json --owner me --redirect https://claude.ai/api/mcp/auth_callback
   ```

5. Restart the Bridge so that it opens the store:

   ```sh
   cirak restart
   ```

6. Add the connector in claude.ai: Settings, Connectors, add a custom connector with your `https://<host>/mcp`, **"Your own OAuth client"**, and the id and secret of step 4. claude.ai opens the consent page of your Bridge. **Do not type anything yet.**

7. List the waiting request (its fingerprint is on the consent page too; check that they are the same):

   ```sh
   cirak oauth pair
   ```

8. Print its pairing code (shown once, never logged), then type it into the consent page:

   ```sh
   cirak oauth pair <fingerprint>
   ```

   Three wrong tries on one code kill that request; three killed codes within an hour lock `/authorize` (`cirak oauth unlock`, below).

9. Look at what you made:

   ```sh
   cirak oauth list --store /var/lib/cirak/oauth.json --owner me
   ```

   One line per grant: `gnt_… owner=me client=cli_… created=… last_used=… idle_ends=… ends=… live`. **No token and no hash is ever printed.** A grant lives 30 days idle and 90 days at most (`ends`); access tokens last one hour and are renewed by the refresh.

10. Check the Bridge:

    ```sh
    cirak doctor
    ```

    Expect `oauth store: 1 client(s), 1 live grant(s)`. In `both` the doctor's token lines say that a rotation stops only the static token.

Stay in `both` while you watch: the audit shows `oauth_token` lines with `refreshed` (about once an hour while claude.ai is in use). Wait until you have seen a week of refreshes before the next step.

## 2. From `both` to `oauth`

1. In the config file set `"mode": "oauth"` and **remove** `token.file` (or `token.credential`) and `token.expires` **from the config**. **Keep the token file on the host** (step 4 says why).
2. Check it:

   ```sh
   cirak config check
   ```

   Expect `auth.mode=oauth: /mcp takes OAuth access tokens only; the static token is refused`, `token: not used`, and **no** `token.file is still set` warning. A leftover token is named (never read) with a warning, because it opens nothing in this mode.
3. Restart:

   ```sh
   cirak restart
   ```

4. Delete the old header connector in claude.ai. **Keep the token file on the host, unused, and do not delete it yet**: `cirak token rotate` (the way back, section 3) works only from a token file that the config names, and the file is the one thing that makes the way back one command. The old token opens nothing in `oauth` (the static token is refused), so keeping the file costs nothing, but it is still a secret: it stays `0600` in its private directory. Delete it only when you have decided not to go back, after the week in `oauth` has passed.
5. Check:

   ```sh
   cirak doctor
   ```

   Expect `token deadline: not used (auth.mode=oauth has no static token)` and your live grant.

`oauth` with **no live grant** answers `401` to everything on `/mcp`: the check warns `no live grant: nothing can reach /mcp` until a connector is paired.

## 3. Back: `oauth` to `both` to `bearer`

1. To `both`. `cirak token rotate` needs a token file that the config names, and it only looks at the file (it never reads it), so:
   1. Set `"mode": "both"` and put `token.file` back in the config, naming the file you kept in section 2. If you deleted it, make an empty one at the same path first (it is never used as a token): `install -m 0600 /dev/null <the old token.file path>` (in the same private directory).
   2. Make the new token and its deadline (it writes a new file next to the old one and points `token.file` and `token.expires` at it; the deadline is **168 hours** from now, or `limits.token_max_lifetime` when that is smaller, and the header connector stops working after it, so rotate again before then):

      ```sh
      cirak token rotate
      ```

   3. Restart, then re-add the header connector in claude.ai with the new token (`cirak connect --show-token` on a terminal shows it):

      ```sh
      cirak restart
      ```
2. To `bearer` (today's behaviour): set `"mode": "bearer"` (or remove `auth.mode`), then:

   ```sh
   cirak restart
   ```

   The grant store is left in place and ignored (no store file is opened in `bearer`). Delete the OAuth connector in claude.ai.

## 4. Day to day

| What | Command |
|---|---|
| Who has a grant | `cirak oauth list --store <file> --owner <name>` |
| End one grant (a lost laptop, a doubt). A running Bridge refuses its tokens on the next request, no restart | `cirak oauth revoke --store <file> --owner <name> <grant-id>` |
| A leaked client secret: retire the client and revoke every grant of it | `cirak oauth client --delete <client-id> --store <file> --owner <name>` |
| `/authorize` answers 429 (three pairing codes were invalidated within an hour) | `cirak oauth unlock --store <file> --owner <name>` |
| The whole picture and its warnings | `cirak config check`, `cirak doctor` |

`config check` and `doctor` in `both` and `oauth` say, in this order: the mode, a leftover static token (in `oauth`), whether the store is private (a file of the service user, `0600`, in a directory others cannot write; otherwise the Bridge does not start, and a running one answers `503`; `config check` REFUSES it, exit 2), the store's counts (clients, live, expired and revoked grants, the date the next one ends), a locked `/authorize`, and, in `oauth`, no client or no live grant. They show **numbers only**: never a grant id, a client id, a token, a hash or a secret.

Run `cirak config check` as the service user: another user can see that the store is private but cannot read what is in it (the check says so).

## 5. What is not here

- No DCR and no CIMD: the client is the one `cirak oauth client` made.
- No page in the console for the grants, and no approval in the console yet: `cirak oauth pair` is the way.
- What claude.ai does when a refresh fails, and the token lifetimes it applies, have not been seen yet.
