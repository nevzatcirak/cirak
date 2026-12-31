# The agent's page beside the list, as built (task #2844, D234)

Screenshots rendered from the code with fake data, by a headless Chromium, light and dark. The design they are built from is `../../I-Agent-Desktop.html`.

- `agent-*`: the page of Kindi at 1440, 1000 and 390 px. From 1000 px the agents by project stand at the left (the open one marked), the agent in the middle, its work and the facts at the right. Its job is the first request, with its day and time; "What it did" is one row for each run, newest first: a run that works now, one whose end is not recorded (no time is guessed), one that was stopped, and one with its closing answer's first sentence and its files. The model is not known to the console, so it has no fact. At 390 px the page is G-Agent's one column; the list is not there.
- `project-*`: a project's page in the same frame (1440 px), no agent marked open.
- `history-*`: History in the same frame (1440 px), from the History fixture.

Not built: G-Work's "Copy a sentence for Chat" button, and "Its work" shows only when a source gives an agent's work (no source does yet). The frame is in the page at every width (the server cannot know the width): under 1000 px it is `display: none`, and it costs one batch read of at most 8 projects.

The times are the page's own UTC text; in a browser with scripts the page writes them in the reader's zone.
