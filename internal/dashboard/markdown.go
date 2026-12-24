package dashboard

import (
	"html"
	"html/template"
	"strings"
)

// rendered is the one type of already-escaped markup the transcript pages hold (an alias, so views.go and the other pinned files never name template.HTML): only renderMarkdown makes one.
type rendered = template.HTML

// renderMarkdown is the closed Markdown subset of the transcript page (task #1617, ADR-041, D86): paragraphs, ordered and unordered lists, fenced code, inline code and bold. It runs
// in the Bridge, on text that is ALREADY cleaned, redacted and capped (transcriptText), so redaction and the caps come first. Every piece of text is escaped with html.EscapeString
// before it is placed between the tags this file writes; the only tags that can appear are p, strong, code, pre, ul, ol and li, none of them with an attribute. A link, an image and
// an HTML tag stay text: "[x](http://y)" and "<b>" are shown as typed, and no URL becomes active. The renderer reads no input but its argument and has no dependency.
func renderMarkdown(s string) rendered {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(s, "\n")
	var b strings.Builder
	var para []string
	list := "" // "ul", "ol" or "" for none open
	flushPara := func() {
		if len(para) > 0 {
			b.WriteString("<p>" + mdInline(strings.Join(para, "\n")) + "</p>")
			para = para[:0]
		}
	}
	closeList := func() {
		if list != "" {
			b.WriteString("</" + list + ">")
			list = ""
		}
	}
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if mdFence(line) {
			flushPara()
			closeList()
			var code []string
			i++
			for ; i < len(lines) && !mdFence(lines[i]); i++ {
				code = append(code, lines[i])
			}
			b.WriteString("<pre><code>" + html.EscapeString(strings.Join(code, "\n")) + "</code></pre>")
			continue // the closing fence (or the end of the text) ends the block
		}
		if kind, rest, ok := mdItem(line); ok {
			flushPara()
			if list != kind {
				closeList()
				b.WriteString("<" + kind + ">")
				list = kind
			}
			b.WriteString("<li>" + mdInline(rest) + "</li>")
			continue
		}
		if strings.TrimSpace(line) == "" {
			flushPara()
			closeList()
			continue
		}
		closeList()
		para = append(para, line)
	}
	flushPara()
	closeList()
	return template.HTML(b.String()) // #nosec G203 -- every byte of text went through html.EscapeString; the tags are the fixed set above
}

// mdFence reports a fence line: up to three spaces, then three or more back-ticks (a language word after them is ignored and never shown).
func mdFence(line string) bool {
	t := strings.TrimLeft(line, " ")
	return len(line)-len(t) <= 3 && strings.HasPrefix(t, "```")
}

// mdItem reports a list item line: "- ", "* " or "+ " (unordered) or "1. " / "1) " with at most nine digits (ordered). Nesting is not supported: the indent is ignored.
func mdItem(line string) (kind, rest string, ok bool) {
	t := strings.TrimLeft(line, " \t")
	if len(t) >= 2 && (t[0] == '-' || t[0] == '*' || t[0] == '+') && t[1] == ' ' {
		if r := strings.TrimSpace(t[2:]); r != "" {
			return "ul", r, true
		}
		return "", "", false
	}
	n := 0
	for n < len(t) && n < 9 && t[n] >= '0' && t[n] <= '9' {
		n++
	}
	if n > 0 && n+1 < len(t) && (t[n] == '.' || t[n] == ')') && t[n+1] == ' ' {
		if r := strings.TrimSpace(t[n+2:]); r != "" {
			return "ol", r, true
		}
	}
	return "", "", false
}

// mdInline renders back-ticks and double asterisks inside one block. An opener with no closer is plain text; code does not nest and nothing nests inside code; bold may hold code.
func mdInline(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		switch {
		case s[i] == '`':
			if j := strings.IndexByte(s[i+1:], '`'); j > 0 {
				b.WriteString("<code>" + html.EscapeString(s[i+1:i+1+j]) + "</code>")
				i += j + 2
				continue
			}
		case strings.HasPrefix(s[i:], "**"):
			if j := strings.Index(s[i+2:], "**"); j > 0 && !strings.HasPrefix(s[i+2:], " ") {
				inner := s[i+2 : i+2+j]
				b.WriteString("<strong>" + mdBoldInner(inner) + "</strong>")
				i += j + 4
				continue
			}
		}
		// plain text up to the next marker
		k := i + 1
		for k < len(s) && s[k] != '`' && s[k] != '*' {
			k++
		}
		b.WriteString(html.EscapeString(s[i:k]))
		i = k
	}
	return b.String()
}

// mdBoldInner is the inside of a bold span: code spans are kept, a nested bold marker is text.
func mdBoldInner(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] == '`' {
			if j := strings.IndexByte(s[i+1:], '`'); j > 0 {
				b.WriteString("<code>" + html.EscapeString(s[i+1:i+1+j]) + "</code>")
				i += j + 2
				continue
			}
		}
		k := i + 1
		for k < len(s) && s[k] != '`' {
			k++
		}
		b.WriteString(html.EscapeString(s[i:k]))
		i = k
	}
	return b.String()
}
