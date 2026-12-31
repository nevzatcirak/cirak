# Console v4: the approved design (D172, D174, D175)

The maintainer approved these screens on 2026-12-28. Files: `Main` (home, phone), `A-Desktop` (home, desktop), `C-Dark`, `A-Agent`, `C-Project`, `C-Changes`, `C-Settings`, `C-History`, `C-Team` (the agents). Approved on the same day as well (D180, D181): the remote machine, `E-Password`, `E-Where`, `E-Wait`, `E-Running` (the page on that computer, reachable from it only), `E-Machines` and `E-Machine` (the main Cirak). Approved as well (D182): `D-*` (several users, D176, D179).

- **Four places:** Home (what needs a yes, then who works now), Projects (project, workspace, agent, changes), History (the day's tracks), Settings.
- **Colours:** ground `#FFFFFF`, ink `#17262B`, quiet text `#4A5E63`, lines `#D5DFDF`, tint `#DDEBEA`, action `#0B5A5E`, needs you `#F2B824`. Dark: `#122024`, `#E8F0F0`, `#A3B6B9`, `#2C4247`, `#1F3D40`, `#7CCFCB`, `#F2B824`. No blue.
- **Type:** Schibsted Grotesk (SIL OFL), served by the console itself; sentence case; body 16 px.
- **No card around everything:** lines and space divide. Yellow only for what waits for a person.
- **Faces** (`faces/`): own drawings, one for each name of D171, round, never used for a person.
- **Words:** what a person knows ("Working for 14 minutes"), never `Guard: Held`, `Lifecycle root`, an em dash for a missing value. A value that is not known is not shown.
- **The console acts, it does not talk with agents** (D174).
- The pages are static examples with invented content; the real ones stay server-rendered under the present CSP.

## Approved on 2026-12-30 (D199, D200)

- `F-Home`, `F-Desktop`: Home when nothing waits. Never an empty page: the state of the server, what finished last (with its day), one sentence to start work from Chat, the agents that can go on. When something waits, `Main` and `A-Desktop` stay as they are.
- `F-Account`: who is signed in. The name and the initials stand at the top right of Home on a phone and of every page on a desktop, and open this page. A person has a square with initials, never a face (faces are the agents').
- `F-Settings`, `F-Settings-Desktop`, `F-Agents`, `F-Apply`: the console is the place where Cirak is set up. Each row opens a page that can be changed and saved.
- `F-Publishing`, `F-Key`, `F-Key-None`, `F-Key-Project`, `F-Key-Clone`: the GitHub page says first what is set. The boxes for a key come only after Replace or Add. A private project that cannot be read says so and leads to the key that is missing. A project publishes with the common key unless it has a key of its own.
- `F-Danger`, `F-Danger-Yes`: settings that open more ask for a fresh sign-in, and come back by themselves without your "it still works" within 5 minutes.
- `G-Agent`, `G-Agent-New`: an agent's page says its project and workspace, the job it was given, what it said last and why it has its name. `G-Workspaces-Desktop`: workspaces by project as a table on a desktop; on a phone the same rows stand below each other.
- `G-Work`: where an agent stands with its work: not committed, committed but not on GitHub, on GitHub. The shortest true one of the three stands on the agent's page, on the project page when something is not saved, and on the page that archives it.
- `G-Project`: who works where and on what; nothing about archiving on it but one row. `G-Cleanup`, `G-Archive`, `G-Archived`, `G-Archived-One`: archiving is a page of its own that says what is kept and what is gone, for one agent or several; the page is the second yes, nothing is typed. The work of archived agents is found, downloaded and deleted there; it is never deleted by itself unless the owner says so.
- `H-Login`, `H-Login-Desktop`, `H-Login-Password`, `H-Login-No`: the page before the console. It shows only the ways that are on; with one way it goes there at once. An account that may not come in is told which account it is. `H-Ways`: the ways to sign in, in Settings; a new way is tried before it is on. The faces are Cirak's own; the small "logo" squares stand for the official marks of the providers.

## Approved on 2026-12-31 (D234): wide screens

- `I-Home-Desktop`: on a wide screen Home is one table of every agent (agent, project, its job, state, its work, when), with a filter by project, and no chosen boxes. What waits for a person stands above it, as in `A-Desktop`. It takes the place of `F-Desktop`.
- `I-Agent-Desktop`: the list of agents by project on the left, the agent in the middle, the facts on the right. Its job is what the agent was asked first, not the last message. "What it did" is one row for each run. Then where its work stands (`G-Work`).
- `I-Account-Desktop`: the settings have a menu at the side, and the account is a page in it. The menu shows only pages that exist.
- Projects and History follow the same frame. A phone keeps one column (`F-Home`, `G-Agent`, `F-Account`).

## Chosen on 2026-12-31 (D236): the bar on a phone

- `J-Bar-C`, `J-Bar-C-Dark` (Turkish): the four places float at the bottom as one rounded bar. The open place shows its icon and its name on the action colour; the others show the icon alone, with their name for a screen reader. When something waits for a person, the icon of Home carries the number in yellow, on every page. The bar stays while the page moves. The icons are Cirak's own.
