# FIT-FINAL (task #2566): the six screens as one

PR #2552 and PR #2557 are one piece on `main`. Each picture has the **approved screen on the left** (the approved HTML of `docs/design/console-v4/`, rendered at the same width) and **the real page on the right**
(`TestFitServe` and `TestFit2Serve` over the invented fixture, headless Chromium, the whole page). Phone light and dark at 390, desktop at 1280, for Home, Project, Agent, Changes, Settings and History.
Where the approved set has no dark (or no desktop) screen, its light (or phone) screen stands on the left. Nothing real is shown: invented data only.

What this step settled:
- **History:** the day ("2026-12-29") and "Another day" stand in one row; a bar too short for its words shows none (the words are in the list below); the side margins are those of the other pages.
- **Decline** is one quiet text button and starts at the left edge of the text above it, on Home and on Changes. **What Cirak checks** is one piece of markup on both.
- **An agent's page:** the tinted block starts right under the header and runs to the page's side margins; no white strip.
- A waiting request on History is found by project, workspace and agent (R2559-C P2-1).
