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
