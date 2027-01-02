package opencode

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

// OC-BIG (#3235): a history read is decoded as a stream. One USER message's info.summary.diffs holds, for the whole turn, one patch per changed file with the WHOLE file as context: a turn that
// touched 283 files is over 8 MiB in ONE message, and the old read (the whole body into memory, json.Unmarshal) refused the page and, with it, the session for good. The reader here
//   - bounds the bytes that come from the wire (maxWireBytes) and, apart from that, the bytes it KEEPS (maxKeptBytes, the old 8 MiB, now counted on what is kept and not on what is passed);
//   - skips, byte by byte and holding nothing, every payload it does not use: info.summary.diffs[].patch (and before/after/context, and any other key of a diff item), any other key of the
//     summary, and any other key of a message;
//   - keeps of info.summary only what its readers use: diffs[].file, additions and deletions (DiffState and the files-edited lists read nothing else).
//
// A message over the kept bound (a real over-limit text) is the plain ErrResponseTooLarge, as before.
const (
	maxWireBytes = 64 << 20
	maxKeptBytes = 8 << 20
	maxScanDepth = 256
)

// capReader fails with ErrResponseTooLarge past maxWireBytes.
type capReader struct {
	r io.Reader
	n int64
}

func (c *capReader) Read(p []byte) (int, error) {
	if c.n >= maxWireBytes {
		// one more byte decides: more data is over the bound, none is the end of the body
		var one [1]byte
		k, err := c.r.Read(one[:])
		if k > 0 {
			return 0, ErrResponseTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > maxWireBytes-c.n {
		p = p[:maxWireBytes-c.n]
	}
	k, err := c.r.Read(p)
	c.n += int64(k)
	return k, err
}

type scanner struct {
	br   *bufio.Reader
	kept int
}

var errShape = ErrInvalidResponse

func (s *scanner) ws() (byte, error) {
	for {
		b, err := s.br.ReadByte()
		if err != nil {
			return 0, s.fail(err)
		}
		switch b {
		case ' ', '\t', '\n', '\r':
			continue
		}
		return b, nil
	}
}

// fail maps a read error: the wire bound and the reader's own errors stay what they are, an end of input inside a value is an invalid response, any other is a failed read.
func (s *scanner) fail(err error) error {
	switch {
	case errors.Is(err, ErrResponseTooLarge):
		return ErrResponseTooLarge
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return errShape
	}
	return ErrResponseRead
}

func (s *scanner) keep(w *bytes.Buffer, b ...byte) error {
	if w == nil {
		return nil
	}
	s.kept += len(b)
	if s.kept > maxKeptBytes {
		return ErrResponseTooLarge
	}
	w.Write(b)
	return nil
}

// value consumes one JSON value whose first non-blank byte is first, appending its bytes to w when w is not nil (nothing is held when it is nil).
func (s *scanner) value(first byte, w *bytes.Buffer, depth int) error {
	if w == nil { // OC-BIG-2: a value that is skipped is walked without recursion, so its depth is not a reason to refuse the page (the old decoder took 10000 levels)
		return s.skip(first)
	}
	if depth > maxScanDepth {
		return errShape
	}
	switch first {
	case '"':
		return s.str(w)
	case '{', '[':
		closer := byte('}')
		if first == '[' {
			closer = ']'
		}
		if err := s.keep(w, first); err != nil {
			return err
		}
		b, err := s.ws()
		if err != nil {
			return err
		}
		if b == closer {
			return s.keep(w, closer)
		}
		for {
			if first == '{' {
				if b != '"' {
					return errShape
				}
				if err := s.str(w); err != nil {
					return err
				}
				if b, err = s.ws(); err != nil || b != ':' {
					if err == nil {
						err = errShape
					}
					return err
				}
				if err := s.keep(w, ':'); err != nil {
					return err
				}
				if b, err = s.ws(); err != nil {
					return err
				}
			}
			if err := s.value(b, w, depth+1); err != nil {
				return err
			}
			if b, err = s.ws(); err != nil {
				return err
			}
			if b == closer {
				return s.keep(w, closer)
			}
			if b != ',' {
				return errShape
			}
			if err := s.keep(w, ','); err != nil {
				return err
			}
			if b, err = s.ws(); err != nil {
				return err
			}
		}
	case '}', ']', ',', ':':
		return errShape
	}
	// number or literal: up to the next delimiter
	if err := s.keep(w, first); err != nil {
		return err
	}
	for {
		b, err := s.br.ReadByte()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil // the value ended with the input: the caller's next read says so
			}
			return s.fail(err)
		}
		switch b {
		case ',', '}', ']', ' ', '\t', '\n', '\r':
			return s.br.UnreadByte()
		}
		if err := s.keep(w, b); err != nil {
			return err
		}
	}
}

