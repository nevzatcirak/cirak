# ADR-023 Amendment A2: console v3 (visual hierarchy, a visual timeline, infographics, less text)

Date: 2026-12-03. Status: **ACCEPTED (D50, 2026-12-03)** (maintainer direction of 2026-12-03, task #842; reviews #861 and #862, both
PASS-WITH-NITS, folded by task #877: section 11; the maintainer's answers are section 9). This document changes no code, no
deployment and no other ADR. Every change it asks for takes effect only when a slice of section 8 is merged. It amends
ADR-023 Amendment A1 (the v2 visual system, sections A1.1 to A1.18) and keeps A1.0 (the invariants) unchanged.

**Maintainer direction (2026-12-03), quoted:** "Dashboard tasarımımızı Hallmark skill kullanarak gözden geçir; Cirak dashboard
çok basic görünüyor. Her yer yazı, çok karışık; infogram vs. kullanabileceğin yerlerde kullan." The console
(`console.nevzatcirak.com`, ADR-031) is now the maintainer's daily window.

## 0. Summary of the recommendations

1. **Audit result (section 1).** Hallmark's static gates (`sloplint --scope app`) find, per page copy, **one Floor (24a) and five Reflex (24b)
   findings, all in the CSS of ADR-031 S4's timeline page**, plus one Reflex (38iii) on the catalog page and one warning (49) on the timeline page;
   everything A1.13 fixed still holds. The weakness the maintainer sees is
   **composition**, which the mechanical gates do not measure: the page's signature (the execution timeline) is a table, every
   element has the same weight, the session page opens with a nine-row key/value stack (the sessions list has eight columns), and explanation is printed inline.
2. **Information architecture (section 2).** An **Overview** page (one hero figure with its state bar, one fleet timeline of the
   last 24 hours, one repository table), **Sessions grouped by repository** with status-first rows and no empty columns, and a
   **session page with a compact header, a visual execution timeline and the changes beside it**. Four nav destinations instead of
   five (Overview at `/`, Sessions at `/sessions`, Audit, Health); the Executions and Catalog routes stay but leave the nav (D50).
3. **The visual timeline (section 3)** is the signature: one bar per execution on a time axis, server-rendered inline SVG, labels
   in HTML, a table as the text alternative, state shown by **label and mark, never colour alone**, markers for a pending
   permission and a stall.
4. **Infographics (section 4)** that Hallmark's data-viz rules allow: a hero figure, a **stacked state bar** (not a donut), the fleet
   timeline, diff stat bars, and (only if the fields are verified) tokens and cost. **Rejected:** donut, gauges and a wall of five
   KPI tiles (Hallmark: "no donut walls, gauge rows or confetti of KPIs").
5. **Less text (section 5):** explanation moves behind a native `<details>` hint control (no script), empty columns disappear,
   the identity block collapses.
6. **No new script** for charts (server-rendered SVG); the D34 caps stay; the gate stays GET-only; redaction and the CSP are
   unchanged. **Four slices S1 to S4** (section 8; S5 is deferred by D50) with golden, geometry and redaction tests and mutants. The maintainer's
   answers D50 are section 9.

## 1. Hallmark audit of the current pages

### 1.1 Method and sources

- **Reference:** `nutlope/hallmark` (MIT), a **read-only clone at commit `04977e15f3dfd6ee4b74c887dac3eb52665d6c92`**, the commit A1.13
  used (the commit is dated 2026-11-11; A1.13 is task #469, 2026-11-21), cloned again on 2026-12-03 and **not installed**: none of `install.mjs`, `install-hook.mjs` or `lint-hook.mjs` was run. Its
  rules are data applied here; this repository's rules and ADR-023 A1.0 win on any conflict (there was none). Rules are cited by gate number
  from `skills/hallmark/references/gates.md`, `flow.md` ("App screens") and `data-viz.md`; nothing is quoted at length.
- **Scope:** the dashboard is an **app screen** (A1.13): the hero, section-gap and word-budget gates do not apply, and a system face is allowed.
- **Linter:** `node sloplint.mjs --scope app <dir>` (Node v24.22.1; the script was read first: static tier only, zero dependencies; it writes a
  `.hallmark/` snapshot only with `--before` (or `--kept --render`), and it was run in a scratch directory outside the repository anyway). Input: copies of ten
  golden pages (`list`, `detail`, `detail-live-noprogress`, `executions`, `catalog`, `audit`, `health-local`, `turn`, and the S4 `timeline` and
  `expand`) and `dashboard.css`. **`--render` was not run: no headless browser exists in the sandbox** (UNVERIFIED, as in A1.11 and A1.13).
- **Artifact to know about:** the pages link `/dashboard.css` instead of inlining it, so a lint of the HTML files alone reports `26a`
  (no `:focus-visible`), `34` (no `overflow-x: clip`) and `26b` (no `:active` or `:disabled`) **falsely** on every page (21 FAIL across the ten
  files). With the stylesheet inlined into copies of the pages the same lint reports **10 FAIL, 51 REFLEX, 1 WARN, 70 WAIVED** counted over the ten page
  copies, which is, per page copy, one 24a (Floor), five 24b (Reflex) and seven 7b (waived), plus one 38iii (Reflex, `catalog.html` only) and one 49 (warning,
  `timeline.html` only): **four gates that count (24a, 24b, 38iii, 49)** and the A1.13 waiver (7b). The totals were **not re-run** for this revision (UNVERIFIED by a
  second run; they follow from the per-page counts). The CSS does
  carry `:focus-visible` (one global rule), `overflow-x: clip` on `html` and `body`, and `:active` and `:disabled` states.

### 1.2 Mechanical findings (sloplint, static tier)

| Gate | Tier | Where | Finding |
| --- | --- | --- | --- |
| 24a | Floor | `dashboard.css` `.tl-items` | `gap: 12px` where `--space-3` exists |
| 24b | Reflex | `.tl-head` (twice), `.tl-part`, `.legend` (twice): five per page copy | `6px` and `18px` off the 4 px scale |
| 38iii | Reflex | the `.label` span in an `h2` of `catalog.html` | "accented word inside a heading" (one page) |
| 49 | Warn | `timeline.html` | long clickable label "Show the collapsed output" without `nowrap` |
| 7b | Waived | `.skip`, `.topbar`, `.menu a`, `.card`, `.input`, `.btn--primary`, `thead th` | pure white, waived on the record in A1.13 (`genre: modern-minimal`) |

**The 24a and 24b findings and the 49 warning are in the CSS and markup that ADR-031 S4 added after the A1.13 sweep** (`.tl-*`, `.legend`, `.msg-text`);
**the 38iii finding is the `<span class="label">` inside an `h2` of `catalog.html`** (an A1/S3 page, not S4). The other A1.13 pages are mechanically
clean; a v3 slice fixes these (section 8, S1).

### 1.3 Judged findings (not measured by sloplint; found by reading the pages and the goldens)

| Hallmark rule | Page and element | Finding |
| --- | --- | --- |
| App screens: "the signature is still owed: the one object this tool is known by (the ledger, the timeline, the queue)" | session page, "Execution timeline" | A1.13 named the **per-session execution timeline** as the signature, and it is a five-column table with no time axis: duration is a string, not a length; a stalled run and a completed one look alike except for a chip |
| Pre-emit axis **H** (hierarchy survives the squint test) | all pages | `h1` is 19.2 px against 14 px body (ratio 1.37) and weights are flat; the squint test finds no focal element. The session page opens with a **nine-row key/value block** (harness, ID, title, path, lifecycle root, state, guard, current execution, last activity) before any content |
| App screens: "density is the design" and **tables before cards**, with "figures are the product's own" | sessions list | an **8-column table** (Harness, Session, Repository and path, Lifecycle root, State, Guard, Current execution, Last activity) where "Lifecycle root", "Guard" and "Current execution" read "None" for nearly every row (desk observation, screenshots of 2026-12-03) and carry the same weight as the state; no grouping; no summary figure anywhere on any page |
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
**Decided (D50):** `/` is the **Overview**; the session list moves to **`/sessions`**, and `/` keeps answering (an old `/` bookmark lands on the Overview,
which links to Sessions). **Routes (S3 and S4):** `/sessions` (the list, GET, new) and `/api/state/overview` (the Overview's JSON twin, GET, new, same
redaction and caps) are added; `/api/state` keeps serving the sessions list unchanged (a rename would break the page script and gains nothing);
`/catalog` and `/api/state/catalog` keep rendering **the existing catalog page unchanged** (the grouped Sessions view with `?archived=1` is the new,
nav-visible way, `/catalog` is bookmark-safe and leaves the nav); no other route is added.

**Overview (`/`).** Three regions, no more (data-viz "the dashboard bar": one hero figure, one supporting chart, one table):
1. **Hero:** the figure **N running** with a worded qualifier ("1 waiting for a permission, 1 stalled") and, beside it, the **stacked state bar** of
   the last 24 hours with its legend (the five counts live in the legend as text).
2. **Fleet timeline:** one swimlane row per active session, grouped by repository, last 24 hours, one bar per execution (section 3).
3. **Repositories table:** repository, its sessions as state labels, last activity, "Open in VS Code" (ADR-031 S5) for a listed session.
Every region draws its four states (loading is N/A: server-rendered), including "no executions since the Bridge started".

**Sessions (`/sessions`).** Grouped by repository (the session's root; the ADR-033 project name when it exists). **Status first:** each row starts with its state
label, then the title, harness and last activity. A column that is empty for every row of the page (lifecycle root, guard, current execution) is not
rendered; a non-empty value moves into the row's title line as text. The filters of A1 (search, state, harness) keep working.

**Session page.** A **compact header**: title, the state label and chips for harness, model, agent, repository and last activity (model and agent from
the Bridge's `execution.Execution`, which carries both; `dashboard.Execution` does not yet, so S2 adds two read-only fields; "branch and HEAD" is deferred by D50 (Q4): it needs a native read). The identity block (ID with its copy button, path,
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
- **Bounds.** At most 100 bars per session (the existing `maxDetailRows`, 100, `internal/dashboard/views.go:21`; ADR-031's 50 is the parts-per-message cap, not
  executions), at most 12 lanes and 200 bars on the fleet chart; the rest is counted in a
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
| Two notes and a legend printed above the timeline (the chat-text note, the redaction sentence, the order note) | one line "How to read this page" `<details class="hint">` per page; the chat-text note and the legend fold into it. **The redaction caveat stays visible as one line** ("Redaction is a convenience: a secret that matches no pattern is still shown.") on every page that shows harness text (session, turns, timeline), because on a remote surface it is safety-relevant; both ADR-031 S4 sentences stay in the page and in the JSON twin |
| "A convenience, not a confinement…" and "UNVERIFIED: the attach subcommand…" printed beside the buttons | inside a `?` hint control next to the button; the UNVERIFIED label stays in the text of the hint |
| Key/value stack of nine rows | header chips + a closed **Details** `<details>` |
| Sessions table: eight columns, mostly "None" | empty columns are not rendered; non-empty values join the title line |
| Long nav labels ("Catalog and archived", "About and health") | `Overview`, `Sessions`, `Audit`, `Health` |
| Message text in a full-width block | `max-width: 65ch` on prose |

The hint control is a **native `<details>`** (works without script, keyboard accessible, no popover API dependency); a `?` summary opens it inline.
**Word budget (this ADR's own rule, not Hallmark's):** at most two sentences of static text above the first data region of a page (the visible redaction line
is one of them); everything else is a hint. The goldens carry a test that counts them.

## 6. Accessibility and tokens

WCAG 2.2 AA as A1.5: contrast tests extended to the new fill classes in both themes (non-text 3:1) and to the hatch and dashed strokes; the focus ring on
bar links is the global one; **no animation** (nothing to reduce); `forced-colors` shows the bars as outlined shapes with the same labels;
colour is never the only signal (section 3); every chart has a text alternative (the table) and a summary; hints are real `<details>`; touch targets
are 44 px on coarse pointers (A1.13). **Tokens:** no new colour; the state classes map to the existing tone tokens; new spacing uses `--space-*` only
(the S1 fix of gates 24a and 24b). The first CSS lines carry the Hallmark stamp (`shape: app screen`, the critique line and the 7b waiver of A1.13,
updated by S1).

## 7. Invariants that stay

The dashboard `Source` interface stays read-only (the Overview needs no new method: `Sessions`, `Executions` and `Health` already exist; grouping by
repository uses the session's root, a repository identity from ADR-012 belongs to the data decision D50 deferred (Q4) and would be a read-only field); the gate stays **GET-only**
until ADR-033 lands (`/sessions` and `/api/state/overview` are the two new GET templates of D50, and `/` changes handler: the gate's route table, its literal pins
(`TestGateExactRoutesArePinned`, `internal/console/routes_test.go`) and its journal templates change in S3 and S4, with the same tests as ADR-031 S5's routes); redaction runs as before (a session title, an execution error or a part text reaches the SVG `<title>`, the HTML
labels and the JSON twin **only through the existing redactor and caps**, and a planted secret is tested in every new output, including the new `model`, `agent` and repository-name
fields); **the SVG is never assembled as a string and never converted to `template.HTML`**: the builder fills typed numeric and enum fields of an
`html/template` (the template converts nothing), so an escaped value cannot become markup; the A1.6 CSP is
unchanged (inline SVG with presentation attributes and class names, **no `style` attribute**); **no external URL or CDN** in any page; D34: **no new
script**, the per-script and total caps unchanged; CSS may grow to at most 24 KiB (today 13,284 bytes, 12.97 KiB; raised to 40 KiB by task #1616, see ADR-041), pinned by a test; HTML stays under the existing 2 MiB
bound with a per-page byte budget table in the tests (Overview 64 KiB, session 96 KiB at its caps).

## 8. Slices (at most five, one PR each, golden snapshots, no network)

Each slice first writes its tests and watches them fail for the right reason, then the code. Mutants run on a sandbox copy, must compile and each must be
killed by a named test. Each slice ends with `sloplint --scope app` (static, 0 FAIL and 0 REFLEX on the CSS and the page copies, run in a scratch
directory) and, **when a headless browser exists**, `--render`; `GOOS=darwin go build ./...` and `go vet` stay green. Each PR carries **before and after
screenshots rendered from the fixtures when a browser is available**; this record carries SVG **wireframes** instead (below).

1. **S1 Foundations and the Hallmark fixes.** The S4 timeline CSS on the spacing tokens (gates 24a, 24b, 38iii, 49), the card-in-card and the middle dot
   removed, the `hint` control, conditional columns, the nav labels, the stamp and waiver update, the CSS byte cap test, and the visible one-line redaction
   caveat. Tests: sloplint-derived assertions
   on the CSS (no raw `px` gap where a token exists), a golden for every touched page, the word-budget test. Mutants: a raw `px` gap reintroduced, a middle dot
   reintroduced, an empty column rendered.
2. **S2 Session page.** Compact header with chips, the Details disclosure, the **visual timeline** (HTML labels, SVG tracks, hatch and dashed marks, markers,
   text alternative, links), Timeline and Changes side by side from 72 rem, diff stat bars. Tests: geometry (bars inside the axis, minimum width, zero-based
   scale, a bar that began before the window is notched, a non-terminal bar ends at now), fixed-clock SVG goldens, escaping (a `<script>` title in every text
   and `<title>`), a **planted secret in an execution error, a session title, the `model`, the `agent` and the repository name never reaches the SVG, the HTML or the JSON**
   (each field with its cap), the table alternative present and linked, no `style` attribute, at most 100 bars, contrast pairs for the new classes. Mutants: a
   truncated (non-zero) axis, two state classes swapped, a title written unescaped, **the SVG assembled as `template.HTML` or by string concatenation**, the table
   alternative removed, a bar drawn past the axis, a model or agent field written without its redactor.
3. **S3 Sessions grouped.** The session list at **`/sessions`** (D50), group by repository, status-first rows, `?archived=1` toggle replacing the Catalog destination,
   nav of four (Overview, Sessions, Audit, Health), `/api/state` unchanged, the old routes kept (`/catalog` unchanged). Tests: grouping and ordering, the filters, empty
   groups, the 200-row cap note, the gate's literal pins updated for `/sessions` (`TestGateExactRoutesArePinned`), the old routes still answer. Mutants: a session in
   two groups, a hidden session shown, a group count that does not sum.
4. **S4 Overview.** `/` becomes the Overview (D50) and `/api/state/overview` is its JSON twin; the hero figure, the stacked state bar, the fleet timeline, the repository
   table with the four states; the gate's literal pins updated for `/api/state/overview` and every golden whose `/` link or nav changes. Tests: the five counts sum to the
   executions in the window, the zero-based bar, "since the Bridge started, newest 200" shown when the cap or a restart applies, the empty state, a gate test that the
   exact set of added routes is `/sessions` and `/api/state/overview` and that both are GET templates, an old `/` bookmark still answers, byte budget.
   Mutants: counts that do not sum, the bar drawn as a donut path, a state missing from the legend, the cap note dropped.
5. **S5 Optional data: BUILT (D75 item 3, task #1223; D50 Q4 reversed).** Tokens and cost per session and per execution **where the harness declares them**, and the branch and HEAD
   chip, in the session list, the session header and the JSON twins (`tokens_text`, `cost_text`, `branch_text`; per execution `tokens_text` and `cost_text`, omitted when undeclared).
   **What is read, and from where (no new native call):**
   - OpenCode: the assistant message's `info.cost` and `info.tokens{input, output, reasoning, cache{read, write}}`, decoded leniently from the same bytes as the message
     (`opencode.Message.Usage`, unexported, so no tool schema or output changes), summed over the newest window the timeline already read. A session whose timeline has not been read
     shows the dash; a sum over a window that has an older page is marked "(newest messages)". The cost unit is not stated by the server, so no currency sign is shown.
   - Claude Code: the `cost_usd` of each turn's end record, already in the history store the row reads (cached); **zero means not reported**, because the record stores a plain
     number. Claude's history has no token counts: tokens show the dash. The sum is over every turn, shown with `$` (the unit is stated: `total_cost_usd`).
   - Branch and HEAD: OpenCode, the workspace the discovery already inspected; Claude, the same bounded, policy-checked `repository.Inspect` (HEAD, the ref and `packed-refs` under the
     admitted root, 2 s budget), a failure is the dash. Branch and HEAD pass the page's redactor and caps (80 and 64 runes) like every other free-text field.
   **Rules kept:** a value that is not declared shows the dash (never zero, never a guess); a declared 0 shows 0; a negative, non-finite or absurd number (over 10^12 tokens or 10^6 cost) is
   read as not declared; the chips carry `chip--wrap` so a long branch wraps inside the 390 px row. **Limits:** the OpenCode figure is per last timeline read (not live); no sparkline
   (optional, not built); the header chips are rendered with the page and are not updated by the 5 s poll; no screenshots (no headless browser in the sandbox; goldens
   `detail-usage-declared.html` and `list-usage-declared.html` carry the declared form). Mutants killed: sum not summed, zero-filled dash, clamp removed (counts and cost),
   Partial dropped, branch not redacted, currency sign without a stated unit, zero cost read as reported, the wrap rule removed, an empty branch chip without the dash, a user
   message read as usage.

Dependencies: S2 and S3 need S1; S4 needs S2 (the timeline component) and S3 (the nav and `/sessions`); S5 is built (D75).

## 9. Maintainer decisions (D50, 2026-12-03, PR #850 comment 7377731826)

The five questions of the proposal were answered; each answer and where it lands:

1. **Landing page: `/` becomes the Overview; the session list moves to `/sessions`.** The goldens and the gate's literal route pins are updated in the slices (S3
   adds `/sessions`, S4 changes `/` and adds `/api/state/overview`; section 2). An old `/` bookmark keeps answering (it lands on the Overview).
2. **Chart forms: a hero figure and a stacked state bar.** No donut, no five KPI tiles (sections 0, 4).
3. **Navigation: four destinations (Overview, Sessions, Audit, Health).** `/executions` and `/catalog` stay as routes for bookmarks (section 2).
4. **Data additions: deferred.** Tokens and cost and the branch and HEAD chip are not in S1 to S4; S5 needs a separate decision after the fields are verified
   (sections 4, 8, 10).
5. **Typeface: keep the system face, no CSP change** (a desk default the maintainer may override; none was recorded). A1.6 stays byte-identical.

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

## 11. Review dispositions (task #877; reviews #861 by B and #862 by A, both PASS-WITH-NITS)

Every P3 is folded or declined here in one line.

| Review item | Disposition |
| --- | --- |
| B P3-1 audit prose counts and attribution (one Floor and five Reflex; "six"; "eleven pages"; 38iii not an S4 page; `.hallmark/` wording) | **Folded**: sections 0 and 1.1 and 1.2 now state per-gate counts over **ten** page copies, attribute 38iii to `catalog.html`, and say `.hallmark/` is written only with `--before` or `--kept --render`; the totals are marked not re-run |
| B P3-2 and A (list columns) eight, not nine | **Folded**: the sessions list is eight columns; the nine rows belong to the detail identity block (sections 0, 1.3, 5) |
| B P3-3 and A P3-1 the bound is `maxDetailRows` = 100, not 50 | **Folded**: at most 100 bars per session (section 3); ADR-031's 50 is parts per message |
| B P3-4 S4's "no other route" versus the landing | **Folded**: with D50 the exact set of added routes is `/sessions` and `/api/state/overview`, `/` changes handler, the literal pin test `TestGateExactRoutesArePinned` is named in S3 and S4 |
| B P3-5 `/catalog` content and the Overview JSON twin unspecified | **Folded**: `/catalog` and its twin keep the existing page unchanged; the Overview has the twin `/api/state/overview` (section 2) |
| B P3-6 and A P3-1 CSS unit | **Folded**: 13,284 bytes (12.97 KiB); the 24 KiB cap is unchanged (section 7) |
| A P3-2 SVG builder and `template.HTML` | **Folded**: section 7 forbids string assembly and `template.HTML` for the SVG; S2 adds the mutant |
| A P3-3 planted-secret list | **Folded**: the new `model`, `agent` and repository-name fields (each with its cap) join the S2 planted-secret tests and the section 7 sentence |
| A P3-4 the wireframes name a real private repository | **Folded**: the three SVGs were regenerated with the placeholder names `example-org/app`, `example-org/docs`, `example-org/sdk` and `example-org/infra`; layout unchanged |
| A P3-5 the redaction caveat inside a closed `<details>` | **Folded**: one visible line stays on every page that shows harness text; both ADR-031 S4 sentences stay in the page and in the JSON twin (section 5) |
| A P3-6 the Hallmark commit date; the Overview twin | **Folded**: the commit is dated 2026-11-11 and A1.13 is task #469 of 2026-11-21 (section 1.1); the twin is stated (above) |
| A note: 426 versus 422 visible words | **Declined as a finding**: a counting difference; B recomputed exactly 422 and 212 from the same golden, so the figures stay |

## As built: agent workspaces (D78, task #1236)

- **Key.** `console.agent_workspaces` (`CIRAK_CONSOLE_AGENT_WORKSPACES`), a JSON array of `{path,label,project,harness}` kept as one string like `console.allowed_identities`. `config.ParseAgentWorkspaces` is strict (unknown field, trailing data, more than 16 entries, relative or unclean path, `/`, duplicate path, label outside 1 to 40 printable characters, harness other than `opencode`/`claudecode`); `ValidateAgentWorkspacesUnder` requires every path under a configured lifecycle root. The start and `cirak config check` call the same function.
- **Match.** A session is an agent row when its raw root equals a configured path exactly (not a prefix, not a parent). Label and project pass `displayText` (redactor and 40-rune cap).
- **Where it shows.** Overview: an "Agents" card before Repositories (agent, project, harness, state chips, last activity, editor link); Sessions: an agents table before the repository groups. Agent sessions are not in Repositories or in the groups. `/api/state/overview` gains `agents`; `/api/state` rows gain `agent_label`, `agent_project`, `agent_harness`, `agent_code_href`. The list script draws the same two tables.
- **Unchanged.** `Source` stays read-only; with the key unset or no session in a workspace, output is byte-identical.
- **Delta (R1238-FIX-1, review #1242).** (1) The strict parser also refuses a key that differs only by case, a repeated key, `null` (the list, an entry or a field) and a non-string value, like `checkStrictKeys` in `internal/lifecycle/config.go`. (2) An archived agent session carries the `Archived` chip in the Agents table, server and script. (3) `cirak config check` **warns** (never refuses; the start accepts it) for a listed path that does not exist here or is not its own `EvalSymlinks` result, because sessions are matched by the exact root string the harness reports. (4) The `harness` hint no longer replaces what the sessions really are: the Overview badge lists the real harness names, and a hint naming a harness none of the sessions uses is added as `<name> (configured)`; a session's own badge was never touched. (5) With both tables on the Sessions page, the regions are named by their captions (`h-agents-cap`, `h-groups-cap`); without an agent workspace the one table keeps `h-main`, byte-identical. (6) The merge with `main` (#1228 tokens, cost and branch; #1250 Claude `active`) kept both sides of `poll.go` and `views.go`; no golden changed.
