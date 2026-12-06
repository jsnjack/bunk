package jobs

import (
	"bytes"
	"io"
	"sync"
	"unicode/utf8"
)

// plain turns what a command writes to its terminal into the text an agent
// reads: escape sequences and control characters go, a line that a
// carriage return or an erase starts again (a progress bar) keeps only its
// last state, and lines are written as they end. Flush writes a line that
// has not ended yet, such as a prompt; text that later starts that line
// again goes on a line of its own.
type plain struct {
	mu      sync.Mutex
	w       io.Writer
	line    []byte // the current line
	flushed int    // bytes of line already written by Flush
	cr      bool   // a carriage return came; the next text starts the line again
	state   plainState
	csi     []byte // parameters of the CSI sequence being read
	partial []byte // an incomplete UTF-8 sequence at the end of a chunk
}

type plainState uint8

const (
	plainText   plainState = iota
	plainEsc               // after ESC
	plainEscInt            // ESC and intermediates, before the final byte
	plainCSI               // in a CSI sequence
	plainString            // in an OSC, DCS, APC, PM or SOS string
	plainStrEsc            // ESC inside a string: ST ends it
)

func newPlain(w io.Writer) *plain { return &plain{w: w} }

// Write takes the next bytes of output; it never fails.
func (p *plain) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := len(b)
	if len(p.partial) > 0 {
		b = append(p.partial, b...)
		p.partial = nil
	}
	var out bytes.Buffer
	for i := 0; i < len(b); {
		c := b[i]
		switch p.state {
		case plainEsc:
			switch {
			case c == '[':
				p.state, p.csi = plainCSI, p.csi[:0]
			case c == ']' || c == 'P' || c == '_' || c == '^' || c == 'X':
				p.state = plainString
			case c >= 0x20 && c <= 0x2f:
				p.state = plainEscInt
			default:
				p.state = plainText
			}
			i++
			continue
		case plainEscInt:
			if c < 0x20 || c > 0x2f {
				p.state = plainText
			}
			i++
			continue
		case plainCSI:
			if c >= 0x40 && c <= 0x7e {
				p.state = plainText
				p.csiFinal(c, &out)
			} else {
				p.csi = append(p.csi, c)
			}
			i++
			continue
		case plainString:
			switch c {
			case 0x07:
				p.state = plainText
			case 0x1b:
				p.state = plainStrEsc
			}
			i++
			continue
		case plainStrEsc:
			if c == '\\' {
				p.state = plainText
			} else if c != 0x1b {
				p.state = plainString
			}
			i++
			continue
		}
		switch {
		case c == 0x1b:
			p.state = plainEsc
			i++
		case c == '\n':
			p.endLine(&out)
			i++
		case c == '\r':
			p.cr = true
			i++
		case c == '\b':
			if len(p.line) > p.flushed {
				_, size := utf8.DecodeLastRune(p.line)
				p.line = p.line[:len(p.line)-size]
			}
			i++
		case c == '\t' || c >= 0x20 && c != 0x7f:
			r, size := utf8.DecodeRune(b[i:])
			if r == utf8.RuneError && size <= 1 && !utf8.FullRune(b[i:]) {
				p.partial = append(p.partial, b[i:]...)
				i = len(b)
				continue
			}
			if p.cr {
				p.restart(&out)
			}
			p.line = append(p.line, b[i:i+size]...)
			i += size
		default: // other controls
			i++
		}
	}
	if out.Len() > 0 {
		p.w.Write(out.Bytes()) //nolint:errcheck // the agent's copy is best effort
	}
	return n, nil
}

// csiFinal acts on a CSI sequence that ended with c: an erase of the whole
// line, or of the line from its start, starts the line again; everything
// else (colours, cursor movement) goes.
func (p *plain) csiFinal(c byte, out *bytes.Buffer) {
	if c == 'K' && (string(p.csi) == "2" || string(p.csi) == "1") {
		p.restart(out)
	}
}

// restart begins the current line again.
func (p *plain) restart(out *bytes.Buffer) {
	p.cr = false
	if p.flushed > 0 {
		out.WriteByte('\n')
	}
	p.line, p.flushed = p.line[:0], 0
}

// endLine writes the current line and a newline.
func (p *plain) endLine(out *bytes.Buffer) {
	out.Write(p.line[p.flushed:])
	out.WriteByte('\n')
	p.line, p.flushed, p.cr = p.line[:0], 0, false
}

// Flush writes the part of the current line not written yet.
func (p *plain) Flush() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.line) > p.flushed && !p.cr {
		p.w.Write(p.line[p.flushed:]) //nolint:errcheck // best effort
		p.flushed = len(p.line)
	}
}

// Close writes what is left of the output and ends its last line.
func (p *plain) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.line) > p.flushed {
		p.w.Write(p.line[p.flushed:]) //nolint:errcheck // best effort
		p.flushed = len(p.line)
	}
	if p.flushed > 0 {
		p.w.Write([]byte{'\n'}) //nolint:errcheck // best effort
	}
	p.line, p.flushed = p.line[:0], 0
}
