# MESSAGE-RUNNING spike (ADR-043, task #2350)

Scripts that produced the evidence of ADR-043 section 1. **They are not part of the program and nothing in the build uses them.**

- `fake_anthropic.py PORT LOG`: a fake Messages API. A user text containing `SLEEP` makes the model call the bash tool (`sleep 6`); every other message gets a reply that
  names the user texts it was sent, so whether and when a message reached the model is read off the reply and the log.
- `drive_claude.py`, `scenarios_claude.py`: run `claude -p --input-format stream-json --output-format stream-json --verbose --replay-user-messages` against the fake and write
  planned lines to its standard input (a second message mid-tool, after the result, during the model call, an interrupt, `--resume`, a `uuid`, `priority`, `cancel_async_message`).
- `drive_opencode.py`: starts `opencode serve` against the fake and sends a second and third `prompt_async` to a busy session.

Run (needs `claude` / `opencode` on `SPIKE_PATH`; every run uses a sandbox `HOME`, set `SPIKE_SANDBOX` to choose its directory; **no real credential, loopback only**):

    SPIKE_PATH=/usr/bin:/bin:$HOME/.local/bin python3 -I scenarios_claude.py s1
    SPIKE_PATH=/usr/bin:/bin:$HOME/.opencode/bin python3 -I drive_opencode.py
