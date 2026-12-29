# CONSOLE-FIT-5: Settings and History on the approved screens

Approved on the left, the real page on the right, rendered from the fixture of `internal/dashboard/fit_fixture_test.go` (`FITPORT=… go test -run '^TestFitServe$'`), invented data only.
The approved phone screens are `s1/approved/C-Settings-390.png` and `C-History-390.png`; the approved desktop History is `C-History.html` rendered at 1280.

| Picture | Shows |
| --- | --- |
| `Settings-light-390-vs-C-Settings-390.png`, `Settings-dark-…` | the yellow block of a Claude login that ends in 9 days, "On for cirak", "Claude, OpenCode", Appearance "Follows your device" |
| `History-light-390-vs-C-History-390.png`, `History-dark-…` | the phone: the workspace under each name, the window of the busy hours, "Another day" folded |
| `History-light-1280-vs-C-History-1280.png`, `History-dark-…` | the desktop: the jobs' words on the bars, the job running now strong, a wait yellow with "Waits for you" |

## Settings

- The block appears when a profile's `claude_oauth_token` or `claude_credentials` has an end entered that is at most 14 days away, or past. It names the profile only when more than one
  profile has a Claude login with an end. The date is the one the person entered; Cirak never reads the login.
- Machines, Connected chats and Server health are rows only with a real value. Machines and Connected chats have no reader on this Bridge, so they are not on the page (the approved
  screen shows "This server" and "Claude", values no reader gives yet). Server health is a row when the Bridge's reading was made; otherwise one quiet line links `/health`, so no
  address is lost.
- Appearance: the row says "Follows your device", or "Light" or "Dark" for a stored choice. Tapping the row opens the three choices in it. Without JavaScript no stored choice applies,
  and the words are still true.
- "Signing in" keeps its words ("On, keycloak"), which are not part of this task.

## History

- The lanes show the part of the day that has something on it: from the whole hour before the first bar, to now on today, or to the whole hour after the last bar on another day. The
  hours are marked across the top and down the lanes.
- On a desktop the bars carry the job's title. A wait carries "Waits for you": the approved "Pull request, waits for you" needs the merge request, which the History store does not keep.
  On a phone the bars stay thin and wordless.
- The sentences of the list are not underlined, and still open the job.
- **DQ-FIT5-1 (D182).** The day is the UTC day, because the store's files and `?day=` are UTC days (D182). The task asks for no "by the UTC day" line when the reader's zone is known.
  The time script now hides the line for a reader whose zone is UTC. For any other reader, dropping it would hide that the day starts at 00:00 UTC, so the line stays. To drop it
  everywhere, the page would have to show the reader's own day: the zone would need to reach the server (for example a `tz` the script adds to the links), and `?day=` would then mean
  a local day. That changes D182 and is the maintainer's decision. Until then the axis is labelled UTC, and the times of the list are in the reader's zone (CONSOLE-S4).
