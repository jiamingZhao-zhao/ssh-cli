package cli

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

const summaryGroupLimit = 20

const (
	scanNoteCovered = "scanned lines cover the requested window"
	scanNoteShort   = "scanned lines start after the requested window"
	scanNoteNoStamp = "no timestamps in the scanned lines"
	scanNoteOpen    = "no time window requested; scanned the selected recent lines"
)

var (
	causedByLine  = regexp.MustCompile(`(?i)^caused by:\s*(.+)$`)
	exceptionLine = regexp.MustCompile(`^(?:[A-Za-z_][\w$]*\.)+[A-Z][\w$]*(?:Exception|Error|Throwable)\b.*`)
	logLevelError = regexp.MustCompile(`(?i)\b(?:ERROR|FATAL|SEVERE)\b`)
	traceIDValue  = regexp.MustCompile(`(?i)(?:\[TID:|\b(?:trace[_-]?id|x-b3-traceid)\b\s*[=:]\s*)([0-9A-Za-z][0-9A-Za-z._:-]{4,})`)
)

type summaryEvent struct {
	when  time.Time
	lines []string
}

type exceptionGroup struct {
	Count   int    `json:"count"`
	First   string `json:"first,omitempty"`
	Last    string `json:"last,omitempty"`
	TraceID string `json:"traceId,omitempty"`
	Root    string `json:"root"`
	lastAt  time.Time
	firstAt time.Time
}

type logCoverage struct {
	RequestedSince  string `json:"requestedSince,omitempty"`
	RequestedUntil  string `json:"requestedUntil,omitempty"`
	EarliestScanned string `json:"earliestScanned,omitempty"`
	LatestScanned   string `json:"latestScanned,omitempty"`
	ScannedLines    int    `json:"scannedLines"`
	CoversWindow    bool   `json:"coversWindow"`
	Truncated       bool   `json:"truncated,omitempty"`
	OmittedGroups   int    `json:"omittedGroups,omitempty"`
	Note            string `json:"note,omitempty"`
}

func (w *logOutput) observeStamp(when time.Time) {
	if w.earliest.IsZero() || when.Before(w.earliest) {
		w.earliest = when
	}
	if w.latest.IsZero() || when.After(w.latest) {
		w.latest = when
	}
}

func (w *logOutput) absorbSummary(line string, when time.Time, stamped bool) {
	if stamped || w.current == nil {
		if w.current != nil {
			w.events = append(w.events, *w.current)
		}
		w.current = &summaryEvent{when: when, lines: []string{line}}
		return
	}
	w.current.lines = append(w.current.lines, line)
}

func (w *logOutput) closeSummary() {
	if !w.opts.summary {
		return
	}
	if w.current != nil {
		w.events = append(w.events, *w.current)
		w.current = nil
	}
	w.groups, w.omittedGroups = groupExceptions(w.events, w.opts.filter, w.opts.zone)
}

func (w *logOutput) coverage(truncated bool) logCoverage {
	since, until := w.opts.requestedSince, w.opts.requestedUntil
	if since.IsZero() {
		since = w.opts.since
	}
	if until.IsZero() {
		until = w.opts.until
	}
	note := scanNoteOpen
	covers := true
	switch {
	case w.earliest.IsZero():
		note, covers = scanNoteNoStamp, false
	case !since.IsZero() && w.earliest.After(since):
		note, covers = scanNoteShort, false
	case !since.IsZero() || !until.IsZero():
		note = scanNoteCovered
	}
	if truncated {
		covers = false
		note = "output truncated; " + note
	}
	return logCoverage{
		RequestedSince:  formatLogTime(since, w.opts.zone),
		RequestedUntil:  formatLogTime(until, w.opts.zone),
		EarliestScanned: formatLogTime(w.earliest, w.opts.zone),
		LatestScanned:   formatLogTime(w.latest, w.opts.zone),
		ScannedLines:    w.scanned,
		CoversWindow:    covers,
		Truncated:       truncated,
		OmittedGroups:   w.omittedGroups,
		Note:            note,
	}
}

