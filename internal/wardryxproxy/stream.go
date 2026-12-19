package wardryxproxy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// A decide body over MaxBufferedBodyBytes is not read whole. It goes through
// scanDecide, which copies it compactly except for the arguments of its tool
// call, and keeps those only up to the cap: the one part of such a body the
// oversize rule needs to see is whether the arguments fit, and a body that is
// large for any other reason is one wardryx refuses anyway. Memory is bounded
// by MaxBufferedBodyBytes plus the cap, however large the body.

var (
	// errTooLarge: the body is over MaxBodyBytes, or what is left of it once
	// the arguments are taken out is still over MaxBufferedBodyBytes.
	errTooLarge = errors.New("the body is too large for wardryx")
	// errMalformed: not one JSON object.
	errMalformed = errors.New("the body is not one JSON object")
)

// maxScanDepth bounds nesting, the same bound encoding/json applies.
const maxScanDepth = 10000

// maxMatchedKeyBytes is the longest raw key compared against a field name:
// "arguments" written entirely in \u escapes is 54 bytes, so a longer key can
// never be one.
const maxMatchedKeyBytes = 64

// scanResult is what scanDecide found.
type scanResult struct {
	// Body is the body, compact, with every arguments member of the last
	// top-level tool_call object taken out.
	Body []byte
	// SawArgs says the last tool_call object had an arguments member.
	SawArgs bool
	// Args is the compact value of the last arguments member, when it fit.
	Args []byte
	// Over says that value was over the cap as compact JSON.
	Over bool
}

type scanner struct {
	r       *bufio.Reader
	read    int64
	limit   int64
	out     limitedBuffer
	args    capBuffer
	sawArgs bool
	depth   int
}

// limitedBuffer is a buffer that refuses to grow past its limit.
type limitedBuffer struct {
	b     bytes.Buffer
	limit int
}

func (l *limitedBuffer) WriteByte(c byte) error {
	if l.b.Len() >= l.limit {
		return errTooLarge
	}
	return l.b.WriteByte(c)
}

// capBuffer keeps at most cap+1 bytes and says whether more were written.
type capBuffer struct {
	b   bytes.Buffer
	cap int
}

func (c *capBuffer) WriteByte(x byte) error {
	if c.b.Len() <= c.cap {
		return c.b.WriteByte(x)
	}
	return nil
}

func (c *capBuffer) over() bool { return c.b.Len() > c.cap }

type sink interface{ WriteByte(byte) error }

// scanDecide reads at most limit bytes of r (more is errTooLarge) and returns
// the body with its tool call's arguments taken out, kept compact in Args up to
// argsCap bytes.
func scanDecide(r io.Reader, limit int64, outLimit, argsCap int) (scanResult, error) {
	s := &scanner{limit: limit, out: limitedBuffer{limit: outLimit}, args: capBuffer{cap: argsCap}}
	s.r = bufio.NewReaderSize(readCounter{r, s}, 32<<10)
	c, err := s.next()
	if err != nil {
		return scanResult{}, readErr(err)
	}
	if c != '{' {
		return scanResult{}, errMalformed
	}
	if err := s.object(&s.out, levelTop); err != nil {
		return scanResult{}, err
	}
	if _, err := s.next(); err != io.EOF {
		if err == nil {
			err = errMalformed
		}
		return scanResult{}, err
	}
	res := scanResult{Body: s.out.b.Bytes(), SawArgs: s.sawArgs, Over: s.args.over()}
	if s.sawArgs && !res.Over {
		res.Args = s.args.b.Bytes()
	}
	return res, nil
}

// readCounter counts what the scanner has read and stops at its limit.
type readCounter struct {
	r io.Reader
	s *scanner
}

func (rc readCounter) Read(p []byte) (int, error) {
	n, err := rc.r.Read(p)
	rc.s.read += int64(n)
	if rc.s.read > rc.s.limit {
		return n, errTooLarge
	}
	return n, err
}

type level int

const (
	levelTop      level = iota // the body itself
	levelToolCall              // the top-level tool_call object
	levelOther
)

// next returns the next byte that is not JSON whitespace.
func (s *scanner) next() (byte, error) {
	for {
		c, err := s.r.ReadByte()
		if err != nil {
			return 0, err
		}
		switch c {
		case ' ', '\t', '\n', '\r':
			continue
		}
		return c, nil
	}
}

// readErr turns the end of the input inside a value into errMalformed.
func readErr(err error) error {
	if err == io.EOF {
		return errMalformed
	}
	return err
}

