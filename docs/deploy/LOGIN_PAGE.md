# The page before the console (LOGIN-PAGE, D217)

A person who is not signed in sees one page of the console's own, in the approved look (`H-Login`, `H-Login-Password`, `H-Login-No` of `docs/design/console-v4`), with a Content-Security-Policy of its own (no script, no outside style, font or picture). It exists only when the console does a sign-in itself: the password sign-in (`console.password_dir`) or the one provider of `console.login_providers` while it is on.

- **`/login`** is the page of the ways that are on. One way alone goes straight there (the provider, or the password page). After a sign-out the page shows itself once with the button, because a provider whose own session is still open would sign the person in again at once; the console's sign-out sentence (D165) is unchanged.
- **The way back.** The address a person returns to after signing in is a path of this console of a closed shape (letters, digits, `.`, `~`, `_`, `-`, one to seven segments, no query, never `/login` or `/api/`), carried in the query of `/login`, `/login/password` and the start of the provider login, and, for the provider, in its sealed state. A request cannot name another place.
- **This account cannot come in.** An identity that is not in the list gets a page with status 403 that names the account as the provider said it (an e-mail address or user name, cleaned, shown, never used) and the provider, and says only "The owner of this Cirak has not added you". "Use another account" starts the sign-in again with `prompt=select_account` when the provider says it knows it, `prompt=login` otherwise.

## Behind the proxy (`console.login=both`)

The proxy (Traefik with oauth2-proxy) sends every browser that has no session of its own to ITS sign-in, so the page is never reached: the browser is refused before the console sees it. For the page and the sign-in to be reached, the login paths must go to the console **without** the forward-auth middleware, and oauth2-proxy must let them through:

```yaml
http:
  routers:
    cirak-login:
      rule: "Host(`console.example.org`) && (Path(`/login`) || PathPrefix(`/login/`))"
      priority: 100                 # above the router of the console itself
      entryPoints: [websecure]
      tls: {}
      service: cirak-console        # the same service as the console's router
      # no forwardAuth here: the console serves the page and the sign-in itself
```

and, for the proxy's own routes, `--skip-auth-route="GET=^/login"` (or the same in its configuration file). Everything else keeps its forward-auth. The provider's callback is `https://<first console host>/login/oidc/callback`, so it is on the same router.

## Not in this slice

The marks of the providers (D218, with the table of the owners' terms), the name of this Cirak as a setting, the kind a self-hosted provider is, the faces in the band, Turkish (the catalogue of LANG-1 is not on `main`), and several ways at once (LOGIN-MANY, a proposal).
