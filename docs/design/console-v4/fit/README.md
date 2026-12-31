# CONSOLE-FIT-1: the real pages beside the approved screens (D190)

Task #2531. How the pictures are made: `go test -run TestFitServe ./internal/dashboard` with `FITPORT=<port>` serves **the fixture of the approved screens** (`internal/dashboard/fit_fixture_test.go`: Hopper, Kindi, Sinan, Popper, the project `cirak` with the workspaces `login-keycloak` and `stuck-worker`, the History of one day; invented data only). Headless Chromium, 390 x 844 and 1280 x 800, the first screen. Left: the approved screen as rendered for S1 (`s1/approved/`); right: the real page. Later slices use the same fixture (`fitHandler()`), and add their pages to the same list.

## Slice 1: the frame (this PR)
Done on every page: **(1)** one title size, 34 px, tight (`h1`, 2.125rem, letter-spacing -0.03em, line-height 1.1; Home has no size of its own); **(2)** one button shape, a rectangle with a 4 px corner, filled or outlined; **(3)** the second row under the header is gone, no address lost (a test walks from the four places to every page the row listed: Settings rows, a quiet "Workspaces" line at the foot of Projects, "All sessions / Executions / Audit" at the foot of the sessions pages); **(4)** the "More" menu is gone, on the phone and on the desktop: who is signed in, which Bridge and the token's date are rows at the foot of Settings, the theme is Settings > Appearance, the phone's header is the name and one quiet link ("All projects", Home only, as in `Main`); **(5)** small text 15 px (`--fs-0`) and 16 px (`--fs-1`).

| Picture | Approved | Real |
|---|---|---|
| `slice1/Home-light-390-vs-Main-390.png` | Main-390 | Home, phone, light |
| `slice1/Home-dark-390-vs-C-Dark-390.png` | C-Dark-390 | Home, phone, dark |
| `slice1/Home-light-1280-vs-A-Desktop-1280.png` | A-Desktop-1280 | Home, desktop |
| `slice1/Project-light-390-vs-C-Project-390.png` | C-Project-390 | a project |
| `slice1/Settings-light-390-vs-C-Settings-390.png` | C-Settings-390 | Settings |
| `slice1/History-light-390-vs-C-History-390.png` | C-History-390 | History |

The approved dark exists for Home only (`C-Dark-390`); the other screens have no approved dark, so light is compared and the real dark is in the same fixture.