func (s *scanner) value(w sink, lv level) error {
	c, err := s.next()
	if err != nil {
		return readErr(err)
	}
	switch {
	case c == '{':
		return s.object(w, lv)
	case c == '[':
		return s.array(w)
	case c == '"':
		if err := w.WriteByte('"'); err != nil {
			return err
		}
		return s.str(w)
	case c == 't':
		return s.literal(w, "true")
	case c == 'f':
		return s.literal(w, "false")
	case c == 'n':
		return s.literal(w, "null")
	case c == '-' || (c >= '0' && c <= '9'):
		return s.number(w, c)
	}
	return errMalformed
}

// literal copies true, false or null, whose first byte was already read. A
// letter after it is caught by the caller, which expects a separator.
func (s *scanner) literal(w sink, word string) error {
	if err := w.WriteByte(word[0]); err != nil {
		return err
	}
	for i := 1; i < len(word); i++ {
		b, err := s.r.ReadByte()
		if err != nil {
			return readErr(err)
		}
		if b != word[i] {
			return errMalformed
		}
		if err := w.WriteByte(b); err != nil {
			return err
		}
	}
	return nil
}

// number copies a number, whose first byte was already read, checking it
// against the JSON grammar: -?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?
// It streams, so a long number costs nothing but its bytes.
func (s *scanner) number(w sink, first byte) error {
	read := func() (byte, error) {
		b, err := s.r.ReadByte()
		return b, readErr(err)
	}
	digits := func(min int) error {
		for n := 0; ; n++ {
			b, err := read()
			if err != nil {
				return err
			}
			if b < '0' || b > '9' {
				if n < min {
					return errMalformed
				}
				return s.r.UnreadByte()
			}
			if err := w.WriteByte(b); err != nil {
				return err
			}
		}
	}
	if err := w.WriteByte(first); err != nil {
		return err
	}
	c := first
	if c == '-' {
		b, err := read()
		if err != nil {
			return err
		}
		if b < '0' || b > '9' {
			return errMalformed
		}
		if err := w.WriteByte(b); err != nil {
			return err
		}
		c = b
	}
	if c != '0' {
		if err := digits(0); err != nil {
			return err
		}
	}
	b, err := read()
	if err != nil {
		return err
	}
	if b == '.' {
		if err := w.WriteByte(b); err != nil {
			return err
		}
		if err := digits(1); err != nil {
			return err
		}
		if b, err = read(); err != nil {
			return err
		}
	}
	if b == 'e' || b == 'E' {
		if err := w.WriteByte(b); err != nil {
			return err
		}
		sign, err := read()
		if err != nil {
			return err
		}
		if sign == '+' || sign == '-' {
			if err := w.WriteByte(sign); err != nil {
				return err
			}
		} else if err := s.r.UnreadByte(); err != nil {
			return err
		}
		return digits(1)
	}
	return s.r.UnreadByte()
}

// str copies a string whose opening quote was already read and written.
func (s *scanner) str(w sink) error {
	for {
		b, err := s.r.ReadByte()
		if err != nil {
			return readErr(err)
		}
		if b < 0x20 {
			return errMalformed
		}
		if err := w.WriteByte(b); err != nil {
			return err
		}
		switch b {
		case '"':
			return nil
		case '\\':
			if err := s.escape(w); err != nil {
				return err
			}
		}
	}
}

// escape copies the rest of an escape whose backslash was already read and
// written, refusing one JSON does not have.
func (s *scanner) escape(w sink) error {
	esc, err := s.escapeBytes()
	if err != nil {
		return err
	}
	for _, b := range esc {
		if err := w.WriteByte(b); err != nil {
			return err
		}
	}
	return nil
}

// escapeBytes reads the rest of an escape whose backslash was already read:
// one of "\/bfnrt, or u and four hex digits.
func (s *scanner) escapeBytes() ([]byte, error) {
	e, err := s.r.ReadByte()
	if err != nil {
		return nil, readErr(err)
	}
	switch e {
	case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
		return []byte{e}, nil
	case 'u':
		out := []byte{e}
		for i := 0; i < 4; i++ {
			h, err := s.r.ReadByte()
			if err != nil {
				return nil, readErr(err)
			}
			if !(h >= '0' && h <= '9' || h >= 'a' && h <= 'f' || h >= 'A' && h <= 'F') {
				return nil, errMalformed
			}
			out = append(out, h)
		}
		return out, nil
	}
	return nil, errMalformed
}

func (s *scanner) array(w sink) error {
	if s.depth++; s.depth > maxScanDepth {
		return errMalformed
	}
	defer func() { s.depth-- }()
	if err := w.WriteByte('['); err != nil {
		return err
	}
	c, err := s.next()
	if err != nil {
		return readErr(err)
	}
	if c == ']' {
		return w.WriteByte(']')
	}
	if err := s.r.UnreadByte(); err != nil {
		return err
	}
	for {
		if err := s.value(w, levelOther); err != nil {
			return err
		}
		c, err := s.next()
		if err != nil {
			return readErr(err)
		}
		switch c {
		case ']':
			return w.WriteByte(']')
		case ',':
			if err := w.WriteByte(','); err != nil {
				return err
			}
		default:
			return errMalformed
		}
	}
}

