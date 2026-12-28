# Signing in to the console with Keycloak

A guide for the person who runs the console and wants to sign in with their own Keycloak, using the terminal as little as possible (LOGIN-KEYCLOAK, rc.26). It is one action per step, with what you should see after it and what to do when you do not.

> **Read this first: what has and has not been tried.**
> - **It was rehearsed once against a real Keycloak container, but not through Keycloak's own screens.** In CI (task #2303: `internal/console/keycloak_ci_test.go`, Keycloak 26.8.4 from the official image pinned by digest, run 52295287848) the realm, the client with the settings of Step 2 and the users were made through Keycloak's **admin API**, and the console's whole sign-in was driven over HTTP: Steps 5 to 10 and the refusals of "When it fails" below. **Nothing below about a screen of Keycloak is a recording of one.** The six labels quoted from Keycloak's own getting-started page (Clients, Create client, Client type, Client ID, Valid redirect URIs, Standard flow) are checked against it; **every other Keycloak label is marked "(not verified)"**: they are the names in Keycloak 26's Admin Console as they were known when this was written, and Keycloak moves things between versions. If a label is not where it says, look for the setting by its meaning (the sentence after the label).
> - **The console's side is checked** by the repository's tests with a stand-in provider that speaks the same protocol (and, for Keycloak 26.8.4, by the CI case above) (discovery, authorization code with PKCE, token, signed ID token, the keys): the test, turning it on, a second person refused, a changed secret, turning off, the reset and every refusal named in "When it fails" below. Where this guide says what the console does, it was read from the code and those tests, not guessed.
> - **Your first run is therefore the first rehearsal through Keycloak's own screens.** Do it on a Keycloak that is yours, and send back what differed.
> - **Shyntr is at the end and is not tried.**

## What you need before you start

1. **A console that is reached on 443** at a name you own, for example `console.example.org`: the first name of `console.hosts`. The console's login address is exactly `https://console.example.org/login/oidc/callback` (no port).
2. **A Keycloak you administer**, reachable by the **console's computer** over `https` at a **public** address, for example `https://id.example.org`. The Sign-in page and the gate refuse a private, loopback or link-local address (or a name that points to one). If your Keycloak is on a private address, see "Keycloak on a private address" near the end: it takes a different way in.
3. **A shell on the console's computer, as the service user**, for a few short commands (the one-time codes). That is the one thing that cannot be done from a browser: it is the proof that a person with the machine is there (ADR-031 A4, D144).
4. **A way back in.** Keep the GitHub sign-in (forward-auth) working while you try this. `console.login=both` keeps both. `cirak console login reset` always works.
5. **Your reverse proxy must let the login addresses through.** The paths `/login/oidc/*`, and a request that carries the console's own session cookie, must reach the console **without** the GitHub forward-auth in front. See "Deployment (yours)" in [CONSOLE.md](CONSOLE.md). Without this the browser is sent to the GitHub sign-in when it returns from Keycloak, and nothing below works.

## Step 1: switch the login on in the configuration (terminal, once)

Set these in the Bridge's environment file (or its config; the console reads the same ones), then restart the Bridge and the console.

| Key | Environment variable | Value for this guide |
|---|---|---|
| `console.login` | `CIRAK_CONSOLE_LOGIN` | `both` |
| `console.hosts` | `CIRAK_CONSOLE_HOSTS` | `console.example.org` (yours) |
| `console.login_state_file` | `CIRAK_CONSOLE_LOGIN_STATE_FILE` | an absolute path in a directory the service user owns, for example `/var/lib/cirak/console-login.json` |
| `console.login_settings_file` | `CIRAK_CONSOLE_LOGIN_SETTINGS_FILE` | an absolute path in the same kind of directory, for example `/var/lib/cirak/console-login-settings.json` (the file does not exist yet: the Sign-in page makes it) |
| `console.login_socket` | `CIRAK_CONSOLE_LOGIN_SOCKET` | an absolute path, for example `/run/cirak/login.sock`; the Bridge and the console must run as the same user |

