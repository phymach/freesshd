package telnetd

import (
	"bufio"
	"io"
	"sync/atomic"
)

// Telnet protocol bytes.
const (
	cmdSE   = 240
	cmdSB   = 250
	cmdWILL = 251
	cmdWONT = 252
	cmdDO   = 253
	cmdDONT = 254
	cmdIAC  = 255

	optEcho = 1
	optSGA  = 3
	optNAWS = 31
)

// negotiation is sent right after accepting a connection.
var negotiation = []byte{cmdIAC, cmdWILL, optEcho, cmdIAC, cmdWILL, optSGA, cmdIAC, cmdDO, optNAWS}

// decoder states
const (
	stData = iota
	stIAC
	stOption // after WILL/WONT/DO/DONT
	stSB
	stSBIAC
)

// reader strips Telnet commands from the input stream, tracks the window
// size (NAWS) and turns "\r\n" and "\r\0" into "\r". Decoding is a byte-wise
// state machine so Read never blocks once it has returned data.
type reader struct {
	r        *bufio.Reader
	state    int
	lastCR   bool
	sb       []byte
	cols     atomic.Int32
	rows     atomic.Int32
	onResize func(cols, rows int)
}

func newReader(r io.Reader) *reader {
	t := &reader{r: bufio.NewReader(r)}
	t.cols.Store(80)
	t.rows.Store(24)
	return t
}

func (t *reader) size() (int, int) { return int(t.cols.Load()), int(t.rows.Load()) }

// decode feeds one raw byte and reports whether it yields a data byte.
func (t *reader) decode(b byte) (byte, bool) {
	switch t.state {
	case stIAC:
		switch b {
		case cmdIAC:
			t.state = stData
			t.lastCR = false
			return cmdIAC, true
		case cmdWILL, cmdWONT, cmdDO, cmdDONT:
			// ignored without reply to avoid negotiation loops
			t.state = stOption
		case cmdSB:
			t.state = stSB
			t.sb = t.sb[:0]
		default:
			t.state = stData
		}
		return 0, false
	case stOption:
		t.state = stData
		return 0, false
	case stSB:
		if b == cmdIAC {
			t.state = stSBIAC
		} else if len(t.sb) < 64 {
			t.sb = append(t.sb, b)
		}
		return 0, false
	case stSBIAC:
		if b == cmdSE {
			t.state = stData
			t.subnegotiation(t.sb)
		} else {
			t.state = stSB
			if len(t.sb) < 64 {
				t.sb = append(t.sb, b) // IAC IAC -> 255
			}
		}
		return 0, false
	}
	if b == cmdIAC {
		t.state = stIAC
		return 0, false
	}
	if t.lastCR && (b == '\n' || b == 0) {
		t.lastCR = false
		return 0, false
	}
	t.lastCR = b == '\r'
	return b, true
}

func (t *reader) subnegotiation(buf []byte) {
	if len(buf) >= 5 && buf[0] == optNAWS {
		cols := int(buf[1])<<8 | int(buf[2])
		rows := int(buf[3])<<8 | int(buf[4])
		if cols > 0 && rows > 0 {
			t.cols.Store(int32(cols))
			t.rows.Store(int32(rows))
			if t.onResize != nil {
				t.onResize(cols, rows)
			}
		}
	}
}

// ReadByte returns the next data byte, blocking as needed.
func (t *reader) ReadByte() (byte, error) {
	for {
		raw, err := t.r.ReadByte()
		if err != nil {
			return 0, err
		}
		if b, ok := t.decode(raw); ok {
			return b, nil
		}
	}
}

// Read implements io.Reader: it blocks for one data byte and then decodes
// only what is already buffered.
func (t *reader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	b, err := t.ReadByte()
	if err != nil {
		return 0, err
	}
	p[0] = b
	n := 1
	for n < len(p) && t.r.Buffered() > 0 {
		raw, _ := t.r.ReadByte()
		if b, ok := t.decode(raw); ok {
			p[n] = b
			n++
		}
	}
	return n, nil
}

// iacWriter doubles 0xFF bytes in output.
type iacWriter struct{ w io.Writer }

func (w iacWriter) Write(p []byte) (int, error) {
	start := 0
	for i, b := range p {
		if b == cmdIAC {
			if _, err := w.w.Write(p[start : i+1]); err != nil {
				return start, err
			}
			start = i // write 0xFF again with the next chunk
		}
	}
	if _, err := w.w.Write(p[start:]); err != nil {
		return start, err
	}
	return len(p), nil
}
