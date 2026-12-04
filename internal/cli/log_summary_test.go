package cli

import (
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
	if !cov.CoversWindow || !strings.Contains(cov.EarliestScanned, "14:00:00") || !strings.Contains(text, scanNoteCovered) {
		t.Fatalf("coverage: %+v\n%s", cov, text)
	}
	if !strings.Contains(w.summaryText(true), "output truncated") {
		t.Fatal("truncated scan note missing")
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
}