func (w *logOutput) summaryText(truncated bool) string {
	if !w.opts.summary {
		return ""
	}
	cov := w.coverage(truncated)
	var b strings.Builder
	fmt.Fprintf(&b, "scan: requested %s; earliest %s; latest %s; %d lines; %s\n",
		requestedWindow(cov), emptyAsNone(cov.EarliestScanned), emptyAsNone(cov.LatestScanned), cov.ScannedLines, cov.Note)
	if len(w.groups) == 0 {
		fmt.Fprintf(&b, "exceptions: 0\n")
		return b.String()
	}
	fmt.Fprintf(&b, "exceptions: %d groups, newest first\n", len(w.groups)+cov.OmittedGroups)
	for _, group := range w.groups {
		trace := ""
		if group.TraceID != "" {
			trace = " trace=" + group.TraceID
		}
		fmt.Fprintf(&b, "%dx %s .. %s%s\n  %s\n", group.Count, emptyAsNone(group.First), emptyAsNone(group.Last), trace, group.Root)
	}
	if cov.OmittedGroups > 0 {
		fmt.Fprintf(&b, "%d older groups omitted\n", cov.OmittedGroups)
	}
	return b.String()
}

func requestedWindow(cov logCoverage) string {
	switch {
	case cov.RequestedSince == "" && cov.RequestedUntil == "":
		return "window not set"
	case cov.RequestedUntil == "":
		return "since " + cov.RequestedSince
	case cov.RequestedSince == "":
		return "until " + cov.RequestedUntil
	default:
		return cov.RequestedSince + " .. " + cov.RequestedUntil
	}
}

func emptyAsNone(value string) string {
	if value == "" {
		return "none"
	}
	return value
}

func formatLogTime(t time.Time, zone *time.Location) string {
	if t.IsZero() {
		return ""
	}
	if zone != nil {
		t = t.In(zone)
	}
	return t.Format(time.RFC3339Nano)
}

func groupExceptions(events []summaryEvent, filter *regexp.Regexp, zone *time.Location) ([]exceptionGroup, int) {
	by := map[string]*exceptionGroup{}
	var order []string
	for _, event := range events {
		if filter != nil && !filter.MatchString(strings.Join(event.lines, "\n")) {
			continue
		}
		root := rootException(event.lines)
		if root == "" {
			continue
		}
		key := strings.Join(strings.Fields(root), " ")
		group := by[key]
		if group == nil {
			group = &exceptionGroup{Root: displayRoot(key)}
			by[key] = group
			order = append(order, key)
		}
		group.Count++
		trace := findTrace(event.lines)
		if event.when.IsZero() {
			if group.TraceID == "" {
				group.TraceID = trace
			}
			continue
		}
		if group.firstAt.IsZero() || event.when.Before(group.firstAt) {
			group.firstAt = event.when
			group.First = formatLogTime(event.when, zone)
		}
		if group.lastAt.IsZero() || !event.when.Before(group.lastAt) {
			group.lastAt = event.when
			group.Last = formatLogTime(event.when, zone)
			group.TraceID = trace
		}
	}
	groups := make([]exceptionGroup, 0, len(order))
	for _, key := range order {
		groups = append(groups, *by[key])
	}
	sort.Slice(groups, func(i, j int) bool {
		if !groups[i].lastAt.Equal(groups[j].lastAt) {
			return groups[i].lastAt.After(groups[j].lastAt)
		}
		if groups[i].Count != groups[j].Count {
			return groups[i].Count > groups[j].Count
		}
		return groups[i].Root < groups[j].Root
	})
	omitted := 0
	if len(groups) > summaryGroupLimit {
		omitted = len(groups) - summaryGroupLimit
		groups = groups[:summaryGroupLimit]
	}
	return groups, omitted
}

func rootException(lines []string) string {
	var caused, first string
	header := false
	for _, line := range lines {
		text := strings.TrimSpace(line)
		if text == "" {
			continue
		}
		if match := causedByLine.FindStringSubmatch(text); match != nil {
			caused = match[1]
			continue
		}
		if first == "" && exceptionLine.MatchString(text) {
			first = text
		}
		if logLevelError.MatchString(text) {
			header = true
		}
	}
	switch {
	case caused != "":
		return caused
	case first != "":
		return first
	case header && len(lines) > 0:
		return messageAfterLevel(lines[0])
	default:
		return ""
	}
}

func messageAfterLevel(line string) string {
	loc := logLevelError.FindStringIndex(line)
	if loc == nil {
		return strings.TrimSpace(line)
	}
	rest := strings.TrimSpace(line[loc[1]:])
	if cut := strings.Index(rest, " - "); cut >= 0 && cut < 180 {
		rest = strings.TrimSpace(rest[cut+3:])
	}
	return rest
}

func findTrace(lines []string) string {
	for _, line := range lines {
		if match := traceIDValue.FindStringSubmatch(line); match != nil {
			return match[1]
		}
	}
	return ""
}

func displayRoot(text string) string {
	runes := []rune(text)
	if len(runes) > 240 {
		return string(runes[:240]) + "..."
	}
	return text
}
