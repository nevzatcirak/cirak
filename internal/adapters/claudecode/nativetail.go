package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"time"
	"unicode/utf8"
)

// D70 (task #1124): the tail of a session's NATIVE transcript. ADR-021 A1 section 3.3 had the Bridge only lstat a transcript; a session it did not run (one started in a
// terminal, such as a worker) therefore had an empty history and a question it was waiting on could not be seen. This is the one reader that opens a transcript, under rules that
// treat the file as hostile text written by an agent:
//
//   - the caller names ONE admitted file; it is opened ONCE, read-only, without following a final link, without blocking (a FIFO is refused after the open, never waited on),
//     and the checks are on the DESCRIPTOR: a regular file, owned by the service user, a single link;
//   - only the last window is read (256 KiB by default), a line over 64 KiB is skipped, a line that does not parse is skipped (never an error of the read), at most 400 records are kept;
//   - nothing is executed or interpreted; a record is a role, a kind (text, tool_use, tool_result), a bounded redacted text and a time. A tool use other than the question carries
//     its name only, never its input; a tool result and a text are capped at 8 KiB after the redaction;
//   - a question (the AskUserQuestion tool use) is "waiting" only when it is the LAST record of the main conversation: a result, a typed prompt or more assistant work after it means
//     it was answered or dismissed. Cirak never answers it: this is a read.
//
// The reader makes no decision about who may read which session: the MCP layer's admission and Policy decide that before they hand it a path.

// The bounds of one read.
const (
	MaxTailBytes     = 256 << 10 // the window read from the end of the file
	MaxTailLineBytes = 64 << 10  // a longer line is skipped
	MaxTailRecords   = 400       // the newest records kept
	MaxTailTextBytes = 8 << 10   // one record's text, after the redaction
	MaxQuestionBytes = 2 << 10   // the question text, after the redaction
	tailChunk        = 32 << 10  // one read of the window; the context is checked between chunks
)

// ErrTailRefused is returned for a file that is not a regular, single-link file of the service user (a link, a directory, a FIFO, a device, another owner).
var ErrTailRefused = errors.New("claudecode: the native transcript is not a regular file of the service user with one link")

// TailInfo is the fstat of the open descriptor.
type TailInfo struct {
	Size  int64
	Mode  fs.FileMode
	UID   uint32
	Nlink uint64
	MTime time.Time
	// Dev and Ino identify the open descriptor's file (fstat). With TailOptions.Identity they prove that the file read is the one the admission recorded, however the path was
	// reached: O_NOFOLLOW guards only the last component, and a directory the container owns can be swapped for a link after the recheck and before the open.
	Dev, Ino uint64
}

// TailIdentity is the device and inode the admission recorded for a transcript.
type TailIdentity struct{ Dev, Ino uint64 }

// TailFile is an open transcript: stat and positional read on the descriptor, nothing else.
type TailFile interface {
	Stat() (TailInfo, error)
	ReadAt(p []byte, off int64) (int, error)
	Close() error
}

// TailFS is the seam of the reader (production: OSTail; tests count every open and every byte).
type TailFS interface {
	OpenTail(path string) (TailFile, error)
}

// TailOptions: a zero field takes its default. Now is the clock of the age of a question.
type TailOptions struct {
	MaxBytes   int
	MaxRecords int
	Now        time.Time
	// AnyOwner relaxes ONLY the owner test: the file may belong to a user other than the service user. It is for a transcript of a Docker workspace's own claude directory (WIRE-1d,
	// D97 item 1), which the container user wrote; the regular-file, one-link, bound and redaction rules and the recheck of the admitted chain still apply.
	AnyOwner bool
	// Identity, when set, must equal the opened file's device and inode (F1589-FIX-A, review #1595 P2-2); any other file is refused (ErrTailRefused). NativeTail always sets it.
	Identity *TailIdentity
}

// TailRecord is one record of the main conversation. Role is user, assistant or tool; Kind is text, tool_use or tool_result.
type TailRecord struct {
	Role, Kind, Tool, ToolUseID, Text string
	At                                time.Time
}

// Waiting is an unanswered question: the redacted, capped question text, its tool use id and when it was asked.
type Waiting struct {
	Question  string
	ToolUseID string
	At        time.Time
}

// Age is how long the question has been open at now (never negative).
func (w Waiting) Age(now time.Time) time.Duration {
	if w.At.IsZero() || now.Before(w.At) {
		return 0
	}
	return now.Sub(w.At)
}

// Tail is the result of one read. Truncated is true when the file holds more than the window or the record cap shows; Skipped counts lines that did not parse and
// OversizeLines those over the line bound.
type Tail struct {
	Records       []TailRecord
	Waiting       *Waiting
	Truncated     bool
	Skipped       int
	OversizeLines int
	// WaitingWithheld is true when the last record is an unanswered question but a line after it could not be read (D71 DQ-A): no Waiting is reported.
	WaitingWithheld bool
	MTime           time.Time
}

