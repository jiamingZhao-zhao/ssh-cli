package snapshot

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
)

func TestServiceCoverage(t *testing.T) {
	dir := t.TempDir()
	h := &config.Host{Host: "127.0.0.1", User: "private-user", Services: map[string]*config.Service{}}
	cfg := &config.Config{Version: 1, Groups: map[string]*config.Group{"group": {Env: "test", Hosts: map[string]*config.Host{"box": h}}}}
	host, _ := cfg.Find("box")
	now := time.Now()
	off := false
	for _, name := range []string{"missing", "old", "changed", "future", "same", "current", "signal"} {
		h.Services[name] = &config.Service{Port: 80, Logs: []string{"/private-log"}}
		if name == "missing" {
			continue
		}
		s := Sample{Host: "box", Env: "test", Service: name, Port: 80, At: now, State: "active", Listening: &off}
		switch name {
		case "old":
			s.At = now.Add(-time.Hour * 2)
		case "future":
			s.At = now.Add(time.Hour)
		case "same":
			if _, err := Save(dir, Scope(cfg, host, name), s); err != nil {
				t.Fatal(err)
			}
		case "current":
			on := true
			zero := 0
			s.Listening = &on
			s.Exceptions = &zero
			s.Sources = 1
			s.Covered = 1
		case "signal":
			s.State = "failed"
		}
		if _, err := Save(dir, Scope(cfg, host, name), s); err != nil {
			t.Fatal(err)
		}
		if name == "changed" {
			h.Services[name].Logs = []string{"/changed"}
		}
	}
	q := CoverageQuery{MaxAge: time.Hour, Page: 1, Size: 10, Attention: true}
	p, err := Coverage(dir, cfg, q, now)
	if err != nil || p.Total != 6 || p.Counts["current"] != 2 {
		t.Fatal(p, err)
	}
	for _, k := range []string{"same_time", "future", "scope_changed", "missing", "stale"} {
		if p.Counts[k] != 1 {
			t.Fatal(k, p)
		}
	}
	raw, _ := json.Marshal(p)
	if strings.Contains(string(raw), "private-") || !strings.Contains(string(raw), "port_closed") {
		t.Fatal(string(raw))
	}
	q.Service = "signal"
	p, err = Coverage(dir, cfg, q, now)
	if err != nil || p.Total != 1 || len(p.Rows[0].Signals) != 3 {
		t.Fatal(p, err)
	}
}
