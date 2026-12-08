package cli

import (
	"bytes"
	"io"
	"regexp"
	"strings"
)

// Match assignments in both standalone and dotted keys such as nacos.password.
var secretAssign = regexp.MustCompile(`(?i)((?:password|passwd|token|secret|access[_-]?key)\b[ \t]*[=:][ \t]*)(?:"(?:[^"\\\r\n]|\\.)*(?:"|\\?$)|'[^'\r\n]*(?:'|$)|\S+)`)

// execRedactor sees complete lines before any output or audit limits. A line
// beyond the buffer limit is dropped in full because neither end is safe alone.
type execRedactor struct {
	dst            io.Writer
	line           []byte
	overflowBytes  int
	omittedBytes   int
	previousHeader bool
}

const maxExecRedactionLine = 1 << 20

func (w *execRedactor) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		line, rest, complete := bytes.Cut(p, []byte{'\n'})
		if w.overflowBytes > 0 || len(w.line)+len(line) > maxExecRedactionLine {
			w.overflowBytes += len(w.line) + len(line)
			w.line = w.line[:0]
		} else {
			w.line = append(w.line, line...)
		}
		if complete {
			if err := w.flush("\n"); err != nil {
				return 0, err
			}
		}
		p = rest
	}
	return n, nil
}

func (w *execRedactor) flush(newline string) error {
	if w.overflowBytes > 0 {
		w.omittedBytes += w.overflowBytes + len(newline)
		w.overflowBytes = 0
		// A continuation of an omitted authentication header is also unsafe.
		w.previousHeader = true
		return nil
	}
	if len(w.line) == 0 && newline == "" {
		return nil
	}
	line := string(w.line)
	w.line = w.line[:0]
	if w.previousHeader && strings.TrimLeft(line, " \t") != line {
		line = "[REDACTED]"
	} else {
		w.previousHeader = false
		if mayHoldSecret(line) {
			masked, header := maskLogHeaders(line)
			w.previousHeader = header
			line = secretAssign.ReplaceAllString(masked, "${1}[REDACTED]")
		}
	}
	_, err := io.WriteString(w.dst, line+newline)
	return err
}

func (w *execRedactor) finish() int {
	_ = w.flush("")
	return w.omittedBytes
}

func mayHoldSecret(text string) bool {
	lower := strings.ToLower(text)
	for _, key := range []string{"password", "passwd", "token", "secret", "authorization", "blade-auth", "cookie", "x-api-key", "access_key", "access-key", "accesskey"} {
		if strings.Contains(lower, key) {
			return true
		}
	}
	return false
}