type tailLine struct {
	Type      string          `json:"type"`
	Sidechain bool            `json:"isSidechain"`
	Timestamp string          `json:"timestamp"`
	Message   json.RawMessage `json:"message"`
}

type tailMessage struct {
	Content json.RawMessage `json:"content"`
}

type tailBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
}

// ReadTail reads the tail of the transcript at path (see the file comment). uid is the service user's uid. The read ends with ctx: the context is checked before the open and before
// every chunk of at most 32 KiB, so a slow read stops within one more chunk; a read the kernel has BLOCKED (a hung network or FUSE file system) cannot be interrupted from here.
func ReadTail(ctx context.Context, fsys TailFS, path string, uid uint32, o TailOptions) (Tail, error) {
	if o.MaxBytes <= 0 {
		o.MaxBytes = MaxTailBytes
	}
	if o.MaxRecords <= 0 {
		o.MaxRecords = MaxTailRecords
	}
	if err := ctx.Err(); err != nil {
		return Tail{}, err
	}
	f, err := fsys.OpenTail(path)
	if err != nil {
		return Tail{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Tail{}, err
	}
	if !info.Mode.IsRegular() || info.UID != uid && !o.AnyOwner || info.Nlink != 1 || info.Size < 0 {
		return Tail{}, ErrTailRefused
	}
	if o.Identity != nil && (info.Dev != o.Identity.Dev || info.Ino != o.Identity.Ino) {
		return Tail{}, fmt.Errorf("%w: the opened file is not the one that was admitted", ErrTailRefused)
	}
	tl := Tail{MTime: info.MTime}
	window := int64(o.MaxBytes)
	off := info.Size - window
	if off < 0 {
		off, window = 0, info.Size
	}
	buf := make([]byte, window)
	n := 0
	for n < len(buf) {
		if err := ctx.Err(); err != nil {
			return Tail{}, err
		}
		end := n + tailChunk
		if end > len(buf) {
			end = len(buf)
		}
		m, rerr := f.ReadAt(buf[n:end], off+int64(n))
		n += m
		if rerr != nil {
			if !errors.Is(rerr, io.EOF) {
				return Tail{}, rerr
			}
			break
		}
		if m == 0 {
			break
		}
	}
	buf = buf[:n]
	if off > 0 {
		tl.Truncated = true // the first line of the window is a fragment of a longer one
		if i := bytes.IndexByte(buf, '\n'); i >= 0 {
			buf = buf[i+1:]
		} else {
			buf = nil
			tl.OversizeLines++
		}
	}
	// D71 DQ-A: where the newest record came from, and the newest line that could not be read. A line the reader cannot read may be the answer to a question,
	// so a question followed by one is never reported as waiting (fail closed). A well-formed line of another type is not "unreadable": it carries no answer.
	var recs []TailRecord
	lastRecLine, lastUnreadable, lastRecPartial := -1, -1, false
	for i, line := range bytes.Split(buf, []byte{'\n'}) {
		line = bytes.TrimRight(line, "\r")
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if len(line) > MaxTailLineBytes {
			tl.OversizeLines++
			lastUnreadable = i
			continue
		}
		got, st := parseTailLine(line)
		switch st {
		case lineUnreadable:
			tl.Skipped++
			lastUnreadable = i
			continue
		case lineOtherType:
			tl.Skipped++
			continue
		case linePartial:
			lastUnreadable = i // a block of this line was dropped: it may have been the answer
		}
		if len(got) > 0 {
			recs = append(recs, got...)
			lastRecLine, lastRecPartial = i, st == linePartial
		}
	}
	if len(recs) > o.MaxRecords {
		recs = recs[len(recs)-o.MaxRecords:]
		tl.Truncated = true
	}
	tl.Records = recs
	if n := len(recs); n > 0 {
		if last := recs[n-1]; last.Kind == "tool_use" && last.Tool == "AskUserQuestion" && last.ToolUseID != "" {
			if lastUnreadable > lastRecLine || lastRecPartial {
				tl.WaitingWithheld = true
			} else {
				tl.Waiting = &Waiting{Question: last.Text, ToolUseID: last.ToolUseID, At: last.At}
			}
		}
	}
	return tl, nil
}

// lineStatus is what parseTailLine made of one line (D71 DQ-A tells an unreadable line from a well-formed line of another type).
type lineStatus int

const (
	lineRead       lineStatus = iota // a conversation line, read whole (a subagent's line too: read, and not the session's)
	linePartial                      // a conversation line with at least one block it dropped
	lineOtherType                    // a well-formed line of another type (a summary, a system note): it carries no conversation
	lineUnreadable                   // malformed, or a conversation line whose message is in a shape the reader does not know
)

// parseTailLine returns the records of one JSONL line and what it made of the line.
func parseTailLine(line []byte) ([]TailRecord, lineStatus) {
	var l tailLine
	if err := json.Unmarshal(line, &l); err != nil {
		return nil, lineUnreadable
	}
	if l.Type != "user" && l.Type != "assistant" {
		return nil, lineOtherType
	}
	if l.Sidechain {
		return nil, lineRead // a subagent's own conversation: not the session's, and not an error
	}
	var m tailMessage
	if err := json.Unmarshal(l.Message, &m); err != nil {
		return nil, lineUnreadable
	}
	var at time.Time
	if t, err := time.Parse(time.RFC3339Nano, l.Timestamp); err == nil {
		at = t.UTC()
	}
	role := l.Type
	if len(m.Content) > 0 && m.Content[0] == '"' {
		var s string
		if json.Unmarshal(m.Content, &s) != nil {
			return nil, lineUnreadable
		}
		return []TailRecord{{Role: role, Kind: "text", Text: tailText(s, MaxTailTextBytes), At: at}}, lineRead
	}
	var blocks []json.RawMessage
	if json.Unmarshal(m.Content, &blocks) != nil {
		return nil, lineUnreadable
	}
	// D71 DQ-A: dropped is true when a block was dropped AFTER the last record this line produced (or the line produced none): only such a block can be an
	// answer to a question that is the newest record. A block dropped before the record that follows it is not.
	var out []TailRecord
	dropped := false
	for _, raw := range blocks {
		var b tailBlock
		if json.Unmarshal(raw, &b) != nil {
			dropped = true
			continue
		}
		n := len(out)
		switch b.Type {
		case "text":
			out = append(out, TailRecord{Role: role, Kind: "text", Text: tailText(b.Text, MaxTailTextBytes), At: at})
		case "tool_use":
			if b.ID == "" || b.Name == "" || len(b.ID) > 256 || len(b.Name) > 128 {
				dropped = true
				continue
			}
			r := TailRecord{Role: "assistant", Kind: "tool_use", Tool: tailText(b.Name, 128), ToolUseID: tailText(b.ID, 256), At: at}
			if b.Name == "AskUserQuestion" {
				r.Text = questionText(b.Input)
			}
			out = append(out, r)
		case "tool_result":
			if b.ToolUseID == "" || len(b.ToolUseID) > 256 {
				dropped = true
				continue
			}
			out = append(out, TailRecord{Role: "tool", Kind: "tool_result", ToolUseID: tailText(b.ToolUseID, 256), Text: tailText(resultText(b.Content), MaxTailTextBytes), At: at})
		case "thinking", "redacted_thinking":
			// the assistant's own reasoning: read, never shown and never an answer
		default:
			dropped = true // a block of a type the reader does not read (D71 DQ-A: after a question it may be the answer)
		}
		if len(out) > n {
			dropped = false // a record follows the dropped block: the block is not after the newest record
		}
	}
	if dropped {
		return out, linePartial
	}
	return out, lineRead
}

// resultText is a tool result's content as text: a string, or the text blocks of an array. Anything else is empty.
func resultText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	if raw[0] == '"' {
		var s string
		_ = json.Unmarshal(raw, &s)
		return s
	}
	var parts []struct {
		Type, Text string
	}
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var sb strings.Builder
	for _, p := range parts {
		if p.Type == "text" {
			sb.WriteString(p.Text)
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}

// questionText renders the AskUserQuestion input as plain text: each question, its header and its option labels (at most 4 questions and 6 options each), redacted and capped.
func questionText(raw json.RawMessage) string {
	var in struct {
		Questions []struct {
			Question string `json:"question"`
			Header   string `json:"header"`
			Options  []struct {
				Label string `json:"label"`
			} `json:"options"`
		} `json:"questions"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return ""
	}
	var parts []string
	for i, q := range in.Questions {
		if i >= 4 {
			break
		}
		s := q.Question
		if q.Header != "" {
			s += " [" + q.Header + "]"
		}
		var labels []string
		for j, o := range q.Options {
			if j >= 6 {
				break
			}
			if o.Label != "" {
				labels = append(labels, o.Label)
			}
		}
		if len(labels) > 0 {
			s += " (options: " + strings.Join(labels, " | ") + ")"
		}
		parts = append(parts, s)
	}
	return tailText(strings.Join(parts, "\n"), MaxQuestionBytes)
}

// tailText makes a transcript string safe to hand on: valid UTF-8, no control character but newline and tab, redacted, then capped at max bytes on a rune boundary.
func tailText(s string, max int) string {
	s = strings.ToValidUTF8(s, "�")
	s = strings.Map(func(r rune) rune {
		// the C0 controls (but newline and tab), DEL and the C1 controls (U+0080 to U+009F: U+009B is a CSI to some terminals) never leave this reader
		if r == '\n' || r == '\t' || r >= 0x20 && r < 0x7f || r > 0x9f {
			return r
		}
		return ' '
	}, s)
	s = Redact(s)
	if len(s) <= max {
		return s
	}
	const mark = "…[truncated]"
	cut := max - len(mark)
	if cut < 0 {
		cut = 0
	}
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + mark
}
