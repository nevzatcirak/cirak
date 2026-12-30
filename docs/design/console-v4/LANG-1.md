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

## Questions for the desk

- **DQ-LANG-1 (the person's setting and the switch).** There is no store of a person's settings, so the first place of the order (`setting`) is a seam that nothing fills, and nothing sets the cookie `cirak_lang`; today Turkish is reached by the browser's `Accept-Language` (or a cookie set by hand). Where is the setting kept (the people store of ADR-044 P2?) and where is it switched (a row on the account page, a POST through the gate's write path with its audit)?
- **DQ-LANG-2 (ADR-031 section 2).** `X-Cirak-Operator` was "the one header the gate sends upstream"; `X-Cirak-Lang` is a second one (a closed word, never a client's). It needs one sentence in ADR-031 section 2 and A1; I did not edit the ADR.
- **DQ-LANG-3 (the scripts' caps, D94).** `dashboard-time.js` is at 1 529 of its 1 536 bytes. The relative "5 min ago" of the polling lists (`dashboard.js`, inside the 40 KiB sum) stays English: its words need a few hundred bytes the cap does not have. A cap raise is the desk's.