## What still differs, and why (not in slice 1)
**Frame:** none left of the five. (The approved `C-History` has a two-row header on the phone; the desk's `Main` has the bottom bar, which is what the real pages follow, as S1 decided.)
**Home** (next slice): the tinted "Refresh / Updated 0 s ago" bar and "Everything since the Bridge started" are still there (the page should renew itself; the second goes to History); on the desktop the columns are not as in `A-Desktop` (left what needs a yes, right Working now and Finished today, time at the right, side margins); the title reads "One thing needs your yes" because the fixture has one waiting session and no machine or pull request to answer (those have no source yet); "hopper asks for a permission" is a lower-case name where the approved is a sentence about the work (needs the job's title); no "Nightingale / 14 min" (Working now carries no minutes on purpose: the model has no start time of a run).
**A project:** each agent is not yet one row that opens itself (a "Details" line stays); a stopped workspace has the "stopped" chip and a long sentence and no Start; Limits and Publishing are not yet one row each; "New workspace" is not drawn (it cannot work from the console yet).
**Settings:** no yellow block for the Claude login that ends within 14 days; "Machines" and "Connected chats" show "Not shown yet" and a command, "Server health" shows "Not read yet" (a value must be read or the row left out).
**History:** the day is a title and the lanes are drawn (the approved wording: the day, the previous day, then "Everything an agent did"); the picker for another day is open and not behind a quiet link; the desktop's tracks with words on the bars are not drawn; the lanes name the project `cirak` where the approved names the workspace.
**Projects list:** "Not a project yet" and "No project" are not yet one quiet line at the foot.

## Slice 2 (task #2546, CONSOLE-FIT-4): Home, a project, the Projects list
Pictures in `slice2/`, taken as above but the **whole page** (the window is as tall as the page, so the bottom bar stands at the foot). The fixture now has the waiting merge (Hopper) as well as Hopper's permission, and workspace buttons.
Pairs: `Home-light-390`/`Main-390`, `Home-dark-390`/`C-Dark-390`, `Home-light-1280`/`A-Desktop-1280`, `Project-light-390`/`C-Project-390`, and (not changed in this slice) `Settings-light-390`/`C-Settings-390`, `History-light-390`/`C-History-390`. Real only (no approved screen exists): `real-only-Project-dark-390`, `real-only-Project-light-1280`, `real-only-Projects-light-390`, `real-only-Home-dark-1280`.

**Every page:** title about 20 px higher (the title's top margin is 8 px, not 16); links "All projects" and "Workspaces" in the action colour without an underline; on a desktop the page and the header have side margins of 6 % of the width (at least 16 px).
**Home:** no Refresh bar (the page reloads itself every 60 s, `<meta http-equiv=refresh>`); "Everything since the Bridge started" is on History, closed, under today only; "Working now" has the time at the right ("14 min", the time of the last sign of life); the name has a capital; the title breaks as approved; on a desktop the title stands over the left column and the right column starts at the title's height. Found on the way: with one request to merge and one session waiting, Home said "1 more are not listed" (it counted the sessions only); fixed, with a test.
**A project:** the whole row opens the agent, no "Details" (directory, branch and last-run text are gone from the page; the agent's own page has its state and last run); at the right "14 min" for an agent that works, "Done" when it last ran today, else "Idle" (never a green "Running"); no "stopped" chip (the sentence says it); Start and Stop at the right of the workspace's name; no raw state; Limits, Publishing and "Archive an agent" are one closed row each.
**Projects list:** "Not a project yet" and "No project" are one closed line at the foot, "Not in a project".

### What still differs, and why
- **Home, "Your MacBook is on a new network"** (Allow / Only this time / Refuse): no source for it yet. The merge request's text is longer than the approved "All checks passed. Ready to merge." and carries Decline and the commit (the buttons of MRG-2); Cirak's own sentence is kept.
- **Home, "14 min" of Working now** is the time since the agent's last sign of life, not "running for": the model has no start time of a run (DESIGN-QUESTION on #2546). The fixture's "Nightingale" and "Katip Celebi" rows are not in the real fixture (it shows what the content of the page yields).
- **Home, desktop:** the title is 34 px (one size on every page, D190 slice 1), the approved desktop title is larger.
- **A project, "Merge" at the right of Hopper:** the row does not know that a merge request waits for that agent (the project page would need the request's agent per row). "New workspace": not drawn, it cannot work from the console yet. "2 of 3 workspaces": the page counts the workspaces it shows ("2 workspaces, 4 agents, 1 running · acme/cirak"). A stopped workspace says "Nothing is lost; it starts again when an agent is asked to work in it." (the approved "after an hour without work" needs the reason, which the model does not have).
- **Settings, History:** unchanged in this slice (see slice 1 list).
- The first screen of the real Home on a phone is longer than the approved one: the merge card carries its own text, Decline and the commit.

# CONSOLE-FIT-2 and CONSOLE-FIT-3 (task #2532, #2541)

## CONSOLE-FIT-2 (D190): an agent's page and its changes

The pictures are in `stack/` (FIT-STACK, task #2547: made again on the frame of CONSOLE-FIT-1). Each one has the approved screen on the left and the real page on the right.

| Picture | Approved | Real |
| --- | --- | --- |
| `stack/Agent-light-390-vs-A-Agent-390.png` | `s1/approved/A-Agent-390.png` | the agent's page, light |
| `stack/Agent-dark-390-vs-A-Agent-390.png` | the same (there is no approved dark) | the agent's page, dark |
| `stack/Changes-light-390-vs-C-Changes-390.png` | `C-Changes-approved-390.png` (from `../C-Changes.html`, without its font) | the Changes tab with a waiting request, light |
| `stack/Changes-dark-390-vs-C-Changes-390.png` | the same | the Changes tab, dark |

The pairs come from `TestFit2Serve` over CONSOLE-FIT-1's projects (`fitProjects`: the project `cirak` with `login-keycloak` and `stuck-worker`). Two differences remain:
- **The agent's line names the project** ("Security, in cirak"); the approved screen names the workspace ("in login-keycloak").
- **The Changes tab's back link is the agent**; the approved link is the workspace (`stuck-worker`).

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

The pictures (now in `stack/`) come from a server that also holds a request of MRG-2 waiting for Hopper. They show three things.

- **The Changes tab is `C-Changes`:**
  - back to the agent, then the title as a sentence ("Hopper changed 3 files");
  - the agent's own summary;
  - the files in the text font at 16 px, with their counts.
- **A waiting request adds Home's card to the foot**, under the same rules (`askWaits`):
  - the sentence of what Cirak checked;
  - Merge, Decline and the commit. FIT-STACK took "See 3 files" away here, because the files are on the page; Home keeps it;
  - then Open in VS Code.
  - There is no Stop on this tab. Merging is never a second way: the buttons post to the same route through the same script.
- **The times and "Its job, from Chat" are 15 px.**

How the changed lines themselves could be shown is a proposal, not code: `changed-lines-proposal.md`.

## Machines (task #2575, CONSOLE-MACHINES)
Pictures in `machines/` (invented data of `machinesFixture`; approved left, real right): `Machines-light-1280` / `E-Machines`, `Machine-light-390` / `E-Machine`; real only: dark, phone and the Settings row.
Done: `/machines` (the table of E-Machines: state with its square, memory bar, the faces of the agents working now, new work, the sentence below) and `/machines/{id}` (E-Machine: when it is removed, the four choices, memory, processor, work that stays there), in the frame, reached from **Settings > Machines** (no item in the main menu; E-Where says "Settings, Machines"). They read `Options.Machines` (`MachinesSource`, two read methods) that NODE-N2 fills; with none, both routes answer 404 and Settings has no row. The gate forwards both and the access table reads them as `see: machines`.
Still different: no **Add a machine**, **Settings**, **Keep it**, **Remove**, **Save**, **Remove now** (and D187's "Remove and forget"): they are writes and the dashboard has no write method; they need a gate template and a socket, which is N2's. The choices of "Remove it when it stays away for" are shown, not buttons. "Memory for agents" on the one page reads the memory the source gives, not an editable field. Approved faces are drawn with a name beside them. The D-Machines rows (shared machines) are not built: they need the people of ADR-044.

## Slice 3 (task #2560, CONSOLE-FIT-7): the last differences on Home and a project
Pictures in `slice3/` (same fixture and method as slice 2): `Home-light-390`/`Main-390`, `Home-dark-390`/`C-Dark-390`, `Home-light-1280`/`A-Desktop-1280`, `Project-light-390`/`C-Project-390`; real only: `real-only-Project-dark-390`, `real-only-Projects-light-390`.
Done: the merge card says "All checks passed. The pull request changes 3 files in cirak." and nothing more, with Merge, "See 3 files" and a quiet Decline; the long sentence and the commit are in a closed "What Cirak checks" (one piece, `mergeChecks`, for the Changes tab to take too). A project: Hopper, whose request waits, has the yellow round and "Merge" at the right and opens the Changes tab; the line under the name is close to it ("2 workspaces, 4 agents"), says no "running", and the repository only where it is not the project's own name; "Workspaces" is at the foot of the list page only. The Projects list says "2 workspaces, 4 agents" at the right. The desktop title of Home is 40 px. No minutes where the start of a run is not known: a project row says "Working", Home's "Working now" says no time (reading a session for every row on every page is a long read; the agent's own page has the minutes).
Still different: "Your MacBook is on a new network" (no source); "14 min" / "6 min" of Working now; "New workspace" (cannot work from the console yet); "2 of 3 workspaces" (the page counts what it shows); the stopped workspace's reason ("after an hour without work") is not in the model; the Settings and History differences of slice 1.

## Minutes of a working agent (task #2643, HOME-MINUTES)
Pictures in `minutes/` (fixture of `fit_fixture_test.go`, Kindi's run started 14 minutes before the page's clock; approved left, real right): `Home-light-390` / `Main`, `Home-light-1280` / `A-Desktop`, `Project-light-390` / `C-Project`.
Done: a working agent says "14 min" at the right of its row on Home (Working now) and on a project, as the approved files do. The source (`cmd/cirak/projectagents.go`) reads the start of the run for agents that work now only: the time of the newest prompt (a `user` line that is text, not a tool result) in the last 256 KiB of the agent's newest transcript, through the same root and bounds as the last-run scan. Not found, unreadable, under a minute or over a day: the row keeps "Working" (Home: nothing at the right).
Still different: "Nightingale 6 min" is not in the fixture; an agent that holds a slot but has had no prompt for a day reads "Working". An earlier note (above) says the Home figure is the last sign of life: that is replaced by this.

## A quiet real console (task #2652, CONSOLE-LIVE-28, first PR: items 1 and 3)
Pictures in `quiet/` (fixture `quiet_fixture_test.go`: two stopped workspaces made before names, nothing ran today; real only, there is no approved screen for them): Projects, a project, an agent with what it did last, an agent with nothing to read; phone light and dark, desktop.
Done: the Projects list says "2 workspaces, 4 agents" as the project's page does (the list was built without rows, so it always said "No workspace yet"; the source now counts them without reading a workspace, `ProjectPageRow.Held`, one wording `countsLine`). The page of an agent in a stopped workspace shows what it was asked and what it said last, read from its transcript on the host (last 256 KiB, `ProjectAgentRow.Last`, nothing is started); with nothing to read it says why in one sentence and what Start does.
Still different: the Changes tab of a stopped agent has no files (the file list needs a session the Bridge reads): the sentence says so; items 2 and 4 to 8 of the issue are for the next pull requests.

### Quiet Home (task #2652, CONSOLE-LIVE-28 item 2)
Pictures `quiet/Home-*`. With nothing waiting Home shows "Last finished" (up to three agents that last finished on earlier days, with the day in the reader's short form), then "Your agents" with the state of each, and with no agent at all one sentence on starting work from Chat. Home now asks the source for the workspaces of the first eight projects (the list model carries only counts), which also lets "Working now" be filled on a real console.
Still different: no approved picture exists for this state; the two lists repeat an agent (the second gives its state).

### Machines, round 2 (task #2587, FIX-2578; main merged first)
Pictures in `machines/` retaken at the same cut (desktop 1280, phone 390x844), after merging main. Done (R2578-B P2-1): the machine page starts with the back link (15px/500, `8px 20px 0`, no "cirak" bar on the phone); desktop content at most 1184px with 48px edges; title 40px/1.05/-0.03em (32px/1.08 on the phone); the chosen removal time is a filled teal button, the others framed, all sharing the row; Memory/Processor side by side; "One agent has work there" is the tinted box; no square in the state row of the machine page; "Working now" shows faces only (name as alt text), overlapping 8px with a 2px ring; the memory bar is 12px in the primary colour. P3: the id is checked with `machine.ValidMachineID` before the source is asked; non-finite or negative memory reads "Unknown"; four faces and sixteen machines are tested.
Still different: Memory and Processor are read-only text, not fields; no buttons (writes, N2's); the phone list is the table in a sideways-scrolling wrapper, not the approved phone list that keeps Machine and State and moves the rest into the machine page; the stylesheet cap went from 44 to 46 KiB for these pages (main had 0.7 KiB left).
## Home and the account (task #2659, D199)

`account/`: the quiet Home (F-Home, F-Desktop), the page of the person who is signed in (F-Account) and the page of an agent in a stopped workspace (says Stopped, has Start), phone light and dark and desktop light, from the quiet-console fixture with the operator "Ada". These are real renders, not approved screens.

### Home beside F-Home and F-Desktop (task #2683)
`account/Home-*` retaken: the title on one line, the server's line with its square, the name and initials in place of "All projects", "Finished last" (what was done, the day only, a line between rows), the Chat box, "Ready to go on" (three at most, not in the list above, project and workspace, Asleep; no heading when none is left), two columns on a desktop. Still different: the pictures use the real fixture's faces and names, not F-Home's; "what was done" is the first sentence of the agent's last answer cut at one line (an agent in a running workspace has no readable answer: its job from Chat is shown).

## Settings, Health, Publishing and Sign-in in both languages (task #2710, LANG-2a)

`inner/`: the four pages, English and Turkish, phone light and desktop light, and Turkish phone dark (`<Page>-<en|tr>-<phone|desktop>-<light|dark>.png`), from the quiet fixture (`X-Cirak-Operator: Ada`, `X-Cirak-Lang: tr`). Done: every word of the four pages (rows, values, the Claude-login block, the health rows and chips, the publishing card and its token form, the sign-in states, settings and linked sign-ins) comes from the catalogue; the explaining texts stand in a closed `<details>` with an arrow; the config key names are gone from Publishing and the sign-in's no-socket card says them only inside its closed how-to.
Still different: the fixture has no publishing and no profiles, so the token form of Publishing and the account rows are not in the pictures (the tests hold them); Health and Sign-in keep their older layout (a key/value list and cards), not F-Settings rows; the Accounts page is not converted (see the report).
## Settings > GitHub (task #2713, PUBLISH-PAGE, D210)
`github/`: `/settings/publishing` (`Publishing-*`), the key's page (`Key-*`), the Bridge's own switch (`On-off-*`) and the yes to a public repository (`Public-set-*`), phone and desktop light, phone dark, in the state "key set, two projects, one on" (`-set`), with no key (`-none`) and with the Bridge's switch off (`-off`). Serve a state with `PUBPORT=<port> PUBSTATE=set|none|off go test -run TestPublishPageServe .` in `internal/dashboard` (header `X-Cirak-Operator: Ada`).
Done: F-Publishing (Keys with the key's state and one button, "Agents may publish" with a switch a project, one closed link for the long text), F-Key (New key, Works until as a date field, "No key yet?", Save and Cancel, "Remove this key" as a quiet link), F-Key-None (the sentence, "Not set", Add, "Add the publishing key first."); no box on the list.
Still different: "Public" / "Private" under a project is not known to the console, so the line under a name is its repository (or "Public, you said yes" is not shown: the yes has its own page); "Reading private projects" is left out until C's CLONE-KEY, as asked; not compared pixel by pixel with the approved files (no tool).
### HOME-FIT-2 (task #2702)
`account/Home-*` and `account/Account-*` retaken: 12px above and 16px below "Copy this sentence" in its box; the person's square light with dark letters (white on the account page's tinted head); the account page's facts (light, not bold labels, 40px rows, no link, "On" without :443), a gap, then the rows that open something in bold; a Home row of an agent that has said nothing shows its kind of work ("Tests").

### The question of a button, in the page (task #2751, CONFIRM-IN-PAGE, D219 (7))
`confirm/`: an agent's page with the Stop question (phone and desktop, light; phone and desktop dark) and the state after Escape ("login-keycloak was not stopped.", the button back and focused). The pictures were taken with `window.confirm` replaced by a function that throws, as in a browser that blocks the window: nothing breaks. The same question (one sentence, "Stop"/"Keep it running" and its sisters) stands for Stop anyway, Clear downloads, Delete a secret and Clear the OpenCode body; only Stop is pictured. Not compared pixel by pixel with an approved file (none exists for the question).
### Settings > GitHub, round 2 (task #2748, PUBLISH-PAGE-2)
`github/` retaken. Done: links ("Open GitHub", "What agents can do on GitHub", "Turn off ...") in the link colour at weight 500; the row "Public projects" with "cirak needs your yes" or "Your yes is given" (none when no project is on); "Turn on" and "Replace" never wrap (the text beside them does); the two statements of "Turn on for the whole Cirak" are 24px boxes with the text beside them; the gap above "What agents can do on GitHub" is gone.
