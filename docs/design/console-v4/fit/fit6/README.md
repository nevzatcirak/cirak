# CONSOLE-FIT-6: the last differences on the agent's page, Changes, Settings and History

Approved on the left, the real page on the right, phone light and dark, and History on a desktop. Settings, History: `TestFitServe` (`FITPORT`). The agent's page and its Changes tab:
`TestFit2Serve` (`CIRAK_FIT2_SERVE`). Both fixtures use invented data only.

The pictures now carry Schibsted Grotesk. The FIT-2 server passed no host allowlist, so the browser's font request (which carries an `Origin`) was refused. It now passes the
console's `DefaultHosts`, and the picture script waits for the font (`--virtual-time-budget`).

| Picture | Shows |
| --- | --- |
| `Agent-light-390-vs-A-Agent-390.png`, `Agent-dark-…` | one tinted block with "Back to home"; "Security, in login-keycloak"; the job in the person's own words; Open in VS Code (wide) and Stop at the foot, above the four places |
| `Changes-light-390-vs-C-Changes-390.png`, `Changes-dark-…` | "All checks passed", Merge wide and Open in VS Code at the foot; the long sentence and the commit under a closed "What Cirak checks"; Decline quiet |
| `Settings-light-390-vs-C-Settings-390.png`, `Settings-dark-…` | "Keycloak"; Server health "All good" as a row; no foot link |
| `History-light-390-vs-C-History-390.png`, `History-dark-…` | 24-hour times without a gap; no "UTC" once the reader's zone is known |
| `History-light-1280-vs-C-History-1280.png`, `History-dark-…` | the buttons at the right of the title; the list 48 rem wide; Hopper's bar "Pull request, waits for you" |

## What changed

- **The agent's page.**
  - The line names the workspace.
  - "Back to home" and the header are one tinted block.
  - The buttons sit at the foot of a phone screen, above the four places, and Open in VS Code takes the room.
  - The Workspaces link is not on an agent's page.
  - The job is the sentence that started the newest run (the transcript model's `Prompt`), cleaned and cut like the answer. It is never the fixed prompt of a create (`Bootstrap`) or an older run's. The title stays when the sentence is not read.
- **Changes.**
  - The bar says "All checks passed". The tab offers only a request that waits, and a request that waits is always pending.
  - The long sentence and the commit Merge brings are folded under "What Cirak checks".
  - Decline is a quiet text button. The merge script finds its result line from both places, unchanged.
- **Settings.**
  - Signing in names the provider: "Keycloak". A one-word issuer host gets its first letter capital; any other host is shown as it is.
  - The yellow block keeps the buttons' 4 px corners.
  - Server health is a row when its reading was made. There is no foot link.
- **History.**
  - `dashboard-time.js` (1,021 bytes, under its 1 KiB cap) writes every `time[data-loc]` and every `[data-at]` (the hours of the axis, its right end) in the reader's zone, 24 hours.
  - The figures of a time are not tabular: Schibsted Grotesk's tabular colon is what drew "20 : 41".
  - With the script, "UTC" goes from the axis, and the day line says when the UTC day starts in the reader's time ("2026-12-29, from 03:00 to 03:00 your time"; only the date for a reader in UTC).
  - A wait that goes on says "Pull request, waits for you" when a request to merge waits for that agent in that workspace, else "Asks for a permission". A wait that ended says "Asked for a permission".
- **Underlines.** Links have none, as on the approved pages. Hover and keyboard focus underline them, and so do links in the fine print (`.label`) and the yellow block. Back links are teal, as approved.

## Left as they are

- **Stop's label.** Kindi's Stop says "Stop", not "Stop Kindi". The button stops the workspace, and login-keycloak also holds Sinan, so it names the agent only when the agent is all that stops (CONSOLE-FIT-2).
- **A short wait's words.** Hopper's wait in the fixture is 19 minutes long, so "Pull request, waits for you" is cut at the bar's end on a desktop; a longer wait shows it whole.
- **The Changes back link** still names the agent (Hopper), not the workspace. No changed lines yet: CHANGED-LINES-1, #2551.
- **The UTC day.** The day is still the UTC day (D182, DQ-FIT5-1). Only the words say the reader's time.