// skip consumes one value whose first byte is read, holding nothing and recursing never: a counter of the open brackets, strings walked by their escapes. It checks the brackets' balance and
// the strings' end; the validity of what it skips is not its business (it is not kept).
func (s *scanner) skip(first byte) error {
	switch first {
	case '"':
		return s.str(nil)
	case '}', ']', ',', ':':
		return errShape
	case '{', '[':
	default:
		for { // a number or a literal: up to the next delimiter
			b, err := s.br.ReadByte()
			if err != nil {
				if errors.Is(err, io.EOF) {
					return nil
				}
				return s.fail(err)
			}
			switch b {
			case ',', '}', ']', ' ', '\t', '\n', '\r':
				return s.br.UnreadByte()
			}
		}
	}
	depth := 1
	var stack []byte // the closers expected, innermost last: a mismatch is a broken body
	if first == '{' {
		stack = append(stack, '}')
	} else {
		stack = append(stack, ']')
	}
	for depth > 0 {
		b, err := s.br.ReadByte()
		if err != nil {
			return s.fail(err)
		}
		switch b {
		case '"':
			if err := s.str(nil); err != nil {
				return err
			}
		case '{':
			stack = append(stack, '}')
			depth++
		case '[':
			stack = append(stack, ']')
			depth++
		case '}', ']':
			if stack[len(stack)-1] != b {
				return errShape
			}
			stack = stack[:len(stack)-1]
			depth--
		}
	}
	return nil
}

// str consumes a string whose opening quote is read already.
func (s *scanner) str(w *bytes.Buffer) error {
	if err := s.keep(w, '"'); err != nil {
		return err
	}
	for {
		b, err := s.br.ReadByte()
		if err != nil {
			return s.fail(err)
		}
		if w != nil {
			if err := s.keep(w, b); err != nil {
				return err
			}
		}
		switch b {
		case '"':
			return nil
		case '\\':
			c, err := s.br.ReadByte()
			if err != nil {
				return s.fail(err)
			}
			if err := s.keep(w, c); err != nil {
				return err
			}
		}
	}
}

// key reads an object key (the opening quote is read) as a Go string; a key is small, a long one is refused.
func (s *scanner) key() (string, error) {
	var buf bytes.Buffer
	save := s.kept
	if err := s.str(&buf); err != nil {
		return "", err
	}
	s.kept = save
	if buf.Len() > 256 {
		return "", errShape
	}
	var k string
	if json.Unmarshal(buf.Bytes(), &k) != nil {
		return "", errShape
	}
	return k, nil
}

// object walks the members of an object whose opening brace is read: each call of member gets the key and the first byte of its value and must consume the value.
func (s *scanner) object(member func(key string, first byte) error) error {
	b, err := s.ws()
	if err != nil {
		return err
	}
	if b == '}' {
		return nil
	}
	for {
		if b != '"' {
			return errShape
		}
		k, err := s.key()
		if err != nil {
			return err
		}
		if b, err = s.ws(); err != nil || b != ':' {
			if err == nil {
				err = errShape
			}
			return err
		}
		if b, err = s.ws(); err != nil {
			return err
		}
		if err := member(k, b); err != nil {
			return err
		}
		if b, err = s.ws(); err != nil {
			return err
		}
		if b == '}' {
			return nil
		}
		if b != ',' {
			return errShape
		}
		if b, err = s.ws(); err != nil {
			return err
		}
	}
}

