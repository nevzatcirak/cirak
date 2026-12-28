# Sign in with Keycloak: notes for developers

The user's guide is [docs/deploy/LOGIN_KEYCLOAK.md](../deploy/LOGIN_KEYCLOAK.md). What it leaves out for its reader is here.

## The rehearsal

The guide was rehearsed once in CI (task #2303): `internal/console/keycloak_ci_test.go`, Keycloak 26.8.4 from the official image pinned by digest, run 52295287848. The realm, the client with the settings of Step 2 and the users were made through Keycloak's admin API, and the console's whole sign-in was driven over HTTP (Steps 5 to 10 and the refusals of "When it fails"). Nothing about a screen of Keycloak is a recording of one.

## Where the guide's statements come from

- The one-time code from a shell is the proof that a person with the machine is there: ADR-031 A4, D144.
- The settings write is one of the login socket's templates: `internal/console/loginwrite.go`.
- The client secret is sent in the form (`client_secret_post`) whenever the provider lists it, by HTTP Basic otherwise: `internal/console/oidc.go`, `exchange`.
- Turning on and linking from a session made by the provider itself wait for the step-up (ADR-031 A4, L3). Shyntr is a later slice (L4).
- The shell commands need no socket (`cmd/cirak/consolelogin.go`); a secret id is added to the provider only for one made on the Sign-in page (`internal/config/consolelogin.go`).
- The console's logout and Keycloak's end-session address: decided by D165 (it was the open question of the first text): it does not, and the page after signing out says the provider's session stays open. The rehearsal that showed it is CI run 52295287848.

## Things that were unclear while writing the guide, and what was done

Fixed in the same change (small): the page now **shows the redirect address to register** (it used to be only in the documents); the subject field says it is **the user's ID, not the e-mail**, and where Keycloak shows it; the page that answers the return from Keycloak when the provider could not be reached is no longer **empty** (it says "login unavailable" at the start and, since #2307, a sentence and `Reason: <word>` at the return); the page after a passed test no longer says to turn it on **only** from a shell (the page has the button); `cirak console login code` and its help now say it is also the code for **saving the settings**.

**Not changed, for the maintainer to decide** (each is a design choice, not a wording):
1. **A restart of the console is needed after saving the settings**, and a restart is a terminal action. The person who wants no terminal has to ask for one here. (A console that re-reads its settings file would remove it.)
2. **Three codes from a shell** in one first setup (save, turn on, and one for every link): a terminal each time.
3. **Done by #2307: a failed login shows its closed reason.** The page that answers the return from Keycloak says a fixed sentence and `Reason: <word>` (the table of "When it fails"); the journal, which needs a terminal, is no longer the only place. What is left: the page of the **start** of a sign-in still says only "login unavailable" (503), on purpose (a stranger must not learn that the provider is off or down).
4. **There is no "Sign in with Keycloak" button or link**: people must know `/login/oidc/start`. A link on the page the forward-auth shows is the proxy's, not the console's.
5. **Sign out** is the address `/login/oidc/logout`; there is no button.
6. **Turning on and linking from a session made by the provider itself are refused** (`stepup`) until L3's step-up exists: the first setup must be done from the GitHub sign-in or a shell.
7. **The first setup needs the reverse proxy to be changed first** (the exemption of `/login/oidc/*`), which is not a browser step.
