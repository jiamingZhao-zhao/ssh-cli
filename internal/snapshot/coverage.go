package snapshot

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
)

// Scope must remain byte-compatible with the original snapshot store.
func Scope(cfg *config.Config, h config.ResolvedHost, service string) string {
	var svc *config.Service
	if service != "" {
		svc = h.Host.Services[service]
	}
	identity, _ := json.Marshal([]any{cfg.SessionFingerprint(h), service, svc})
	return fmt.Sprintf("%x", sha256.Sum256(identity))
}

type CoverageQuery struct {
	Hosts        []string
	Env, Service string
	MaxAge       time.Duration
	Attention    bool
	Page, Size   int
}
type CoverageRow struct {
	Host    string     `json:"host"`
	Env     string     `json:"env"`
	Service string     `json:"service"`
	Status  string     `json:"status"`
	Last    *Reference `json:"last,omitempty"`
	Signals []string   `json:"signals"`
}
type CoveragePage struct {
	Schema        string         `json:"schema"`
	CheckedAt     time.Time      `json:"checkedAt"`
	MaxAgeSeconds int64          `json:"maxAgeSeconds"`
	Counts        map[string]int `json:"counts"`
	Total         int            `json:"total"`
	Page          int            `json:"page"`
	HasMore       bool           `json:"hasMore"`
	Rows          []CoverageRow  `json:"rows"`
}

// Coverage joins the current inventory to the most recent retained observation.
// Never substitute an older matching record for an incompatible latest one.
func Coverage(dir string, cfg *config.Config, q CoverageQuery, now time.Time) (CoveragePage, error) {
	if q.MaxAge < time.Second || q.Size < 1 || q.Size > 100 || q.Page < 1 {
		return CoveragePage{}, fmt.Errorf("invalid age or page")
	}
	c, err := read(dir)
	if err != nil {
		return CoveragePage{}, err
	}
	type key struct{ host, service string }
	latest := map[key]saved{}
	tied := map[key]bool{}
	for _, s := range c.Items {
		k := key{s.Host, s.Service}
		v, ok := latest[k]
		if !ok || s.At.After(v.At) {
			latest[k] = s
			tied[k] = false
		} else if s.At.Equal(v.At) {
			tied[k] = true
		}
	}
	out := CoveragePage{Schema: "ssh-cli.service.coverage.v1", CheckedAt: now.UTC(), MaxAgeSeconds: int64(q.MaxAge / time.Second), Page: q.Page, Counts: map[string]int{}, Rows: []CoverageRow{}}
	for alias, h := range cfg.Index() {
		if h.Host == nil || q.Env != "" && q.Env != h.EnvName || len(q.Hosts) > 0 && !slices.Contains(q.Hosts, alias) {
			continue
		}
		for name, svc := range h.Host.Services {
			if svc == nil || q.Service != "" && q.Service != name {
				continue
			}
			row := CoverageRow{Host: alias, Env: h.EnvName, Service: name, Status: "missing", Signals: []string{}}
			k := key{alias, name}
			if s, ok := latest[k]; ok {
				row.Last = &Reference{s.ID, s.At}
				switch {
				case tied[k]:
					row.Status = "same_time"
					row.Last = nil
				case s.Env != h.EnvName || s.Scope != Scope(cfg, h, name) || s.Port != svc.Port:
					row.Status = "scope_changed"
				case s.At.After(now):
					row.Status = "future"
				case now.Sub(s.At) > q.MaxAge:
					row.Status = "stale"
				default:
					row.Status = "current"
					if s.State == "failed" || s.State == "inactive" {
						row.Signals = append(row.Signals, "unit_down")
					}
					if s.Port > 0 && s.Listening != nil && !*s.Listening {
						row.Signals = append(row.Signals, "port_closed")
					}
					if s.State == "" || s.Port > 0 && s.Listening == nil || len(svc.Logs) > 0 && (s.Sources == 0 || s.Sources != s.Covered || s.Exceptions == nil) {
						row.Signals = append(row.Signals, "incomplete")
					}
				}
			}
			out.Counts[row.Status]++
			if !q.Attention || row.Status != "current" || len(row.Signals) > 0 {
				out.Rows = append(out.Rows, row)
			}
		}
	}
	sort.Slice(out.Rows, func(i, j int) bool {
		a, b := out.Rows[i], out.Rows[j]
		if a.Service != b.Service {
			return a.Service < b.Service
		}
		return a.Host < b.Host
	})
	out.Total = len(out.Rows)
	start := out.Total
	if q.Page-1 <= out.Total/q.Size {
		start = (q.Page - 1) * q.Size
	}
	end := min(start+q.Size, out.Total)
	out.HasMore = end < out.Total
	out.Rows = out.Rows[start:end]
	return out, nil
}
