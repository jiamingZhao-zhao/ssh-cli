package snapshot

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPruneRetention(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	put := func(task, service string, days int) string {
		t.Helper()
		s, err := Save(dir, "private-scope", Sample{TaskID: task, Env: "test", Host: "box", Service: service, At: now.Add(-time.Duration(days) * 24 * time.Hour), Disks: map[string]int{"/private-path": 44}})
		if err != nil {
			t.Fatal(err)
		}
		return s.ID
	}
	var old []string
	for _, task := range []string{"", "task1", "task2"} {
		for _, svc := range []string{"", "web"} {
			for _, days := range []int{50, 40, 40, 39} {
				id := put(task, svc, days)
				if days == 50 {
					old = append(old, id)
				}
			}
		}
	}
	rule := Retention{Keep: 2, Days: 30}
	before, err := os.ReadFile(path(dir))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := PreviewPrune(dir, rule)
	if err != nil || plan.Applied || len(plan.Candidates) != 6 || plan.Remaining != 18 || plan.Token == "" {
		t.Fatal(plan, err)
	}
	raw, _ := json.Marshal(plan)
	if strings.Contains(string(raw), "private-") {
		t.Fatal(string(raw))
	}
	for _, x := range plan.Candidates {
		if !slices.Contains(old, x.ID) {
			t.Fatal("removed boundary tie", x.ID)
		}
	}
	for _, r := range []Retention{{Days: 0, Keep: 2}, {Days: 1, Keep: 1}, {Days: 1, Keep: 2, HostOnly: true, Service: "web"}} {
		if _, err := PreviewPrune(dir, r); err == nil {
			t.Fatal(r)
		}
	}
	rule.TaskID = "task1"
	rule.HostOnly = true
	if _, err := ApplyPrune(dir, rule, plan.Token); !errors.Is(err, ErrStalePreview) {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path(dir))
	if !slices.Equal(before, after) {
		t.Fatal("preview or rejected approval changed store")
	}
	p, err := PreviewPrune(dir, rule)
	if err != nil || len(p.Candidates) != 1 {
		t.Fatal(p, err)
	}
	put("new", "other", 1)
	if _, err := ApplyPrune(dir, rule, p.Token); !errors.Is(err, ErrStalePreview) {
		t.Fatal(err)
	}
	p, err = PreviewPrune(dir, rule)
	if err != nil {
		t.Fatal(err)
	}
	applied, err := ApplyPrune(dir, rule, p.Token)
	if err != nil || !applied.Applied || applied.Token != "" || applied.Remaining != 24 {
		t.Fatal(applied, err)
	}
	if _, err := ApplyPrune(dir, rule, p.Token); !errors.Is(err, ErrStalePreview) {
		t.Fatal(err)
	}
	items, err := List(dir, "", "", "", "")
	if err != nil || len(items) != 24 {
		t.Fatal(err, len(items))
	}
}
