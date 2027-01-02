# The console, version 6 (D263, D264, D265)

`index.html` is the drawing and it works: open it in a browser (`#ana`, `#ajan/shannon`, `#projeler`, `#gecmis`, `#ayarlar/ajanlar`). The maintainer saw it on 2 January 2027 and said: code it so. Its data is made up. `pictures/` shows it at 1440, 820 and 390 px for who has no browser.

**The markup and the CSS of `index.html` are the specification.** Take its class names, its structure and its rules as they are; write new rules only for what it does not show. Every page sends one head, one `look` file and its own markup; what the old pages no longer use goes away in the same PR.

## Rules for every page
1. One list row for every agent, Claude Code or OpenCode: who, project, the job in words, what happens now, the time.
2. Four states, one source (`internal/dashboard`, one function, used by every page and the JSON): waits for you, works, finished (failed is finished with its reason), sleeps. Not known: "no answer since 23:29".
3. A step in the present tense only while it runs. The person's own time everywhere; UTC in the title only.
4. No ids, config keys, ADR numbers or paths in the open page. They are under "Technical details".
5. Bounds: up to 767 px phone (the pill bar), 768 to 1023 tablet (the top menu, two columns where drawn), 1024 and more wide. No page scrolls sideways at 390, 820, 1440.
6. Touch targets 44 px. Nothing underlined. Focus seen. `prefers-reduced-motion`: the shapes on the lines stand still.
7. English and Turkish, light and dark. Empty and broken states in one sentence.

## Pages
- **Home.** The title is the answer ("2 agents work, 1 waits for you"). The card of who waits links to the request (allowing from the console is a later, separate work). Wide: the list at the left, the live map at the right and it stays in view. Phone and tablet: the map first, a switch to the list, the choice kept in the browser. Finished today. Who sleeps in one line that opens. Each agent once in the lists. The first answer of the server holds the list: nothing moves after loading.
- **The live map** is the one that exists (`dashboard-live.js`, D245, D249) with these looks: a ring per agent, an arc per project, a line to the middle; on the line of an agent that works the shape of its step moves, in when something comes to the agent (read, test, internet, message), out when it does something (write, command, thinking, GitHub).
- **An agent.** Head with its actions; "now" with the strip of steps; what it did, newest first, its own sentences between the steps; a step opens where it stands (D260: the command and its output by the per-item route, never in the page); at the right the map of its eight kinds (a touch filters the steps), the result (changes, branch, publishing), technical details closed. The strip is no percentage. The steps exist for OpenCode already (the Timeline page).
- **Projects.** Wide and tablet: projects at the left, the chosen one at the right. Phone: list, then project.
- **History.** Days, each a list of the same rows.
- **Settings.** Seven parts (You, Agents, GitHub, Chat connection, Signing in, Server, Advanced), list at the left and the part at the right; phone: list, then part. What the 15 settings become: `SETTINGS.md`. A change that needs a restart gathers in the bar at the bottom.
