package cli

import (
	"io"
	"strconv"
	"unicode/utf8"
)

// Consume all bytes so output limits never close the SSH channel early.
// A positive maxLine keeps the head and the tail of a long line, with the
// omitted byte count in the line. Limits are independent for stdout/stderr
// and count retained bytes, including LF.
type outputLimiter struct {
	dst               io.Writer
	maxLine, maxTotal int
	total             int
	cut               bool
	omittedBytes      int

	pending    []byte
	lineBytes  int
	tail       []byte
	tailPos    int
	tailUsed   bool
	skipUTF8   int
	streamTail bool
}

const outputLineHold = 1 << 20
const outputTailHold = 4096

func (w *outputLimiter) Write(p []byte) (int, error) {
	if w.maxLine == 0 && w.maxTotal == 0 {
		return w.dst.Write(p)
	}
	if w.maxLine == 0 {
		return w.writeTotal(p)
	}
	for _, c := range p {
		if c == '\n' {
			if err := w.flushLine(); err != nil {
				return 0, err
			}
			if err := w.emit([]byte{'\n'}); err != nil {
				return 0, err
			}
			continue
		}
		w.addByte(c)
	}
	return len(p), nil
}

// Flush emits a trailing partial line. Remote output often has no final LF.
func (w *outputLimiter) Flush() error {
	if w == nil || w.maxLine == 0 {
		return nil
	}
	return w.flushLine()
}

func (w *outputLimiter) recordOmission(n int) {
	if n > 0 {
		w.cut = true
		w.omittedBytes += n
	}
}

func (w *outputLimiter) addByte(c byte) {
	w.lineBytes++
	if !w.tailUsed && len(w.pending) < outputLineHold {
		w.pending = append(w.pending, c)
		return
	}
	if !w.tailUsed {
		w.tailUsed = true
		w.tail = make([]byte, outputTailHold)
	}
	w.tail[w.tailPos] = c
	w.tailPos = (w.tailPos + 1) % len(w.tail)
	w.streamTail = true
}

func (w *outputLimiter) tailBytes() []byte {
	if !w.streamTail {
		return nil
	}
	if w.lineBytes <= outputLineHold+len(w.tail) {
		n := w.lineBytes - len(w.pending)
		if n <= 0 {
			return nil
		}
		if w.tailPos >= n {
			return append([]byte(nil), w.tail[w.tailPos-n:w.tailPos]...)
		}
		out := append([]byte(nil), w.tail[len(w.tail)-(n-w.tailPos):]...)
		return append(out, w.tail[:w.tailPos]...)
	}
	out := append([]byte(nil), w.tail[w.tailPos:]...)
	return append(out, w.tail[:w.tailPos]...)
}

func (w *outputLimiter) flushLine() error {
	if w.lineBytes == 0 {
		return nil
	}
	var fitted []byte
	var omitted int
	if !w.tailUsed {
		fitted, omitted = fitLine(w.pending, w.maxLine)
	} else {
		fitted, omitted = fitEnds(w.pending, w.tailBytes(), w.lineBytes, w.maxLine)
	}
	w.pending = w.pending[:0]
	w.lineBytes = 0
	w.tailUsed = false
	w.streamTail = false
	w.tailPos = 0
	w.recordOmission(omitted)
	return w.emit(fitted)
}

func (w *outputLimiter) emit(p []byte) error {
	if len(p) == 0 {
		return nil
	}
	if w.maxTotal > 0 && w.total >= w.maxTotal {
		w.recordOmission(len(p))
		return nil
	}
	if w.maxTotal > 0 && w.total+len(p) > w.maxTotal {
		room := w.maxTotal - w.total
		tail := suffixBytes(p, room)
		w.recordOmission(len(p) - len(tail))
		p = tail
	}
	if len(p) == 0 {
		return nil
	}
	if _, err := w.dst.Write(p); err != nil {
		return err
	}
	w.total += len(p)
	return nil
}

