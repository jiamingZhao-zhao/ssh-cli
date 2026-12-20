package snapshot

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestTaskReviewPairing(t *testing.T) {
	dir := t.TempDir()
	add := func(at int64, id, host, env, service, route, offset, state string) Sample {
		t.Helper()
		s, err := Save(dir, route, Sample{At: time.Unix(at, 0), Host: host, Env: env, Service: service, Offset: offset, TaskID: id, State: state, Disks: map[string]int{"/private-disk": 72}})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	// Deliberately interleave tasks, dimensions, and out-of-order writes.
	latest := add(90, "case", "a", "test", "web", "private-scope", "UTC", "active")
	add(100, "Case", "a", "test", "web", "private-scope", "UTC", "failed")
	add(80, "case", "b", "test", "web", "route", "UTC", "failed")
	add(70, "case", "a", "prod", "web", "route", "UTC", "active")
	add(60, "case", "a", "test", "worker", "old", "UTC", "active")
	add(50, "case", "a", "test", "worker", "new", "UTC", "failed")
	add(40, "case", "a", "test", "worker", "old", "UTC", "failed")
	prev := add(30, "case", "a", "test", "web", "private-scope", "UTC", "failed")
	add(20, "case", "a", "test", "logs", "route", "UTC", "active")
	add(10, "case", "a", "test", "logs", "route", "+08:00", "failed")
	add(1, "case", "a", "test", "", "route", "", "")
	add(1, "case", "a", "test", "", "route", "", "")
	all := ReviewTask(dir, "case", nil, "")
	if all.Status != "ok" || all.Total != 11 || len(all.Targets) != 6 {
		t.Fatal(all)
	}
	r := ReviewTask(dir, "case", []string{"a"}, "test")
	if r.Total != 9 || len(r.Targets) != 4 {
		t.Fatal(r)
	}
	pair := r.Targets[0]
	if pair.Status != "compared" || pair.Previous.ID != prev.ID || pair.Latest.ID != latest.ID ||
		pair.Changes["unknown"] != 2 || pair.Changes["recovered"] != 1 || pair.Changes["same"] != 1 {
		t.Fatal(pair)
	}
	if r.Targets[1].Count != 3 || r.Targets[1].Status != "scope_changed" || r.Targets[2].Status != "scope_changed" || r.Targets[3].Status != "same_time" {
		t.Fatal(r)
	}
	data, err := json.Marshal(r)
	if err != nil || strings.Contains(string(data), "private-") || strings.Contains(string(data), "cpuPercent") {
		t.Fatal(err, string(data))
	}
	if err := Remove(dir, prev.ID); err != nil {
		t.Fatal(err)
	}
	if x := ReviewTask(dir, "case", nil, "").Targets[0]; x.Status != "single" || x.Previous != nil || len(x.Changes) > 0 {
		t.Fatal(x)
	}
	if x := ReviewTask(dir, "missing", nil, ""); x.Status != "ok" || x.Total != 0 || x.Targets == nil {
		t.Fatal(x)
	}
	if err := os.WriteFile(path(dir), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if x := ReviewTask(dir, "case", nil, ""); x.Status != "unavailable" {
		t.Fatal(x)
	}
}
