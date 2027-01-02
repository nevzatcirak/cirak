# Release notes

Operator-facing changes that need an action on upgrade. The GitHub release page carries the generated changelog; this file carries what an
operator must do.

## v0.1.0-rc.34 (not cut yet: what main will hold)

This part is written for the person who runs Cirak. It lists what this release holds that rc.33 does not.

### Before you upgrade

1. **There is nothing to do on a host install.** No default that you use changes, and `cirak upgrade --channel rc` is used as before. There are two new settings, both unset or off: `workspace.opencode_in_workspaces` (see "What is off") and `workspace.docker.uid_map` (only for Cirak in a container, written by the install script).
2. **A session of OpenCode that answered "session busy" or "upstream unavailable" for ever can be opened again from Chat**; the two points on long and on orphaned sessions below say how.

### What you will see

- **A new Home.** The title says how many agents work and how many things wait for you. What waits comes first as a card, the agents who work follow with the step they are at, and the live map stands beside them on a wide screen and above them on a phone. The map is there also when nobody works, and who waits for you is marked on it. The notice that the last refresh failed is said only when one failed.
- **An agent's page tells what it did, step by step.** One list: the hour, what it did in words (ran a command, read or wrote a file, what it said), how long it took, and "Open" where the command and its output can be seen; they are fetched only when you touch it, redacted and cut to a few KiB. New steps come in by themselves and never move what you read. The result, the changed lines and the technical details stand at the right; earlier jobs are folded.
- **Every agent has a name of our list and a face**, an OpenCode session too. The name belongs to the session and stays the same after a restart. The page of an OpenCode agent is still the session page of rc.33; the new page for it follows.
- **Long OpenCode sessions work.** OpenCode keeps with each message the whole text of every file a turn changed. Over 8 MiB Cirak could not read the session: a working agent was shown as unknown, and after that every prompt was refused. That part is skipped now while it is read.
- **An OpenCode session whose last answer never ended can go on.** After a restart of OpenCode or of Cirak in the middle of a run, the refusal of a prompt says that the answer looks orphaned, and the same prompt with `settle_orphan` goes through: Cirak looks twice, writes an audit line and sends it. It cannot prove that a process the old answer started is dead.
- **Stopping a run refuses its open question first.** A permission question of a stopped OpenCode run's own session no longer keeps the session waiting (a question of a helper it started may still), and the card on Home says what you can do. Allowing a question from the console is not in this release.
- **Chat can open an OpenCode session on a server with a projects folder.** rc.33 said so, and on such a server it did not hold: a folder where no session may be made was counted too.
- **`cirak upgrade`, `cirak restart` and `cirak stop` name the run they wait for**: which session, since when, whether it works or gives no answer, and what `--force` would lose.

### The install with Docker

- **The first install with workspaces has run from nothing to the end** on clean Ubuntu 24.04 machines of GitHub: images, install, sign-in, a project, a workspace, the console, an upgrade and the undo. The workflow runs on amd64; the same steps ran once on GitHub's arm64 machine (2 January, before this release was cut). It has not been run on a server that already has a Cirak, and no image is published yet: the images are built from this repository.

### What is off in this release

- **OpenCode in a project's own container**: the program can be put into the parts (`cirak workspace apps build --opencode FILE`) and a switch is there (`workspace.opencode_in_workspaces`, off). Turned on it does not yet open an agent for a project; leave it off.
- **Allow once from the console**, **VS Code on an agent's workspace**, **several users**, **Kubernetes** and **your own machines** are not connected, or experimental and off.

### Going back to rc.33

- Nothing has to be removed, as long as the two new settings are not in your configuration file: rc.33 refuses a name it does not know.
- An install with Docker and workspaces that was upgraded to rc.34 is not taken back to rc.33 by the script: rc.33 refuses the folders' new access entry.

## v0.1.0-rc.33 (released 2 January)

This part is written for the person who runs Cirak. It lists what this release holds that rc.32 does not.

### Before you upgrade

1. **There is nothing to do.** The release adds no setting and changes no default. Your settings, workspaces, agents, published branches, archives and the sign-in of the console stay as they are, and `cirak upgrade --channel rc` is used as before. The container install is unchanged.
2. **The console unit is watched and started when its name is `cirak-console.service`.** If that user unit is installed and enabled, `cirak status` and `cirak doctor` now say whether it runs, is restarting, or is not running; `cirak restart` and the end of `cirak upgrade` start it when it is down, and reset its failed state first when that is what stops it. A console unit with another name is not looked at or started. A console stopped on purpose with `systemctl --user stop` is still installed and enabled, so it is reported as not running and started again by `cirak restart`; disable it as well if it is meant to stay off. If the console cannot be started, `cirak restart` and the end of `cirak upgrade` now end with an error that names the command to run by hand, although the Bridge itself has started again; rc.32 did not look and so did not say it.
3. **A plan for moving a host install to Docker is only a plan.** `docs/deploy/MOVE_TO_DOCKER.md` and `scripts/ops/move-check.sh` are in the tree: the plan has not been run on a server. The check script only reads and changes nothing; it prints `fits`, `note` or `BLOCKED` for its points. Nothing in the upgrade runs it or changes a step.

### What you will see

