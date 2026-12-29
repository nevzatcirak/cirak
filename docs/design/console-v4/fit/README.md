# Fit of the real console to the approved screens

## CONSOLE-FIT-2 (D190): an agent's page and its changes

| Approved | Real, light | Real, dark |
| --- | --- | --- |
| `A-Agent-approved-390.png` (from `../A-Agent.html`) | `Agent-390.png` | `Agent-390-dark.png` |
| `C-Changes-approved-390.png` (from `../C-Changes.html`) | `Changes-390.png` | `Changes-390-dark.png` |

**Invented data only.** The real pages were served by `TestFit2Serve` (`internal/dashboard/agentwork_serve_test.go`, off unless `CIRAK_FIT2_SERVE=host:port` is set) over the content of the approved screens. No host data and no real session were used. Headless Chromium (Playwright's `chromium-headless-shell` 1260, Linux arm64), 390 x 844, the first screen only. Light and dark come from `prefers-color-scheme`. The approved files were drawn by the same browser without their font, so their letters differ a little.

### What the real page shows

- **Header:** the face, the name in the large title size, the craft and the project, and "Working for 14 minutes". The minutes are the start of the newest run that has not ended; with no open run the page says "Working now" or when it last ran.
- **What it did:**
  - the job box ("Its job, from Chat"), in the approved surface colour with a 4 px corner;
  - the agent's own last answer, a few lines;
  - the steps of the newest run, with the time they took when the history knows it for every call;
  - what an open run does now.
- **Changes, N files:** the second tab, from the same read. Each file shows its line counts.
- **Footer:** "Open in VS Code" and the Stop of its workspace, only when they work. The Stop says the agent's name ("Stop Kindi") only when the agent is the workspace's one agent. Otherwise it says "Stop", because it stops the whole workspace.

### Where it differs from the approved screens, and why

- **Steps say what the history carries, never more.** It keeps no command and no output of a tool (ADR-041 invariant 8), so "Ran the tests, one failed" becomes "Ran 2 commands, one failed". "Running the tests again" becomes "Running a command".
- **The changed-file step row shows the time, not "+24 −6".** The line counts the Bridge keeps are of the whole session, not of one run; the Changes tab shows them per file.
- **The Changes tab lists files with their counts and no diff lines.** The Bridge keeps counts only (ADR-041 T4), never a line of a change.
- **Merge is not on this tab.** It stays where MRG-2 put it: Home and the project page.
- **Colours and buttons come from the console's own tokens and button style.** The stylesheet has no new token and stays under its 40 KiB cap:
  - header: `--tint-info`;
  - job box: `--surface-low`;
  - the "what it does now" square: `--primary`.

## CONSOLE-FIT-3 (D190): Merge on the Changes tab

`Agent-390*.png` and `Changes-390*.png` were made again by the same server, which now also holds a request of MRG-2 that waits for Hopper. They show three things.

- **The Changes tab is `C-Changes`:**
  - back to the agent, then the title as a sentence ("Hopper changed 3 files");
  - the agent's own summary;
  - the files in the text font at 16 px, with their counts.
- **A waiting request adds Home's card to the foot**, under the same rules (`askWaits`):
  - the sentence of what Cirak checked;
  - Merge, Decline and "See 3 files", and the commit;
  - then Open in VS Code.
  - There is no Stop on this tab. Merging is never a second way: the buttons post to the same route through the same script.
- **The times and "Its job, from Chat" are 15 px.**

How the changed lines themselves could be shown is a proposal, not code: `changed-lines-proposal.md`.
