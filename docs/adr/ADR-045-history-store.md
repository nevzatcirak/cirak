# ADR-045: The History store (CONSOLE-S5a, D182)

Date: 2026-12-28. Status: **PROPOSED**, built in task #2388 (the store and its reading; **no page yet**, the page is slice S5 of the console). Principle: **D182** (the maintainer, 28 December: History is stored for 90 days: who, when, which job, its state; never the conversation, the prompt, the output or code; DQ-3 of #2351). It reads with ADR-044 (an owner on every entry), ADR-042 section 9 (`owners_not_supported` is not lifted), ADR-023 (the read-only dashboard) and D178. It changes no D-item.

## 1. What is kept, and what is never kept

One line per **change of state** of one job (an execution of the Bridge's manager), with six fields and no place for more:

| field | what | why |
|---|---|---|
| `t` | when, UTC, to the second | the History is a list of times |
| `owner` | who; **written only when it is not the fixed owner** (`default`) | ADR-044: a file written for one person is the same file with the second-person seam; an entry is ready for an owner without several users being built |
| `exec`, `session` | which job: the execution id and the session id (`opencode:ses_…`, closed shape, at most 128 characters) | to join the changes of one job |
| `title` | the session's title, **cleaned** (section 2) | a person looks for a job by its name |
| `state` | one of `submitting`, `running`, `waiting_for_permission`, `completed`, `failed`, `interrupted`, `unknown` | the manager's own words |

**Never kept:** the conversation, a prompt, an output, a diff, a path, a model, an error text, a command, a token. There is no field for them: a test lists the keys an entry can have and fails on a seventh, and the observer the execution manager offers (`execution.Event`) hands over a copy of the execution and the title, of which the wiring takes the id, the session, the state and the time. The prompt and the messages are not in the event at all.

## 2. What a title may hold, and why it is kept at all

A title **can carry a person's words**: a harness may make it from the first prompt ("Fix the retry in payments-api, the customer is X"). It is kept because a History without names is a list of numbers, and the same title is already shown by the dashboard and Chat. So it is kept **small and plain**: the first line that has something in it; control characters, zero-width and direction-changing characters (`‮`, `​`) removed; the letters that draw nothing (the Hangul fillers, the blank braille cell) removed; every kind of line end (also U+2028, U+2029, U+0085) ends the line; runs of blanks made one; **at most 80 characters** (the 80th an ellipsis when cut). A line of an entry never exceeds 1 KiB, whatever the escapes. The title lives exactly as long as the entry, 90 days, and is in a directory the Claude CLI of a worker is **denied** (`claudeDenyList`), like the profile store. **DQ-HIST-1** below asks whether titles should be kept at all.

## 3. The files

- **Where:** `<workspace.state_dir>/history/`, beside `profiles/`; **no new key**. The store is off while `workspace.state_dir` is not set. It is **not** the audit journal: another directory, another format (JSON lines, one object a line), another lifetime (90 days; the journal is the operator's). The store never opens, renames, truncates or removes anything that is not its own day file; a test puts a journal file beside it and checks it is byte-identical after writes and a prune.
- **One file per day**, `YYYY-MM-DD.jsonl` (UTC), **appended as things happen**: one `write` of one whole line, then `fsync`; a new file also syncs the directory.
- **Rights:** the directory `0700` and owned by the Bridge's user (a wider one is narrowed; a symlink, a file or another user's directory is refused: `ErrNotPrivate`); files `0600`. **A day file is the store's own or nothing (review #2402 P2-1):** it is opened without following a symbolic link (a dangling link too: nothing is created at its target), and it must be a plain file of the Bridge's user with no other name (a hard link to another file is refused); an existing day file of wider rights is narrowed to `0600`. Anything else is `ErrNotPrivate`, noted as a gap, and the target is never touched. The reading and the size count skip a link or a directory with the name of a day, and the removal takes the link, never its target. A file `since` holds the time the store was first started.
- **Crash and restart:** a line is one `write`; a crash can leave a **torn last line**. The reading skips it (and counts it), and the next write starts on a fresh line so it is never glued to the torn one. Garbage, an unknown field, a state outside the closed words or a line over 1 KiB is skipped and counted, never an error of the reading.
- **Bounds:** a day file at most **2 MiB**, the whole store at most **64 MiB** (an entry is about 200 bytes: ten thousand jobs a day would be needed to fill a day). Over a bound the entry is **not written** (`ErrFull`) and nothing is deleted to make room.
- **Removal:** a day is kept while it is **less than 90 days old by the date in its name**, never by the file's modification time (a restored copy keeps its day). Removal runs **at every start** and **once a day** in the recorder's own goroutine, and touches only files named like a real date; anything else in the directory is left alone. A file named for a day **more than two days ahead** (a clock that was wrong once) is removed too, so it is not kept and counted for ever.

## 4. A full or broken store never stops a job

The execution manager tells an observer, **once per change of state**, with the run's lock held; the observer (`history.Recorder.Record`) only puts the entry on a queue of 256 and returns, a panic in it is caught, and one goroutine does the writing. A store that cannot be opened is logged and the Bridge starts without History. Failures of the writer are logged **once per kind** until it works again. What was lost is a **gap** (`full`, `error` or `busy`, from and to), kept in memory and written as a line in front of the next entry that is written, so the reading says where it does not know: `Result.Since` (the first start on this state directory) and `Result.Gaps`. A gap that was never written because the Bridge stopped first is not on record: the page can only say "from `since`".

## 5. The reading

`Store.Read(from, to, owner)` returns entries in time order, the gaps inside the window, the first start, the number of skipped lines and whether the window was cut at 20 000 entries (the oldest are left out). An empty `owner` means every owner; today there is one. Nothing reads the store but this call; the page of slice S5 will.

## 6. DESIGN-QUESTIONs

- **DQ-HIST-1: keep titles at all?** They can carry a person's words (section 2). Recommendation: **keep them, cleaned to 80 characters**, because the History is unusable without a name; add a switch only if the maintainer wants one.
- **DQ-HIST-2: the bounds.** 2 MiB a day and 64 MiB in all are large for one person. Recommendation: keep; they exist to stop a fault, not to size a use.
- **DQ-HIST-3: a gap kept only in memory** is lost when the Bridge stops while the store is broken. Recommendation: accept; the page says "from the first start" and a stop is itself in the journal.
- **DQ-HIST-4: who is in the file of a shared machine** (ADR-044 section 5): the `owner` is the person whose job it is, never the machine's owner. Recommendation: as written.

## TRUTH-1 (task #3176): the day of the History is the person's own day

The store's files are cut in UTC and the page cut its days in UTC too ("Friday, from 03:00 to 03:00 your time" was the script saying where a UTC day lay in the reader's zone). **Now the page cuts in the reader's zone:** its script puts the browser's IANA zone in `?tz=` once (a name of a closed shape, at most 64 characters, looked up in the zone database that is compiled into the binary; anything else is UTC, as before); the day asked for (`?day=`), "today", the seven days of the list, the window asked of the store, the notes ("starts at 14:10") and the grouping of the jobs are all in that zone, a day is counted in calendar days (a day of 23 or 25 hours is one day), and every address of the page (older days, the project switch, the form of another day) carries the zone. Without script, or with no zone, the page is the UTC page it was. The store keeps its files by UTC day: a day of the reader's that lies across two of them reads both (the window is two instants).
