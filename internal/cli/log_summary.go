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
	scanNoteEarly   = "scanned lines end before the requested window boundary"
	scanNoteNoStamp = "no timestamps in the scanned lines"
	scanNoteOpen    = "no time window requested; scanned the selected recent lines"
)

var (
	causedByLine  = regexp.MustCompile(`(?i)^caused by:\s*(.+)$`)
	exceptionLine = regexp.MustCompile(`^(?:[A-Za-z_][\w$]*\.)+[A-Z][\w$]*(?:Exception|Error|Throwable)\b.*`)
	logLevelError = regexp.MustCompile(`(?i)\b(?:ERROR|FATAL|SEVERE)\b`)
	// Label, optional quotes, and a space after the separator. [TID: abc] and
	// traceId="abc" were missed when the value had to touch the colon.
	traceIDValue = regexp.MustCompile(`(?i)(?:\[TID:\s*|(?:^|[^A-Za-z0-9])(?:trace[_-]?id|x-b3-traceid)\s*(?:["']?\s*[=:]\s*["']?|\[))([0-9A-Za-z][0-9A-Za-z._:-]{4,})`)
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
	Owner   string `json:"owner,omitempty"`
	Source  string `json:"source,omitempty"`
	Shared  bool   `json:"shared,omitempty"`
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
	Matches         int    `json:"matches"`
	CoversWindow    bool   `json:"coversWindow"`
	Truncated       bool   `json:"truncated"`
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
	w.groups, w.omittedGroups, w.matched = groupExceptions(w.events, w.opts.filter, w.opts.zone, w.opts.serviceNames)
	for i := range w.groups {
		if w.opts.source != "" {
			w.groups[i].Source = w.opts.source
		}
		if w.opts.shared {
			w.groups[i].Shared = true
		}
	}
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
	case w.incomplete || w.cut:
		note, covers = "log input was incomplete", false
	case w.earliest.IsZero():
		note, covers = scanNoteNoStamp, false
	case !since.IsZero() && w.earliest.After(since):
		note, covers = scanNoteShort, false
	case !since.IsZero() && w.latest.Before(since), !w.opts.until.IsZero() && w.latest.Before(until):
		note, covers = scanNoteEarly, false
	case !since.IsZero() || !until.IsZero():
		note = scanNoteCovered
	}
	return logCoverage{
		RequestedSince:  formatLogTime(since, w.opts.zone),
		RequestedUntil:  formatLogTime(until, w.opts.zone),
		EarliestScanned: formatLogTime(w.earliest, w.opts.zone),
		LatestScanned:   formatLogTime(w.latest, w.opts.zone),
		ScannedLines:    w.scanned,
		Matches:         w.matchCount(),
		CoversWindow:    covers,
		Truncated:       truncated,
		OmittedGroups:   w.omittedGroups,
		Note:            note,
	}
}

func (w *logOutput) matchCount() int {
	if w == nil {
		return 0
	}
	return w.matched
}

