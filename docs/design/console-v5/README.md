# Console layout, version 5 (D248)

`L-Layout.html` is a page to click through with made-up data: Home with the live map, a project, an agent, Settings. It is a drawing, not code to copy. Colours, font, faces and words stay those of the console.

What changes against version 4:

1. **Buttons.** One filled button for the main thing on a part of the page, outlined for the second, plain text for the rest, red text for removing. 44 px high, the corner of the fields (8 px), a clear pressed state.
2. **A small job opens in place.** From the right on a wide screen, from the bottom on a phone. The page behind stays. Without JavaScript the same link opens the page that exists today.
3. **Settings.** On a wide screen the list stays at the left and the chosen setting is beside it. On a phone: the list, then one setting.
4. **On/off is a switch,** not a page with a button.
5. **Home.** What waits for the maintainer is first, with its answer beside it. Then the live map (`../console-v4/live`, D245), then the agents.
6. **A page's title** has its actions at the right; on a phone they are under it, the main one first and as wide as the page.

What does not change: the live map and its moving marks, the faces, the words for a state, the confirmation with a tick before something is removed, and every rule of security (CSRF, one-use forms, no EventSource or WebSocket).

## Added 2027-01-01 (D254): what the maintainer saw on his phone

7. **No underline, ever, on a row, a name, a button or the menu**, not while pressed and not after. On a phone `:hover` stays after a touch, so every hover rule lives inside `@media (hover: hover)`. A pressed row gets the tint behind it. Only a link inside a running sentence may be underlined, with a mouse.
8. **Projects:** one row a project: its name, one line on its state (waits for you, N agents work, asleep), the faces of its agents, a chevron on a wide page. No counts of workspaces, no second line between rows.
9. **History:** days one under the other (Today, Yesterday, a date), not one day a page. A row: the face, the agent, what it did in one line, how it ended and how long it took. The project switch above, "Older" below. No sentence about the Bridge on the page.
10. **An agent on a phone:** the filled button first, then the two others; the job, what it last said, what it did, then the facts. Nothing is fixed over the page but the menu, and the page ends above it.
11. Dates never break in the middle ("Yesterd-ay"), a commit's number is never a job.

Pictures at 390 px: `phone/`.

## look.css: the drawing on the real pages (2027-01-01, the desk)

Written by the desk in a browser on `fixture/console-v5` (the real markup), linked last. `phone/real-*.png` is how the real pages look with it. It is the look to ship, not an example.
