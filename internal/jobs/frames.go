package jobs

import (
	"bufio"
	"encoding/binary"
	"io"
)

// A frame on the in FIFO, from the job pane to Run: a kind byte, the
// payload's length as a big-endian uint16, then the payload. Run ignores
// kinds it does not know.
const (
	frameInput = 'i' // bytes for the command's terminal: keys, query replies
	frameSize  = 'w' // the pane's size: cols, rows, width and height in pixels, four uint16
	// framePayload caps a frame's payload, so a frame is written to the
	// FIFO in one piece (PIPE_BUF is 4096).
	framePayload = 4000
	frameHeader  = 3
)

// writeFrame writes payload in frames of the kind, as many as it takes.
func writeFrame(w io.Writer, kind byte, payload []byte) error {
	buf := make([]byte, 0, frameHeader+min(len(payload), framePayload))
	for first := true; first || len(payload) > 0; first = false {
		n := min(len(payload), framePayload)
		buf = append(buf[:0], kind, byte(n>>8), byte(n))
		buf = append(buf, payload[:n]...)
		if _, err := w.Write(buf); err != nil {
			return err
		}
		payload = payload[n:]
	}
	return nil
}

// sizeFrame is the payload of a frameSize.
func sizeFrame(cols, rows, width, height uint16) []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint16(b[0:], cols)
	binary.BigEndian.PutUint16(b[2:], rows)
	binary.BigEndian.PutUint16(b[4:], width)
	binary.BigEndian.PutUint16(b[6:], height)
	return b
}

// parseSize reads a frameSize payload; ok is false for a malformed one.
func parseSize(p []byte) (cols, rows, width, height uint16, ok bool) {
	if len(p) < 8 {
		return 0, 0, 0, 0, false
	}
	cols, rows = binary.BigEndian.Uint16(p[0:]), binary.BigEndian.Uint16(p[2:])
	width, height = binary.BigEndian.Uint16(p[4:]), binary.BigEndian.Uint16(p[6:])
	return cols, rows, width, height, cols > 0 && rows > 0
}

// readFrames calls fn for each frame read from r until r fails. The
// payload is reused after fn returns.
func readFrames(r io.Reader, fn func(kind byte, payload []byte)) error {
	br := bufio.NewReader(r)
	var head [frameHeader]byte
	payload := make([]byte, 1<<16)
	for {
		if _, err := io.ReadFull(br, head[:]); err != nil {
			return err
		}
		n := int(head[1])<<8 | int(head[2])
		if _, err := io.ReadFull(br, payload[:n]); err != nil {
			return err
		}
		fn(head[0], payload[:n])
	}
}
