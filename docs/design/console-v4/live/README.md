# Live view (D245)

`K-Live.html` is the approved moving prototype: open it in a browser, it runs on sample data. It is a picture of the behaviour, not code to copy: the console bans `innerHTML`, inline script and inline style.
The console's own font is not bundled here, so the text falls back to the system's.

## What moves

| Step | Shape on the line | Direction |
|---|---|---|
| Thinking | dots that swell and shrink | away from the agent |
| Reading files | small pages | towards the agent |
| Writing files | small pages | away from the agent |
| Command | small terminal windows | away from the agent |
| Tests | ticks; red crosses when tests failed | towards the agent |
| Internet | a wave along the whole line | towards the agent |
| GitHub | rings, like commits on a branch | away from the agent |
| Helper started | one dot that splits in two | away from the agent |
| A message from the person | a speech bubble | towards the agent |

On Home the other end of the line is the count in the middle; on the agent's own map it is the station.

## Rules

- Home: faces grouped by project; who works has a turning ring and the icon of the step; who waits for the person is yellow with "!".
- Nobody works: no map, the list of agents instead. The switch Map / List is kept per browser.
- "Now" and "Latest" below (beside, on a wide screen) carry the same facts in words: the map is never the only place of a fact.
- Reduced motion: one still shape in the middle of the line, no ring turning.
- Shown: the kind of the step and at most a file's base name. Never code, a command's text, an address, a prompt or a tool's output.
- Names and icons never sit on a line: the name of a face or station in the upper part is above it.
- Under every name on the Home map stands the agent's job in one or two words ("Login", "Tests"), 18 characters at most. Whoever gives the job gives the short word too; without one it is the workspace's name, and with neither the line is absent. It is never cut out of the middle of a sentence.
- The tool (Claude Code, OpenCode) and the model stand at the end of an agent's row in "Now" and in the list; on the agent's own page tool, model and machine stand under its job. Not on the map: the names there keep their room. The model is the one the run really used, not the one asked for; unknown means the line is absent, never a guess.
