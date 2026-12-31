# LANG-1: the console's texts in one catalogue (D205, D206)

The way in, in ten lines (proposed first, built as written):

1. **Package `internal/i18n`** (name proposed): `Lang` is a closed list (`en`, `tr`); `Parse` and `Known` turn anything else into English; `Choose(setting, cookie, acceptLanguage)` is the order person's setting, cookie, `Accept-Language` (by `q`, `q=0` is "no", an oversize header is none), English.
2. **Texts are embedded files** `internal/i18n/locales/en.json` and `tr.json`: a flat map `key -> "text"` or `key -> {"one": "...", "other": "..."}`; `{0}`, `{1}` are the arguments and `{n}` the count. `Lang.T(key, args...)` and `Lang.N(key, n, args...)`; a key missing in a language reads English, a key missing everywhere reads as itself (a visible fault, never a blank).
3. **Plain text only.** A text never holds HTML (a test refuses `<`, `>` and entities); escaping stays `html/template`'s. No value of the package is `template.HTML`. The templates call `{{t .Lang "key" args}}`.
4. **The gate chooses.** The dashboard sees only `Accept` and `If-None-Match` (ADR-031 section 2), so the gate, the one hop that sees `Cookie` and `Accept-Language`, reads the cookie `cirak_lang` (exactly one, exactly `en` or `tr`) and `Accept-Language` (exactly one header), and sends **one** closed word, `X-Cirak-Lang: en|tr`. A client's own header of that name is dropped with every other. The dashboard reads it once into the request context (a value not exactly on the list is English).
5. **Every page**: `<html lang="{{.Lang}}">` from that value (a test refuses a fixed `lang` in any page template and counts the pages); every response carries `Vary: Accept-Language, Cookie`; `Cache-Control: no-store` stays.
6. **Converted now:** the menu (the four places), the frame (skip link, menu label, "All projects", the account's label), Home (heading, what waits, working now, finished today and last, ready, the sentence for Chat, the server line, the states of an idle agent, durations), the title of Home, and the script's words ("today", "yesterday", "from .. to .. your time") with the dates written in the page's locale.
7. **Not converted yet, and said so:** a page whose own words are still English puts `lang="en"` on its `<main>` (eleven templates, the Machines page of #2659 among them), so a Turkish frame never claims English words are Turkish. A test counts them (`fixedEnglishPages`): it may only fall, a new page without the catalogue fails it.
8. **English stays byte for byte**: no golden file changed; the Turkish page is the same template with other words. The scripts keep their English defaults; a test holds them equal to the catalogue's English.
9. **Tests:** every key has every language with the same forms and placeholders; no text holds HTML; no key without a use; the choice (order, `q`, hostile values); the gate's one word (client header dropped, two cookies are none); Home, frame, needs, headings and durations in Turkish; the time script with Turkish words and locale; the menu words stay 10 letters or fewer (the phone's menu is four equal places).
10. **Words that stay English:** logs, the audit trail, MCP answers, the session titles and the words of agents; the dates' machine forms (`datetime`, ISO) too.

## Add a language or a key

A language: add its tag to `i18n.Languages` and a `locales/<tag>.json` with every key (the parity test names what is missing). A key: add it to both files, use it with `T`/`N`/`{{t}}` with the key as a string literal (a family built from a quoted prefix such as `home.heading.` also counts as a use).

## LANG-1b (task #2703, D209)

- **The choice.** The account page has "Language and time": a plain form (no script) of three buttons, English, Türkçe and "Use my browser's language", that POST `lang=en|tr|auto` to the gate's own route `POST /account/language`. The gate sets the cookie `cirak_lang` (a year, `Path=/`, `Secure`, `HttpOnly`, `SameSite=Lax`; `auto` removes it so `Accept-Language` chooses again) and answers `303` to `/account`. It stores nothing and calls no upstream, and it works with or without the write surface. Its checks are the write path's, minus the custom header a plain form cannot send: exact Host and Origin (required), `Sec-Fetch-Site` when the browser sends it, the proxy secret and identity (or a session of the gate's own login), no query, one form content type, a body of 128 bytes at most, exactly one field of a closed list. A refusal sets no cookie. It is in `access.OpenRoutes` (it holds nothing of a person's).
- **The ADR sentence.** ADR-031 section 2 now says the gate sends two headers of its own, `X-Cirak-Operator` and `X-Cirak-Lang`.
- **The relative times** of the polling lists ("5 min ago") are written by `dashboard.js` from the page's JSON block (`ago.s`, `ago.min`, `ago.h`, `ago.d`), English by default; the D94 sum of the scripts is 40 956 of 40 960 bytes (it was 40 949), so the next word in any of those scripts needs a cap decision of the desk.
- **The texts** of D209 are in `tr.json` as given (`home.heading.*`, `home.needs.aria`, `home.say.h`, `home.say`, `home.noagents`, `home.status.look`, "Uyuyor"); the day words and months of the quiet Home (`day.*`, `month.*`) are in the catalogue; the yellow square of the server line no longer reads English words (`homeView.StatusFine`).
- **Turkish in a browser.** The Turkish page is the same template: send `Accept-Language: tr` (or the cookie `cirak_lang=tr`) to whatever serves the fixture. In the tests `langGet(t, "/", "tr", operatorHeader, "ada")` renders it. I started no browser and made no pictures.

## LANG-2b (task #2711, D206, D209)

- **Converted:** History (the day's name, the day line, the picker, the lanes' and the list's sentences, the notes of what the History does not know), Projects (the list, the empty list, "Not in a project"), a project (the counts, the agents' rows, the stopped workspace's note, archiving, the limits and their form, the Publishing row's word), an agent (What it did, its steps and state, the Changes tab, the open file's lines and notes) and the merge rows that Home and the Changes tab share ("What Cirak checks", Decline, the card's sentences, the count of files and the title of a request without one). `fixedEnglishPages` 11 → 10.
- **Whole sentences.** A sentence with a name or a count in it is one key with placeholders (`history.ev.started` "{0} başladı"), never English pieces glued together: Turkish puts the verb last. Counts are plural keys (`count.file`, `count.workspace` ...).
- **Still English, and said so:** the Publishing page (E's LANG-2a) shares the projects template, so its `<main>` keeps its `lang="en"` (the template's one `ContentEN`); the Publishing card inside a project's page and the closed foot "Everything since the Bridge started" of History (the old overview) carry their own `lang="en"`. The page scripts' status words (Stop, Merge, Archive answers) are not converted yet.
- **English output** is the same text; html/template now writes an apostrophe of a catalogue text as `&#39;`.

## FIX-2731 (task #2788, E's P2-1, P3-1, P3-3 of #2736)

- **The day words on every page with a local time.** `dashboard-time.js` reads "today", "yesterday" and "your time" from the page's `#i18n-words`, which only the shell wrote; the agent page
  and History have templates of their own and wrote "Son çalışma today, 14:33". Both now write the same block (the template function `words`, one source with the shell's `page.Words`),
  and a test holds that every Turkish page with a `<time data-loc>` or a `[data-utc-day]` has it, and an English one has none.
- **History's foot stays English, and says so.** "Everything since the Bridge started" is the old overview: its hero, state bar, fleet, agents and repositories, with captions and
  summaries built in Go. Converting the heading alone would put a Turkish title over an English body, so the fold keeps its own `lang="en"`. **No task takes it yet**: it is a task of
  its own (the old overview in both languages), asked of the desk in the report of #2788.
- **A sentence carries its own capital.** `proj.idle.hour` is "bir saat", lower-case like every word that can stand inside a sentence; `Lang.Sentence` writes the first letter of a
  sentence in the language's own case (Turkish `i` is `İ`), and the stop note ("Bir saat iş olmadığı için durduruldu.") uses it.
