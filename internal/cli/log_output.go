package cli

import (
	"bytes"
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"
	"time"
)

var (
	logControl        = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|[\x00-\x08\x0b-\x1f\x7f]`)
	secretHeader      = regexp.MustCompile(`(?i)\b(?:proxy-authorization|authorization|blade-auth|set-cookie|cookie|x-api-key|x-auth-token|access-token)(?:\\?["'])?[ \t]*[:=][ \t]*`)
	quotedHeaderValue = regexp.MustCompile(`^"(?:[^"\\\r\n]|\\.)*"`)
	logTimestamp      = regexp.MustCompile(`(?:^|\[)(\d{4}-\d\d-\d\d[ T]\d\d:\d\d:\d\d(?:[.,]\d+)?(?:Z|[+-]\d\d:\d\d)?)`)
)

func maskLogHeaders(line string) (string, bool) {
	line = logControl.ReplaceAllString(line, "")
	var out strings.Builder
	matched := false
	for {
		loc := secretHeader.FindStringIndex(line)
		if loc == nil {
			if !matched {
				return line, false
			}
			out.WriteString(line)
			return out.String(), true
		}
		matched = true
		key := strings.TrimSpace(line[loc[0]:loc[1]])
		jsonKey := loc[0] > 0 && line[loc[0]-1] == '"' && strings.HasSuffix(strings.TrimSpace(strings.TrimSuffix(key, ":")), `"`) && strings.HasSuffix(key, ":")
		out.WriteString(line[:loc[1]])
		line = line[loc[1]:]
		value := quotedHeaderValue.FindString(line)
		rest := strings.TrimSpace(line[len(value):])
		if jsonKey && value != "" && (strings.HasPrefix(rest, "}") || strings.HasPrefix(rest, ",")) {
			out.WriteString(`"[REDACTED]"`)
			line = line[len(value):]
			continue
		}
		out.WriteString("[REDACTED]")
		return out.String(), true
	}
}

type logOutputOptions struct {
	redact                         bool
	filter                         *regexp.Regexp
	since, until                   time.Time
	zone                           *time.Location
	summary                        bool
	requestedSince, requestedUntil time.Time
	serviceNames                   []string
	source                         string
	shared                         bool
}

type logOutput struct {
	mu                                                sync.Mutex
	closed                                            bool
	dst                                               io.Writer
	opts                                              logOutputOptions
	line                                              []byte
	overflow, cut, redacted, inWindow, previousHeader bool
	incomplete                                        bool
	unstamped, scanned, matched                       int
	earliest, latest                                  time.Time
	current                                           *summaryEvent
	events                                            []summaryEvent
	groups                                            []exceptionGroup
	omittedGroups                                     int
}

func (w *logOutput) Write(data []byte) (int, error) {
	const maxLogLine = 64 << 10
	length := len(data)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return length, nil
	}
	for len(data) != 0 {
		segment, rest, complete := bytes.Cut(data, []byte{'\n'})
		if !w.overflow && len(segment)+len(w.line) <= maxLogLine {
			w.line = append(w.line, segment...)
		} else {
			w.overflow = true
		}
		if complete {
			w.flush("\n")
		}
		data = rest
	}
	return length, nil
}

func (w *logOutput) finish(complete bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	w.incomplete = !complete
	if complete {
		w.flush("")
	}
	w.closeSummary()
}

func (w *logOutput) flush(newline string) {
	if w.overflow {
		w.cut, w.overflow, w.inWindow = true, false, false
		w.line = w.line[:0]
		return
	}
	if len(w.line) == 0 && newline == "" {
		return
	}
	line := strings.TrimSuffix(string(w.line), "\r")
	w.line = w.line[:0]
	w.scanned++
	if w.opts.redact {
		if w.previousHeader && strings.TrimLeft(line, " \t") != line {
			line = "[REDACTED]"
		} else {
			line, w.previousHeader = maskLogHeaders(line)
		}
		w.redacted = w.redacted || w.previousHeader
	}
	when, stamped := parseLogStamp(line, w.opts.zone)
	if stamped {
		w.observeStamp(when)
	}
	if !w.opts.since.IsZero() || !w.opts.until.IsZero() {
		if stamped {
			w.inWindow = (w.opts.since.IsZero() || !when.Before(w.opts.since)) && (w.opts.until.IsZero() || !when.After(w.opts.until))
		} else if logTimestamp.MatchString(line) {
			w.inWindow = false
			w.unstamped++
		} else if !w.inWindow {
			w.unstamped++
		}
		if !w.inWindow {
			return
		}
	}
	if w.opts.summary {
		w.absorbSummary(line, when, stamped)
		return
	}
	if w.opts.filter == nil || w.opts.filter.MatchString(line) {
		w.matched++
		_, _ = io.WriteString(w.dst, line+newline)
	}
}

func parseLogStamp(line string, zone *time.Location) (time.Time, bool) {
	stamp := logTimestamp.FindStringSubmatch(line)
	if len(stamp) == 0 {
		return time.Time{}, false
	}
	value := strings.Replace(strings.Replace(stamp[1], " ", "T", 1), ",", ".", 1)
	if when, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return when, true
	}
	loc := zone
	if loc == nil {
		loc = time.UTC
	}
	if when, err := time.ParseInLocation("2006-01-02T15:04:05.999999999", value, loc); err == nil {
		return when, true
	}
	if when, err := time.ParseInLocation("2006-01-02T15:04:05", value, loc); err == nil {
		return when, true
	}
	return time.Time{}, false
}

func logBoundary(raw string, now time.Time) (time.Time, error) {
	if raw == "" {
		return time.Time{}, nil
	}
	if duration, err := time.ParseDuration(raw); err == nil && duration > 0 && duration <= 30*24*time.Hour {
		return now.Add(-duration), nil
	}
	if timestamp, err := time.Parse(time.RFC3339Nano, raw); err == nil && !timestamp.After(now) {
		return timestamp, nil
	}
	return time.Time{}, fmt.Errorf("expected a past RFC3339 timestamp or duration such as 15m (max 720h)")
}