func (w *outputLimiter) writeTotal(p []byte) (int, error) {
	b := make([]byte, 0, len(p))
	for _, c := range p {
		keep := w.maxTotal == 0 || w.total < w.maxTotal
		if w.skipUTF8 > 0 {
			if c&0xc0 == 0x80 {
				keep = false
				w.skipUTF8--
			} else {
				w.skipUTF8 = 0
			}
		}
		width := utf8Width(c)
		if width > 1 && w.maxTotal > 0 && w.total+width > w.maxTotal {
			keep = false
			w.skipUTF8 = width - 1
		}
		if keep {
			b = append(b, c)
			w.total++
		} else {
			w.recordOmission(1)
		}
	}
	if len(b) > 0 {
		if _, err := w.dst.Write(b); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

func utf8Width(c byte) int {
	switch {
	case c >= 0xc2 && c <= 0xdf:
		return 2
	case c >= 0xe0 && c <= 0xef:
		return 3
	case c >= 0xf0 && c <= 0xf4:
		return 4
	default:
		return 1
	}
}

// fitLine keeps a prefix and a suffix inside max bytes and reports how many
// bytes of the original line were not kept. The marker is ASCII-plus-ellipsis
// and counts toward max. A budget too small for the marker keeps the tail.
func fitLine(line []byte, max int) ([]byte, int) {
	if max <= 0 || len(line) <= max {
		return append([]byte(nil), line...), 0
	}
	return fitEnds(line, nil, len(line), max)
}

func fitEnds(prefix, suffix []byte, total, max int) ([]byte, int) {
	if max <= 0 || total <= max && len(suffix) == 0 {
		return append([]byte(nil), prefix...), 0
	}
	omitted := total - max
	if omitted < 1 {
		omitted = 1
	}
	for attempt := 0; attempt < 4; attempt++ {
		marker := []byte("…+" + strconv.Itoa(omitted) + "…")
		if len(marker) >= max {
			tail := suffixBytes(joinEnds(prefix, suffix), max)
			return tail, total - len(tail)
		}
		budget := max - len(marker)
		tailN := budget / 2
		if tailN < 1 {
			tailN = 1
		}
		headN := budget - tailN
		head := prefixBytes(prefix, headN)
		var tail []byte
		if len(suffix) > 0 {
			tail = suffixBytes(suffix, tailN)
		} else {
			tail = suffixBytes(prefix, tailN)
		}
		if len(head)+len(tail) >= total {
			kept := suffixBytes(joinEnds(prefix, suffix), max)
			return kept, total - len(kept)
		}
		next := total - len(head) - len(tail)
		if next == omitted && len(marker)+len(head)+len(tail) <= max {
			out := make([]byte, 0, len(head)+len(marker)+len(tail))
			out = append(out, head...)
			out = append(out, marker...)
			out = append(out, tail...)
			return out, next
		}
		omitted = next
	}
	kept := suffixBytes(joinEnds(prefix, suffix), max)
	return kept, total - len(kept)
}

func joinEnds(prefix, suffix []byte) []byte {
	if len(suffix) == 0 {
		return prefix
	}
	out := make([]byte, 0, len(prefix)+len(suffix))
	return append(append(out, prefix...), suffix...)
}

func prefixBytes(b []byte, max int) []byte {
	if max <= 0 || len(b) == 0 {
		return nil
	}
	i := 0
	for i < len(b) {
		_, size := utf8.DecodeRune(b[i:])
		if size <= 0 || i+size > max || i+size > len(b) {
			break
		}
		i += size
	}
	return append([]byte(nil), b[:i]...)
}

func suffixBytes(b []byte, max int) []byte {
	if max <= 0 || len(b) == 0 {
		return nil
	}
	if len(b) <= max && utf8.Valid(b) {
		return append([]byte(nil), b...)
	}
	i := len(b)
	n := 0
	for i > 0 && n < max {
		_, size := utf8.DecodeLastRune(b[:i])
		if size <= 0 || n+size > max {
			break
		}
		i -= size
		n += size
	}
	return append([]byte(nil), b[i:]...)
}
