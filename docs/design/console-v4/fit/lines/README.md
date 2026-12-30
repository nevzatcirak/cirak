# CHANGED-LINES-1: the lines of one file on C-Changes (task #2551, ADR-022 A5)

The pictures are taken from the console over the invented content of `TestFit2Serve` (`internal/dashboard/agentwork_serve_test.go`), whose reader gives invented lines and reads nothing. Hopper's request to merge waits, so each file of its Changes tab opens.

- `phone-light.png`, `phone-dark.png`: the approved `C-Changes` beside the built page with `main.go` opened (390 px), light and dark. The lines are tinted with the console's approved `--tint-ok` and `--tint-error`; the `+`/`-` sign stays in the text.
- `phone-long.png`: `listener.go`, light and dark. Its long line scrolls inside its block and the page does not. A key in an added line shows `[redacted]`, and the sentence under the lines says so.
- `desktop-light.png`, `desktop-dark.png`: the same at 1280 px, with the request's Merge at the foot.
- `phone-no-lines.png`: a file GitHub gives no lines for says so in one sentence.

What differs from the approved picture, on purpose:
- the commit line ("As pushed, commit 0123456, the one Merge brings");
- the hunk line (`@@ … @@`), muted;
- the file that is open is listed too, as a link like the others;
- the sign is the `-` of the patch, not a typographic minus: the lines are GitHub's text, shown as text.

## Way A: the agent's own copy (CHANGED-LINES-2, task #2573)

- `own-copy-light.png`: the approved C-Changes next to Kindi's file, which no waiting request covers. It is read in Kindi's own copy, and the label says so: "In the agent's own copy as it is now, not published; against commit 89abcde, where its work began". No "As pushed" and no Merge.
- `own-copy-dark.png`: the same in dark. Next to it, a stopped workspace: one sentence, no lines, and nothing is started.

All lines are invented by the fixture (`fitLinesPages.AgentLines`); nothing is read from a real copy.
