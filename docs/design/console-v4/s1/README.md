# CONSOLE-S1: the real pages beside the approved screens

Task #2359 (D172, D174, D175, D178). **Invented data only**: the pages were rendered by a sandbox console on `127.0.0.1` built from the dashboard's own test fixtures (`demo-bridge`, `acme/api`, `payments-api/services/billing`, the `ses_ov*` sessions); no host data, no real secret. Headless Chromium (Playwright's `chromium-headless-shell`, Linux arm64), light and dark by `prefers-color-scheme`, 390 x 844 and 1280 x 800, the first screen only.
The approved screens (`approved/`) are the `docs/design/console-v4/*.html` of PR #2353, rendered at the same size.

| Real page | Pictures (`real/`) | Approved screen (`approved/`) |
|---|---|---|
| Home (the Overview, `/`) | `home-light-390`, `home-dark-390`, `home-light-1280`, `home-dark-1280` | `Main-390`, `C-Dark-390`, `A-Desktop-1280` |
| History (the sessions list, `/sessions`) | `history-*` | `C-History-390` |
| Projects (`/projects`) | `projects-*` | `C-Project-390` |
| Settings (the profiles, `/profiles`) | `settings-*` | `C-Settings-390` |

`A-Agent-390` is shown for completeness: the agent's page, the changes, the team and the new data are later slices (S3 to S6) and are **not** compared.

## What matches
- The four places in the header on the desktop, and as the bar at the bottom of the phone (`Main`): text only, the current one in the action colour and bold.
- The wordmark `cirak`; Schibsted Grotesk served by the console itself (`font-src 'self'`); sentence case; body 16 px.
- The green palette of the README in both themes (ground, ink, quiet text, lines, tint, action `#0B5A5E` / `#7CCFCB`); no blue anywhere in the stylesheet (a test pins it).
- Lines and space instead of a card round everything (`.card` is a top line).

## Honest list of differences
1. **The content is the old content.** S1 is the shell and the look, "existing data only": the real Home is still the Overview (counts, the state bar, the fleet timeline), not "Two things need your yes" and "Working now"; History is the sessions list, not the day's tracks; Projects and Settings are the present forms. No faces, no "Merge" / "Allow" buttons, no empty block for data that does not exist yet.
2. **Headings are small.** The approved `h1` is about 34 px with a tight letter-spacing; the real ones keep the present size. The stylesheet's floor (a test, A1.10) forbids `letter-spacing`, so the wordmark and the headings are a little looser than the approved ones. Much of the small text (tables, captions) is still 14 px.
3. **A section row under the header** (`Sessions, Executions, Audit`; `Projects, Workspaces, Catalog`; `Profiles, Sign-in, Health`) is not in the approved screens. It keeps every old page one click away until S2 to S5 move them; it is not drawn for a place that has one page.
4. **`More` instead of `All projects`** at the right of the phone header: it opens the operator, the instance, the token chip, the theme button and the `Read-only` word. The approved screens have no place for them. (The `Read-only` word is still there: the dashboard's own pages are read-only; D174 item 4 is about the console's actions and is a later slice.)
5. **The phone's nav differs among the approved screens themselves** (`Main`: a bottom bar; `C-History`: two rows at the top). I followed `Main`.
6. **Chips and charts keep their present colours**, re-tinted to the green palette: "waiting for permission" is still the purple chip, not yellow. Yellow (`--attention`, `#F2B824`) is defined and not used yet, because the pages have no "waits for a person" block to put it on (it arrives with Home, S4).
7. **Controls** (filter bar, selects, `Show archived`) keep their present shapes and the pale tint; the approved screens have only outlined and filled buttons.
8. **Dark theme on the desktop** has no approved screen (only `C-Dark-390`).
9. The Projects page, on the phone, still opens `More` by default (a present behaviour of that page, whose script is not the core one): not changed here.
