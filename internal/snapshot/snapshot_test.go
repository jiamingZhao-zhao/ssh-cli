package snapshot

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestLegacyGapsAndMissingMount(t *testing.T) {
	v := 0.0
	old := Sample{Host: "a", At: time.Unix(1, 0), Service: "web", State: "active", CPU: &v, Memory: &v, Disks: map[string]int{"/": 0, "/data": 12}, Sources: 1, Notes: []string{"logs_incomplete", "cpu_unavailable", "logs_untrusted"}}
	current := old
	current.At = time.Unix(2, 0)
	current.Disks = map[string]int{"/": 1}
	n := 0
	current.Exceptions = &n
	current.Covered = 1
	d, err := compareSaved(saved{"route", old}, saved{"route", current})
	if err != nil || len(d.Before.Gaps) != 1 || d.Before.Gaps[0].Reason != "incomplete" || d.Before.Gaps[0].Next == "" || len(d.After.Gaps) != 1 || d.After.Gaps[0].Reason != "mount_unobserved" || d.After.Gaps[0].Metric != "disk:/data" {
		t.Fatal(err, d)
	}
	if len(current.Report().Gaps) > 0 {
		t.Fatal("zero treated as missing or comparison mutated sample")
	}
}

func TestComparableEvidence(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	save := func(scope string, s Sample) Sample {
		t.Helper()
		x, err := Save(dir, scope, s)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	cpu := 64.3
	listening := true
	count := 0
	a := save("route", Sample{At: now, Host: "demo", Env: "dev", Service: "app", Offset: "+00:00", Port: 9000, CPU: &cpu, Disks: map[string]int{"/": 20}, Listening: &listening, State: "active", Sources: 1, Covered: 1, Exceptions: &count})
	b := Sample{At: now.Add(time.Minute), Host: a.Host, Env: a.Env, Service: a.Service, Offset: a.Offset, Port: a.Port, State: "failed", Sources: 1}
	changed := save("other", b)
	if _, err := Compare(dir, a.ID, changed.ID); err == nil {
		t.Fatal("different connection compared")
	}
	b.Offset = "+08:00"
	zone := save("route", b)
	if _, err := Compare(dir, a.ID, zone.ID); err == nil {
		t.Fatal("different zones compared")
	}
	b.Offset = a.Offset
	after := save("route", b)
	diff, err := Compare(dir, a.ID, after.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(diff.Rows) != 6 {
		t.Fatal(diff.Rows)
	}
	for _, r := range diff.Rows {
		if r.Metric == "systemd" {
			if r.Change != "regressed" {
				t.Fatal(r)
			}
			continue
		}
		if r.Change != "unknown" || r.After != "" || r.Delta != nil {
			t.Fatalf("missing evidence became data: %+v", r)
		}
	}
	if err := Remove(dir, "missing"); err == nil {
		t.Fatal("missing ID")
	}
	if _, err := Compare(dir, after.ID, a.ID); err == nil {
		t.Fatal("backwards diff")
	}
}

func TestCapturePreflight(t *testing.T) {
	dir := t.TempDir()
	c := collection{Schema: schema}
	for i := 0; i < Limit; i++ {
		c.Items = append(c.Items, saved{"route", Sample{ID: fmt.Sprintf("%020x", i), At: time.Now(), Host: "box"}})
	}
	write := func() {
		t.Helper()
		b, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path(dir), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write()
	if CanCapture(dir) == nil {
		t.Fatal("full store accepted")
	}
	if err := Remove(dir, c.Items[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := CanCapture(dir); err != nil {
		t.Fatal(err)
	}
	c.Items = c.Items[:2]
	c.Items[1].ID = c.Items[0].ID
	write()
	if CanCapture(dir) == nil {
		t.Fatal("duplicate id accepted")
	}
	c.Items[1].ID = "invalid-id"
	write()
	if CanCapture(dir) == nil {
		t.Fatal("invalid id accepted")
	}
}

func TestPrivateAtomicSnapshotStore(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := Save(dir, "route", Sample{Host: "box", At: time.Now(), TaskID: "task"}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	items, err := List(dir, "box", "", "", "task")
	if err != nil || len(items) != 8 {
		t.Fatal(items, err)
	}
	file := filepath.Join(dir, "snapshots.json")
	if err := os.WriteFile(file, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Save(dir, "route", Sample{Host: "box", At: time.Now()}); err == nil {
		t.Fatal("invalid store overwritten")
	}
	data, err := os.ReadFile(file)
	if err != nil || string(data) != "broken" {
		t.Fatal("lost existing data")
	}
}
