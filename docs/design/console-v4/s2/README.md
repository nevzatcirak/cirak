# CONSOLE-S2: Settings (task #2384; D174, D175, D178)

**Invented data only**: pages rendered by a sandbox console on `127.0.0.1` from the dashboard's own test fixtures (`default`, `work`, `login.example.org`), headless Chromium, 390 and 1280 px, light and dark. The approved screen to compare with is `../s1/approved/C-Settings-390.png`; the pictures here are `real/settings-*`, `real/publishing-*` and `real/projects-*`.

## What moved, what is new
- **`/settings`** is one page of rows (a name on the left, its state on the right, a hairline under it): *Signing in* (`/signin`), *GitHub publishing* (`/settings/publishing`), *Accounts for agents* (`/profiles`), *Workers* (`/workers/add`), *Machines* and *Connected chats* (no page yet: they say the command, `cirak machine join` and `cirak connect`), *Server health* (`/health`), *Appearance* (the theme button). The **Settings** place of the header and of the bottom bar lands here, whatever sources exist.
- **GitHub publishing** (the token form and the operator's switch) **left the list of projects** and is now `/settings/publishing`, the same card, the same script and the same routes behind it. The project's own switch stays on the project's page.
- **The `Read-only` word is gone from every page** (D174 1), also from the `<meta name="description">`. The handler still refuses every method but GET and HEAD.
- **Letter-spacing:** the wordmark and the `h1` have the approved `-0.03em`; the floor test now says exactly that (those two selectors, that value) and fails on any other `letter-spacing`.
- Every old address still answers (`/profiles`, `/signin`, `/health`, `/projects`, `/workers/add`); the section row of Settings has *Settings, Profiles, Sign-in, Publishing, Health*.

## Differences from the approved screen (named, not hidden)
1. The approved screen has a yellow notice at the top (*The Claude login ends in 9 days*). There is no such source in the console yet (only the connector token's badge in the header), so none is drawn.
2. The approved rows carry a chevron-less, single-line state; here *Machines* and *Connected chats* carry a second line with the command, as the task says.
3. **Workers** is an extra row (the approved list has seven); the page of adding a worker had no other way in.
4. *Signing in* and *GitHub publishing* say On/Off, not the provider's name (the approved screen says *GitHub, Keycloak*): the console does not know the provider names; the issuer host is shown instead.
5. The typeface in these pictures looks like the system fallback, not Schibsted Grotesk: the sandbox browser did not show the embedded font here (not investigated; S1's pictures show it). Layout and colour are the real ones.
6. On the phone the header's *More* is open on this page (no script of the page closes it), as on the Projects page of S1.