// summary reads info.summary and writes the part its readers use: {"diffs":[{"file":..,"additions":..,"deletions":..},...]} (diffs null when it was not an array, absent when it was absent).
func (s *scanner) summary(first byte, w *bytes.Buffer) error {
	if first != '{' {
		if err := s.value(first, nil, 0); err != nil {
			return err
		}
		return s.keep(w, []byte(`{}`)...)
	}
	var out bytes.Buffer
	out.WriteByte('{')
	err := s.object(func(k string, b byte) error {
		if k != "diffs" {
			return s.value(b, nil, 0)
		}
		if b != '[' {
			out.WriteString(`"diffs":null`)
			return s.value(b, nil, 0)
		}
		out.WriteString(`"diffs":[`)
		first := true
		ib, err := s.ws()
		if err != nil {
			return err
		}
		for ib != ']' {
			if !first {
				out.WriteByte(',')
			}
			first = false
			if ib != '{' {
				out.WriteString(`{}`)
				if err := s.value(ib, nil, 0); err != nil {
					return err
				}
			} else {
				out.WriteByte('{')
				sep := false
				if err := s.object(func(ik string, vb byte) error {
					if ik != "file" && ik != "additions" && ik != "deletions" {
						return s.value(vb, nil, 0)
					}
					var raw bytes.Buffer
					save := s.kept
					if err := s.value(vb, &raw, 0); err != nil {
						return err
					}
					s.kept = save
					if sep {
						out.WriteByte(',')
					}
					sep = true
					kb, _ := json.Marshal(ik)
					out.Write(kb)
					out.WriteByte(':')
					out.Write(raw.Bytes())
					if s.kept+out.Len() > maxKeptBytes { // what the summary keeps is counted as it grows, not only at the end
						return ErrResponseTooLarge
					}
					return nil
				}); err != nil {
					return err
				}
				out.WriteByte('}')
			}
			if ib, err = s.ws(); err != nil {
				return err
			}
			if ib == ',' {
				if ib, err = s.ws(); err != nil {
					return err
				}
				if ib == ']' { // a comma before the end of diffs
					return errShape
				}
			} else if ib != ']' {
				return errShape
			}
		}
		out.WriteByte(']')
		return nil
	})
	if err != nil {
		return err
	}
	out.WriteByte('}')
	return s.keep(w, out.Bytes()...)
}

// message reads one message object (its opening brace is read) into m.
func (s *scanner) message(m *Message) error {
	var info, parts bytes.Buffer
	haveInfo, haveParts := false, false
	err := s.object(func(k string, b byte) error {
		switch k {
		case "info":
			haveInfo = true
			if b != '{' {
				return errShape
			}
			info.WriteByte('{')
			sep := false
			if err := s.object(func(ik string, ib byte) error {
				if sep {
					info.WriteByte(',')
				}
				sep = true
				kb, _ := json.Marshal(ik)
				info.Write(kb)
				info.WriteByte(':')
				if ik == "summary" {
					return s.summary(ib, &info)
				}
				return s.value(ib, &info, 0)
			}); err != nil {
				return err
			}
			info.WriteByte('}')
			return nil
		case "parts":
			haveParts = true
			return s.value(b, &parts, 0)
		}
		return s.value(b, nil, 0)
	})
	if err != nil {
		return err
	}
	if !haveInfo {
		return errShape
	}
	if !haveParts {
		parts.WriteString("[]")
	}
	buf := make([]byte, 0, info.Len()+parts.Len()+24)
	buf = append(buf, `{"info":`...)
	buf = append(buf, info.Bytes()...)
	buf = append(buf, `,"parts":`...)
	buf = append(buf, parts.Bytes()...)
	buf = append(buf, '}')
	if json.Unmarshal(buf, m) != nil {
		return ErrInvalidResponse
	}
	return nil
}

func newScanner(r io.Reader) *scanner {
	return &scanner{br: bufio.NewReaderSize(&capReader{r: r}, 64<<10)}
}

// decodeMessages reads a JSON array of messages.
func decodeMessages(r io.Reader) ([]Message, error) {
	s := newScanner(r)
	b, err := s.ws()
	if err != nil {
		return nil, err
	}
	if b == 'n' { // null: the old decoder took it as an empty list, and took nothing else that begins with n
		var lit bytes.Buffer
		if err := s.value(b, &lit, 0); err != nil {
			return nil, err
		}
		if lit.String() != "null" {
			return nil, errShape
		}
		return nil, s.end()
	}
	if b != '[' {
		return nil, errShape
	}
	out := []Message{}
	if b, err = s.ws(); err != nil {
		return nil, err
	}
	for b != ']' {
		if b != '{' {
			return nil, errShape
		}
		var m Message
		if err := s.message(&m); err != nil {
			return nil, err
		}
		out = append(out, m)
		if b, err = s.ws(); err != nil {
			return nil, err
		}
		if b == ',' {
			if b, err = s.ws(); err != nil {
				return nil, err
			}
			if b == ']' { // a comma before the end
				return nil, errShape
			}
		} else if b != ']' {
			return nil, errShape
		}
	}
	return out, s.end()
}

// decodeMessage reads one message object.
func decodeMessage(r io.Reader) (Message, error) {
	s := newScanner(r)
	var m Message
	b, err := s.ws()
	if err != nil {
		return m, err
	}
	if b != '{' {
		return m, errShape
	}
	if err := s.message(&m); err != nil {
		return m, err
	}
	return m, s.end()
}

// end checks that nothing but blanks follows the value that was read: a body with garbage after it is refused, as the old decoder refused it.
func (s *scanner) end() error {
	for {
		b, err := s.br.ReadByte()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return s.fail(err)
		}
		switch b {
		case ' ', '\t', '\n', '\r':
			continue
		}
		return errShape
	}
}
