package task

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/audit"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/snapshot"
)

func TestIndex(t *testing.T) {
	dir := t.TempDir()
	for _, id := range []string{"snapshot-only", "incident", "snapshot-only"} {
		if _, err := snapshot.Save(dir, "scope", snapshot.Sample{TaskID: id, Host: "box", Env: "test", At: time.Unix(1717500000, 0), Disks: map[string]int{"/private": 10}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"", "incident"} {
		if _, err := audit.Append(dir, audit.Record{TaskID: id, Host: "other", Env: "prod", Op: audit.OpStatus, Status: audit.StatusDenied}); err != nil {
			t.Fatal(err)
		}
	}
	q := Query{Page: 1, Size: 1}
	check := func() Page {
		t.Helper()
		p, err := Index(dir, q)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := check(); p.Total != 2 || !p.HasMore || p.Tasks[0].TaskID != "incident" || len(p.Tasks[0].Hosts) != 2 || p.Tasks[0].Issues != 1 {
		t.Fatal(p)
	}
	q.Page = 2
	if p := check(); p.HasMore || p.Tasks[0].Snapshots != 2 || p.Tasks[0].Audits != 0 {
		t.Fatal(p)
	}
	q.Page = 1
	q.Search = "BOX"
	q.Env = "test"
	q.Issues = true
	if p := check(); p.Total != 0 {
		t.Fatal(p)
	}
	q.Issues = false
	q.Hosts = []string{"box"}
	if p := check(); p.Total != 2 || p.Tasks[0].Audits != 0 || p.Tasks[0].TaskID != "incident" {
		t.Fatal(p)
	}
	if err := os.WriteFile(filepath.Join(dir, "snapshots.json"), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	q = Query{Page: 1, Size: 10, Issues: true}
	if p := check(); p.Total != 1 || p.SnapshotStatus != "unavailable" || p.Tasks[0].Snapshots != 0 {
		t.Fatal(p)
	}
}

func TestEvidenceWindow(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC)
	for _, d := range []time.Duration{-time.Second, 0, time.Minute, time.Hour} {
		if _, err := snapshot.Save(dir, "scope", snapshot.Sample{TaskID: "test", Host: "box", At: start.Add(d)}); err != nil {
			t.Fatal(err)
		}
	}
	q := Query{Page: 1, Size: 10}
	if q.Window("bad", "") == nil || q.Window("2025-04-04", "2025-01-01") == nil {
		t.Fatal("invalid range")
	}
	if err := q.Window(start.Format(time.RFC3339), start.Add(time.Hour).Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	p, err := Index(dir, q)
	if err != nil || p.Total != 1 || p.Tasks[0].Snapshots != 2 {
		t.Fatal(p, err)
	}
}

func TestRetestTargets(t *testing.T) {
	dir := t.TempDir()
	for i, v := range [][3]string{{"a", "box", "old"}, {"a", "box", "new"}, {"b", "box", "same"}, {"b", "box", "same"}, {"a", "db", "new"}} {
		if _, err := snapshot.Save(dir, v[2], snapshot.Sample{TaskID: v[0], Host: v[1], At: time.Unix(int64(i+1), 0)}); err != nil {
			t.Fatal(err)
		}
	}
	q := Query{Page: 1, Size: 10, NeedsRetest: true}
	p, err := Index(dir, q)
	if err != nil || p.Total != 1 || p.Tasks[0].Pending != 2 || p.Tasks[0].Snapshots != 3 {
		t.Fatal(p, err)
	}
	q.Since = time.Unix(4, 0)
	p, err = Index(dir, q)
	if err != nil || p.Total != 2 || p.Tasks[0].Pending != 1 {
		t.Fatal(p, err)
	}
}
