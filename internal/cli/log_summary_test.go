package cli

import (
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

func TestLogSummaryGroupsRootException(t *testing.T) {
	zone := time.FixedZone("UTC+8", 8*3600)
	since := time.Date(2026, 12, 4, 14, 30, 0, 0, zone)
	w := &logOutput{dst: io.Discard, opts: logOutputOptions{summary: true, since: since, zone: zone, requestedSince: since}}
	input := strings.Join([]string{
		"2026-12-04 14:00:00.000 INFO startup",
		"2026-12-04 15:10:01.001 ERROR [http-nio-9202-exec-1] [TID:aaa111] com.example.Mes - query failed",
		"java.sql.SQLSyntaxErrorException: Unknown column 'change_ticket' in 'field list'",
		"	at com.mysql.cj.jdbc.ClientPreparedStatement.execute(ClientPreparedStatement.java:1)",
		"Caused by: java.sql.SQLSyntaxErrorException: Unknown column 'change_ticket' in 'field list'",
		"2026-12-04 15:21:02.000 ERROR [TID:ccc333] com.example.Mes - null",
		"java.lang.NullPointerException: ticket",
		"	at com.example.Mes.save(Mes.java:10)",
		"2026-12-04 15:22:18.500 ERROR [http-nio-9202-exec-2] [TID:bbb222] com.example.Mes - query failed",
		"java.sql.SQLSyntaxErrorException: Unknown column 'change_ticket' in 'field list'",
		"	at com.mysql.cj.jdbc.ClientPreparedStatement.execute(ClientPreparedStatement.java:1)",
		"Caused by: java.sql.SQLSyntaxErrorException: Unknown column 'change_ticket' in 'field list'",
		"",
	}, "\n")
	if _, err := io.WriteString(w, input); err != nil {
		t.Fatal(err)
	}
	w.finish(true)
	text := w.summaryText(false)
	if strings.Contains(text, "ClientPreparedStatement") || strings.Contains(text, "Mes.save") {
		t.Fatalf("summary kept stack frames:\n%s", text)
	}
	if !strings.Contains(text, "Unknown column 'change_ticket'") || !strings.Contains(text, "NullPointerException") {
		t.Fatalf("missing roots:\n%s", text)
	}
	if len(w.groups) != 2 || w.groups[0].Count != 2 || w.groups[0].TraceID != "bbb222" || w.groups[1].Count != 1 || w.groups[1].TraceID != "ccc333" {
		t.Fatalf("groups: %+v\n%s", w.groups, text)
	}
	if !strings.Contains(w.groups[0].First, "15:10:01") || !strings.Contains(w.groups[0].Last, "15:22:18") {
		t.Fatalf("sql times: %+v", w.groups[0])
	}
	cov := w.coverage(false)
	if !cov.CoversWindow || cov.Matches != 3 || !strings.Contains(cov.EarliestScanned, "14:00:00") || !strings.Contains(text, scanNoteCovered) || !strings.Contains(text, "matches: 3") || !strings.Contains(text, "truncated: false") {
		t.Fatalf("coverage: %+v\n%s", cov, text)
	}
	cut := w.coverage(true)
	cutText := w.summaryText(true)
	if !cut.CoversWindow || !cut.Truncated || !strings.Contains(cutText, "truncated: true") || !strings.Contains(cutText, scanNoteCovered) || strings.Contains(cutText, "output truncated") {
		t.Fatalf("truncation mixed into coverage: %+v\n%s", cut, cutText)
	}
}

func TestLogSummaryReportsUncoveredWindow(t *testing.T) {
	zone := time.FixedZone("UTC+8", 8*3600)
	since := time.Date(2026, 12, 4, 14, 0, 0, 0, zone)
	w := &logOutput{dst: io.Discard, opts: logOutputOptions{summary: true, since: since, zone: zone, requestedSince: since}}
	if _, err := io.WriteString(w, "2026-12-04 15:20:00.000 ERROR [TID:dddddd] com.example.Mes - late\njava.lang.IllegalStateException: late only\n"); err != nil {
		t.Fatal(err)
	}
	w.finish(true)
	text := w.summaryText(false)
	cov := w.coverage(false)
	if cov.CoversWindow || !strings.Contains(text, scanNoteShort) || !strings.Contains(cov.EarliestScanned, "15:20:00") || !strings.Contains(cov.RequestedSince, "14:00:00") {
		t.Fatalf("coverage: %+v\n%s", cov, text)
	}
	if len(w.groups) != 1 || w.groups[0].Count != 1 || w.groups[0].TraceID != "dddddd" {
		t.Fatalf("%+v\n%s", w.groups, text)
	}
	if !strings.Contains(text, "matches: 1") || !strings.Contains(text, "covers=false") || !strings.Contains(text, "truncated: false") {
		t.Fatalf("coverage and matches were not separate:\n%s", text)
	}
}

func TestLogSummaryKeepsSpacedAndOlderTrace(t *testing.T) {
	w := &logOutput{dst: io.Discard, opts: logOutputOptions{summary: true, serviceNames: []string{"mes", "pmis"}, source: "/data/logs/error.log", shared: true}}
	input := strings.Join([]string{
		"2026-12-04 15:10:01.000 ERROR [traceId: bbb222] com.example.Pmis - query failed",
		"java.sql.SQLSyntaxErrorException: Unknown column 'change_ticket'",
		"2026-12-04 15:22:18.500 ERROR com.example.Pmis - query failed again",
		"java.sql.SQLSyntaxErrorException: Unknown column 'change_ticket'",
		"2026-12-04 15:30:00.000 ERROR traceId=\"ccc333\" com.example.Mes - other",
		"java.lang.IllegalStateException: mes only",
		"",
	}, "\n")
	if _, err := io.WriteString(w, input); err != nil {
		t.Fatal(err)
	}
	w.finish(true)
	if len(w.groups) != 2 {
		t.Fatalf("%+v\n%s", w.groups, w.summaryText(false))
	}
	sql, mes := w.groups[0], w.groups[1]
	if sql.Root == "" || mes.Root == "" {
		t.Fatal(w.groups)
	}
	if !strings.Contains(sql.Root, "change_ticket") {
		sql, mes = mes, sql
	}
	if sql.TraceID != "bbb222" || sql.Owner != "pmis" || !sql.Shared || sql.Source != "/data/logs/error.log" {
		t.Fatalf("sql group: %+v", sql)
	}
	if mes.TraceID != "ccc333" || mes.Owner != "mes" {
		t.Fatalf("mes group: %+v", mes)
	}
}

func TestLogSummarySeparatesOwnersAndCountsOmittedGroups(t *testing.T) {
	w := &logOutput{dst: io.Discard, opts: logOutputOptions{summary: true, serviceNames: []string{"mes", "pmis"}}}
	for i := 0; i < summaryGroupLimit; i++ {
		fmt.Fprintf(w, "2026-12-04 14:00:%02d ERROR - sample %d\n", i, i)
	}
	for _, owner := range []string{"mes", "pmis"} {
		fmt.Fprintf(w, "2026-12-04 14:01:00 ERROR logger - %s\nCaused by: java.lang.IllegalStateException: common\n", owner)
	}
	w.finish(true)
	got := w.coverage(false)
	if got.Matches != summaryGroupLimit+2 || got.OmittedGroups != 2 || len(w.groups) != summaryGroupLimit {
		t.Fatalf("%+v", got)
	}
	if w.groups[0].Owner != "mes" || w.groups[1].Owner != "pmis" || w.groups[0].Count != 1 || w.groups[1].Count != 1 {
		t.Fatalf("%+v", w.groups[:2])
	}
}

func TestLogSummaryRejectsMissingWindowEnd(t *testing.T) {
	since := time.Date(2026, 12, 4, 14, 0, 0, 0, time.UTC)
	until := since.Add(time.Hour)
	for _, test := range []struct {
		name   string
		last   string
		covers bool
	}{
		{"ends before window", "13:30:00", false},
		{"ends within window", "14:30:00", false},
		{"includes window", "15:30:00", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := &logOutput{dst: io.Discard, opts: logOutputOptions{summary: true, since: since, until: until}}
			fmt.Fprintln(w, "2026-12-04 13:00:00 INFO first line")
			fmt.Fprintf(w, "2026-12-04 %s INFO last line\n", test.last)
			w.finish(true)
			if got := w.coverage(false); got.CoversWindow != test.covers {
				t.Fatalf("%+v", got)
			}
		})
	}
}
