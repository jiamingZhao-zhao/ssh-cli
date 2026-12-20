package snapshot

import (
	"errors"
	"slices"
	"sort"
	"time"
)

// Selection takes a fixed anchor ID or an exact target. Service "" means host only.
type Selection struct{ Anchor, Host, Env, Service, TaskID string }

func history(dir string, q Selection, limit int) ([]saved, string, error) {
	if limit < 2 || limit > 50 {
		return nil, "", errors.New("limit must be 2-50")
	}
	c, err := read(dir)
	if err != nil {
		return nil, "", err
	}
	sort.SliceStable(c.Items, func(i, j int) bool { return c.Items[i].At.After(c.Items[j].At) })
	if q.Anchor != "" {
		i := slices.IndexFunc(c.Items, func(s saved) bool { return s.ID == q.Anchor })
		if i < 0 {
			return nil, "", errors.New("snapshot not found")
		}
		q.Host, q.Env, q.Service, q.TaskID = c.Items[i].Host, c.Items[i].Env, c.Items[i].Service, c.Items[i].TaskID
		c.Items = c.Items[i:]
	} else if q.Host == "" || q.Env == "" {
		return nil, "", errors.New("expected a host and environment")
	}
	var rows []saved
	for _, s := range c.Items {
		if s.Host != q.Host || s.Env != q.Env || s.Service != q.Service || q.TaskID != "" && s.TaskID != q.TaskID {
			continue
		}
		if len(rows) > 0 {
			prev := rows[len(rows)-1]
			switch {
			case s.TaskID != prev.TaskID:
				return rows, "task_changed", nil
			case !sameScope(s, prev):
				return rows, "scope_changed", nil
			case !s.At.Before(prev.At):
				return rows, "same_time", nil
			}
		}
		if len(rows) == limit {
			return rows, "limit", nil
		}
		rows = append(rows, s)
	}
	return rows, "end", nil
}

type Latest struct {
	Schema string     `json:"schema"`
	Status string     `json:"status"`
	Latest *Reference `json:"latest,omitempty"`
	Diff   *Diff      `json:"diff,omitempty"`
}

func LatestPair(dir string, q Selection) (Latest, error) {
	rows, stop, err := history(dir, q, 2)
	out := Latest{Schema: "ssh-cli.snapshot.latest.v1", Status: "empty"}
	if err != nil || len(rows) == 0 {
		return out, err
	}
	out.Latest = &Reference{rows[0].ID, rows[0].At}
	if len(rows) < 2 {
		out.Status = stop
		if stop == "end" {
			out.Status = "single"
		}
		return out, nil
	}
	d, err := compareSaved(rows[1], rows[0])
	if err != nil {
		return Latest{}, err
	}
	out.Status = "compared"
	out.Diff = &d
	return out, nil
}

// Point intentionally has no paths, captured messages, or scope fingerprint.
type Point struct {
	ID         string    `json:"id"`
	At         time.Time `json:"at"`
	CPU        *float64  `json:"cpuPercent"`
	Memory     *float64  `json:"memoryPercent"`
	PeakDisk   *int      `json:"maxDiskPercent"`
	Exceptions *int      `json:"exceptions15m"`
	Listening  *bool     `json:"listening"`
}
type Series struct {
	Schema string  `json:"schema"`
	Stop   string  `json:"stop"`
	Points []Point `json:"points"`
}

func Trend(dir string, q Selection, limit int) (Series, error) {
	rows, stop, err := history(dir, q, limit)
	out := Series{Schema: "ssh-cli.snapshot.trend.v1", Stop: stop, Points: []Point{}}
	if err != nil {
		return out, err
	}
	for _, s := range rows {
		p := Point{ID: s.ID, At: s.At, CPU: s.CPU, Memory: s.Memory, Listening: s.Listening}
		for _, n := range s.Disks {
			if p.PeakDisk == nil || n > *p.PeakDisk {
				v := n
				p.PeakDisk = &v
			}
		}
		if s.Sources > 0 && s.Sources == s.Covered {
			p.Exceptions = s.Exceptions
		}
		out.Points = append(out.Points, p)
	}
	slices.Reverse(out.Points)
	return out, nil
}
