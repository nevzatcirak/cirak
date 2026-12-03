# ADR-023 Amendment A2: console v3 (visual hierarchy, a visual timeline, infographics, less text)

Date: 2026-12-03. Status: **PROPOSED** (maintainer direction of 2026-12-03, task #842). This document changes no code, no
deployment and no other ADR. Every change it asks for takes effect only when a slice of section 8 is merged. It amends
ADR-023 Amendment A1 (the v2 visual system, sections A1.1 to A1.18) and keeps A1.0 (the invariants) unchanged.

**Maintainer direction (2026-12-03), quoted:** "Dashboard tasarımımızı Hallmark skill kullanarak gözden geçir; Cirak dashboard
çok basic görünüyor. Her yer yazı, çok karışık; infogram vs. kullanabileceğin yerlerde kullan." The console
(`console.nevzatcirak.com`, ADR-031) is now the maintainer's daily window.

## 0. Summary of the recommendations

1. **Audit result (section 1).** Hallmark's static gates (`sloplint --scope app`) find **one Floor failure and five Reflex findings,
   all in the CSS of ADR-031 S4's timeline page**; everything A1.13 fixed still holds. The weakness the maintainer sees is
   **composition**, which the mechanical gates do not measure: the page's signature (the execution timeline) is a table, every
   element has the same weight, the session page opens with a nine-row key/value stack, and explanation is printed inline.
2. **Information architecture (section 2).** An **Overview** page (one hero figure with its state bar, one fleet timeline of the
   last 24 hours, one repository table), **Sessions grouped by repository** with status-first rows and no empty columns, and a
   **session page with a compact header, a visual execution timeline and the changes beside it**. Four nav destinations instead of
   five (Overview, Sessions, Audit, Health); the Executions and Catalog routes stay but leave the nav.
3. **The visual timeline (section 3)** is the signature: one bar per execution on a time axis, server-rendered inline SVG, labels
   in HTML, a table as the text alternative, state shown by **label and mark, never colour alone**, markers for a pending
   permission and a stall.
4. **Infographics (section 4)** that Hallmark's data-viz rules allow: a hero figure, a **stacked state bar** (not a donut), the fleet
   timeline, diff stat bars, and (only if the fields are verified) tokens and cost. **Rejected:** donut, gauges and a wall of five
   KPI tiles (Hallmark: "no donut walls, gauge rows or confetti of KPIs").
5. **Less text (section 5):** explanation moves behind a native `<details>` hint control (no script), empty columns disappear,
   the identity block collapses.
6. **No new script** for charts (server-rendered SVG); the D34 caps stay; the gate stays GET-only; redaction and the CSP are
   unchanged. **Five slices** (section 8) with golden, geometry and redaction tests and mutants. Five questions (section 9).

## 1. Hallmark audit of the current pages

### 1.1 Method and sources

- **Reference:** `nutlope/hallmark` (MIT), a **read-only clone at commit `04977e15f3dfd6ee4b74c887dac3eb52665d6c92`**, the commit A1.13
  used (2026-11-21), cloned again on 2026-12-03 and **not installed**: none of `install.mjs`, `install-hook.mjs` or `lint-hook.mjs` was run. Its
  rules are data applied here; this repository's rules and ADR-023 A1.0 win on any conflict (there was none). Rules are cited by gate number
  from `skills/hallmark/references/gates.md`, `flow.md` ("App screens") and `data-viz.md`; nothing is quoted at length.
- **Scope:** the dashboard is an **app screen** (A1.13): the hero, section-gap and word-budget gates do not apply, and a system face is allowed.
- **Linter:** `node sloplint.mjs --scope app <dir>` (Node v24.22.1; the script was read first: static tier only, zero dependencies, it writes a
  `.hallmark/` snapshot in the **current directory**, so it was run in a scratch directory outside the repository). Input: copies of eleven
  golden pages (`list`, `detail`, `detail-live-noprogress`, `executions`, `catalog`, `audit`, `health-local`, `turn`, and the S4 `timeline` and
  `expand`) and `dashboard.css`. **`--render` was not run: no headless browser exists in the sandbox** (UNVERIFIED, as in A1.11 and A1.13).
- **Artifact to know about:** the pages link `/dashboard.css` instead of inlining it, so a lint of the HTML files alone reports `26a`
  (no `:focus-visible`), `34` (no `overflow-x: clip`) and `26b` (no `:active` or `:disabled`) **falsely** on every page (21 FAIL across 11
  files). With the stylesheet inlined into copies of the pages the same lint reports **10 FAIL, 51 REFLEX, 1 WARN, 70 WAIVED** counted
  per page (the two findings below repeat on ten pages), which are **six distinct mechanical findings** plus the A1.13 waiver. The CSS does
  carry `:focus-visible` (one global rule), `overflow-x: clip` on `html` and `body`, and `:active` and `:disabled` states.

### 1.2 Mechanical findings (sloplint, static tier)

| Gate | Tier | Where | Finding |
| --- | --- | --- | --- |
| 24a | Floor | `dashboard.css` `.tl-items` | `gap: 12px` where `--space-3` exists |
| 24b | Reflex | `.tl-head` (twice), `.tl-part`, `.legend` (twice) | `6px` and `18px` off the 4 px scale |
| 38iii | Reflex | one `.label` heading | "accented word inside a heading" (one page) |
| 49 | Warn | `timeline.html` | long clickable label "Show the collapsed output" without `nowrap` |
| 7b | Waived | `.skip`, `.topbar`, `.menu a`, `.card`, `.input`, `.btn--primary`, `thead th` | pure white, waived on the record in A1.13 (`genre: modern-minimal`) |

**Every Floor and Reflex finding is in the CSS and markup that ADR-031 S4 added after the A1.13 sweep** (`.tl-*`, `.legend`, `.msg-text`).
The A1.13 pages themselves are mechanically clean; a v3 slice fixes these (section 8, S1).

### 1.3 Judged findings (not measured by sloplint; found by reading the pages and the goldens)

| Hallmark rule | Page and element | Finding |
| --- | --- | --- |
| App screens: "the signature is still owed: the one object this tool is known by (the ledger, the timeline, the queue)" | session page, "Execution timeline" | A1.13 named the **per-session execution timeline** as the signature, and it is a five-column table with no time axis: duration is a string, not a length; a stalled run and a completed one look alike except for a chip |
| Pre-emit axis **H** (hierarchy survives the squint test) | all pages | `h1` is 19.2 px against 14 px body (ratio 1.37) and weights are flat; the squint test finds no focal element. The session page opens with a **nine-row key/value block** (harness, ID, title, path, lifecycle root, state, guard, current execution, last activity) before any content |
| App screens: "density is the design" and **tables before cards**, with "figures are the product's own" | sessions list | a **9-column table** where "Lifecycle root", "Guard" and "Current execution" read "None" for nearly every row (desk observation, screenshots of 2026-12-03) and carry the same weight as the state; no grouping; no summary figure anywhere on any page |
| Gate 4 (a card inside a card, Floor) | timeline page | `.tl-item` boxes (hairline border, radius) sit **inside** `section.card`; A1.13 removed the same pattern from `<details>` boxes |
| Gate 63 (template punctuation, Floor house rule) | session page, `shell.go` link row | `Back to the sessions · Timeline` joins two links with a middle dot (introduced by ADR-031 S4); A1.13 removed the other middle-dot strings |
| App screens: "motion is state", four states per region | new regions | none of the S3/S4 regions draw loading/empty/error (S4's timeline shows empty only) |
| Text density (no gate in app scope; the maintainer's complaint) | timeline page | **212 words before the first list**, 422 visible words in all (`golden-timeline/timeline.html`); session page 77 words before its first table; the two notes, the legend and three `label` paragraphs are printed inline |
| Gate 25 (measure) | `.msg-text` | message text has no `max-width` in `ch`; lines exceed 88 characters at wide containers |
| Data-viz: "parts of a whole: a stacked horizontal bar, never a pie, a donut or a gauge"; "the KPI wall with six gauges is the tell this file exists to kill" | the request | the request names a **donut** and five KPI tiles: both are what the data-viz rules refuse; section 4 replaces them |
| Gate 30a (emoji for an icon) | A1.13 history | A1.13 removed Unicode glyphs from chips because they read as emoji; v3 marks are **drawn vector shapes inside SVG**, with the text label still the primary cue (section 3) |

### 1.4 What passes and must not churn

Tokens only (no literal colour or font outside the token block), `:focus-visible` 2 px instant, `prefers-reduced-motion`, no italics, no tracked
caps or eyebrow (gates 54, 67), tabular numerals on times and counts, contrast 124 token pairs and 26 fill pairs with 0 failures (minimum text
4.62:1, non-text 4.06:1; A1.13), the top-bar shell, the system face (allowed for app screens), every page complete without script.

## 2. Information architecture

**Nav (four destinations):** `Overview`, `Sessions`, `Audit`, `Health`. The **Executions** page becomes the "Recent executions" table of the
Overview and the **Catalog and archived** page becomes the Sessions page's grouped view with a "Show archived" toggle (`?archived=1`, unchanged).
The routes `/executions`, `/catalog` and their JSON twins **keep working** (bookmarks, the gate allowlist, ADR-023 A1.8 twins) but leave the nav.
`/overview` is a new read-only route (S4); whether `/` becomes the Overview is Q1.

**Overview (`/overview`).** Three regions, no more (data-viz "the dashboard bar": one hero figure, one supporting chart, one table):
1. **Hero:** the figure **N running** with a worded qualifier ("1 waiting for a permission, 1 stalled") and, beside it, the **stacked state bar** of
   the last 24 hours with its legend (the five counts live in the legend as text).
2. **Fleet timeline:** one swimlane row per active session, grouped by repository, last 24 hours, one bar per execution (section 3).
3. **Repositories table:** repository, its sessions as state labels, last activity, "Open in VS Code" (ADR-031 S5) for a listed session.
Every region draws its four states (loading is N/A: server-rendered), including "no executions since the Bridge started".

**Sessions.** Grouped by repository (the session's root; the ADR-033 project name when it exists). **Status first:** each row starts with its state
label, then the title, harness and last activity. A column that is empty for every row of the page (lifecycle root, guard, current execution) is not
rendered; a non-empty value moves into the row's title line as text. The filters of A1 (search, state, harness) keep working.

**Session page.** A **compact header**: title, the state label and chips for harness, model, agent, repository and last activity (model and agent from
the Bridge's `execution.Execution`, which carries both; `dashboard.Execution` does not yet, so S2 adds two read-only fields; "branch and HEAD" is Q4, it needs a native read). The identity block (ID with its copy button, path,
lifecycle root, guard, current execution) moves into a native `<details>` "Details", closed. Below: the **visual execution timeline**, and on wide
screens (at least 72 rem) **Timeline and Changes side by side**, stacked below that; turns and the diff keep their routes. No tabs (CSS-only radio
tabs are Floor gate 53's trap); a short in-page jump line on narrow screens.

**Projects (ADR-033, later):** a page in the same shell; this amendment reserves no nav slot for it (the nav has room for a fifth destination).

## 3. The visual execution timeline (the signature)

**One component, two uses:** per session (the session page) and fleet (the Overview, one lane per session).

- **Geometry.** Linear time axis; window = the earliest `Started` of the shown executions (the last 24 hours for the fleet; at most the last 7 days per
  session) to now, with 3 ticks (start, middle, now). A bar runs from `Started` to `Ended`; a terminal execution without `Ended` uses `Updated`; a
  non-terminal one runs to now. **Minimum width 6 px**, so an instant execution is visible; a bar that began before the window is clipped with a left
  notch and its text says so. Bars never exceed the axis; the scale starts at zero time, never truncated.
- **Honesty (ADR-031 section 4, S3 rule).** An execution has **no state history**: a bar is coloured by its **current** state, and a marker sits at a time
  the Bridge actually observed (a stall's `ObservedAt`, a permission wait's own time) or at the bar's end when none is held. The page says "state as
  of this page" once, in a hint. The executions list is **memory only** (ADR-010) and capped at the newest 200: the chart's caption says "since the Bridge
  started, newest 200" whenever either applies.
- **Encoding: colour is never the only signal.** Each state has (a) its **text label** in the row, (b) the fill from the existing state tone tokens
  (`info`, `warn`, `error`, `ok`, `neutral`, as the chips use them) through **CSS classes** (`.st-running { fill: var(--info) }`, never a colour literal in
  the markup: the A1.13 token rule, and the light/dark themes keep working), and (c) a **second channel**: failed is hatched with an SVG `<pattern>`,
  interrupted and unknown are outlined with a dashed stroke, waiting and stalled carry the marker shapes (a square for a permission wait, a triangle for a
  stall). The marks are drawn vector shapes, not Unicode glyphs (the A1.13 emoji finding).
- **Structure for access and for small screens.** Labels are **HTML**, not SVG text (real text, selectable, wrapping, in the page's face, never scaled
  down with a `viewBox`): each row is a grid `label | track | state word`, and the track is a small inline SVG (`viewBox="0 0 1000 20"`,
  `preserveAspectRatio="none"`) sharing one scale across the rows. The chart has `role="img"` and a summary `<desc>`; **the executions table that A1
  already renders stays directly under it as the text alternative** and each bar is an `<a href="#exec-<id>">` to its table row (S2 adds the `id` anchors to the rows; keyboard focus, the
  global focus ring, no script). Native `<title>` gives the tooltip; there is no hover-only information.
- **Bounds.** At most 50 rows per session (the existing `maxDetailRows`), at most 12 lanes and 200 bars on the fleet chart; the rest is counted in a
  line ("and 7 more sessions"). Estimated size: a bar is about 110 bytes, so the fleet chart stays under 30 KiB.
- **Motion:** none. **Contrast:** non-text 3:1 for every fill against its surface, tested with the A1.2 machinery for the new classes in both themes.

## 4. Infographics

| Figure | Form | Data (all from `Source`, read-only) | Notes |
| --- | --- | --- | --- |
| Running now, waiting, stalled | **hero figure** + worded qualifier (tabular numerals, no icon tile, no trend arrow) | executions in a non-terminal state; liveness stall reason | a figure the page cannot compute is not shown ("No executions since the Bridge started") |
| State of the last 24 h | **stacked horizontal bar**, zero-based, counts in the legend text | executions by current state with `Updated` in the window | replaces the requested donut: parts of a whole are a bar (Hallmark data-viz) |
| Activity by session | **fleet timeline** (section 3) | `Executions()` | the page's single supporting chart |
| Duration of an execution | the **bar length** of the timeline | `Started`, `Ended`, `Updated` | no separate chart |
| Executions per hour | **not drawn** by default | | a second chart competes with the timeline; revisit after use |
| Changed files | **diff stat bars** per file: additions and deletions in two segments, zero-based, the numbers beside the bar | `DiffLine` / working-tree summary (already on the page) | in the file list and the turn page |
| Tokens and cost per execution | a small figure on the session header and a bar per execution, **only if verified** | OpenCode assistant `info.cost`, `info.tokens{input, output, reasoning, cache{read, write}}` and `step-finish` parts | **UNVERIFIED against a live server**: the fields come from the hand-written fixture `messages_parts_1_19_4.json`, built from the upstream type definitions (ADR-031 section 4 step 0), not captured; Claude Code records no cost in its history store used by the dashboard |
| Sparkline | allowed **inside a table row** only (no axes, one colour) | a session's recent execution states or durations | optional, last |

**Rejected forms and why.** Donut and pie (parts of a whole: a stacked bar), gauges and a **wall of five KPI tiles** (data-viz: "the KPI wall with six
gauges is the tell"; flow.md: "not a greeting above four stat cards"), dual axes, gradients in marks, 3D, a decorative hero illustration (gate 80),
counting devices of 24 or more identical marks standing for a quantity (gate 82). **Honesty (gate 46a):** every figure is computed from the Bridge's
own records or omitted; sample data appears only in tests and in the wireframes of this record, labelled as such.

## 5. Less text

| Today | v3 |
| --- | --- |
| Two notes and a legend printed above the timeline (the chat-text note, the redaction sentence, the order note) | one line "How to read this page" `<details class="hint">` per page; the two required sentences (ADR-031 S4 tests) stay in the page, inside the hint, and in the JSON twin |
| "A convenience, not a confinement…" and "UNVERIFIED: the attach subcommand…" printed beside the buttons | inside a `?` hint control next to the button; the UNVERIFIED label stays in the text of the hint |
| Key/value stack of nine rows | header chips + a closed **Details** `<details>` |
| Sessions table: nine columns, mostly "None" | empty columns are not rendered; non-empty values join the title line |
| Long nav labels ("Catalog and archived", "About and health") | `Overview`, `Sessions`, `Audit`, `Health` |
| Message text in a full-width block | `max-width: 65ch` on prose |

The hint control is a **native `<details>`** (works without script, keyboard accessible, no popover API dependency); a `?` summary opens it inline.
**Word budget (this ADR's own rule, not Hallmark's):** at most two sentences of static text above the first data region of a page; everything else is a
hint. The goldens carry a test that counts them.

## 6. Accessibility and tokens

WCAG 2.2 AA as A1.5: contrast tests extended to the new fill classes in both themes (non-text 3:1) and to the hatch and dashed strokes; the focus ring on
bar links is the global one; **no animation** (nothing to reduce); `forced-colors` shows the bars as outlined shapes with the same labels;
colour is never the only signal (section 3); every chart has a text alternative (the table) and a summary; hints are real `<details>`; touch targets
are 44 px on coarse pointers (A1.13). **Tokens:** no new colour; the state classes map to the existing tone tokens; new spacing uses `--space-*` only
(the S1 fix of gates 24a and 24b). The first CSS lines carry the Hallmark stamp (`shape: app screen`, the critique line and the 7b waiver of A1.13,
updated by S1).

## 7. Invariants that stay

The dashboard `Source` interface stays read-only (the Overview needs no new method: `Sessions`, `Executions` and `Health` already exist; grouping by
repository uses the session's root, a repository identity from ADR-012 is Q4-adjacent and would be a read-only field); the gate stays **GET-only**
until ADR-033 lands (`/overview` is one more GET template: the gate's route table, its literal pins and its journal template change in S4, with
the same tests as ADR-031 S5's routes); redaction runs as before (a session title, an execution error or a part text reaches the SVG `<title>`, the HTML
labels and the JSON twin **only through the existing redactor and caps**, and a planted secret is tested in every new output); the A1.6 CSP is
unchanged (inline SVG with presentation attributes and class names, **no `style` attribute**); **no external URL or CDN** in any page; D34: **no new
script**, the per-script and total caps unchanged; CSS may grow to at most 24 KiB (today 13.3 KiB), pinned by a test; HTML stays under the existing 2 MiB
bound with a per-page byte budget table in the tests (Overview 64 KiB, session 96 KiB at its caps).

## 8. Slices (at most five, one PR each, golden snapshots, no network)

Each slice first writes its tests and watches them fail for the right reason, then the code. Mutants run on a sandbox copy, must compile and each must be
killed by a named test. Each slice ends with `sloplint --scope app` (static, 0 FAIL and 0 REFLEX on the CSS and the page copies, run in a scratch
directory) and, **when a headless browser exists**, `--render`; `GOOS=darwin go build ./...` and `go vet` stay green. Each PR carries **before and after
screenshots rendered from the fixtures when a browser is available**; this record carries SVG **wireframes** instead (below).

1. **S1 Foundations and the Hallmark fixes.** The S4 timeline CSS on the spacing tokens (gates 24a, 24b, 38iii, 49), the card-in-card and the middle dot
   removed, the `hint` control, conditional columns, the nav labels, the stamp and waiver update, the CSS byte cap test. Tests: sloplint-derived assertions
   on the CSS (no raw `px` gap where a token exists), a golden for every touched page, the word-budget test. Mutants: a raw `px` gap reintroduced, a middle dot
   reintroduced, an empty column rendered.
2. **S2 Session page.** Compact header with chips, the Details disclosure, the **visual timeline** (HTML labels, SVG tracks, hatch and dashed marks, markers,
   text alternative, links), Timeline and Changes side by side from 72 rem, diff stat bars. Tests: geometry (bars inside the axis, minimum width, zero-based
   scale, a bar that began before the window is notched, a non-terminal bar ends at now), fixed-clock SVG goldens, escaping (a `<script>` title in every text
   and `<title>`), a **planted secret in an execution error and a session title never reaches the SVG, the HTML or the JSON**, the table alternative present
   and linked, no `style` attribute, contrast pairs for the new classes. Mutants: a truncated (non-zero) axis, two state classes swapped, a title written
   unescaped, the table alternative removed, a bar drawn past the axis.
3. **S3 Sessions grouped.** Group by repository, status-first rows, `?archived=1` toggle replacing the Catalog destination, nav of four, the old routes kept.
   Tests: grouping and ordering, the filters, empty groups, the 200-row cap note, the gate allowlist unchanged, the old routes still answer. Mutants: a session in
   two groups, a hidden session shown, a group count that does not sum.
4. **S4 Overview.** `/overview`, the hero figure, the stacked state bar, the fleet timeline, the repository table with the four states, the route in the gate
   (templates, literal pins, journal). Tests: the five counts sum to the executions in the window, the zero-based bar, "since the Bridge started, newest 200"
   shown when the cap or a restart applies, the empty state, a gate test that `/overview` is a GET template and that no other route was added, byte budget.
   Mutants: counts that do not sum, the bar drawn as a donut path, a state missing from the legend, the cap note dropped.
5. **S5 Optional data and polish** (only after Q4): tokens and cost from the assistant messages already read for the timeline (one extra field read, no new
   native call), branch and HEAD chips if a read-only source is approved, a sparkline in a table row. Tests: absent fields are omitted, never zero-filled;
   a hostile number is clamped; redaction unchanged.

Dependencies: S2 and S3 need S1; S4 needs S2 (the timeline component) and S3 (the nav); S5 needs Q4.

## 9. Questions for the maintainer (at most five)

1. **Landing page.** Should `/` become the Overview (recommended: it is the daily window), with the session list at `/sessions`, or should the Overview live
   at `/overview` and `/` stay the sessions list? Changing `/` touches every golden and the gate's literal route pins.
2. **Chart forms.** Accept a **stacked state bar and one hero figure** instead of the requested donut and five KPI tiles (Hallmark's data-viz rule), or do you
   want the donut and the tiles anyway (then it is a documented waiver of the data-viz guidance)?
3. **Navigation.** Fold Executions and Catalog into the Overview and the grouped Sessions page (four destinations, the old routes kept for bookmarks), or keep five?
4. **Data additions.** May the dashboard show tokens and cost (OpenCode only, fields UNVERIFIED against a live server) and a branch and HEAD chip (needs a
   read-only native source that is not approved today)?
5. **Typeface.** Keep the system face (allowed for app screens, no CSP change), or allow `font-src 'self'` and one self-hosted face of at most about 60 KiB
   (an A1.6 CSP amendment) to give the console a character of its own?

## 10. Limitations and UNVERIFIED

- **No rendering was done.** The sandbox has no headless browser, so the Hallmark **render tier (`--render`) was not run**, no page was screenshotted
  and no layout, contrast or overlap was checked visually. The three SVGs under `docs/design/console-v3/` (`overview.svg`, `sessions.svg`,
  `session.svg`) are **hand-generated wireframes with sample data**, valid XML, **not screenshots and not a rendered mockup of the real pages**; whether their
  text fits is UNVERIFIED. Real before and after screenshots belong to each slice's PR, taken where a browser exists.
- The static lint covered copies of the **golden pages**, not the live console; the desk's screenshots of 2026-12-03 are the source of the "None columns"
  observation. The word counts are from the goldens (visible text, script and style removed), a proxy for what a person reads.
- **UNVERIFIED:** the OpenCode `cost` and `tokens` field names against a live server; that the executions list (200 newest, memory only) is enough for a 24 hour
  fleet chart on a busy Bridge; a repository identity on `Session` (ADR-012) versus the root path as the grouping key; branch and HEAD sources; the contrast of
  the hatch and dashed marks (to be measured in S2 with the A1.2 machinery); browser support of the `<details>` hint with a `?` summary on every target.
- **Not designed here:** a write surface (ADR-033), Projects page content, dark/light theme changes beyond the new classes, a sidebar (the nav has four
  destinations), printing.