**All five are needed for this guide's route**: the Sign-in page's form and buttons write through the login socket (`console.login_socket`; the settings write is one of its templates, `internal/console/loginwrite.go`), and the form writes the settings file. **A person who skips the page and its buttons** (the private-address route of the last section, the shell commands `cirak console login code`, `test`, `on`, `off` and `reset`, and `/login/oidc/start` in a bookmark) **needs only `console.login`, `console.hosts` and `console.login_state_file`**, with `console.login_providers` (and `console.login_allow_private_issuer` for a private address) in place of the settings file: `console.login_settings_file` and `console.login_socket` can be left out, because those shell commands and the `/login/oidc/*` routes do not use the socket (`cmd/cirak/consolelogin.go` has no socket; `console.login_socket` is read only for the page and the Bridge's socket).

Do **not** set `console.login_providers`: the settings file and that key are two sources and **both set is refused**.

**Check:** run `cirak config check`. You should see a line "console login through an OIDC provider: no settings yet" and no refusal. If it refuses, the sentence names the key.

**After the restart, open `https://console.example.org/signin`** (the **Sign-in** item of the menu). You should see "No provider is set up yet." and a form. The page also shows **the redirect address to register at the provider**: `https://console.example.org/login/oidc/callback`. Copy it from there for Step 2.

## Step 2: make the client in Keycloak (browser)

In Keycloak's Admin Console, in the realm you use (not `master` if you can avoid it):

1. **Clients** → **Create client**. (checked)
2. **Client type**: `OpenID Connect`. **Client ID**: a name you choose, for example `cirak-console`. Write it down: it is the "client ID" of Step 4. **Next**. (checked)
3. **Capability config** (not verified): **Client authentication: On** (this makes the client *confidential*, which has a secret: the console sends one). **Authentication flow**: leave **Standard flow** on (checked) and switch **off** Direct access grants, Implicit flow, Service accounts roles and the device grant if they are on. **Next**.
4. **Login settings**: **Valid redirect URIs** (checked): the address from the Sign-in page, **exactly**, with nothing added: `https://console.example.org/login/oidc/callback`. **No wildcard.** Leave **Web origins** empty. **Save**.
5. **Require PKCE** (not verified: Keycloak 26 puts it under the client's **Advanced** tab, **Advanced settings**, as **Proof Key for Code Exchange Code Challenge Method**): choose **S256**. **Save** that section. The console always sends S256 and refuses a provider that does not list it; setting it here also makes Keycloak refuse a login without it.
6. **Credentials** tab (not verified): with *Client authentication* On there is a **Client Secret** (client authenticator **Client Id and Secret**). Copy it when Step 4 asks. Do not paste it anywhere else.
7. **The ID token's algorithm**: leave the default. The console accepts **RS256 or ES256** only; Keycloak's default is RS256 (not verified: if you changed it under **Advanced**, **Fine grain OpenID Connect configuration**, set it back).

**What you should see:** the client in the list, with the redirect address on its Settings tab. Nothing else changes in Keycloak.

**Scopes:** the console asks for the scope `openid` only. Nothing needs adding; the e-mail and the name do not matter, because **the console knows you only by your user's ID (`sub`)**.

## Step 3: find your own subject (browser)

The console lets in only the people **you name by their subject** (`sub`): the ID Keycloak gives the user, not the e-mail. In Keycloak: **Users** → your user → the **ID** field (not verified: a UUID such as `3f2b…`). Copy it. A different person's ID gets in nobody: signing in gives no right of its own.

## Step 4: enter the settings on the Sign-in page (browser, one code from the shell)

1. In a shell on the console's computer, as the service user, run: `cirak console login code`. It prints a **code of 20 characters** (0 to 9, a to f). It works **once, for ten minutes, for one change**.
2. On the Sign-in page, fill the form:
   - **Issuer**: `https://id.example.org/realms/<your realm>` — nothing after the realm name, no trailing slash. It must be **exactly** what Keycloak's discovery document says as `issuer`: open `https://id.example.org/realms/<your realm>/.well-known/openid-configuration` in a browser and compare the first lines. Older Keycloak versions have `/auth` before `/realms`. **If Keycloak sits behind a proxy and the `issuer` there shows `http://` or an internal name, the console will refuse every login: a discovery document whose `issuer` is not the one you entered is refused before any login, with "login unavailable" and `provider_down` in the journal, not `id_token`; the repository's test of a discovery document with another issuer pins it):** fix Keycloak's hostname setting (`KC_HOSTNAME`, and the proxy headers option) so that it says the public `https` address.
   - **Client ID**: the one of Step 2.
   - **Client secret**: from Step 2. It is written once, to a file of its own that only the service user can read, and is never shown again.
   - **Your subject at the provider**: the ID of Step 3.
   - **A name for it** (optional).
   - **The code it printed**: the code of the first action.
3. Press **Save**.

**What you should see:** "Saved. The provider is draft. Restart the console to read the new settings, then test the provider." A **wrong or old code** says "That code is wrong, used or older than ten minutes. Ask the host for a new one." and **nothing was changed**. A refused issuer says what is wrong with it (not https, private address, a query or a trailing slash).

**Then restart the console (terminal).** This is the one step that cannot be done from the page: the console reads the settings when it starts. Until then the page keeps showing the old state.

After the restart the page says "The provider is saved but not tested: nobody can sign in with it yet."

## Step 5: test it (browser)

1. On the Sign-in page press **Test the sign-in**. Your browser goes to Keycloak.
2. Sign in at Keycloak **as the user of Step 3**.
3. Keycloak sends you back to the console and you should see: "The login test passed. Go back to the console's Sign-in page and turn the sign-in on there (it asks for a code from `cirak console login code`), or run `cirak console login on` in a shell." A test makes **no session**: you are not signed in by it.
4. Open the Sign-in page again: "The provider is tested and ready to be turned on." A test is good for **ten minutes**.

If you signed in as another user: the page says "This sign-in is not one of the identities that may sign in here." and `Reason: identity`. That is the "second person refused" working; try again with the right user.

## Step 6: turn it on (browser, one code from the shell)

1. Run `cirak console login code` again (a code works for one change only).
2. On the Sign-in page press **Turn the sign-in on**, type the code, confirm.

**What you should see:** "The sign-in is on." and the page says "The sign-in with the provider is on, beside the GitHub path." Both ways in now work.

## Step 7: sign out and in (browser)

1. Open `https://console.example.org/login/oidc/logout`. It ends **the console's** session of the provider login (not the GitHub one). **It does not end your session at Keycloak:** the console's logout only ends its own session and clears its own cookie (it does not call Keycloak's end-session address, which Keycloak's discovery document advertises), and in the rehearsal (CI run 52295287848) the next `/login/oidc/start` of the same browser signed in again **without showing Keycloak's login form**. **On a computer that is not yours, sign out at Keycloak too** (its own account page) before you leave: until Keycloak's own session ends, anyone who opens `/login/oidc/start` in that browser is signed in as you. **This is decided (D165): the console does not call Keycloak's end-session address, and signing out leaves the session at Keycloak open.** The page after signing out says so in one sentence ("You are signed out of the console, but your session at the provider stays open, so signing in again may ask for no password: sign out at the provider too if this is not your own computer."), and the step-up on Approve goes on asking for a fresh login.
2. Open `https://console.example.org/login/oidc/start`. Your browser goes to Keycloak and you land on the console: **if Keycloak still has your session it asks for nothing** (point 1), otherwise you sign in first. This address is how people sign in with the provider; **there is no button for it yet** (a list item below), so keep it in a bookmark.
3. A session lasts **eight hours**, and a restart of the console ends it.

## Step 8: a second person is refused (browser, optional)

Make a second user in Keycloak (or use another account), open `/login/oidc/start` in a private window and sign in as that user. You should see only "This sign-in is not one of the identities that may sign in here." and `Reason: identity`, and the console's journal a line with `via=oidc` and the reason `identity`. **A user who is not on your list gets nothing**, however well Keycloak knows them. To let a second person of yours in, use **Link another sign-in** on the Sign-in page (it needs a code too, and a new test afterwards).

## Step 9: change the secret

1. In Keycloak, on the client's **Credentials** tab, press **Regenerate** (not verified) and copy the new secret.
2. `cirak console login code`; on the Sign-in page enter the **same issuer, client ID and subject** and the **new secret** with the code; **Save**. (Leaving the secret empty keeps the old one, but **a changed issuer needs a new secret**.)
3. Restart the console. **On the route of this guide (the settings file, Steps 1 to 4)** the provider is **draft** again: test it (Step 5) and turn it on (Step 6). Until then nobody can sign in with the provider; the GitHub way stays. **On the private-address route (the last section: the secret is a file you replace, the provider is named in `console.login_providers`) it is NOT draft:** the provider's digest holds the secret file's path and not its content (a secret id is added to it only for a provider made on the Sign-in page: `internal/config/consolelogin.go`), so after you replace the file and restart, **the provider is still on and signs in at once** (rehearsal, CI run 52295287848). **Until you restart, the console still holds the old secret and every new sign-in fails with `token_exchange`** (same run).

## Step 10: turn it off, and the way back in

- **Off:** on the Sign-in page press **Turn the sign-in off**. It works without a code. With `console.login=both` the GitHub path is untouched. (With `console.login=oidc` the console refuses it when it would leave no way in.)
- **The way back in, from the shell:** `cirak console login reset`. It needs no restart: `console.login` is read as `proxy`, the provider is draft, every sign-in made through it ends at once. The settings are kept. Later: test, then turn on, as above.

## When it fails

The page that answers the return from Keycloak says **a fixed sentence and, on its last line, the closed word `Reason: <word>`**: nothing of the token, of the person or of Keycloak's own answer is on it (a stranger learns no more from it than from the journal). The same word is in the console's journal, in the `console_access` lines with `via=oidc`. The page of the **start** of a sign-in (Test, or `/login/oidc/start`) still says only "login unavailable" (503) when Keycloak cannot be used, so the reason of that one is in the journal only. `cirak console login status` says where the sign-in stands.

| What the page says (its last line is `Reason: <word>`) | The reason (page and journal) | What it means and what to do |
|---|---|---|
| "This sign-in cannot be completed: it took longer than ten minutes…" and `Reason: state` | `state` | The login in flight is older than ten minutes, belongs to another browser, or was used already. Start again from the Sign-in page (Test), in the same browser. |
| "The provider refused the sign-in. Look at the provider's own page…" and `Reason: provider_error` (for a wrong redirect address only, an error page of Keycloak's own comes first and nothing returns to the console) | `provider_error` | Keycloak refused. **For a wrong redirect address Keycloak shows its own page** ("Invalid parameter: redirect_uri": the address in Step 2 is not exactly the Sign-in page's) and sends nobody back. **For other refusals Keycloak sends the browser back to the console with an error and the console shows that sentence, with no Keycloak page to look at** (a login without PKCE is answered "Missing parameter: code_challenge_method" in the address Keycloak sends back; the console always sends S256, so you meet this only if something in between strips it). Keycloak's own event log may say why (Realm settings, Events: **not verified**, the rehearsal read the container's log only). |
| At the start (Test, or `/login/oidc/start`): "login unavailable" (503), no reason on the page. When Keycloak sends you back (502): "The console could not reach the provider or read its settings…" and `Reason: provider_down` | `provider_down` | The console could not reach Keycloak or read its discovery document, **or the `issuer` in that document is not the one you entered** (Step 4: this is the reason for a Keycloak behind a proxy that says `http://`, not `id_token`). Is Keycloak up? Is the issuer right (open the discovery address from the console's computer)? Does it list S256? |
| At the start: "login unavailable" (503 at the start, 502 at the return). At the return: "The console does not call the provider's address…" and `Reason: provider_address` | `provider_address` | The console does not call that address (private, loopback, link-local, a number written as a host). Use a public address, or see the last section. |
| "The provider did not give the console a token for this sign-in…" and `Reason: token_exchange` | `token_exchange` | Keycloak refused the code: the **client secret is wrong** (Step 9 again), or *Client authentication* is Off. **After you change the secret at Keycloak, this is what every new sign-in says until the console is restarted with the new one.** |
| "The provider's answer did not pass the console's checks (its issuer, audience, signature or time)…" and `Reason: id_token` | `id_token` | The ID token did not pass: its `iss` differs from the issuer you entered **while Keycloak's discovery document names the right one** (a discovery document that names another issuer is `provider_down`, above), the algorithm is not RS256 or ES256, or the computers' clocks differ by more than a few minutes. |
| "This sign-in is not one of the identities that may sign in here." and `Reason: identity` | `identity` | A real login by a user who is not on your list (Step 3 and Step 8), or the subject was typed by hand wrongly. |
| "The sign-in with the provider is off." and `Reason: provider_off` | `provider_off` | The provider was turned off (or went back to `draft`) between the start and the return. Turn it on again (Step 6) after a new test. |
| "try again" (429) | `busy` | Four calls to the provider are in flight. Wait a few seconds. |
| the page says a code is wrong | | The code works once, for ten minutes, for one change. Run `cirak console login code` again. |
| the page says "You are signed in with the provider itself. Turning on or linking needs the GitHub sign-in..." | | **Turning on, linking and saving need the one-time code from a shell**, and are refused from a session made by the provider itself until the step-up exists (L3). Do those from the GitHub sign-in. |
| the page keeps the old state after Save | | The console was not restarted. |

## Keycloak on a private address

The Sign-in page **always** requires a public address. If your Keycloak is only on a private or loopback address (a container on the same computer, a home network), set the provider in the **configuration** instead of on the page:

- Do **not** set `console.login_settings_file`. Set `console.login_providers` to a JSON array with one object: `{"issuer": "...", "client_id": "...", "client_secret_file": "/path/to/secret", "identities": [{"sub": "...", "name": "..."}]}` (see [CONSOLE.md](CONSOLE.md)). The client secret is a `0600` file that the service user owns.
- Set `console.login_allow_private_issuer` to true (`CIRAK_CONSOLE_LOGIN_ALLOW_PRIVATE_ISSUER=1`). It lets the console call a loopback, private, unique-local or carrier-grade NAT address, **never link-local**. It counts **only** for a provider named in `console.login_providers`.
- `cirak config check` says `provider_address` and why when an address will not be called.
- Then Steps 5 to 10 are the same, except Step 9 (point 3 there says what differs); Step 4 is done in the configuration and the restart.

## Shyntr (not tried)

**Nothing in this section has been tried.** The console speaks standard OpenID Connect to **one** provider, and Shyntr support is a later slice (ADR-031 A4, L4), so what follows is only what the console requires of any provider, to compare with what Shyntr offers. **No Shyntr was contacted to write this.**

The provider must offer: a discovery document at `<issuer>/.well-known/openid-configuration` whose `issuer` equals the issuer you enter exactly; the authorization-code flow with PKCE `S256` (listed in `code_challenge_methods_supported`); a confidential client with a secret (the console sends the secret in the form, `client_secret_post`, **whenever the provider lists it, even beside `client_secret_basic`**, and by HTTP Basic otherwise: `internal/console/oidc.go`, `exchange`); an ID token signed RS256 or ES256 that carries `iss`, `aud` (the client ID), `exp`, `iat`, `nonce` and a `sub`; and, for **linking** a second sign-in only, `auth_time` honouring `prompt=login` and `max_age=0`. The redirect address, the scope (`openid`) and the way of finding your `sub` are the provider's own screens: **they are what differs, and they are unknown here.** An issuer without a `/realms/<name>` part is allowed. A Shyntr on a private address needs the configuration route of the last section.

## Things that were unclear while writing this, and what was done

Fixed in the same change (small): the page now **shows the redirect address to register** (it used to be only in the documents); the subject field says it is **the user's ID, not the e-mail**, and where Keycloak shows it; the page that answers the return from Keycloak when the provider could not be reached is no longer **empty** (it says "login unavailable" at the start and, since #2307, a sentence and `Reason: <word>` at the return); the page after a passed test no longer says to turn it on **only** from a shell (the page has the button); `cirak console login code` and its help now say it is also the code for **saving the settings**.

**Not changed, for the maintainer to decide** (each is a design choice, not a wording):
1. **A restart of the console is needed after saving the settings**, and a restart is a terminal action. The person who wants no terminal has to ask for one here. (A console that re-reads its settings file would remove it.)
2. **Three codes from a shell** in one first setup (save, turn on, and one for every link): a terminal each time.
3. **Done by #2307: a failed login shows its closed reason.** The page that answers the return from Keycloak says a fixed sentence and `Reason: <word>` (the table of "When it fails"); the journal, which needs a terminal, is no longer the only place. What is left: the page of the **start** of a sign-in still says only "login unavailable" (503), on purpose (a stranger must not learn that the provider is off or down).
4. **There is no "Sign in with Keycloak" button or link**: people must know `/login/oidc/start`. A link on the page the forward-auth shows is the proxy's, not the console's.
5. **Sign out** is the address `/login/oidc/logout`; there is no button.
6. **Turning on and linking from a session made by the provider itself are refused** (`stepup`) until L3's step-up exists: the first setup must be done from the GitHub sign-in or a shell.
7. **The first setup needs the reverse proxy to be changed first** (the exemption of `/login/oidc/*`), which is not a browser step.