// object copies an object whose opening brace was already read. In the body it
// finds tool_call; in tool_call it takes every arguments member out.
func (s *scanner) object(w sink, lv level) error {
	if s.depth++; s.depth > maxScanDepth {
		return errMalformed
	}
	defer func() { s.depth-- }()
	if err := w.WriteByte('{'); err != nil {
		return err
	}
	c, err := s.next()
	if err != nil {
		return readErr(err)
	}
	if c == '}' {
		return w.WriteByte('}')
	}
	wrote := false
	for {
		if c != '"' {
			return errMalformed
		}
		name, err := s.key(w, lv, &wrote)
		if err != nil {
			return err
		}
		c, err = s.next()
		if err != nil {
			return readErr(err)
		}
		if c != ':' {
			return errMalformed
		}
		switch {
		case lv == levelToolCall && strings.EqualFold(name, "arguments"):
			s.sawArgs = true
			s.args.b.Reset()
			if err := s.value(&s.args, levelOther); err != nil {
				return err
			}
		case lv == levelTop && strings.EqualFold(name, "tool_call"):
			// A later tool_call replaces an earlier one whatever its value. The
			// scanner's output is checked for two such members afterwards
			// (unreadable, in signLarge), and a body that has them is a 413.
			s.sawArgs = false
			s.args.b.Reset()
			if err := w.WriteByte(':'); err != nil {
				return err
			}
			c, err := s.next()
			if err != nil {
				return readErr(err)
			}
			if err := s.r.UnreadByte(); err != nil {
				return err
			}
			next := levelOther
			if c == '{' {
				next = levelToolCall
			}
			if err := s.value(w, next); err != nil {
				return err
			}
		default:
			if err := w.WriteByte(':'); err != nil {
				return err
			}
			if err := s.value(w, levelOther); err != nil {
				return err
			}
		}
		c, err = s.next()
		if err != nil {
			return readErr(err)
		}
		switch c {
		case '}':
			return w.WriteByte('}')
		case ',':
			c, err = s.next()
			if err != nil {
				return readErr(err)
			}
		default:
			return errMalformed
		}
	}
}

// key reads a member's key, whose opening quote was already read, and writes
// it (with the comma before it) unless it names the arguments of the tool
// call, which are taken out. It returns the key, unescaped, when it is short
// enough to be a name this scanner looks for.
func (s *scanner) key(w sink, lv level, wrote *bool) (string, error) {
	if lv == levelOther {
		if err := s.comma(w, wrote); err != nil {
			return "", err
		}
		if err := w.WriteByte('"'); err != nil {
			return "", err
		}
		return "", s.str(w)
	}
	// Keep the key until it is known; a long one is streamed.
	var kept []byte
	for {
		b, err := s.r.ReadByte()
		if err != nil {
			return "", readErr(err)
		}
		if b < 0x20 {
			return "", errMalformed
		}
		kept = append(kept, b)
		if b == '"' {
			break
		}
		if b == '\\' {
			esc, err := s.escapeBytes()
			if err != nil {
				return "", err
			}
			kept = append(kept, esc...)
		}
		if len(kept) > maxMatchedKeyBytes {
			// Too long to be a name looked for: write what was kept and copy
			// the rest, which starts on a clean boundary.
			if err := s.comma(w, wrote); err != nil {
				return "", err
			}
			if err := w.WriteByte('"'); err != nil {
				return "", err
			}
			for _, c := range kept {
				if err := w.WriteByte(c); err != nil {
					return "", err
				}
			}
			return "", s.str(w)
		}
	}
	// kept is the key's bytes and its closing quote.
	var name string
	if json.Unmarshal(append([]byte{'"'}, kept...), &name) != nil {
		return "", errMalformed
	}
	if lv == levelToolCall && strings.EqualFold(name, "arguments") {
		return name, nil
	}
	if err := s.comma(w, wrote); err != nil {
		return "", err
	}
	if err := w.WriteByte('"'); err != nil {
		return "", err
	}
	for _, b := range kept {
		if err := w.WriteByte(b); err != nil {
			return "", err
		}
	}
	return name, nil
}

func (s *scanner) comma(w sink, wrote *bool) error {
	if *wrote {
		if err := w.WriteByte(','); err != nil {
			return err
		}
	}
	*wrote = true
	return nil
}