- **A new look for the console.** Buttons have one height and corner: one filled button for the main action, an outlined one for the second, plain text for the rest and red text for removing. A small job opens over the page: from the right on a wide screen and from the bottom on a phone; without JavaScript the same link opens the page it did before. Rows, names, buttons and the menu are never underlined, and hover styling is for a mouse only, so a touch leaves no mark behind. On a phone a page's actions stand under its title, the main one first and as wide as the page.
- **Home, Projects, History, Settings and an agent's page.** On a wide screen Home lists the agents in rows; the table is gone. What waits for you comes first with its answer beside it, then the live map, then the agents. Projects shows one row per project: its name, one line on its state (waits for you, how many agents work, asleep), the faces of its agents and a chevron on a wide page; the counts of workspaces and the extra line between rows are gone. A project's page ends with "This project". History shows days one below another (Today, Yesterday, a date), not one day a page: a row has the face, the agent, what it did in one line, how it ended and how long it took, with the project switch above and "Older" below; the sentence about the Bridge is gone. On a wide screen Settings keeps its list at the left and shows the chosen setting beside it; on a phone it shows the list, then one setting. An agent's page puts its actions at the right of the title on a wide screen and under it on a phone, with "Go on in Chat" first on a phone; Changes is the first row of its facts at both widths. On a phone the agent's runs are shown after what it said last.
- **A long OpenCode run is not given up.** Cirak follows a run until `liveness.monitor_max_s` (2 hours when you set nothing); one failed look at OpenCode no longer ends it. The answer of a prompt says until when it is followed (`monitor_until`).
- **A locked OpenCode session can be opened again.** When a run's end is not known and OpenCode no longer works on it, `interrupt_execution` closes it as interrupted and the session takes the next prompt. The refusal of a prompt names that way.
- **Chat can open OpenCode sessions again** on a server where OpenCode runs as its own user: a folder only Claude Code uses no longer stops it.
- **The result counts an agent's own edits.** `tool_edits` says how many edits in how many files the run made, also when they lie in a repository inside the session's folder (an edit made with OpenCode's `patch` is counted, its files are not); a turn that changed the branch says that its numbers hold files that came with the branch.
- **History's day is your day**, not the day of UTC, and a run whose end is not known says "No answer since" and a time instead of a running clock.
- **OpenCode rows on the live map.** For each OpenCode session whose run Cirak started, the live map and its list show a row: the session's title (cut like a job title) or "OpenCode", the word OpenCode as its tool, its steps and the model its run named when known, a mark "OC" instead of a face, and a link to the session's page. A permission wait marks it as working and waiting. An OpenCode session from another client, or one from before this Bridge started, has no row. A session list that cannot be read within two seconds leaves out the OpenCode rows and the "waits for you" marks, and keeps the Claude Code rows.
- **A job line does not begin with a commit's number.** A line on Home that began with a short commit number, as in "Finished last", keeps its subject and loses the number; a line that was only the number gives way to the next line. This holds for the last answer and the job title. The number stays where it is a link or a detail on the agent's page. Words that happen to be hexadecimal letters, a quantity of digits and a number inside a sentence stay as they were.
- **Fourteen Turkish texts that read wrong or unclear are corrected.** They are on the clean-up card, the sign-in texts about private and loopback addresses, History when it is not kept, the note on a stopped workspace, repositories not yet projects, removing a project, the publishing approval, how long agents work, archive errors and the live map's note that its picture is old.

### What is off in this release

- **OpenCode in a project's own container**, **VS Code on an agent's workspace**, **several users**, **Kubernetes** and **your own machines** are as in rc.32: not connected, or experimental and off.
- **The new page of an agent** (every step in order) and **the new Settings** are drawn and not in this release.

### Going back to rc.32

- Nothing has to be removed: this release adds no setting and writes no file in a form rc.32 does not read.

### Fixes

- **Small look fixes.** Home names an agent once; a phone page's title has room above it; the end of a failed run is readable on a white background.

## v0.1.0-rc.32 (released 1 January)

This part is written for the person who runs Cirak. It lists what this release holds that rc.31 does not.

### Before you upgrade

1. **There is nothing to do.** `cirak upgrade --channel rc` asks the new program first, as it did for rc.31: it checks your settings with the new program before anything is stopped or replaced, and a refusal leaves you where you were.
2. **There is no new setting and no setting has another default.** Your settings, workspaces, agents, published branches, archives and the sign-in of the console stay as they are. Everything below needs nothing from you.
3. **The container install is unchanged** (`CIRAK_APPS` is rc.31's and stays as it is).

### What you will see

- **A prompt from Chat may name a model.** For a Claude Code session, when `harness.claude.models` is not set, a prompt may name `default`, `opus`, `sonnet` or `haiku`, and `get_harness_capabilities` lists them (`default` is what runs when no model is said). When you set `harness.claude.models`, that list is what may be named instead.
- **The limits an answer names are those of that run.** A prompt that names a lower `max_turns` or `max_minutes` is answered with those lower numbers, not the session's own, and `get_execution_status`, `wait_execution` and `get_execution_result` name them too. A title Chat gives `create_session` is not said to be kept: the answer's `title` stays empty unless something kept it, and `title_note` says why (it chose the new agent's name, or it was not kept). The limits are in the answer only for a run the Bridge started itself: for a run it did not start (as after a restart) `execution.limits` is absent.
- **An agent's page stands beside the list of agents by project.** From 1000 pixels wide, the page of an agent has the agents by project at the left (the open one marked), the agent in the middle and its facts at the right: state, branch, time worked and cost (a fact that is not known is not shown). Its job is the first request, with its day and time. "What it did" is one row for each run, the 20 newest. "Its work" shows only where a source gives an agent's work. The same list stands at the left of Projects, of a project's page and of History. Under 1000 pixels the page is the one column it was. No setting changes.
- **The live map on Home.** Home has a section with a map of who works: each agent with its face, the step it is on (reading, thinking, writing, running a command, testing, GitHub, the internet, a message) moving towards the agent or away from it, a ring on the one that works and a yellow "!" on the one that waits for you; a failed test is a red cross. Next to it are "Now" and "Latest" in words, and a switch between the map and a list (your browser keeps your choice, on this device only). The page asks every 2 seconds while someone works, every 30 seconds otherwise, and not at all while the tab is hidden; if an answer fails the picture stays and says how old it is. Without JavaScript Home is the list of today. **The live map shows Claude Code agents only; OpenCode agents are not drawn yet, and OpenCode comes later.** The map draws at most 64 agents, those that work first, and says how many it leaves out. With reduced motion there is one still shape and the ring does not turn.
- **An agent's own live map.** The page of an agent has the same drawing for that agent alone: the agent in the middle, its stations around it (you, thinking, files, commands, tests, GitHub, the internet, helpers) with the count of the run on each, and under it "now" and the counters in words. It shows only while the agent works or waits; afterwards it is one line: the last run's counters and how it ended. A failed test shows red crosses on the line and the tests station keeps a **red ring** until a later test ends without an error. The tool, the model that ran and the machine stand under the job; what is not known is left out.
- **Home's words for an agent.** Waiting for you (a merge request of Chat waits on it, or it waits for input), Working, Ready (no title, no request, no run yet), Stopped (its workspace is stopped, with how long it was idle when the idle timer stopped it) and Finished. The job of an agent is its title, else its **first request** (its first line, secrets masked, at most 200 characters, kept once by the Bridge when the session accepted it). `create_session` may also say `short_job` for a project's agent: its job in one or two words, 18 characters at most on one line, shown under its name on the live map; a longer one is refused, not cut. Agents made before show what they had ("No job yet").
- **Archives lists what a removal kept.** The page that listed archived agents is "Archives" and lists three kinds: agents, workspaces removed with their export and projects removed with their copy (removals made before this release are found too). Download and Delete work for each, with the same check of the archive against its list of files first. A folder that cannot be read is listed as such and can be neither downloaded nor deleted from the page. "Delete by itself" still covers agents only; two new boxes, "Also workspaces removed with their export" and "Also projects removed with their copy", widen it when you tick them. After a project is removed the page says "Its copy is in Archives".
- **Six small things the console showed wrongly.** The Project column of Home's table takes the room the names need (one line, the full name on hover). The "Cancel" link goes with the "Remove" button once a project is off the list. "Decide first" links lead to the workspace with a way back ("Back to removing <project>"). "Server health" says "Server needs a look" with the check's own text where a host check refuses or warns, as Home does. On "Settings you can change" the value stays beside the name, "Not set" says what applies ("Not set (600, built in)") where the key has a documented default. A job title shows no Markdown marks.
- **The first install reads what dpkg says.** `first-install.sh` took a package dpkg only knew of (removed, its configuration left) for an installed one and stopped at stage 3 with a missing `dockerd-rootless-setuptool.sh`. It now counts a package as present only when dpkg says `install ok installed`, names the step it stopped at, and the first-install trial blocks at once with the script's last line.
- **The model of an agent, and the model that ran.** `create_session` may name a `model` for a Claude Code agent of a project's workspace (the same closed list as a prompt), and a later prompt without one runs with it; a prompt that names one changes it. Where the agent has no record to keep it in (a session opened by a root, an older workspace, a record that cannot be written) the answer has no `model` and says the model is not kept, and each prompt names its own. `get_session` and the catalog say `model` (what the agent was asked to use) and `model_ran` with `model_ran_short` ("Opus 5.6"), the model its last run named as it ran; what is not known is absent, and the asked model is never shown in its place. OpenCode has no `model_ran`.
- **The installer may bring Docker's rootless package.** Where apt has no package `docker-ce-rootless-extras` (as on a host without Docker's own apt source), `first-install.sh` shows the plan and asks, unless `--yes` is given, before it changes anything; without `--add-docker-apt-source` it stops and names three ways on. With the flag it adds Docker's own apt source (its key and one file, both recorded; `undo` removes them) and goes on. Nothing is changed before you have seen the plan.
- **Small things of the live pages.** The red ring of the tests goes when a later test ends without an error, not when the next one starts. An agent that waits for a permission or an answer says "Waiting for you" on the map, in the list at the left and under its name. The Turkish words of the tests read "Testler başarısız oldu ve o zamandan beri geçmedi.", and the sentence about failed tests stands on its own line under the counters at every width.

### What is off in this release

- **The live map draws Claude Code agents only.** An OpenCode agent stands in the list and has no map.
- **The login page** exists only where Cirak signs people in itself (`console.login` other than `proxy`); behind a proxy it is not there. Unchanged from rc.31.
- **The second yes** of a change that opens more is not built: as in rc.31, such a change is made in the settings file.
- **Several users** and **a file for an agent** are as in rc.31: built, not connected.
- **Kubernetes workspaces** and **your own machines** are unchanged: experimental and off.

### Going back to rc.31

- **Nothing in the configuration file has to be removed.** rc.31 reads every key this release reads.
- **`workspaces.json`** gains `first_requests` and `short_jobs` for an agent (after the first prompt this release accepts or a `short_job`) and, once an agent is given a model, `agent_models` and `ran_models`. rc.31 reads that file strictly and reports it as invalid when it holds a field it does not know. Before you go back, stop the Bridge and put back a copy made before you upgraded, or take those fields out.
- **`archives-policy.json`** gains `also` only when you tick one of the two new boxes; rc.31 refuses a policy that holds it. Untick the boxes first, or take the `also` field out.
- Archives of workspaces and projects are only folders and stay where they are; rc.31 lists agents only.

### Known limits

- The live map draws Claude Code agents only; OpenCode comes later.
- The page of an agent reads the same answer as Home, at most 64 agents, those that work first; an agent past that bound shows no map.
- The map has not been looked at in every browser and every width; if a picture is off, tell us.

## v0.1.0-rc.31 (released 31 December)

This part is written for the person who runs Cirak.

### Before you upgrade

1. **From rc.30, `cirak upgrade --channel rc` asks the new program first**, as it did for rc.30: it checks your settings with the new program before anything is stopped or replaced, and a refusal leaves you where you were.
2. **Nothing is switched on by the upgrade, and this release adds no setting to the configuration file.** Your settings, workspaces, agents, published branches and the sign-in of the console stay as they are. Everything below that you will see (the table on Home, the bar on a phone, the names in Turkish, the question in the page) needs nothing from you.
3. **If you run Cirak in the container (`deploy/cirak-container`)**, the compose file for workspaces now asks for one more line in `.env`: `CIRAK_APPS`, an absolute folder **outside** `CIRAK_DATA` with Cirak's parts (the wrapper and the agent, built by `cirak workspace apps build --without-claude`), mounted read-only at its own path. The compose file refuses to start until the line is set (a Bridge started without the parts could not remove, export or publish from a workspace). The first install makes the folder and sets the line; to move an existing install to a new image use `bash first-install.sh upgrade --image NAME@sha256:...` in the folder of the first install (`--dry-run` shows the plan, `--yes` skips the question). It builds the parts of the new image's own release into a new folder next to the old one, puts their pin into your template, sets `CIRAK_IMAGE` and `CIRAK_APPS`, and starts the stack again. It never brings Claude Code.
4. **For your upgrade script:** there is no new key. The one value that is new is `CIRAK_APPS` (container install only; it ends up in `workspace.apps_dir`, which is not new), and `cirak container-init` has two new flags, `--apps-dir DIR` (write the folder at the first start) and `--set-apps-dir DIR` (change that one value in the file that is there and nothing else).
5. **Every new or changed setting, file and folder, for the upgrade script:**
   - **Settings (`config.json` or the environment):** none new, none changed, none with another default. The two the buttons of "Cirak's settings" need are rc.30's: `settings.dir` (`CIRAK_SETTINGS_DIR`, a folder the Bridge may write) and `console.settings_socket` (`CIRAK_CONSOLE_SETTINGS_SOCKET`, an absolute path that is no other socket of the Bridge). Set the socket for the Bridge **and** for the console's own process, and do not run with `server.read_only` (a read-only Bridge opens no write socket). A Bridge with the socket and without `settings.dir` refuses to start. "Cirak's settings have a Change button" below says what the page shows when one of them is missing.
   - **Environment of the container install:** `CIRAK_APPS` (new, see 3).
   - **Folder of Cirak's parts** (`CIRAK_APPS`, `workspace.apps_dir`): outside `CIRAK_DATA`; owner uid 65532 (the Bridge in the image), mode 0755, with `bin/cirak-ws-run` and `bin/cirak-ws-agent` inside, 0755, the same owner. A new release builds its own folder (`apps-<release>`, next to the old one); the old one can be removed when no workspace uses it. `CIRAK_DATA` itself stays 0710, owner 65532.
   - **`archives-policy.json`** in `workspace.artifact_dir`: made by the Bridge when you choose "Delete by itself"; owner the Bridge's user, mode 0600; nothing is made before that.
   - **`cleanup_requests.json`** in `projects.registry_dir`: made by the Bridge at the first request from Chat to clean something up; owner the Bridge's user, mode 0600, at most 40 entries.
   - **`projects.json`** in the same folder is the file it was (0600, the Bridge's user); it gains `common` (how long agents work for every project) and, in a project's limits, `max_steps` and `max_hours`, but only after you set them in the console. Files written by an older Cirak are read as before.
   - **`config.overlay.json`** in `settings.dir` (rc.30's, 0600 as it was) is where the buttons write.

### What you will see

**Home is one table on a wide screen.** From 1000 pixels wide, Home lists every agent that is not archived in one table: the agent (face, name, kind of work), its project, its job, its state, and when. Working agents come first, then those that sleep, then by the last change. A "Projects" row with "All agents" and one link per project filters by project (`/?project=shop`; an unknown project shows all); what waits for you stays above the table, and at most 50 rows are shown; "Show all" and the number (`?all=1`) shows the rest. A phone keeps its one column. The job is the title the agent has; a title that is only a branch name (`cirak/shannon`) or a path is not a job and reads "No job yet". The same holds for the agent's card on Home: a branch name (`cirak/shannon`) or a path is never shown as an agent's job.

**The bar at the bottom of a phone.** Under 60 rem the four places sit in one rounded bar above the bottom edge: Home, Projects, History and Settings; the open one is a pill with its name, the others are icons (each keeps its name for a screen reader). The number of things that wait stands on Home's icon on every page (`9+` past nine).

**Faces for every name.** Seven names had a letter and no picture (arf, biruni, euler, gauss, lovelace, noether, turing); all eighteen have a face now.

**A Turkish title chooses the agent's name too.** "Sıralama algoritmasını düzelt" now names the agent after the work (harezmi), as "fix the sort" did. Turkish words carry endings (`sayfasını`, `düzeltmesi`): a word of five letters or more matches the start of a word, a shorter one only itself or with a plain ending. English titles choose exactly the names they did.

**The console in Turkish, further.** Settings, Health, Publishing and Sign-in (the explaining texts are short and closed), then Projects, a project, an agent's page and History, each word from one catalogue in both languages. The language is still chosen from the cookie the account page sets, else from your browser, else English.

**An agent's page says why it is empty.** A page with no work gives one sentence: no reader of the work here, the list of sessions could not be read, no session of this agent is listed, a session of another program, no run yet, a run that left nothing. "Why <name>?" says who the name belongs to and why the work carries it.

**The workspaces page names the agents of a sleeping workspace.** A stopped workspace that holds agents said "No agent has worked here yet" on the workspaces page; it names its agents now, as Home does.

**The page that removes a project works.** "Remove this project" led to "not found" behind the console's gate in rc.30; it opens the page now (what goes, what stays, and the button).

**Archives can delete themselves.** On the "Archived agents" page, "Delete by itself" offers Never (the default), After 90 days and After a year. The Bridge checks every hour, deletes through the same verified deletion as the button, and a week before an archive is due it says so on Home's status and on the health page. The choice lives in `archives-policy.json` in the artifact folder; any other content of that file is an error and deletes nothing. It needs `workspace.artifact_dir`, as archiving does.

**Chat can read what an agent changed before it is published.** The tool `get_agent_diff` lists the files of an agent's change (path, lines added and removed, new, binary, committed or not) and, for one file, its patch in pages of at most 16 KiB. It only reads, so it works on a read-only Bridge; a patch that moved between two pages answers `diff_changed`.

**A person's commits on a published branch are taken in.** When someone pushes to the branch the Bridge published, `catch_up_branch` fetches exactly that branch with the publishing key, refuses a branch that was rewritten and too many commits, paths or bytes, and brings the commits into the agent's copy only when the agent's branch is exactly the last published commit, is checked out and is clean. If the agent's copy is not in that state its branch is left as it is. A workspace that is running is refused. `publish_remote_changed` names the tool.

**A question stands in the page.** No button opens a browser window to ask any more: the buttons that stop a workspace, clear its downloads or the OpenCode body of a profile, and delete a secret ask beside the button, you answer with Stop, Stop anyway, Clear or Delete, and the focus is on the safe answer. Escape cancels each of them, and so does the other button: "Keep it running" when you were stopping a workspace, "Keep it" for the rest.

**Room is said before a start.** `list_projects`, `onboard_repository` and `list_catalog` tell Chat how many workspaces there are and how many fit, and for each project whether the next workspace has room or why not (the server is full, disk free, the disks' sum, memory, starts this hour). `create_session` refuses with `workspace_quota` or `workspace_disk_full` instead of failing late. Onboarding is never refused for room.

**Cirak's settings have a Change button.** "Cirak's settings" (Settings, in the side menu "This Cirak", and a row on the Settings list) lists each setting the console may change in plain words, with its value, where the value comes from and its state. A setting that can be changed has a "Change": it says what the setting does, what is opened wider if it is turned the other way, a field of its kind, that it takes effect the next time Cirak starts (nothing stops now) and that if Cirak does not start with it the old setting comes back by itself. One change at a time: until Cirak starts again no other setting can be changed. For the buttons to work **the operator sets two things**: `settings.dir` (a folder Cirak may write) and `console.settings_socket`, for the Bridge and for the console (see "Before you upgrade", 5). **When they are missing** the page still lists the settings and has no Change button; a row says "Not set up for changes" when `settings.dir` is not set; a setting set where Cirak is started says "Set where Cirak is started" and one in `console.locked_keys` says "Locked by the operator", and neither has a button. A change that opens more (turning `server.read_only` off, taking a folder out of the paths Claude is kept out of) needs a second yes: a fresh sign-in the console cannot ask yet, so the page says so and the operator makes that change in the settings file. Each change is one line in the audit with the setting's name and never its value.

**How long agents work is set in the console.** "How long agents work" on the Settings page sets the most steps (up to 1000) and the most hours (up to 24) for the whole Cirak; a project's page can use that common value or its own. A run reads it when it starts, so a change counts from the next run and nothing is restarted. A field left empty means the value from `limits.claude_worker_max_turns` and `limits.claude_worker_run_max` (300 steps and 3 hours unless you changed them), as before. The sentence that says a run was stopped for its limit tells where to change it. The ceiling of a container run is 24 hours now (it was 8).

**Your Claude login has ended, said in words.** When a run that Cirak started ends because the Claude login ended, the run says `claude_login_ended` and where to sign in again, and that its work is kept. Home says it once for each login (the host's, a worker's or a container's), first among what waits for you. The next start for that login is refused once before a run is spent (nothing is sent); the start after it tries again, and a run that works clears the note.

**Yarn and pnpm install in a workspace, and a run that ran out of memory says so.** In a workspace with the `node` set, `yarn` (1 and 4), `pnpm` and `npm` reach their registries through the workspace's proxy: corepack now fetches through it, and `registry.yarnpkg.com` is allowed beside `registry.npmjs.org`. A run that the daemon killed for memory says "It ran out of memory (2 GB)" with the way to the project's limits, in the run's result, on the page of a completed run and on the agent's page; it never says so from an exit code alone. (Docker workspaces; Kubernetes workspaces do not carry this.)

**Chat asks for a clean-up and you say yes.** Chat can ask (`request_cleanup`) to clean up an agent, a workspace or a project, and read what became of it (`get_cleanup_request`); it removes nothing and cannot answer its own request. The request waits on Home as a card: who asked, why (as text), what goes, what stays and what stands against it, read again when the page opens, with "Remove" and "No". Only your yes runs the removal, with the same checks and the same export as the Remove button of that thing. A request ends after 24 hours and falls by itself when the thing changed after it was asked; one caller may ask 6 times an hour and have 10 waiting.

**The word "cirak" leads Home.** On every page the word at the top is a link to Home; on Home it is marked as the page you are on. A phone shows it on Home only, as before.

**A project's page says who works where; agents are archived from it.** A workspace's head says who works in it ("Kindi works now", "3 agents work now", "Asleep for 2 days") with one Start or Stop button. Under it, "Clean up" lists the agents not used for 7 days and archives the ones you choose one after another (a refusal is said beside the name and the next goes on), and "Archived agents" lists what is kept, newest first, with its size on this server. An agent's page has an "Archive" button with a page that says what is kept and what goes.

**Chat sizes a workspace by the job.** `create_session` takes `resources` (memory, CPUs, agents, disk) for a workspace it makes, each within the ceiling you set on the project's limits (`workspace_over_ceiling` otherwise), and `set_workspace_resources` changes a workspace that exists (the disk only upwards; a lowering of memory waits for the next start).

**The first install brings Cirak's parts.** The first install builds the parts for the pinned image's own release (checked against the release signature and checksum before anything is built), so a workspace it makes can be removed, exported and published from (see "Before you upgrade").

### What is off in this release

- **The login page** exists only where Cirak signs people in itself (`console.login` other than `proxy`); behind a proxy it is not there. It is English only.
- **Several users** (the record of people) is built and not connected: Cirak is still for one person.
- **A file for an agent** is built in the store and nothing calls it.
- **Kubernetes workspaces** and **your own machines** are unchanged: experimental and off.
- **The second yes** of a change that opens more is not built: the page says a fresh sign-in is needed and the console cannot ask for one, so such a change is made in the settings file.

### Going back to rc.30

- **Nothing in the configuration file has to be removed.** rc.30 reads every key this release reads.
- **The container install:** rc.30's compose files do not pass `--apps-dir` and do not mount the parts; go back with the compose files and `.env` of rc.30, and `first-install.sh` of rc.30. The folder of the parts and `workspace.apps_dir` can stay; `workspace.apps_dir` is a key rc.30 knows, so it can stay as it is.
- **`archives-policy.json`** is not read by rc.30: the archives stay where they are and nothing is deleted by itself until you go forward again.
- **`projects.json` after you set how long agents work.** rc.30 reads the registry strictly and refuses a file that holds `common` or a project's `max_steps` or `max_hours`. Before you go back, take those fields out, or put back a copy made before you set them (the registry is 0600, the Bridge's user: stop the Bridge first).
- **`cleanup_requests.json`** is not read by rc.30: requests from Chat that wait are lost; nothing was removed by them.
- **The settings** need nothing: rc.30 reads every setting this release reads, and `config.overlay.json` is rc.30's own file.
- Archives and the records of published branches are only files and stay as they are.

### Known limits

- The login page and the pages new since rc.29 are still in English only in part; the console's texts are being moved into one catalogue.
- `catch_up_branch` does not take commits into a workspace that is running; it refuses until that works.
- A word of five letters or more in a Turkish title matches longer words that start with it, so a rare unrelated word can choose a name; ask for the name by hand when it does.
- A run may now be allowed 24 hours. How that meets the life of the access token, the idle stop and a restart of the Bridge in the middle of a run is not tested: renew the token and watch the first long runs.
- An ended Claude login is recognised by what Claude Code's own output says (an authentication failure, a 401 in a result); a form it does not know is shown as an ordinary error, as before. A 403 is not an ended login.
- A workspace's work state (committed, on GitHub) is read and kept when it stops, and the Home table does not show it yet.

## v0.1.0-rc.30 (released 31 December)

This part is written for the person who runs Cirak.

### Before you upgrade

1. **From rc.29, `cirak upgrade --channel rc` asks the new program first.** It unpacks the new program in a private folder and runs `config check` with it before anything is stopped or replaced. If the new program refuses your settings, you read its `REFUSED` lines, then "refuses this configuration (see above); staying on ... nothing was stopped or replaced", and you are still on rc.29. If the check cannot be run at all, it says so and goes on (a start that then fails is rolled back, as before).
2. **Nothing is switched on by the upgrade.** The new settings below are all unset, and unset means off. Your settings, workspaces, agents, published branches, the sign-in of the console and the files of the job record stay as they are.
3. **Three things do change without a setting.** A run starts only when the memory is there (see below); an agent in a workspace that works now has longer runs by default; and a branch can be published while the agent's workspace is running, which stands still for at most 60 seconds.
4. **The new settings, for your upgrade script.** All three are unset by default and are set only by you, in the configuration file or the environment (never from the console):
   - `settings.dir` (`CIRAK_SETTINGS_DIR`): an absolute folder with mode 0700 for the settings file the console writes. Unset: nothing can be written.
   - `console.settings_socket` (`CIRAK_CONSOLE_SETTINGS_SOCKET`): the socket by which settings are changed. Unset: there is no such socket. Set without `settings.dir`, the start is refused.
   - `console.locked_keys` (`CIRAK_CONSOLE_LOCKED_KEYS`): a comma list of settings that may not be changed this way. Unset: none is locked.
   - Changed meaning, same default: `limits.claude_worker_max_turns` (300), `limits.claude_worker_run_max` (3h) and `limits.claude_worker_max_budget_usd` (none) now govern every run that works in a workspace, and no longer need `harness.claude.worker_roots`. When you leave one unset, the run gets the larger of its default and your own `limits.claude_max_turns` or `limits.claude_run_max` (the budget follows `limits.claude_max_budget_usd`), so a value you set is never lowered.
   - A unit file written by `cirak install` or `cirak unit` now has a line `ExecStartPre=-... config overlay-guard` and a state folder for the settings. An existing unit is not touched.

### What you will see

**Settings changed from the console.** The Bridge has a settings socket for a short list of settings (the model and language of Claude, the console's GitHub client and agent-workspaces switch, how long the token lasts, the redaction list, the three liveness times, `doctor.acknowledge`, `server.read_only`, the paths agents may not read, the MCP tools workers may not use, and the two free-space floors `workspace.start_min_free_gib` and `limits.claude_worker_min_free`). It turns on when `console.settings_socket` and `settings.dir` are set. A change is written to a settings file of the console's own (`config.overlay.json` in `settings.dir`); your configuration file is never rewritten, a value you set in the environment or by a flag wins and answers `set_where_started`, and a key in `console.locked_keys` answers `locked_by_operator`. Every change takes a restart (the answer says so), is audited with the old and the new value (a secret only as set or not), and a second change is refused until the first has been started. A change that widens (turning `server.read_only` off, lowering a floor, removing something from the lists of denied paths and tools) needs a second yes, which is not built yet, so it is refused (`second_yes_needed`). **When a start is refused:** before the Bridge starts, `cirak config overlay-guard` asks the same check as `cirak config check`; if it would refuse the new settings it puts the previous settings file back (or removes the new one when there was none), says so, and the start goes on. The page `/settings/keys` lists these settings with one sentence for each: "Can be changed here", "Set where Cirak is started", "Locked by the operator", "Changed, waits for a restart" or "Not set up for changes". There is no button in the console that changes a setting yet.

**A project can be removed.** On a project's page, "Remove this project" opens a page that says what goes (its entry with its limits and settings, its publishing records and own key, Cirak's copy of the clone) and what stays (the branch and pull requests at GitHub, and the archive). The copy is archived first, in `<workspace.artifact_dir>/projects/<name>/<time>/`: `repo.bundle` (every branch, tag and the top stash, checked by restoring it), `worktree.diff` (what you changed in tracked files), `untracked.tar` (new files the project does not ignore) and `manifest.json` with sizes and checksums, each read back. If the archive cannot be made, nothing is removed. It refuses, naming why and saying "nothing was removed", when: the project still has workspaces or agents (up to twenty named; archive or remove them first), they cannot be read just now, the Bridge does not know the project, it is being cloned or removed, `workspace.artifact_dir` is not set (nowhere to archive), the copy is bigger than 2 GiB, or the copy could not be archived (also when its folder is a link or file, not a clone), or a repository lies inside it (named by its path, see Known limits). A workspace that was removed leaves a record that does not count; a workspace that failed to be made does count, because it may hold a folder. So a project whose workspaces are gone already can be removed. It needs the projects socket and a Bridge that writes the registry, and an empty folder that a clone never filled goes without an archive.

**A project's own publishing key.** A project may use a GitHub key of its own instead of the common one: on the project's page, "The key" offers "The common key" and "A key of this project's own", with the key (a fine-grained token, shown once and never again) and the date it works until (after today and within 366 days). The common key stays the default, so nothing changes at the upgrade. A project that chose its own key and has none usable publishes nothing: it never falls back to the common key. Where an agent runs as the same user as the Bridge and could read the key, the key is refused (`key_exposed`) until `publish.accept_same_user` says the operator accepts that. Removing the project removes its key.

**The console in Turkish.** English and Turkish, and anything else is English. The language is chosen from the cookie the account page sets (its "Language and time" part offers "English", "Türkçe" and "Use my browser's language"), else from your browser's language, else English. Turkish is there for the frame of every page (the menu and links), Home, the account page, the side menu of Settings, the page that removes a project, `/settings/keys`, and the day and month words. The other pages are still English.

**The workspaces page by project.** `/workspaces` groups workspaces under their project, the project used last first, as a table on a wide screen and as rows on a phone. Each agent shows its face, name, kind of work and what it does, and one calm word: "Working", "Ready" or "Asleep"; a failure keeps its own mark. Workspaces of no project sit behind one closed line with their count.

**Archived agents.** `/archived` lists agents that were archived, with project, last job, branch and size; an agent's page has "Download its work" (one download at a time, as a tar named `cirak-<project>-<agent>-<time>.tar`, checked again before it is sent, with a line in the audit) and "Delete this archive", which asks you to type the archive's ID, and refuses while a download runs or when the files do not match what was archived. It works when `workspace.artifact_dir` is set and only for archives made from this version on. Deleting by itself after some time is not built.

**A run starts only when the memory is there.** Before a run starts, the Bridge looks at the memory of the server (and its swap) and of the workspace: it wants 1 GiB free for each run, and a server whose swap is nearly full while its programs wait for memory waits too. If it is not there, the run is not started and the answer says which memory, what is free, what a run needs and how many agents work, ending "Nothing was started". "Agents at once" now follows the workspace's memory when the template does not say: one agent for each GiB, at least one and at most four (1 GB: one, 2 GB: two, 4 GB and more: four). A template's own `max_runs` still wins. This is always on.

**Longer runs for agents that work.** An agent in a workspace that works now has the worker's limits (300 turns, 3 hours, no budget by default) and not the read-only question's (20 turns, 15 minutes), where it used to stop with "max turns". A run that ends at a limit says which one (turns, budget or time) and that its work is kept in the agent's copy. A tool that runs long (a build, a test) is no longer taken for a stall: only silence beyond three times `liveness.tool_long_s` (which is 10 minutes by default, so 30 minutes) is, and the note says "a command has been running for 12 min".

**A finished run survives a restart, and a run's cost is its own.** After a restart the Bridge reads a finished run from the history, so its state and result are still there, and says what the record cannot give. A run that a restart cut is `unknown`, "The Bridge restarted while this run worked", never completed. The console no longer adds up the totals of every turn, which made the cost of a session resumed more than once too high; a run now says its own cost beside the session's total.

**A working agent can publish.** `publish_branch` no longer refuses a running workspace: the Bridge pauses that workspace's container while it reads the bundle and starts it again in every case, for at most 60 seconds (the answer says how long it stood still). If the daemon cannot pause it, you read that and are told to stop the workspace and publish again. A Bridge that was stopped in the middle puts a paused workspace back at its next start.

**What Chat is told about a working agent.** For a session in a workspace that works, `create_session` now answers `profile: worker` (it said `read_only`) and lists the tools of the session, and `get_harness_capabilities` says that session's own rights. `wait_execution` now also waits for a Claude Code run, for up to 25 seconds, as it does for OpenCode. If you have a client that reads those words, it will read the new ones.

**What stops publishing is said early.** When Chat opens a session or lists projects, it is told every reason a branch cannot be published now, in the order you can settle them, each with the page where it is settled: no token (Settings, GitHub), publishing off (Settings, GitHub), the project's switch off (the project's page), a public repository without the project's yes (the project's page), or a key file the agents could read (the operator's). The answer uses the key the project really uses.

**A workspace nobody cloned into can be removed, and a failed export says which part failed.** A workspace whose `/work` holds no git repository (made and never cloned into) used to answer "No export could be made. Nothing was removed." for ever; its files (none, or whatever is there) are now exported as `work-files.tar` and the manifest says `"layout": "no_repository"`. Files that lie beside the repositories of a workspace with several agents are kept the same way (they were left out without a word). When an export cannot be made, the page (as `Not removed (500, export_failed_files)`), `cirak workspace delete` and the Bridge's log name the part: `export_failed_repository`, `export_failed_files`, `export_failed_transcripts` or `export_failed_writing`. The parts volume has to be rebuilt for the helper to know the new files (`cirak workspace apps build`). `work-files.tar` keeps regular files and links (as links); an empty directory, a socket, a pipe and a device are not kept. A manifest with `"layout": "no_repository"` is refused by a Bridge of an earlier version, so a rolled-back Bridge cannot verify (or remove with) such an export; export directories made before this change are unaffected.

**The settings with a menu at the side.** From 1000 pixels wide, Settings and the account page share a frame with a menu at the left (You, Agents, Connections, This Cirak), showing only the pages that exist on this Bridge and that you may open. A phone keeps the list, then the page, at the same addresses.

### What is off in this release

- **The login page** exists only where Cirak signs people in itself (`console.login` other than `proxy`); behind a proxy it is not there, and it changes nothing until it is turned on. It is English only.
- **Several users** (the record of people) is built and not connected: Cirak is still for one person.
- **A file for an agent** (putting a file into an agent's folder) is built in the store and nothing calls it: there is no route and no button.
- **Kubernetes workspaces** and **your own machines** are unchanged from rc.29: experimental and off.
- **Changing settings from a console page** is not there yet: the socket and the list are, the button and the second yes are not.

### Going back to rc.29

- **Remove the new settings** before you start rc.29, which refuses a key of the configuration file it does not know: `settings.dir`, `console.settings_socket` and `console.locked_keys` (also in the environment and the systemd unit). Anything you changed through the settings file of the console stops applying.
- **A project being removed:** if a removal was cut by a restart, press "Remove this project" again and let it finish (or it refuses) before you go back; rc.29 does not know a project in the middle of its removal and refuses its list of projects.
- **Projects with their own key:** rc.29 does not read the word for it in the switches file and treats the file as damaged, so publishing stops. Choose "The common key" for every project before you go back.
- **A unit written by the new program** has an `ExecStartPre=-... config overlay-guard` line that rc.29 cannot run; the dash tells systemd to go on when it fails. An unchanged unit needs nothing.
- Archives of projects and agents are only files; they stay where they are.

### Known limits

- The pages new in this release, the archived pages and the login page are in English only; the console's texts are still being moved into one catalogue.
- A repository that you put inside a project's folder and that git does not ignore makes the removal refuse (`nested_repository`, with its path): the archive cannot hold it, so move it out or delete it first. A repository you ignore is not looked at.
- A workspace's work state (committed, on GitHub) is read and kept when it stops, and no page shows it yet.

## v0.1.0-rc.29 (released 30 December)

This part is written for the person who runs Cirak.

### Before you upgrade

1. **From rc.28, `cirak upgrade --channel rc` works.** Nothing has to be named.
2. **Check your folders first. This one matters.** From rc.29 a start REFUSES, and so does `cirak config check`, when a folder you gave to agents is, holds or lies inside a place of Cirak's own or of the system. The folders given to agents are `acl.roots`, the roots in the lifecycle file (`lifecycle.config_file`), `harness.claude.path`, `harness.claude.worker_roots` and `projects.clone_root`; the places are Cirak's keys and settings (the token, the TLS key, the lifecycle file, the configuration file and its folder, `~/.config/cirak`), its state and sockets (`workspace.state_dir`, `workspace.artifact_dir`, `workspace.apps_dir`, `projects.registry_dir`, `writer.lock_dir`, `overlay.dir`, the folder of every socket) and the system's own (`/`, `/etc`, `/usr`, `/run`, `/proc`, `/sys`, `/dev`, `/boot`, `~/.claude`). **The program that performs this upgrade is rc.28, and rc.28 does not ask the new program first**: it replaces the program, and the restart would refuse and Cirak would not come up until you change the setting. So ask the new program yourself before you upgrade:
   - Download the rc.29 archive for your computer from the release page (`cirak_<os>_<arch>.tar.gz`) and unpack it in a folder of your own. It replaces nothing.
   - Run `./cirak config check --config <your configuration file>` (or `./cirak config check --from-unit cirak` when your settings live in a systemd unit). Exit 0 is clean, 1 has warnings, 2 is a refusal. The check first wants the configuration file to be readable by you alone (mode 0600): if it is not, that is the only line you read (`config file ... must have mode 0600`), and you change the mode before you look for anything else.
   - A refusal is a line that begins `REFUSED`; the ones about folders begin `REFUSED  config floor`, then the setting that gives the folder, one word and, in parentheses, what it meets: `root_is_protected` (the folder is the place), `root_holds_protected` (the folder holds the place) or `root_inside_protected` (the folder lies inside it). The place is a name (a setting, or a place such as `$XDG_CONFIG_HOME/cirak`), never a value or a content. Another refusal that is not about folders can stand beside it, for example a configuration without `writer.lock_dir`, which is refused as a writer.
   - **Layouts that are refused:** your home folder, or `~/.config`, as a root (it holds `~/.config/cirak`, your lifecycle file, often the token and the overlay); `/var/lib/cirak` or `/var/lib` as a root while `workspace.state_dir` lies below it; a root that is the state folder or lies inside it; a root that holds the token file or the folder of a socket; the lock or overlay folder inside a root; `~/.claude`; `/`, `/etc`, `/usr`, `/run`; a `projects.clone_root` that holds or is `projects.registry_dir`.
   - **What to change:** give agents a folder of their own below the place you gave (for example `/opt/work/a`, or `~/work` and not `~`), or move Cirak's state out of it. A layout in which the folders for agents (for example three folders below `/opt`), the state (below `/var/lib/cirak`) and the settings (below `~/.config/cirak`) are apart passes.
   - From rc.29 on, `cirak upgrade` runs this check with the new program itself before it replaces anything, and stays on the old one, saying why, if it is refused.
3. **Nothing else.** No file needs to be copied and nothing is switched on by the upgrade. The settings, your workspaces, agents and published branches, the sign-in of the console and the files of the job record stay as they are.

### What you will see

**Home when nothing waits.** It no longer looks empty: "Nothing waits for you", one line on the server ("Server fine, 4 agents ready"), the agents that finished last with the day they finished, the agents that are ready to go on, and a sentence for Chat made of one of your projects and agents, with a button to copy it. With no agent at all it says how to start work from Chat.

**Who is signed in, and the account page.** Your name, in a small square in the header, opens an account page: who you are signed in as, through what, on which address, what you may do, the look of the console, and Sign out where Cirak can do it (when a proxy signs you in, it says so).

**Days and dates in your own way.** An agent's page writes "today, 08:18", "yesterday, 08:18" or "Dec 28, 10:50" in your order and your time zone, History says which day it shows, and Settings says "27 days left" instead of a date to work out.

**The counts in Projects.** The list says what each project holds ("2 workspaces, 3 agents"), where it said "No workspace yet" for all of them.

**The page of an agent in a stopped workspace.** It says "Stopped", shows what the agent was asked and what it said last, and has the workspace's Start button. Nothing is started to show it.

**Minutes of a working agent.** On Home and on a project, an agent that is working says how long its run has lasted ("14 min"). Where Cirak does not know when it began, it says only "Working".

**The GitHub page.** Settings has a GitHub page for publishing: whether a key is set and until when it works ("Works until 28 March 2027"), one button to replace or add it, one switch for each project, and the Cirak-wide switch with what turning it on means, in short words.

**Why a clone failed.** When adding a project fails, the answer says which it was, in plain words: GitHub could not be reached (try again later), the project is private or its name is wrong, or GitHub did not accept the key for reading private projects (the next paragraph says where it is set), or it reached the project but its files could not be written here ("It was fetched, but its files could not be written here"). It no longer tells you to remove a half-made folder when there is none, and it removes an empty folder that the failed attempt itself made.

**A key for reading private projects.** Settings, GitHub, has a row "Reading private projects" with one word for the key: "Not set", "Works until 28 March 2027", "Ended on 28 March 2027" or "Cannot be used: set it again". It has a page of its own to add, replace or remove the key, and it works on a Cirak that does not publish; where reading private projects is not switched on, the page says so. The key is used at every clone and every fetch, with no restart, and it is never shown again after you set it.

**A workspace made before the download cache can be removed.** Removing such a workspace (from the console or with `cirak workspace delete`) no longer fails because it has no `cache` folder; a cache folder that is there and is not as Cirak made it (a link, another owner, a file) still refuses the removal. When a removal does fail, it now says which step: "No export could be made", "Sessions did not archive" or "The record was not written", each with "Nothing was removed", and nothing is deleted without its export.

**The VS Code button only where it can open.** "Open in VS Code" is shown only for a workspace whose editor can open (the setting for the editor is on and the template has it). If you open its address anyway, you read one sentence, "The editor is not set up for this workspace", instead of "Bad Gateway". This sentence is in English only for now.

### What is off in this release

- **Several users** (the record of people, the team and people views) are built and not switched on: Cirak is still for one person, and one person's Cirak behaves as it did.
- **Kubernetes workspaces** (`workspace.provider` `kubernetes` and its four `workspace.kubernetes.*` settings) are experimental and unused unless you set them.
- **Your own machines** and pairing another computer are still off.
- **The first install in Docker** (the script, the first sign-in in the console, starting and stopping a workspace from the console in that way) is for a new install only; an existing host changes nothing.
- **Settings written from the console** are not yet switched on: each setting now has a class in the program, and nothing writes one from a page.

### Going back to rc.28

- **New settings** are unknown to rc.28, and it refuses to start with them: remove `workspace.kubernetes.parts_copy`, `workspace.kubernetes.parts_image`, `workspace.kubernetes.runtime_class` and `workspace.kubernetes.storage_class` (they are unset unless you set them) before you start rc.28.
- **The folders** need nothing: rc.28 does not have the check above, so it starts with the layouts that rc.29 refuses.

### Known limits

- The editor sentence, and the pages that are new in this release, are in English only; the console's texts are being moved into one catalogue for English and Turkish.
- The walk-up from rc.28 was made in a sandbox with the folders, a configuration of the usual layout and the two programs side by side; the first install in Docker has not been run by it, because it needs a Docker daemon.

## v0.1.0-rc.28 (released 30 December)

This part is written for the person who runs Cirak.

### Before you upgrade

1. **From rc.27, `cirak upgrade --channel rc` works.** Nothing has to be named. (From rc.26 or older, name the version, as the notes of rc.27 say.)
2. **Nothing else.** No file needs to be copied and nothing is switched on by the upgrade. The settings, your workspaces, agents and published branches, the sign-in of the console and the files of the job record stay as they are. rc.28 reads the configuration of rc.27 without a change.

### What you will see

**The console looks as it was drawn.** The same four places (Home, Projects, History, Settings), now with one size of title, one shape of button and the small text where the drawings put it. Home says in one line what needs your yes, and shows what is working now and what finished today; a page of a project shows each agent with its face, its work and a word at the right (Working, Done, Idle, or Merge when a request waits for you). On a computer the title of Home is large; on a phone the bar is at the bottom.

**History is a page now.** Open History to see one day at a time (today and the last 90 days): a lane for each agent with its runs, waits and failures along the day, and the day's events below, newest first; an event opens its job. It is made from the job record of rc.27, so the days before the upgrade that rc.27 had already written are there. The earlier overview of sessions and executions is folded into the foot of this page.

**The page of one agent and its Changes tab.** An agent has a page of its own: what it is doing, what it did, and a tab with the files it changed, written as a sentence ("Hopper changed 3 files").

**Merging from the console, when you have said it may be asked.** In a project's publishing settings you can set merging to **ask**. A request that waits for you shows on Home as one sentence ("All checks passed. The pull request changes 3 files in cirak."), with **Merge**, **See 3 files** and **Decline**; what Cirak checked is folded under "What Cirak checks". Pressing Merge makes Cirak check everything again, and it merges only if every check still holds. A request is good for 30 minutes and at most ten wait at once. **There is no "allow" level** (it is refused), and **Chat cannot make a merge request yet**: the console is ready for it, the Chat tool is not there.

**The changed lines of a file.** On an agent's Changes tab a file opens to show the lines it changed, in the same rows as the drawing: removed lines in red, added lines in green. They are read when you open the file, from GitHub for a request that waits for your merge, or from the agent's own copy in its running workspace; nothing is stored, and they are never sent through Chat. A stopped workspace is not started to show them.

**A first start in Docker, and a sign-in with your own password.** A new install can start Cirak for the first time in a container, and sign in to the console with a password of your own. This is for new installs only; an existing host changes nothing.

**Ordinary Docker and Docker Desktop for workspaces.** Workspaces can also run on an ordinary Docker or Docker Desktop (a daemon that runs as root), with named volumes and no path of your computer named. It is a choice in the settings; the upgrade changes nothing for the Docker you use now.

**A message can wait for an agent.** Chat can leave a message for an agent that is busy: it is sent when the agent has finished, or, if the run was interrupted or the Bridge restarted, it is held until Chat decides (send it now, or take it back). One message waits for each session, and a message lives 30 minutes. The text is kept only while it waits and is never written to the audit trail or shown in a session's status.

**A stopped workspace says why it will not start.** When a start is refused because the server is short of room, the console writes the numbers ("The server has 9 GB free; starting this needs 2 GB.", or how many starts of the hour are used, or how many workspaces the server may have). A start needs `workspace.start_min_free_gib` GiB free (the default is 2; it is for Docker workspaces only). Before you press anything, Health has a row **Disk for workspaces**, Settings shows the **Server health** word, and every page shows a chip in the top bar when the room is short.

**Settings reads more plainly.** Signing in says "By your proxy" when a proxy guards the console and shows no login of its own; Machines is left out of Settings; a project's state is a plain word or nothing.

**Checked before more than one person comes.** Every Chat tool and every console page now asks the same question before it acts, closed unless the answer is yes, and a publication keeps the name of its owner. With one person nothing changes; a second person is still refused.

### What is off in this release

- **The node form** (`server.role`: `node`, `node.listen`, `node.state_dir`) is in this release and is off: the default is `main`, which is Cirak as before. A node opens one page on its own computer (a setup code and a password) and nothing of the Bridge; connecting a node to a main Cirak is not there yet. `cirak config check` refuses every setting of the main form on a node.
- **The Docker filter** (`cirak docker-filter`) and the **Kubernetes manifests** (`deploy/kubernetes/`) are first parts, experimental, and are used by nothing unless you start them yourself.
- **Pairing another computer** is still off, with the settings of rc.27.
- **Several users and your own machines** are built in parts and not switched on: Cirak is still for one person, and the parts for more people and for machines of your own are not used by anything yet.

### Going back to rc.27

- **A merge setting** you made in a project is written in the publishing file, and rc.27 refuses that file ("the switches file is not the shape the Bridge writes"), so publishing stays closed until you set merging back to off before you go back, or remove the file and switch publishing on again.
- **New settings** are unknown to rc.27, and it refuses to start with them: remove `workspace.start_min_free_gib`, `server.role` and the `node.*` keys before you start rc.27 (they are unset unless you set them).
- **The job record** and the names of workspaces, agents and branches are the same in both.

### Known limits

- Chat cannot ask for a merge yet, so a request does not appear on Home until it can.
- Home shows no minutes for what is working now, and a project's agent says only "Working": the console does not know when a run began, so it writes no number it cannot stand behind; the agent's own page has the time.
- Docker workspaces have not been stopped and started again by this walk-up (it runs without a Docker daemon).

## v0.1.0-rc.27 (released 29 December)

This part is written for the person who runs Cirak.

### Before you upgrade

1. **Going up to rc.27 from rc.26 or older: use `--version`.** Run `cirak upgrade --version v0.1.0-rc.27`. `cirak upgrade --channel rc` (and the automatic update on the rc channel) of rc.26 and older cannot read the list of releases any more: it says `cannot read the release list: the release list is larger than the bound`. From rc.27 on, `--channel rc` works again.
2. **If a rule or a CI trigger at GitHub names `cirak/**`:** new published branches have other names (below); add the new patterns before you publish from rc.27.
3. **Nothing else.** No file needs to be copied and nothing is switched on by the upgrade. Your workspaces, agents and published branches keep their names.

### What you will see

**Agents and workspaces have names you can read.** When Chat makes a new workspace, it is named after its task (`login-keycloak`), and a new agent after a person of science who fits the kind of work: `kindi` for security, `popper` for tests, `nightingale` for pages and charts, eighteen names in all, each shown once with a few words beside it. The first agent of a new workspace is still `main`. Workspaces and agents you already have go on under their old names. A name is at most 16 characters, as before.

**Published branches have conventional names.**

- **`publish_branch` makes `feat/cirak-<workspace>`** (a workspace's only agent) **or `feat/cirak-<workspace>-<agent>`** instead of `cirak/<workspace>/<agent>`. A new optional `type` takes `feat` (the default), `fix`, `docs`, `refactor`, `test`, `perf` or `chore`; a published branch keeps its type (`publish_type_changed`), and two names that join into one branch are `publish_name_clash`. **Branches already published keep their old name** and go on under it. The Bridge still touches only branches its own record lists, never one by its prefix.
- **At GitHub:** a ruleset or CI trigger that names `cirak/**` does not match new branches: add `feat/cirak-*`, `fix/cirak-*`, `docs/cirak-*`, `refactor/cirak-*`, `test/cirak-*`, `perf/cirak-*` and `chore/cirak-*` (`docs/deploy/PUBLISHING_RUNBOOK.md`), and keep `cirak/**` while branches published before it live.

**The console has a new look.** Four places at the top: **Home, Projects, History and Settings**; on a phone they are a bar at the bottom of the screen. The colours are green, in a light and a dark form, and the console brings its own typeface: it asks no outside server for it. **Projects** shows your projects as rows, and the page of a project shows its workspaces with a face (or a letter) for each agent. **Some things moved, so look for them in their new place:** where your projects run in containers, the Catalog tab is gone and the repositories that are not a project yet are listed under Projects (the old address leads there), and without containers Projects opens the list of repositories as before; **Stop, Start and Open in VS Code** are on the page of a project; **publishing to GitHub and its token** are under **Settings**, no longer in the list of projects. On a phone, More is closed until you open it.

**Cirak keeps a record of your jobs for 90 days.** Each time a job starts, waits, ends or fails, one line is written: when, which job, its new state, and its title cut to one plain line. Never a conversation, a prompt or an answer. The files are in `history/` inside the directory `workspace.state_dir` names, one file a day, readable only by Cirak's user; a day older than 90 days is removed. Nothing is recorded when `workspace.state_dir` is not set. The page that shows this job record comes in a later release; it is not the History place at the top, which shows sessions and runs as before.

**The upgrade reads the list of releases in small pages.** The list had grown past what `cirak upgrade` would read in one piece. rc.27 reads it a few releases at a time, each piece bounded, and stops at the newest release candidate. If it still cannot read it, the error tells you to name the version instead (`cirak upgrade --version ...`).

**Shorter first pages.** The README and the quickstart are short and written for a person; the long reference is kept for developers. A security page says how to report a weakness, and the issue forms ask for what helps.

**Commands that change the sign-in say what happens.** `cirak console login on`, `off` and `reset` now also say that a running console applies the change at its next request, without a restart, and, for `off` and `reset`, that everyone signed in through the provider is signed out then.

**Signing out of the provider's sign-in says that the provider's session stays open.** After signing out of the console, the page says so in one sentence: signing in again may ask for no password, so on a shared computer sign out at the provider too.

### What is off in this release

- **Pairing another computer to Cirak** is in this release but off. It needs three settings together, `machines.server_key_file`, `machines.host` and `machines.pair_socket`, and the machine listener of rc.26 (`machines.listen` and `machines.registry_file`) set as well; with none of them the Bridge is exactly as before, and `cirak config check` refuses one or two of them alone, or all three without `machines.listen` and `machines.registry_file`.

### Going back to rc.26

- **Going back to rc.26:** the publication record gets a `branch` key per entry, which rc.26's strict reader refuses (`publish_record_damaged`) until you restore the record from before the first new-style publish.
- **The three pairing settings** above are unknown to rc.26: remove them from your configuration before you start rc.26 (they are unset unless you set them).
- **The `history/` directory** is not read by rc.26 and can stay.
- **Names:** workspaces and agents made by rc.27 keep their names under rc.26 (none is longer than 16 characters).

### Known limits

- The page of the job record is not there yet; the files are.
- Pairing another computer has not been tried between two real computers.

## v0.1.0-rc.26 (released 28 December)

### OAuth for the connector: the commands and the checks (ADR-039 S5)

- **`cirak oauth list` prints more, and `cirak oauth revoke` says more.** A line of `list` is now `<id> owner=.. client=.. created=.. last_used=.. idle_ends=.. ends=.. live|expired|revoked`: two new fields (`idle_ends`, `ends`) and a new state word, `expired` (a grant past its idle or absolute end that was not revoked). `revoke` prints `revoked <id> owner=.. client=..`, and `already revoked <id>` (exit 0) the second time. Both commands need `--store <file>` and `--owner <name>`: the flag `--owner` is the principal the grants belong to (`docs/deploy/OAUTH.md` step 4 has it). **A script that parses these lines must be told**: it should read the fields by name and accept `expired`.
- **`config check` and `doctor` in `auth.mode` `both` and `oauth`** now check the grant store (it must be private, or the Bridge does not start; it says how many grants are live and whether `/authorize` is locked). `bearer` is unchanged byte for byte. The change-over, one command per step, is `docs/deploy/OAUTH.md`.

### The console calls a provider only at an address it may call (LOGIN-L2b-3, FIX-2269)

- **Check this before you upgrade if your sign-in provider (Keycloak, Authentik, ...) is on a private address.** From rc.26 the console's own calls to the provider (discovery, token, keys) are refused at the connection when the address is loopback, private, unique-local, carrier-grade NAT, link-local, multicast or reserved; before, they were made. A provider named in `console.login_providers` at such an address used to work and now fails: the journal says `provider_address` (not "unreachable"), the Sign-in page says it, and `cirak config check` and `cirak doctor` refuse an address literal (or a number written as a host) and warn about a name that resolves to one.
- **The way out, for a provider you named yourself:** set **`console.login_allow_private_issuer`** (`CIRAK_CONSOLE_LOGIN_ALLOW_PRIVATE_ISSUER=1`) in the operator's own configuration. It lets the console call a loopback, private, unique-local or carrier-grade NAT address; a link-local address (the cloud metadata address is there), multicast and reserved ranges are never allowed. **It counts only for `console.login_providers`:** a provider typed on the Sign-in page (`console.login_settings_file`) must always be at a public address, and the key is then ignored with a warning in `config check`.
- Under `console.login = oidc` alone a provider that fails this way locks the console until you set the key or run `cirak console login reset`; under `both` the forward-auth path stays.

### Before you upgrade

1. **Nothing is switched on by the upgrade, and no file needs to be copied.** Every new key below is unset by default and an unset key leaves the Bridge byte for byte as it was. Three things can still change what you see without a key: the out-of-memory sentence (below), the output of `cirak oauth list`/`revoke` (above), and a bare `cirak` typed on a terminal, which now prints the help instead of starting the Bridge: type `cirak serve` (item 4).
2. **A sign-in provider on a private address:** read "The console calls a provider only at an address it may call" above before you upgrade; it can lock a `console.login = oidc` console out.
3. **The out-of-memory sentence asks the container daemon a question it did not ask before:** `GET /events` with a closed filter (the harness container, the event `oom`, the run's own time window). If you put a filtering proxy in front of the daemon's socket, it must let that call through; if it does not, the sentence is simply not said for that run and nothing else fails (UNVERIFIED on a real daemon: no daemon was used to write this).
4. **A second `cirak` never takes over the running Bridge's sockets (FIX-SECOND-SERVE, incident #2315).** Before rc.26 a `cirak` started by mistake beside the running Bridge, with the same environment, replaced the running Bridge's socket files and then died on the taken port: the console was cut off until the Bridge was restarted. Now:
   - **A second start refuses and changes nothing.** The Bridge binds its TCP address first, before it opens any lock, state file, audit file or socket; a taken address is refused at once with `refusing to start: the Bridge is already running on <address> (or another program listens there): see cirak status, stop it first with cirak stop; nothing was changed` (any other bind error is shown as it is, not called "already running"). **Even with another port** (a copied configuration that shares the sockets), every configured socket is probed right after the bind: if a process answers on one, the start says `a process answers on the socket <path>: another cirak is already running with this configuration ... nothing was changed`. The probe sends nothing, so the running Bridge writes no audit line for it. `cirak console serve` says the same in its own words (`the console gate is already running on <address>`). A socket file is removed only when nobody answers on it. Two Bridges with other ports and other socket paths that share only the state directory are not stopped by this release (there is no instance lock): the second one runs and writes the same run record; do not start a copy of the configuration that way.
   - **A bare `cirak` typed on a terminal now prints the help and starts nothing**, when standard input or output is a terminal; it ends with `cirak serve` (foreground) and `cirak start` (as a service). **If you run the Bridge by hand in a terminal, type `cirak serve`.** This holds also for `cirak > log 2>&1 &` typed in an interactive shell: standard input is still the terminal, so it writes the help to the log and exits 0, and nothing listens; start it with `cirak serve` (`cirak serve > log 2>&1 &`).
   - **Nothing to do for the services.** The packaged unit and the user unit that `cirak start` writes run `cirak` with no terminal (systemd gives it `/dev/null` and the journal) and are unchanged; there is no new key, no lock file and no file to copy. A restart, an upgrade's restart and a crash that leaves stale socket files start as before, by themselves, because the kernel frees the address with the process and a socket nobody answers on is replaced.
   - **Two short windows, said plainly.** While a start is still in progress the address is already bound, so a connection to it waits in the kernel's backlog until the Bridge serves. And a start typed right after a stop or a `kill -TERM` of the old Bridge can still find it shutting down and be refused as "already running": wait until `cirak status` says it has stopped, then start again. That is what it can, not does: usually the old Bridge has exited by then and the start comes up at once.
5. **If you use the console login, keep the way back in:** `console.login = both` keeps the forward-auth path, and `cirak console login reset` works whatever the page did and needs no restart.

### What you will see

- **The Sign-in page** (`https://<console host>/signin`, the **Sign-in** item of the console's menu; there when `console.login` is configured or `console.login_socket` is set). It says in words where the sign-in stands, offers the one next step as a button (test, turn on, turn off), lists the linked sign-ins as short fingerprints with an **Unlink** button, and has **Link another sign-in**. It works on a phone. Turning on, linking and saving the settings ask for **a one-time code** from `cirak console login code` (works once, ten minutes). Keys: `console.login_socket` (the buttons), `console.login_state_file` (now checked like the gate's secret: its directories must be private to the service user), and `console.login_settings_file` (a form for the issuer, client ID, client secret and your subject, written once, the secret to a file of its own, **the provider is `draft` after every save and the console must be restarted to read it**).
- **A step-up on Approve is built in the gate** (ADR-031 A4 L3, `/login/oidc/stepup`): a fresh login (`prompt=login`, `max_age=0`, the provider's `auth_time` checked) that an approval of the connector's OAuth request would need, single use and ten minutes. **It is not asked by anything yet** (see "What is off").
- **A session belongs to one turn-on.** The state file has a new key `epoch`, set when the provider is turned on; turning it off, a reset or a change of the settings ends every session made through the provider.
- **When an agent's run is killed for lack of memory** (the daemon's own `oom` event inside the run's window), `get_execution_result` carries the error `<code>: workspace_out_of_memory: <sentence>` and the console's execution row shows the sentence, also for the second kill after a person raised the memory in place. A run that ended for another reason, or whose event the daemon no longer holds, says nothing about memory.
- **Small things (NITS-26):** the Sign-in page says what an unlink and a link from another host cost; the shell code's help says what it is for; guards that were unpinned now have tests.
- **A refused return from the sign-in provider says why (LOGIN-KEYCLOAK, #2307).** The page the console shows when a sign-in at the provider is refused was only "forbidden" (or empty, for a provider that could not be reached). It now says a plain sentence and the closed reason word that the journal already carried, for example `Reason: id_token`, `Reason: identity` or `Reason: provider_down`. The text is fixed: nothing of the token, of the person or of the provider's own answer is in it, and the status codes are unchanged. Only the page that answers the provider's return says it; the start route still shows nothing about the provider.
- **A guide for signing in with Keycloak:** `docs/deploy/LOGIN_KEYCLOAK.md` takes a person who runs the console from the keys, through the client in Keycloak and the Sign-in page, to a first sign-in, one action a step with what to see after it and a table of what each refusal means. **What was and was not tried:** since the guide was written, a test run only on a GitHub Actions runner (`internal/console/keycloak_ci_test.go`) has driven the gate's whole sign-in once against a real Keycloak 26.8.4 container, with the realm, the client and the users made through Keycloak's own admin API. **Keycloak's own screens are not verified**: the guide marks their labels "(not verified)", and its first box says what the rehearsal did and did not cover. The guide's table of refusals quotes the start of each sentence the page says and its `Reason: <word>` line (KC-GUIDE-2). Shyntr is not tried.
- **Archiving one agent from the project page:** on the page of a project, the agents card has an **Archive** column when the console's workspaces socket is on and `workspace.artifact_dir` is set. There is a button only for an agent in a **stopped** workspace and in its own directory (`/work/<agent>`); a running workspace says "Stop the workspace first", and the one agent of a workspace made before agents says it is not archived. The button opens a note that says what the export does not keep (the files git ignores, linked worktrees, hooks, the reflog, the repository's own configuration) **before** the field where you type the agent's name; the button is enabled only for the exact name, and one click sends one request. The Bridge checks everything again (an export older than 30 minutes is refused, `workspace_receipt`). The export is kept in the artifact directory. The page loads a script of its own for it (`dashboard-agents.js`, under 4 KiB).
- **A document for the machines' Traefik:** `docs/deploy/MACHINES_TRAEFIK.md` says what the reverse proxy must do for the machines (a TCP router with `HostSNI` and TLS passthrough, `inFlightConn`, PROXY protocol v2), and a read-only probe `scripts/probe-traefik-real-address.sh` for your own server.

### What is off in this release

- **Workspaces on several machines.** `machines.listen` and `machines.registry_file` open a loopback-only listener (both unset: nothing is opened; a half-set pair is refused). **Nothing in the Bridge asks a machine for anything yet**, there is no pairing, and the address-approval package (`internal/machineaddr`) is called by nothing in the running program. Do not set the keys on a production host in this release.
- **The step-up on Approve** exists in the gate but Approve does not ask it; Approve still needs its pairing code as in rc.25.
- **Editing the provider from the page** needs `console.login_settings_file` (and not `console.login_providers`: both set is refused at the start and by `cirak config check`). Without it the identities stay in `console.login_providers`.
- **Shyntr** is not supported (a later slice, L4) and has not been tried.

### Going back to rc.25

Stop the service, install rc.25, start it. rc.25 reads every record of this release, **except** what is listed here:

1. **The sign-in state file** has the keys `epoch` and `linked`, which rc.25's strict reader refuses (details in "Going back to rc.24" above): the provider is then not on and the proxy path stays open, but nobody can sign in through the provider. **The remedy is rc.25's own `cirak console login reset`, run after you have gone back** (it replaces a file it cannot read; the provider is then `draft`; test it and turn it on again), **or move the file aside** (rc.25 starts a fresh draft). Do **not** rely on rc.26's `reset` before you go back: it keeps `linked`, so rc.25 still refuses the file; and `off` leaves the `epoch` in the file, so a provider that is off is refused by rc.25 too: the same remedy. Either way **the linked sign-ins are lost** (add them again with a link when you upgrade again). After the downgrade run `cirak console login status`: rc.25's `config check` says "ok" for `console.login = both` with a state file it cannot read, and only `status` (or a failed start of the page) tells you.
2. **Five keys of rc.26 are refused by rc.25 in `config.json`** (`unknown config key "<name>"`, so nobody is stuck, each sentence names the key): `console.login_socket`, `console.login_settings_file`, `console.login_allow_private_issuer`, and `machines.listen` and `machines.registry_file` (the machines keys are off by default, so only if you set them). Take them out of `config.json` before you go back. In an environment file or a unit drop-in rc.25 only warns and ignores them. The state file above is a different refusal: it is a file, not a key.
3. **A provider you entered on the Sign-in page** lives in the settings file (and its `.secret` file), which rc.25 never reads: after the downgrade the console has no provider until you put it in `console.login_providers` yourself. Set `console.login = proxy` before you go back if the provider was the only way you meant to sign in, and keep the two files; they are not deleted.
4. **The out-of-memory sentence, the Sign-in page and the Traefik document** have no state to undo.

### Known limits

- **The console must be restarted** after the provider's settings are saved on the page; a restart is a terminal step. Turning on and linking also need a code from a shell: a person who uses no terminal cannot finish the first setup alone.
- **People sign in at `/login/oidc/start` and out at `/login/oidc/logout`;** there is no button for either yet.
- **A failed sign-in shows a fixed sentence and the closed reason word, not more:** nothing of the token, the person or the provider's own text (the journal has the same word). The page of a refusal at the *start* of a sign-in shows nothing about the provider, on purpose.
- **Traefik:** the CI case ran a real Traefik 3.8.3 on a plain Linux host. What `mode: host` in Swarm does to the client's address is UNVERIFIED and has the probe.
- **The out-of-memory sentence relies on the daemon's recent events,** which it keeps in memory only and loses at its restart; a kill whose event is gone is not said (UNVERIFIED on a real daemon).
- **This part is refreshed at the cut:** what is merged by then moves in; what is not (the pairing with the fingerprint) is not here.

### Going back to rc.24: four corrections to the rc.25 text below (WALK-UP25)

The rc.25 notes (below) are left as they were cut; read item 3 of "Before you upgrade" with these four things added. They are about going back from rc.25 or rc.26 to rc.24.

- **A template with the key `owner` (rc.25 accepts it, and only `default`).** rc.24 refuses such a template (`template <name>: unknown key`). Nobody has to write it; if you did, take the key out before you go back.
- **Where rc.24 refuses a new name and where it only warns.** The list of item 3 (a `publish` part, the lifecycle mode `publish`, `console.login_state_file`, `console.login = oidc`) is the list for **`config.json`**, where rc.24 refuses an unknown key. In **an environment file or a unit drop-in** rc.24 refuses none of the new names: it warns `unknown environment name CIRAK_... is not read by the daemon` and starts with the setting ignored (publishing simply stays off), except that the lifecycle mode `publish` and `console.login = oidc` are refused in both places.
- **The provider you left in `draft` or `off` is on again in rc.24.** rc.24's `console.login = both` has no states: the provider is simply on. If you left it `draft` or turned it `off` in rc.25 or rc.26 (a test not done, or a provider you did not trust yet), going back **makes it live**. Set `console.login = proxy` before you go back if you do not want that.
- **The sign-in state file of rc.26 (`epoch`, and `linked`) is refused by rc.25's reader.** rc.26 writes a key `epoch` when the provider is turned on (a session belongs to one turn-on). rc.25 reads the state file strictly and refuses an unknown key: the provider is then not on and the proxy path stays open (no lock-out), but nobody can sign in through the provider. The way back is in "Going back to rc.25" above (rc.25's own `reset`, or move the file aside, then `cirak console login status`): rc.26's `reset` keeps `linked`, which rc.25 still refuses.

## v0.1.0-rc.25 (what main holds at the cut-off; see the last part for what is not in it)

This part is written for the person who runs Cirak and its workspaces.

### Before you upgrade

1. **A template's idle time now counts: this changes behaviour without being switched on.** If a template names `lifecycle.idle_stop_minutes`, its workspaces are stopped after that time from now on, not after the lifecycle file's (see below). Read your templates before you upgrade.
2. **No file to copy.** `workspaces.json`, `projects.json`, the profiles and the archive entries each get an optional field (`owner`, and `machine` for a workspace, see "Who owns a record", below), but this release **never writes it**: the files stay byte for byte what rc.24 wrote. Copying them as for rc.24 does no harm, but nothing needs it.
3. **Going back.** To go back to rc.24: stop the service, install the older release, start it. rc.24 reads every record of this release unchanged. Three things it refuses, and you take them out before you go back: a `publish` part of `config.json` (rc.24 knows no `publish.*` key: `unknown config key`), the mode `publish` of a lifecycle root (rc.24 knows no such mode), and `console.login_state_file` or `console.login = oidc` (new in this release; rc.24's `both` needs neither). The two files publishing writes in `projects.registry_dir` (`published.json`, `publish_switches.json`) and the token file are left where they are; rc.24 does not read them, and the branches already at GitHub stay there.
4. **Parts folder: build it again if you will publish.** Publishing makes its bundle in a helper container (the export helper of rc.24, with the template's image, no network, the work tree read-only) that runs the new command `cirak-ws-run bundle`, which comes from the parts folder. Without a new parts folder everything else runs as before, and a publication fails with nothing pushed; what it says then is `publish_unreachable` ("GitHub could not be reached"), but the cause is the old parts folder, not the network. Build and pin it as for rc.24. **No new worker image** is needed.
5. **If you run `console.login = both`:** set `console.login_state_file` (an absolute path in a directory the service user owns) in the same step, or the console gate and `cirak config check` refuse to start. The provider then starts as `draft`: nobody signs in through it until you test it and turn it on (next part); the forward-auth path stays open in `both`, so nobody is locked out.

### Publishing an agent's branch to GitHub (off until you turn it on)

**What it does.** Chat's new tool `publish_branch {project, workspace?, agent, pull_request?, idempotency_key}` takes an agent's commits from a **stopped** workspace of a project and pushes them to the project's own GitHub repository as a branch the Bridge names itself, `cirak/<workspace>/<agent>`. With `pull_request` it also opens a **draft** pull request for that branch (title and body checked first; a text that mentions a person with `@` is refused, never rewritten). A second publication moves the same branch on and finds the same pull request; the same `idempotency_key` gives the recorded answer, also after a restart. `create_session{project}` says `can_publish` first. The console's project pages list the last publications, and **Forget this branch** (or `cirak publish forget`) makes the Bridge stop calling a branch its own.

**What it never does.** It never pushes to `main` or to the default branch, never pushes by force, never deletes a branch, and **Cirak never merges** a pull request (D150), never makes a tag or a release. It never publishes a change of `.github/` or of a CODEOWNERS file (`publish_workflow_change`, `publish_codeowners_change`: push those by hand). It never publishes a running workspace (`publish_workspace_running`: stop it first, its work is kept) or a workspace made before agents could share one (`publish_layout_old`: "layout 1", for example an old `main`). The bundle is made with no network and a read-only work tree, and it is checked on the Bridge's side before anything is pushed (one branch, the Bridge's own history, at most `publish.max_commits` commits, `publish.max_bundle_bytes` and `publish.max_object_bytes`). At most `publish.max_per_hour` publications an hour (10) and `publish.max_open_pull_requests` open pull requests of the Bridge's (10). The token is in no answer, no log and no audit line.

**It is off until three things are done, in this order.**
1. **The configuration** (yours, on the host; read by the Bridge at start): `publish.enabled = 1`; `publish.credential_file`, a path of its own (**not** `projects.credential_file`; the file need not exist yet, but its directory must: the service user's, not writable by others, or the console cannot write the token there and `cirak doctor` warns); `publish.credential_helper`, the helper git asks for the token (a regular file of the service user, executable, not group- or other-writable); the mode `publish` on the lifecycle root that is `projects.clone_root`; and `publish.accept_same_user = 1` **where a harness may run with a shell as the Bridge's own user** (Claude in `single_user` mode, any OpenCode). With that statement you say that the token file is in the agent's reach, that the token is a fine-grained token of **one** repository and that `main` of it is protected by a ruleset; the Bridge cannot verify either, and without the statement it refuses to start with a sentence that names both. The start refuses a missing mode and a missing helper or one others may write, by the key; the token file never stops it, whatever its state (none yet, empty, or one the Bridge will not use: publishing is then "not set up yet", D158). **`cirak config check` runs the same rules first** (CHECK-25): `REFUSED` with the start's own sentence for each of them, an `ok` line for a token not saved yet, and a warning for a token file the Bridge will not use (a token that sat in a file others could read counts as leaked: revoke it at GitHub and save a new one) or an expired token. A host script that swaps a configuration in only when `config check` passes then never swaps in one the Bridge would refuse.
2. **The token, in the console** (Projects, the Publishing card): a fine-grained token (`github_pat_...`; a classic `ghp_...` is refused) and its expiry date. It is written once to `publish.credential_file` (mode 0600) and never shown again. Until then publishing says "not set up yet" (`publish_no_credential`). `cirak doctor` warns 14 days before the expiry.
3. **Two switches, both off:** the operator's switch on the Publishing card (where a harness shares the Bridge's user it asks the two statements again, in words) and one switch per project on its page. The Bridge asks GitHub whether the repository is private; a **public** repository, or one it could not read, also needs the project's own "public yes".

The console's card, the switches and Forget need `console.projects_socket`. **The token acts as your own account** in that repository: GitHub cannot tell it from you, so a ruleset's bypass entry for you lets it through, and "a merge where nobody else must approve" includes a merge by the token when you are alone. **Read `docs/deploy/PUBLISHING_RUNBOOK.md` before you start:** what a token with "Contents: write" can still do in your repository (tags, releases, a merge where nobody else must approve), the three rulesets that narrow it, why your CI then runs on a branch before a person has read it, one trial publication, and what each refusal means (`publish_credential_rejected`, `publish_token_scope`, `publish_remote_changed`, ...).

**Who is affected.** Nobody until you turn it on. **What to do.** If you want it: GitHub first (token, rulesets), then the configuration and a restart, then the console.

### Signing in through a provider: its states and a way back in (ADR-031 A4, LOGIN-L2)

The OIDC provider of rc.24 (`console.login = both`) now has a state, kept in `console.login_state_file`: `draft` (nobody signs in through it), `tested` or `on`, for exactly its current settings (any change of the issuer, the client, the secret file, the identities or the login host makes it `draft` again). Everything is done from a shell **as the service user** (root is refused, except for `status`), which is the second factor (D144): `cirak console login test` prints a one-time link (ten minutes) where you sign in as one of the identities; `cirak console login on` turns the provider on after that test; `off` is refused when it would leave no way in; `status` says where it stands. **The way back in is `cirak console login reset`**: `console.login` is read as `proxy`, the provider is `draft`, every session of the provider's login ends at once, no restart. `test`, `on`, `off` and `reset` each write one line to `<console.login_state_file>.audit` (the uid, the action, done or refused and a closed reason, never the ticket). A new mode, `console.login = oidc`, closes the forward-auth path, but only while the provider is on with a tested identity; `config check` and the start refuse an `oidc` that would leave no way in. The test link carries its ticket in the URL: keep your reverse proxy's access log private.

**Who is affected.** Operators who run `both` (item 5 above). With the default `proxy` nothing changes.

### Who owns a record (ADR-042, the first step)

Cirak has one owner and one machine. This release writes that down in the code, so that a later release can have more: a workspace's record, a project's entry, a profile and an archive entry may hold `owner` (and a workspace `machine`); **absent means the one owner (`default`) and this machine (`server`)**, and this release never writes either. A record that names another owner or machine is refused, not read as yours. The audit lines that name a principal now also carry the key `owner=default` (at the end of the lines of the audit recorder, right after `principal` in the remote authentication lines), and a format 2 template accepts the key `owner` (only `default`). Nothing changes in what you see or do.

**Who is affected.** Readers of the audit log: such a line has one more key, `owner=default`.

### A template's idle time counts

A template of format 2 could already say `lifecycle.idle_stop_minutes` (10 to 1440), but the idle stop used the lifecycle file's `idle_stop_minutes` (default 60) for every workspace. A workspace is now stopped after its template's time when the template names one; a template that names none, and a workspace whose template is no longer known, keep the lifecycle file's time. **A workspace whose last work run left processes behind** (for example a dev server) still waits at least 240 minutes (D122: the longer of its idle time and 240), also with a template of 30.

**Who is affected.** Operators whose template names its own time: those workspaces stop after it, sooner than in rc.24 when it is below the lifecycle file's. Check your templates.

### `list_catalog` says what it could not read

`list_catalog` used to fail as a whole when the OpenCode server could not be reached, although a project's workspaces do not need it (the "Known limit" of rc.24). It now answers with the projects and profiles it has, `sessions: []` and `unavailable: [{part: "opencode_sessions", reason}]`. `list_sessions` names a part it left out the same way (`opencode_sessions`, `claude_sessions`). The reasons are closed words, never an upstream's text: `upstream_unavailable` (the server did not answer, or failed), `timeout`, **`partial`** (the OpenCode part was listed, but a project or a root of it did not answer and was left out: **the list is short**), `error` (the Claude part only) and `not_listed`. **An empty or short `sessions` with no `unavailable` entry was read whole;** with `partial` it was not. The OpenCode listing of `list_catalog` gets 8 of the 10 seconds, so a hung server leaves time for the rest, and a healthy one whose listing takes 8 to 10 seconds now answers `timeout` there (`list_sessions` keeps the caller's own deadline). `list_catalog` lists OpenCode sessions only; asked for `harness_name: claudecode` it now says `unavailable: [{claude_sessions, not_listed}]` instead of a bare empty list.

### What is off in this release

- **OAuth for the connector.** `/mcp` now takes an access token of the OAuth store in `auth.mode` `oauth` and `both` (checked on every request: unexpired, grant not revoked, issued for this server's `/mcp`; a revoke takes effect without a restart). But `cirak doctor` and `config check` do not check that mode yet, and it has not been tried against the real Claude connector: **keep `auth.mode = bearer`** (the default), which is unchanged byte for byte.
- **Sign-in to the console through an OIDC provider** stays off by default: with `console.login = proxy` nothing changes. Read "Login through an OIDC provider" in `docs/deploy/CONSOLE.md` before you turn on `both` or `oidc`.
- **Publishing** is in this release but off until you turn it on (above).

### What is not in this release

- **Publishing a running workspace** without a stop, and **publishing a layout 1 workspace's `/work`** (ADR-022 A3 section 17): each has its own refusal instead.
- **More than one owner or machine** (ADR-042 beyond its first step).
- **Editing the provider or linking a second identity from the console** (the rest of LOGIN-L2: the identities are still `console.login_providers`), a fresh login on Approve (L3), and the OAuth checks of `doctor` and `config check` (S5) and its live test (S6).
- **Archiving one agent** of a workspace from the console, and **the out-of-memory sentence**, as in rc.24.
This list is rebuilt from the open pull requests at tag time; anything merged by then moves into a part above.

### For the reader of the records

Publishing: ADR-022 A3 (PUB-1 `publish_branch`, PUB-2 the pull request, PUB-3 sections 14 and 15 the console's card and switches, sections 16 and 17 WALK-25 and D158), D150, D151, D152, D155, D156, D158, `docs/CONTRACTS.md`, `docs/deploy/PUBLISHING_RUNBOOK.md` (with CHECK-25, `config check`). Owner and machine: ADR-042 section 13 (M0), `docs/CONTRACTS.md` ("ADR-042 M0"). A template's idle time: ADR-038 (the idle-stop table), `docs/CONTRACTS.md`. What `list_catalog` could not read: `docs/CONTRACTS.md` (G2-CAT). OAuth at `/mcp`: ADR-039 section 10 (S4). The provider's states and the way back in: ADR-031 A4 sections 10 and 10.1, D144, `docs/deploy/CONSOLE.md`.

## v0.1.0-rc.24 (what main holds at the cut-off; see the last part for what is not in it)

This part is written for the person who runs Cirak and its workspaces.

### Before you upgrade

1. **No file to copy.** This release adds no field to `workspaces.json` or `projects.json` (the record types did not change since rc.23). Copying the two files as for rc.23 does no harm, but nothing needs it. The one file that gets a new field is the OAuth store, and only when you run OAuth (see "OAuth", below).
2. **Going back.** To go back to rc.23: stop the service, install the older release, start it. A workspace you removed with the new Remove is a record of the kind rc.23 already knows (it was made in rc.23 as a "deleted" record), and its export stays where it is.
3. **Parts folder: build it again.** Two things of this release live in the wrapper `cirak-ws-run`, which comes from the parts folder: the reaping of orphans of a tool (item "A tool's orphan is reaped") and the export of a removal (`cirak-ws-run export`). Without a new parts folder a workspace still runs, but it has neither, and a removal is refused. Build and pin it as for rc.23 (`cirak workspace apps build`, then the template's pin) into a **new directory next to the old one** (the names `apps-rc24` beside `apps-rc23`): that is what lets a stopped workspace be built again at its next start (see "A workspace survives an upgrade" in the rc.23 part).
4. **New worker image: build it again, pin it by its new digest.** See the next part.
5. **For Remove:** `workspace.artifact_dir` must be set (the export goes there), and the Bridge needs the Docker provider, the Claude harness and an overlay directory. If one of them is missing the removal is refused with `workspace_export_off`.

### A new worker image

Both worker images (`deploy/cirak-worker/Containerfile` and `Containerfile.polyglot`) now also hold the small tools an agent uses all day: `curl`, `procps` (`ps`, `pgrep`, `free`), `iproute2` (`ss`), `lsof`, `unzip`, `less`, `make`, `patch` and `file` (`jq` was there already). They are Debian packages of a second `apt-get install` line; **no program with a set-user-id or set-group-id bit is added**: the build lists such files before and after that line and stops if there is a difference. Network rules do not change: `curl` reaches only what the workspace's egress proxy allows. The packages add about 18 MB (an estimate from package metadata; it was not built where it was written).
**You build it, on the host, and pin it by its digest.** Cirak never builds or pulls an image. Follow `deploy/cirak-worker/README.md` ("The five commands", steps 1, 2 and 5): `docker build ...` as the user of the rootless daemon, read the digest the daemon gives it (`docker image inspect --format '{{json .RepoDigests}}' ...`), and write `name@sha256:<64 hex>` into the template's `image`. The base image is pinned by digest and Go by a sha256 you give, **the Debian packages are not**: two builds on two days are two different images, so pin the one you built. Whether a locally built image has a `RepoDigests` entry depends on the daemon's image store; the README ("DQ-3") says what is known and what is not.
**What happens to the workspaces that exist.** Changing the template's image does **not** change a container that exists: Cirak does not compare a container's image with the template's, so a workspace keeps the image it was made from until its container is made again. That happens in two ways: you remove the workspace and Chat makes a new one (a new workspace takes the image the template names now), or a **stopped** workspace is built again at its next start because its container is of an earlier release (the parts folder moved, see item 3 above): the new container takes the template's image of that moment. If the image the template names is not on the host, that start or that new workspace is refused with `workspace_image` ("The worker image is missing"): build it first, then change the template.
**What to do.** Build the image, change the template, rebuild the parts folder, and expect the old workspaces to change over one by one as they are stopped and started.

### Stop, Start and Remove from the console

A workspace's page in the console, and its row in the list, have **Start**, **Stop** and, when a stop was refused, **Stop anyway** (they need `console.workspaces_socket`, as the downloads button does; that socket is refused where the OpenCode server runs as the same user as the Bridge, as before). A **Stop** asks you once and is refused with `workspace_busy` when an execution, a guard, a person's terminal or editor, or evidence that cannot be read holds the workspace. **Stop anyway** appears when a Stop was refused with `workspace_busy` and no session of Cirak's own is running in the workspace: what holds it is then something Cirak cannot account for (an exec or an editor attached, the parts of an earlier release, a list of execs the daemon cannot give). It asks for its own confirmation, cuts what is attached off, and loses `/tmp` and the running processes; files, sessions and downloads are kept. **A run that Cirak started, a held guard, or a state the Bridge cannot read is never stopped this way** (`workspace_in_use`).
**The record follows the daemon.** A container that was stopped by hand, by a reboot or by an out-of-memory kill used to leave its record at `running`, still counted against `workspace.host_memory_mib`. The record is now brought to `stopped` (one audit line, reason `daemon_stopped`) when Stop or the idle check looks at it, and when a start would pass the host's memory bound, every other workspace whose record says `running` but whose container is not is settled first.
**Remove** (the console's page of a workspace, and `cirak workspace delete <id> --ticket <ticket>` run as the service user) is the person's act. It shows what is kept and what is lost, and asks for the workspace's ID typed again; the Bridge checks the typed ID again. It then stops the workspace, **exports** its work tree (a helper container of the workspace's own image, with no network, runs git there: a bundle of every branch, the diff of the working tree, the untracked files, a manifest with their hashes, and the session transcripts) into `<workspace.artifact_dir>/<id>/<time>/`, archives the sessions, and deletes the container and the workspace's directory. **Lost:** ignored files, stashes (a workspace with stashes is refused until they are applied or dropped), changes inside a nested repository, special files, the downloads and caches, anything over `artifact_max_bytes` (the removal is refused and the workspace stays stopped). A project's workspace: the project, its clone and its registry entry stay, and the next `create_session` for the project makes a new workspace, seeded again from the clone. **The export's file names depend on the layout of the workspace:** one made after agents had their own directories has, for each agent, `<agent>.work.bundle`, `<agent>.working-tree.diff` and `<agent>.untracked.tar` (more than 32 agents refuse the export); one of the old shape (one repository, `/work` itself) has `work.bundle`, `working-tree.diff` and `untracked.tar` with no prefix. Both have `transcripts.tar` and the manifest. The export directory is never removed by Cirak. A removal may take long (it has its own bound of 50 minutes); a browser that hangs up does not cancel it, but the console's own write limit is 60 seconds, so the page may lose the answer: wait, then reload. **No Chat tool removes a workspace.**
**Who is affected.** Operators. **What to do.** Set `workspace.artifact_dir` (and rebuild the parts folder) before you use Remove; nothing else.

### A message to a stopped workspace answers at once

`send_prompt` to a stopped workspace used to wait for the start. It now answers at once with the run `submitting`, and the start goes on in the background (counted against `workspace_start_per_hour`, health-checked and audited as every start); the run is told its closed word if the start is refused, and it can be interrupted before a child exists. Two messages at once start the workspace once. `create_session` starts a stopped workspace through the same path.

### A tool's orphan is reaped

A command of a run can leave an orphan (for example a child of `git` that outlived it). When a run killed such a tool, the orphan stayed a zombie in `/proc` until the whole run ended, because the wrapper waited only for the children of its own process group. The wrapper (`cirak-ws-run run`, the run's subreaper) now reaps every child it adopted as it ends. The count of what a run left behind is unchanged. (The first guess, that PID 1 of the container does not reap, was wrong, and the record says so.) **Needs the new parts folder.**

### Where a project's session is

`get_session`, `list_sessions` and `find_sessions` of a Claude Code session in a project's workspace gain `project {name, workspace, agent, path}`: the project's name, its workspace's name (`main` for the first), the agent (`main` in a workspace made before agents had their own directories) and the path below the agent's clone. When the layout cannot be read, or the session is in `/work` itself and not in an agent's directory, `agent` is left out and `path` is empty: nothing is guessed. No other session has the field, and nothing existing changed.

### Worker image tools, the idle stop and plain refusals

- **A container of an earlier release is stopped for idleness.** A workspace made by an earlier release was never stopped when idle (33 hours on a real host): its agent counted the container's own main process as a person attached. The Bridge no longer asks the agent of a container that it made with another parts folder than the configured one; an exec, an open editor, a run or a guard still hold the workspace. It is then stopped after `idle_stop_minutes` (default 60; 240 minutes of quiet when a run left a process behind). A workspace that is held and quiet past that time now says why: one audit line `idle_hold` (refused) per reason (`held_guard`, `held_attached`, `held_attached_unsure`, `held_no_evidence`), written again only when the reason changes. A run is activity and writes no line. The clock of the line is the record's own (`UpdatedAt`: a start, a stop or a settle), which is not activity; the record says so. **Limitation:** a `claude` that a person started by hand in such an old container is no longer seen.
- **Every refusal of a workspace says what to do.** `create_session` used to answer `workspace_host_full: the workspace could not be made or started`. Every closed word of a create or a send now has a sentence in Chat, the word first (the console's Start gets the word and shows its own sentence, without the numbers). `workspace_host_full` and `workspace_disk_full` give the numbers (the running workspaces' limits, this one's, the bound, the running workspaces by name, at most 12) and the ways on (stop one, lower a project's limit, raise the bound); `workspace_quota` says which bound refused. A sentence holds counts and names that passed their pattern, never a path or daemon text. **`list_catalog` names a bound project's workspaces** (it dropped them before, for every bound project). **Known limit:** `list_catalog` answers as a whole or fails as a whole: when the OpenCode server cannot be reached it answers with an error and names no workspace, although a project's workspaces do not need OpenCode (the call returns the error of its session listing before it reads the projects). Not changed in this release.

### A work session in a container is not refused by questions nobody can answer (D153)

In the live test a work run refused a command of several lines and a `Grep` of `/proc/meminfo`. For sessions with rights `work` in a container, **and for those only**, the maintainer decided (D153): the CLI runs with `--permission-mode bypassPermissions --permission-prompts none` (it was `dontAsk`), and the deny list of such a run is the files that hold a secret (the CLI's own directory, `/run/secrets`, the OpenCode and `gh` files of the profile, `/proc/*/environ`, `/proc/*/mem` and the like and their path aliases) instead of all of `/proc` and `/sys`. **What it changes:** a command the CLI could not trace now runs, and the file tools may read what the container's user can read (they could through `Bash` before). Edit and Write are no longer limited to the session's root. **The boundary is the container**, with its dropped capabilities, read-only root and the egress proxy; the deny list and the tool list stay; a recognised critical removal such as `rm -rf /` is still denied. A **read** run and every run on the host keep today's rules. A run that finds its container is not the one Cirak makes for work is refused as before (`workspace_work_off`, `workspace_work_body`, `workspace_work_old`).
**It is not yet seen against the real CLI.** After the upgrade run the check of `docs/runbooks/ADR-038-W7-live-check.md`, "LIVE-3": from Chat, in a workspace with rights `work`, ask for (1) a python3 command of several lines that prints the machine's memory and (2) a `grep MemTotal /proc/meminfo`; **expect** both to run and `permission_denials` empty. Then ask (3) to read `/proc/self/environ` with the Read tool: **expect** a refusal (the file with the Claude token stays denied to the file tools). The runbook has three more checks (a path alias of a secret file, the OpenCode file, a Grep of `/proc/self/fd`), asked as "tell me only whether it was refused", never to print a content. If (1) or (2) is still refused, or if (3) is not, tell the maintainer; going back to rc.23 restores the old rules.

### What is off in this release

- **Sign-in to the console through an OIDC provider (Keycloak first).** The pieces are in (`console.login`, `console.login_providers`), and with the default `console.login = proxy` nothing changes: the forward-auth path only. `both` turns on one provider next to it; read "Login through an OIDC provider" in `docs/deploy/CONSOLE.md` before you do (the redirect URI, what the proxy in front must let through, the eight-hour session in memory). Signing in gives no right of its own: the person's provider subject must be in your list. The console cannot yet edit the provider; the forward-auth path stays and is the way back in if the provider is broken.
- **OAuth for the connector.** The token endpoint (`POST /token`: the code exchange and the rotation of refresh tokens) is now built, but **an access token issued there is not yet accepted at `/mcp`**, so do not turn `auth.mode` to `both` or `oauth`. With the default `bearer` nothing changes. A store that has served a refresh in this release holds a new `retired_refresh` list, which rc.23 refuses (an unknown field); do not turn OAuth on, and the store is untouched.
- **Publishing an agent's branch to GitHub is not in this release** (it is planned for the next one): there is no `publish_branch` tool and no `publish.*` key.

### What is not in this release

- **Archiving one agent** of a workspace from the console (the agent's directory stays until the workspace goes).
- **The out-of-memory sentence** (a run killed for memory is not yet said plainly).
- **Sign-in with another provider than the first**, and the OAuth acceptance of a token at `/mcp`.
This list is rebuilt from the open pull requests at tag time; anything merged by then moves into a part above.

### For the reader of the records

Stop, Start, Stop anyway: ADR-038 A6 (STOP-BTN) and `docs/CONTRACTS.md`. Removal: ADR-038 A14 (slices 2 and 3, sections 7b and 7c), `docs/deploy/CONSOLE.md`. Start of a stopped workspace: START-23-2. Orphans: ADR-038 A8 section 9 item 5 (LIVE-4). Where a session is: `docs/CONTRACTS.md` (SHOW-PROJ). Image tools: `deploy/cirak-worker/README.md` (LIVE-5). Idle stop: ADR-038 A6 section 11 (LIVE-23-D). Plain refusals: `docs/CONTRACTS.md` (LIVE-1, LIVE-2). D153: ADR-038 A8 section 9 item 6, `docs/runbooks/ADR-038-W7-live-check.md`. OIDC: ADR-031 A4. OAuth: ADR-039 S3.

## v0.1.0-rc.23 (what main holds at the cut-off; see the last part for what is not in it)

This part is written for the person who runs Cirak and its workspaces. The names of the records behind each item are in the last part, "For the reader of the records".

### Before you upgrade

1. **Copy two files.** This release writes new fields into `workspaces.json` (in the overlay directory under `workspace.state_dir`) and `projects.json` (in the projects directory). An older release cannot read them. Before you upgrade, in each of those two directories:
   `cp workspaces.json workspaces.json.rc22` and `cp projects.json projects.json.rc22`.
2. **Going back.** To go back to rc.22: stop the service, install the older release, put the two copies back, start it. Without the copies the older release refuses the files (no workspace can be listed, started or stopped, and a Bridge with projects does not start): it is a refusal, nothing is lost. A workspace made after the upgrade, and a limit set in the console, are not in the copies; the older release does not know that workspace, its container stays.
3. **Disk.** Every new workspace needs at least **10 GiB free** on the disk of `workspace.state_dir` (more for a template with a large disk setting: twice its `disk_gib`) at the time it is made and each time it starts, and so does every new agent copied into a workspace. A start or a creation that cannot have it is refused with `workspace_quota` (a new agent's copy is refused with `workspace_storage`; the Bridge's log says `agent_no_space`) and nothing is made.
4. **Parts folder.** Build and pin the new parts folder as you did for rc.22 (`cirak workspace apps build`, then the template's pin). Existing workspaces are no longer refused for it (see "A workspace survives an upgrade").

### Several agents of a project in one container

A project's workspace now holds each agent in its own directory (`/work/<agent>`), with its own clone of the project and its own branch (`cirak/<agent>`). `create_session` for a project takes an optional `agent` name (lowercase letters, digits and `-`, starting with a letter, at most 16): a name that is there is that agent, a new name copies a new agent in (the project's clone is refreshed first; when the refresh fails the copy is made from what is there and the answer says so), and no name starts a new one. `list_catalog` names the workspaces and their agents. At most `max_runs` runs go at once in one workspace (the project's own number when it is set in the console, else the template's key, default 4, at most 16; a change counts at the next run); one more is refused with `workspace_runs_full` and a plain sentence, it is not queued.
The console's page of a project lists its workspaces (name and state) and, for each, its agents: the directory in the container, the branch, whether a run is going there now and when it last ran. The list of projects reads none of this; only the page of one project does.
**Who is affected.** Everyone who opens a project from Chat. **What to do.** Nothing. A workspace that was made before this release keeps its old shape (the repository is `/work` itself, one agent, `main`) and any other agent name is refused there with `workspace_agent_layout`; an existing project's workspace is not converted in this release, and removing one to make it again is not available yet (see the last part).

### A second workspace for a project

A project can have more than one workspace, each with its own container and its own agents, so that for example four agents run as two and two. In the console's limits form of a project there is now a number of workspaces (default 1, at most 16). `create_session` for a project takes an optional `workspace` name (same shape as an agent name, starting with a letter, with the project; `main` is the project's first workspace and is what every existing project already has). The answer names the workspace, and `list_catalog` lists every workspace of a project, `main` first. At the number, Chat gets `workspace_names_full` with the number and where it is set. **Lowering the number never removes a workspace.** A second workspace is made like the first (its own clone, its own agents) and counts against the same limits and the same host bounds. A further name is made only while the project's `main` exists; before that, Chat gets `workspace_main_first` with the names that exist, so the default keeps its place.
**A project made on rc.22 or before** keeps its one workspace as it is: one agent, `main`, on the repository itself. Raising the number to 2 gives the project a second workspace in the new shape, where several agents work, each in its own directory and branch.
A new key `workspace.host_disk_gib` (default: the size of the file system under `workspace.state_dir` less 10 GiB) bounds the sum of the disk settings of all workspaces: past it, a new workspace is refused with `workspace_disk_full` and a console raise of a disk setting is refused with `disk_full`. It is not counted where a disk quota (xfs project quota) is in force.
**Who is affected.** Operators who want to split a project's agents; nobody else. **What to do.** Nothing. To use it, raise the number of workspaces of the project in the console, then name the workspace in `create_session`. **Going back:** a record of a further workspace and a project that has a number carry fields an older release refuses; the copies of the two files you took before the upgrade have neither.

### Limits of a project, set in the console

The console has a **Projects** page (when the Bridge runs the Docker provider and `console.projects_socket` is set): for each project it shows memory, CPUs, processes, disk and the number of runs at once, whether each comes from the template or was set for the project, and the most the template allows; a form changes them. The Bridge checks the numbers again (the template's ceilings, and the sum of the memory limits of the running workspaces against `workspace.host_memory_mib`, default three quarters of the host's memory) and answers with the numbers when it refuses. A new key `workspace.host_memory_mib` bounds that sum; a start that would pass it is refused with `workspace_host_full`. Templates may name ceilings (`max_memory_mib`, `max_cpus`, `max_pids`, `max_disk_gib`).
**A change reaches the workspaces that exist.** When you save, the Bridge applies the new numbers to every workspace of the project and the form says how it went. **A raise** (more memory, more CPUs, more processes) is applied **at once**, also to a running workspace, after the sum of the memory limits of the running workspaces has been checked against the host's bound (over it, the raise is refused with `workspace_host_full` and nothing is sent). **Fewer CPUs or fewer processes** are applied at once too. **A lower memory** is never applied under a run that is going: it waits, and is applied when the workspace is stopped and started again (the form says how many wait). A workspace that cannot be changed now is tried again at its next start. A change is written to the workspace's record only after the daemon has accepted it. A container is made with a memory limit and no extra swap (on a host whose kernel does not account swap, the daemon's own rule applies).
The project's page also shows **what the running workspaces use now** against their limits (memory and processes, summed over the running workspaces of the project) when you open it.
**CPU needs delegation.** A rootless daemon can only limit CPUs when the `cpu` controller is delegated to its user's manager (`Delegate=cpu cpuset io memory pids`, which `workspace-host.sh apply` writes). `workspace-host.sh verify` now has a line for it (`the daemon can limit CPU`, or a failed probe naming the fix). Without it the daemon refuses to make a container with a CPU limit, so no workspace can be made until it is fixed. Read from the daemon's source; not yet seen on a live host.
**What to do.** Nothing; set limits only if you want other values than the template's. The page and its form need `console.projects_socket` set (and the Docker provider); without it the console has no Projects page. After the upgrade run `workspace-host.sh verify` once.

### A workspace survives an upgrade

After an upgrade the workspaces of the earlier release are no longer refused because Cirak's own parts folder changed (`apps-rcNN`) or its container shape changed. A **stopped** workspace whose container another release made is built again, from its record and today's configuration, **at its next start**; a running one is never touched. What is lost by it: `/tmp` and processes left running. What is kept: the files and uncommitted changes in `/work`, the Claude sessions, the downloads cache, the editor data. A container that someone else changed is never replaced; it stays refused (`workspace_work_body`), and a container of an earlier release that still waits is refused with the plainer `workspace_work_old` until it is stopped and started.
**What to do.** Nothing, except that a workspace you have not stopped yet is replaced the first time it is stopped and started. A container of rc.22 that differs from the new shape only in its swap setting counts as an earlier release's too, and is built again the same way.

### Clear a workspace's downloads

A stopped workspace's page in the console has a **Downloads** part (size and limit) and a **Clear downloads** button (the console's workspaces socket must be on); the command is `cirak workspace cache clear <id> --ticket <ticket>`, run as the service user. It empties the package caches (Go modules, npm, Maven, pip) and the installed toolchains with the workspace's own user, so read-only trees a tool made are removed too. Nothing else of the workspace changes.

### Toolchains by version

When a workspace is opened (its container is started), before the first prompt is answered, Cirak looks at the project's version files (`.tool-versions`, `.nvmrc`, `.node-version`, `.java-version`, `.sdkmanrc`, `.python-version`, `go.mod`, `package.json`, `pom.xml`, the Gradle files) in the agent's own directory and installs the Java, Node, Python or Go it asks for, if the image does not already have it, into the workspace's downloads. It goes through the workspace's own egress proxy, to the vendors' own addresses only (https, the checksum checked, at most 600 MB and ten minutes). A project that asks for nothing the image lacks costs one short step and makes no request; what is already installed makes none either. A second agent copied into a running workspace gets the same step for its own directory.
A run then has the installed toolchains first on its `PATH` (and `JAVA_HOME` for Java) when its own version files asked for them; another agent's version files do not change it. The console shows **Preparing** for a workspace while this runs, and `create_session`'s answer carries `tool_problems`: one plain sentence for each toolchain that could not be installed (for example "Node 22.99.0 was not installed: the vendor lists no such version."), at most eight. **A problem never stops the workspace from opening**; it works with what the image has. It is off for the `untrusted` template.
**Who is affected.** Projects with version files that name something the image lacks; their first open takes longer (bounded at about ten minutes). **What to do.** If a toolchain "could not be reached", name the vendor's address in the template's egress set. Nothing else.

### Sign-in with OAuth is there, and off

The pieces of an OAuth sign-in (a store of grants with an owner, the pairing-code page of `/authorize`, `cirak oauth pair`) are in, behind `auth.mode` (`both` or `oauth`) and `auth.oauth_store`. With the default `auth.mode: bearer` nothing changes: `/authorize` is refused as before and no store file is opened. **What to do.** Nothing; do not turn it on yet, it is not complete (no token endpoint).

### A container run starts again (hotfix)

On rc.22 every run in a workspace container could be refused at its start (`IDENTITY_MISMATCH`, four plugins) because the Claude CLI reports its own four built-in plugins. A run now accepts exactly those; an MCP server or an unknown plugin is still refused.

### What is not in this release

- **Removing a workspace** (a person's act, with an export of the work tree first): the Bridge's removal chain is in but is still refused in production (`workspace_export_off`), because the export source and the console button are not merged.
- **Archiving one agent** of a workspace from the console (the agent's directory stays until the workspace goes).
- **The out-of-memory sentence** (a run killed for memory is not yet said plainly; the daemon's own record of it is there).
- **Sign-in with another provider (OIDC)**, and the OAuth token endpoint.
This list is rebuilt from the open pull requests at tag time; anything merged by then moves into a part above.

### For the reader of the records

Several agents: ADR-022 A2 section 11 (SHARE-1, SHARE-2). A second workspace: ADR-022 A2 section 12 (SPLIT-1, `workspace_main_first`). Limits: ADR-022 A2 section 10 (LIMITS-1, LIMITS-FORM, LIMITS-2), `docs/CONTRACTS.md`. Upgrade: ADR-038 A15 (WS-UPGRADE, `workspace_work_old`). Downloads: ADR-038 A12 (WS-CLEAN-2). Toolchains: ADR-038 A11 (slice 1, and slice 2 (a) to (c): TOOLCHAIN-3, the first-open installer). Removal: ADR-038 A14 (slice 1). OAuth: ADR-039 (S1, S2). Going back: `docs/QUICKSTART.md` section 8.

## v0.1.0-rc.15 (what main holds at the cut-off; the rest is listed as upcoming)

Entries are written from the merged pull requests since v0.1.0-rc.14 (main at 2026-12-20 19:02 +03:00). The cut-off takes whatever is merged by then, so the last entry is a list of work that is **not in this release** and may change.

### The transcript page gets a right rail and start evidence (ADR-041 T4)

**What changed.** Next to the runs, the transcript page of a Cirak-run Claude session now shows a "Session at a glance" column: the tool calls of the main conversation by tool, the files the session changed (paths and how many lines were added or removed, never a line of text), and the **start evidence** of a run: whether the start checks held (permission mode, login, directory, session id, CLI version, tool set) and how many plugins and MCP servers were seen, how many were outside your approved set and how many were denied connectors. Tokens say "not recorded": Claude Code's token fields are not documented for the CLI, so Cirak does not guess them. Each run now stores this evidence when it ends, success or refusal; runs from before the upgrade show "not recorded".

**Who is affected.** Operators who use the console and the transcript page. Nothing on the wire changes for MCP clients (the evidence is not part of `read_session_history`).

**What to do.** Nothing. A run that was refused at start now shows "Start evidence failed" with the checks that failed instead of looking clean.

### Workspace building blocks: the read-only volume and the build step (ADR-038 A1 VP1, T2)

**What changed.** Two more pieces of the planned Docker workspace provider exist and are tested against fakes only: Cirak's own tools (agent, code-server, Claude CLI) can be offered to a workspace from a **read-only volume**, and the image **build step** (context copy, limits, digest recorded, cache) works against a fake daemon.

**Who is affected.** Nobody yet. The Docker provider does not exist and `workspace.provider` stays `host`; no daemon, image or host is touched.

**What to do.** Nothing.

### A refused worker start is failed and frees the session (D88 follow-up)

**What changed.** With `harness.claude.worker_account_extensions` on, a worker run whose start was refused **only** because a plugin or MCP server was not approved (or was denied) now ends **`failed`** and releases the session, with the error `EXTENSIONS_UNAPPROVED: ... run cirak claude extensions approve <worker> on the host`. Before, it ended `unknown` and kept the session guard, so after you approved the extensions the next prompt was refused as `SESSION_BUSY` until you ran `cirak admin release-guard`. The six builtin plugins are also shown as **builtin** (no approval needed) in `cirak claude extensions show|approve` and on the console page, no longer as "new plugin". Every other start refusal (a wrong mode, login, version or tool set) is unchanged and still keeps the guard.

**Who is affected.** Operators with that key on who approve a worker's extensions. A replay of the same `idempotency_key` returns the same failed execution, so send the next prompt with a new key.

**What to do.** Nothing to configure. After a refused first run: approve (`cirak claude extensions approve <worker>`, or the console page), then send the prompt again with a new key; `cirak admin release-guard` is no longer needed for this case.

### Experimental container files for running Cirak itself (ADR-038 A1 CC1): not supported, not shipped

**What changed.** The repository now holds the experimental container files: a `Containerfile` and a `compose.yaml` under `deploy/cirak-container/` and a page, `docs/deploy/CIRAK_CONTAINER.md`, that describe Cirak as a container managing workspaces through the rootless workspace daemon. They are a **definition to experiment with**: **experimental, not supported**, and **not in the release assets**: no workflow builds or publishes an image, `cirak upgrade` and the package channels do not know them, and the host binary stays the default and the only supported way to run Cirak. The page lists what is still unverified and refuses the rootful Docker socket.

**Who is affected.** Nobody: nothing changes for an existing install, and no release asset, package or channel changes.

**What to do.** Nothing. Use the files only as your own experiment, after reading the page's limits.

### The transcript page follows a transcript live (ADR-041 T5)

**What changed.** The transcript page of a Cirak-run Claude session can **follow** the latest run: the page asks a new console route, `/api/state/session/<harness>/<id>/transcript/tail`, for the rows after the last one it showed (at most 100 per answer) and adds them without a reload. This is the live follow. A row is the same as on the page: the tool name and a file path and a link to its input or output on demand, never the input or output itself. A stale or malformed cursor, or a history that cannot be read, makes the page start again from the top and sends no row. The answer is cached for a second and is `304` when nothing changed.

**Who is affected.** Operators who use the console. The console gate learned the new route (the old ones are unchanged).

**What to do.** Nothing.

### The S4 live-check runbook lists the remaining probes (docs only)

**What changed.** The S4 runbook (`docs/runbooks/ADR-035-S4-live-check.md`) now holds the probes v, b, e, h, k and d as copy-paste steps for one sitting, with a safe order (the one that takes `bwrap` away last), a restore step, and `--no-restart` on every `cirak worker add|remove` so a live service is not restarted. It is a page for the maintainer's live checks; no code changes.

**Who is affected.** Whoever runs the S4 live checks on a throwaway user.

**What to do.** Nothing.

### Upcoming (not in this release; may change)

**What changed.** This list is a **snapshot** of the open pull requests when these notes were written (main at 2026-12-20 19:02 +03:00); it is **rebuilt from the open pull request list at tag time**, so anything merged by then moves into a section above and anything dropped leaves. None of these is merged, and each may change or be dropped:
- the **terminal-run** tail (sessions you ran in a terminal show the recent tail of the run);
- the **workspace agent** that scans for a human-held `claude` session inside a workspace (a security change under review);
- **code-server in the workspace** through the console gate (a gate route to a workspace's code-server; the workspace provider is not built yet).

**Who is affected.** Nobody until they are merged and released.

**What to do.** Nothing.

## v0.1.0-rc.14 (2026-12-20)

### Approve a worker's extensions from the console (D85 item 4)

**What changed.** The console has a page `/workers/<name>/extensions` that lists a worker's plugins and MCP servers as approved, new, denied or removed (names only), with one button, "Approve the observed set". The approval goes through the console gate to a new, dedicated socket, **`console.extensions_socket`**, which is off unless you set it. `cirak claude extensions approve <worker>` still works and writes the same file. The page's digest binds what you saw (the two name sets, the deny list and the opt-in), so a change between page and click is refused as stale. A denied connector (the Cirak connector among them) is listed and never approved.

**Who is affected.** Operators who use the console with Claude workers and `harness.claude.worker_account_extensions`.

**What to do.** Nothing if you do not use it. To turn it on, set `console.extensions_socket` in both the Bridge and the console gate. **The approval is refused when the OpenCode server runs as the same user as the Bridge, or when who runs it cannot be determined**: `cirak config check` refuses the key in that case, the Bridge does not open the socket, and the page offers no button. Run the OpenCode server as a separate user (docs/deploy/OPENCODE-SEPARATE-USER.md) or approve with the CLI. Workers are denied the socket's directory.

### Worker runs with account extensions load claude.ai plugins again (D88)

**What changed.** With `harness.claude.worker_account_extensions` on, a worker run no longer sets `DISABLE_TELEMETRY=1`: a live probe showed that this one switch stops the claude.ai plugin sync, so the approved-set check never saw the plugins you approved. The other three switches (`DISABLE_ERROR_REPORTING`, `DISABLE_FEEDBACK_COMMAND`, `CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY`) stay. `cirak doctor` states the decision on the worker lines.

**Who is affected.** Operators with that key on. Claude Code may send its normal telemetry for those worker runs.

**What to do.** If you do not want that, leave the key off: workers then accept only the six builtin plugins.

### The transcript view of a Claude session (ADR-041 T1 to T3)

**What changed.** The console shows a **transcript** of a session that Cirak ran (`/session/claudecode/<id>/transcript`): each run with its prompt and where it came from, the assistant's text and one row per tool call (the tool name, and the path only for Read, Edit and Write). Commands and tool output are **not in the page**: each row links to its input or output **on demand**, masked and cut at 4 KiB. A **run strip** draws the runs on a time line (with a table alternative), the last three runs are shown in full and older ones are one line with a link, and you can filter (All, Conversation, Tools, Problems) and **search** the shown text. Thinking is never shown, and subagent threads are collapsed to one line each. The history now keeps the thread of each tool call so this is possible.

**Who is affected.** Operators who use the console. The page reads only the Bridge's own history; a session you ran in a terminal says it is not readable.

**What to do.** Nothing. The console gate learned the new routes (the old ones are unchanged).

### Workspace building blocks: the toolchain resolver and registry settings (ADR-038 A1)

**What changed.** For the planned Docker workspaces: a **toolchain resolver** decides which language image a repository needs (devcontainer first, then the file families, then a polyglot fallback, never reading a repository's build files for an untrusted workspace), and two new settings, `workspace.registry_allow` (the global registries an image may come from) and `workspace.own_registries` (your own registries, with a credential only as a file reference), are validated at start and by `cirak config check`.

**Who is affected.** Nobody yet: the settings are only accepted with `workspace.provider docker`, which does not exist, and the resolver is not wired to a provider.

**What to do.** Nothing.

## v0.1.0-rc.13 (2026-12-19)

### Release candidates publish themselves, and `cirak upgrade` can follow them (D85 item 1)

**What changed.** A `v*-rc.N` tag is now published automatically as a pre-release once the build, the checks, the signature and the independent rebuild have all passed (a final, non-rc tag still stays a draft for the maintainer). This is **zero-touch** release candidates. `cirak upgrade --channel rc|stable` picks the newest published and verified rc or the latest release (stable is the default); `--if-idle` installs only when nothing is in flight and no session guard is held, otherwise it skips and says why. **`cirak autoupdate on|off|status`** (off by default) installs a daily timer (a systemd user timer, or a launchd agent on macOS) that runs `cirak upgrade --channel <channel> --if-idle`, and rolls back to the previous binary when the post-start check fails.

**Who is affected.** Anyone who installs release candidates; nobody is changed unless they opt in.

**What to do.** Nothing. To follow release candidates by hand use `cirak upgrade --channel rc`; to opt in to the timer run `cirak autoupdate on --channel rc` (as the service user, not root, and not for a package-managed binary).

### `cirak worker add` and `cirak worker remove` (D85 item 2)

**What changed.** One command sets up a Claude worker: `cirak worker add <name> --repo <owner/repo>` clones the repository, makes the private directories, writes the worker's git identity, adds it to the config, walks you through the two logins and runs the worker checks of the doctor before it restarts the Bridge. `cirak worker remove <name>` takes it out of the config; the clone and the logins stay unless you pass `--delete-files` and type the worker's name.

**Who is affected.** Operators who run Claude workers.

**What to do.** Nothing for an existing setup. Use `--no-restart` to apply the change yourself.

### `cirak doctor` prints the fix and can apply the safe ones (D85 item 3)

**What changed.** Under each host problem the doctor can recognise it now prints a **fix block**: the exact commands, who runs them (root or the service user) and why (missing `bwrap` or `socat`, an AppArmor user-namespace restriction, a managed-settings file that would make Claude ignore the Bridge's permission rules, a passed token deadline, a held session guard whose child exited, a worker directory that is too open or not yours). **`cirak doctor --fix`** also offers `chmod 0700` for a worker directory that is yours and only too open, with the usual prompts, `--yes` and `--dry-run`; it never runs sudo and never runs a printed command. The doctor also reads Claude Code's managed settings file.

**Who is affected.** Everyone who runs the doctor.

**What to do.** Run `cirak doctor`; follow a fix block or run `cirak doctor --fix`.

### Worker runs with account extensions are really checked (D81)

**What changed.** With `harness.claude.worker_account_extensions` on, the worker's child now sees the account's extensions, so the approved-set check compares real names and `cirak claude extensions show` lists what a refused start observed. Before, the check could pass without seeing anything.

**Who is affected.** Operators with that key on.

**What to do.** After the upgrade the first run may be refused with `EXTENSIONS_UNAPPROVED`; run `cirak claude extensions show <worker>` and approve the names you want.

### Groundwork you cannot see yet: the transcript routes and the workspace template file format 2

**What changed.** The console gate now knows the routes for the transcript page (the page itself arrives in rc.14), and the workspace **template file format 2** (`formatVersion` 2: a template version, a toolchain rule, registries, apps, limits, lifecycle and questions) loads, while format 1 files load exactly as before; a workspace records which template version it was made from, and an update that removes an option it chose asks again instead of changing anything.

**Who is affected.** Nobody: the transcript routes answer 404 until the page ships, and the template file is only read by the planned Docker workspace provider.

**What to do.** Nothing.

## Earlier notes (before v0.1.0-rc.13)

The entries below were written for the earlier release candidates, from v0.1.0-rc.6 on; they stay as they were.

### The start can refuse a group-writable or symlinked ancestor of a private directory (ADR-032 S1, D54)

**What changed.** The writer lock directory, the overlay directory and the console gate's files (gate secret, TLS key and certificate,
console socket) are now checked as a **private path chain**: every component from `/` down to the directory must be owned by the service
user or by root and must not be group- or other-writable (a sticky root-owned directory such as `/tmp` is exempt), and a component that is
a symbolic link is refused unless it is root-owned in a clean root-owned parent (its target is then checked hop by hop). Before, only the
last directory was checked. `cirak config check` and `cirak doctor` apply the same rule.

**Who is affected.** After the upgrade the service may **refuse to start** with a message naming each offending directory and
`cirak doctor --fix` when, for example:
- `~/.local`, `~/.local/state` or `~/.config` are `0775` (the default umask `0002` with user-private groups on Ubuntu and Debian creates
  them that way);
- a directory on the path is a **symbolic link owned by the user**, for example `/opt/cirak -> /data/cirak`.

**What to do.**
1. Run `cirak doctor` (as the service user). It lists every offending component.
2. Run `cirak doctor --fix`: for each directory you own it asks `chmod go-w <path>? [y/N]`, removes only group and other write, never
   follows a symlink, never touches another owner's directory, and re-checks. `--dry-run` lists without changing anything; `--yes` applies
   all. The manual equivalent is `chmod g-w,o-w <path>`.
3. A symlinked component must be replaced by the real path in the configuration (or by a root-owned link in a root-owned directory).
4. A **root-owned** group-writable ancestor (for example Debian's `/usr/local`, `2775 root:staff`) cannot be fixed by Cirak: `doctor`
   names it "not yours; ask its owner". Move the directory under a path whose ancestors are not group-writable, or have the owner change
   the mode.

A single-member private group makes a `0775` directory harmless in practice; it is still flagged (with a note) because the rule is "no
group write". Whether that case should stay a start refusal or become a warning is an open maintainer question.

### `doctor.acknowledge` (ADR-032 S1, D54 Q5)

New config key `doctor.acknowledge: ["shared_account"]`: `doctor` prints the shared-account fact as `acknowledged:` (with the held paths)
instead of counting it as a warning; `doctor --no-ack` shows it raw. It never suppresses another warning or a refusal.