func (w *logOutput) summaryText(truncated bool) string {
	if !w.opts.summary {
		return ""
	}
	cov := w.coverage(truncated)
	var b strings.Builder
	fmt.Fprintf(&b, "coverage: requested %s; earliest %s; latest %s; scanned %d; covers=%t; %s\n",
		requestedWindow(cov), emptyAsNone(cov.EarliestScanned), emptyAsNone(cov.LatestScanned), cov.ScannedLines, cov.CoversWindow, cov.Note)
	fmt.Fprintf(&b, "matches: %d\ntruncated: %t\n", cov.Matches, cov.Truncated)
	if len(w.groups) == 0 {
		fmt.Fprintf(&b, "exceptions: 0\n")
		return b.String()
	}
	fmt.Fprintf(&b, "exceptions: %d groups, newest first\n", len(w.groups)+cov.OmittedGroups)
	for _, group := range w.groups {
		extra := ""
		if group.TraceID != "" {
			extra += " trace=" + group.TraceID
		}
		if group.Owner != "" {
			extra += " owner=" + group.Owner
		}
		if group.Source != "" {
			extra += " source=" + group.Source
		}
		if group.Shared {
			extra += " shared"
		}
		fmt.Fprintf(&b, "%dx %s .. %s%s\n  %s\n", group.Count, emptyAsNone(group.First), emptyAsNone(group.Last), extra, group.Root)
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

func groupExceptions(events []summaryEvent, filter *regexp.Regexp, zone *time.Location, names []string) ([]exceptionGroup, int, int) {
	type groupKey struct {
		root  string
		owner string
	}
	by := map[groupKey]*exceptionGroup{}
	matches := 0
	for _, event := range events {
		text := strings.Join(event.lines, "\n")
		if filter != nil && !filter.MatchString(text) {
			continue
		}
		root := rootException(event.lines)
		if root == "" {
			continue
		}
		key := groupKey{root: strings.Join(strings.Fields(root), " "), owner: attributeService(text, names)}
		group := by[key]
		if group == nil {
			group = &exceptionGroup{Root: displayRoot(key.root), Owner: key.owner}
			by[key] = group
		}
		group.Count++
		matches++
		trace := findTrace(event.lines)
		if event.when.IsZero() {
			if group.TraceID == "" && trace != "" {
				group.TraceID = trace
			}
			continue
		}
		if group.firstAt.IsZero() || event.when.Before(group.firstAt) {
			group.firstAt = event.when
			group.First = formatLogTime(event.when, zone)
		}
		newest := group.lastAt.IsZero() || !event.when.Before(group.lastAt)
		if newest {
			group.lastAt = event.when
			group.Last = formatLogTime(event.when, zone)
		}
		// A later event that does not repeat the id must not wipe the one we have.
		if trace != "" && (newest || group.TraceID == "") {
			group.TraceID = trace
		}
	}
	groups := make([]exceptionGroup, 0, len(by))
	for _, group := range by {
		groups = append(groups, *group)
	}
	sort.Slice(groups, func(i, j int) bool {
		if !groups[i].lastAt.Equal(groups[j].lastAt) {
			return groups[i].lastAt.After(groups[j].lastAt)
		}
		if groups[i].Count != groups[j].Count {
			return groups[i].Count > groups[j].Count
		}
		if groups[i].Root != groups[j].Root {
			return groups[i].Root < groups[j].Root
		}
		return groups[i].Owner < groups[j].Owner
	})
	omitted := 0
	if len(groups) > summaryGroupLimit {
		omitted = len(groups) - summaryGroupLimit
		groups = groups[:summaryGroupLimit]
	}
	return groups, omitted, matches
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
			id := strings.Trim(match[1], "\"'[]")
			if id == "" || strings.EqualFold(id, "n/a") || strings.EqualFold(id, "null") || strings.EqualFold(id, "none") {
				continue
			}
			return id
		}
	}
	return ""
}

func attributeService(text string, names []string) string {
	lower := strings.ToLower(text)
	best := ""
	for _, name := range names {
		n := strings.ToLower(strings.TrimSpace(name))
		if len(n) < 2 || !containsServiceName(lower, n) {
			continue
		}
		if len(n) > len(best) {
			best = n
		}
	}
	return best
}

func containsServiceName(lowerText, name string) bool {
	start := 0
	for start < len(lowerText) {
		i := strings.Index(lowerText[start:], name)
		if i < 0 {
			return false
		}
		i += start
		before := i == 0 || !serviceNameByte(lowerText[i-1])
		end := i + len(name)
		after := end >= len(lowerText) || !serviceNameByte(lowerText[end])
		if before && after {
			return true
		}
		start = i + 1
	}
	return false
}

func serviceNameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
}

func displayRoot(text string) string {
	runes := []rune(text)
	if len(runes) > 240 {
		return string(runes[:240]) + "..."
	}
	return text
}
