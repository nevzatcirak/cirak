## CONSOLE-FIT-10 (task #2627)

`ChangesOpen-*` made again (phone light and dark, desktop light and dark), beside the approved `C-Changes`. The open file is one row of the list (the tinted name row, its lines under it, the other files after it); its text stands on the page's left edge (20px on a phone; the content's edge on a desktop, the tint reaching 12px beyond it); the sign has a 16px column of its own and a line without one keeps it; an `@@` line is an 8px gap with the place in words for a screen reader only; the green and red are the approved `#DDF0E6` and `#F8E2DC` (tokens `--diff-add`, `--diff-del`, also in `docs/design/dashboard-v2.css`; dark `#1F3D2E` and `#472A28`, text on them 7:1 or better in both themes); "As pushed, commit ..., the one Merge brings" is in "What Cirak checks" and stands on the page only when the lines are of another commit; a file only written is "+88 −0".
Still differs: the back link says the agent's name, not "stuck-worker"; the real page also has "What Cirak checks" and Decline above Merge (the approved file draws neither on this screen).

## CHANGED-MAIN (task #2613)

All pictures made again on the head that has `main` merged in (the changed lines of #2577 and #2584 included). New: `ChangesOpen-*` (the Changes tab with `main.go` open: phone light and dark, desktop) beside the approved `C-Changes`. The changed lines are in the rows of the approved file: 13px monospace on a 20px line plus 1px above and below (22px rows), 8px above and below the block, the open file's name row tinted, 16px/600, 12px 20px, and on a phone both run edge to edge; the lines scroll sideways inside their block and the page does not.
Still differs: (1) the red and green are the tokens' tints, not the approved #F8E2DC and #DDF0E6 (a literal colour outside the token block is refused by `TestV2S1StylesheetTypographyAndFloors`, and a new token by `TestS3bLightBlocksAreIdenticalAndEqualTheReference`; both need the reference token file changed, a D-item); (2) the approved back link says "stuck-worker", the real one the agent's name; (3) the real page keeps the hunk header (`@@ -12,3 ...`) and the line "As pushed, commit ..." which the approved file does not have; (4) the marker is the diff's own `+`/`-` in the text, not a 16px column.

## CONSOLE-FIT-9 (task #2588)

Pictures retaken (approved left with Schibsted Grotesk, real right, same cut). Decline is now seen and reached by keyboard (the merge script found its answer line from the wrong parent and left the button hidden), framed buttons are #0B5A5E, an agent's rows 43px and its files 52px, no white strip above the tinted block, the yellow block square with a 16px title, Home's faces 52/84px and its right column at 340px with a 72px gap, History's lanes (48px faces, 40px square bars, list 28px below), 22px between workspaces and "Stopped after an hour without work. Nothing is lost." when the source says it. Still differs: "Stop Kindi" shows only when the workspace holds one agent (the fixture has two); a bar too narrow for its words shows none.

# FIT-8 (task #2579, D194): the header, the four places and every type size as in the approved files

**Replaced pictures.** The approved screen is on the left, drawn with **Schibsted Grotesk loaded** (the console's own woff2), so both sides have one font; the real page is on the right. Both are the **same cut**: the screen (390x844 for a phone, 1280x720/700/844 for a desktop), not the whole page. Phone light and dark, desktop for Home, History, Project, Settings, Agent and Changes. The pictures of a desktop page without an approved desktop screen stand beside the phone screen.
The numbers are in `internal/dashboard/fit8_test.go` (one table: the phone and the desktop value of every size, margin and weight the desk measured; the rendered values were also read from headless Chromium and agree). What changed: no "cirak" bar on a phone except Home (14px 20px 0, no line); the four places 6px 12px 14px with 48px lines in four equal parts; desktop header 12px 48px with 28px between items and a line under it; titles 32px (phone), 40px (desktop), Home 34px / 50px; back link 15px / 500; need titles 18px / 21px; "Working now" 16px quiet / 18px ink; workspace names 20px; rows at least 70px (Settings 66px) with 44px faces and 15px values; side margin 20px / 48px with the content at most 1184px; History's foot only when it has something; "What Cirak checks" and "Decline" in one quiet line; the agent's tinted block, tab line and foot run to the edges with the text at the side margin.

---

# FIT-FINAL (task #2566): the six screens as one

PR #2552 and PR #2557 are one piece on `main`. Each picture has the **approved screen on the left** (the approved HTML of `docs/design/console-v4/`, rendered at the same width) and **the real page on the right**
(`TestFitServe` and `TestFit2Serve` over the invented fixture, headless Chromium, the whole page). Phone light and dark at 390, desktop at 1280, for Home, Project, Agent, Changes, Settings and History.
Where the approved set has no dark (or no desktop) screen, its light (or phone) screen stands on the left. Nothing real is shown: invented data only.

What this step settled:
- **History:** the day ("2026-12-29") and "Another day" stand in one row; a bar too short for its words shows none (the words are in the list below); the side margins are those of the other pages.
- **Decline** is one quiet text button and starts at the left edge of the text above it, on Home and on Changes. **What Cirak checks** is one piece of markup on both.
- **An agent's page:** the tinted block starts right under the header and runs to the page's side margins; no white strip.
- A waiting request on History is found by project, workspace and agent (R2559-C P2-1).
