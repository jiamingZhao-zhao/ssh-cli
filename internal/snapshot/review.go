package snapshot

import (
	"errors"
	"slices"
	"sort"
	"time"
)

// A task handoff must not expose raw measurements, disk paths or route fingerprints.
type TaskReview struct {
	Status  string       `json:"status"`
	Total   int          `json:"total"`
	Targets []TaskTarget `json:"targets"`
}

type TaskTarget struct {
	Host     string         `json:"host"`
	Env      string         `json:"env"`
	Service  string         `json:"service,omitempty"`
	Offset   string         `json:"offset,omitempty"`
	Count    int            `json:"count"`
	Status   string         `json:"status"`
	Latest   Reference      `json:"latest"`
	Previous *Reference     `json:"previous,omitempty"`
	Changes  map[string]int `json:"changes,omitempty"`
}

type Reference struct {
	ID string    `json:"id"`
	At time.Time `json:"at"`
}

// ReviewTask reads one consistent copy of the store, independently of audit
// retention and pagination. Never look past an incompatible recent sample.
func ReviewTask(dir, taskID string, hosts []string, env string) TaskReview {
	out := TaskReview{Status: "ok", Targets: []TaskTarget{}}
	c, err := read(dir)
	if err != nil || taskID == "" {
		out.Status = "unavailable"
		return out
	}
	sort.SliceStable(c.Items, func(i, j int) bool { return c.Items[i].At.After(c.Items[j].At) })
	type key struct{ host, env, service string }
	type match struct {
		index  int
		latest saved
	}
	grouped := map[key]match{}
	for _, s := range c.Items {
		if s.TaskID != taskID || (len(hosts) > 0 && !slices.Contains(hosts, s.Host)) || (env != "" && env != s.Env) {
			continue
		}
		out.Total++
		k := key{s.Host, s.Env, s.Service}
		m, ok := grouped[k]
		if !ok {
			grouped[k] = match{len(out.Targets), s}
			out.Targets = append(out.Targets, TaskTarget{Host: s.Host, Env: s.Env, Service: s.Service, Offset: s.Offset, Count: 1, Status: "single", Latest: Reference{s.ID, s.At}})
			continue
		}
		t := &out.Targets[m.index]
		t.Count++
		if t.Count > 2 {
			continue
		}
		t.Previous = &Reference{s.ID, s.At}
		d, err := compareSaved(s, m.latest)
		switch {
		case errors.Is(err, errTargetChanged):
			t.Status = "scope_changed"
		case err != nil:
			t.Status = "same_time"
		default:
			t.Status = "compared"
			t.Changes = map[string]int{}
			for _, row := range d.Rows {
				t.Changes[row.Change]++
			}
		}
	}
	return out
}

// Activity contains only the metadata needed by the task index.
type Activity struct {
	TaskID, Host string
	At           time.Time
	Count        int
	NeedsRetest  bool
}

type targetKey struct{ TaskID, Host, Env, Service string }

func (s saved) key() targetKey { return targetKey{s.TaskID, s.Host, s.Env, s.Service} }

// Activities examines the two newest samples per target inside the requested window.
func Activities(dir, env, id string, since, until time.Time) ([]Activity, error) {
	c, err := read(dir)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(c.Items, func(i, j int) bool { return c.Items[i].At.After(c.Items[j].At) })
	type group struct {
		idx    int
		latest saved
	}
	groups := map[targetKey]group{}
	var out []Activity
	for _, s := range c.Items {
		if s.TaskID == "" || env != "" && env != s.Env || id != "" && id != s.TaskID || s.At.Before(since) || !until.IsZero() && !s.At.Before(until) {
			continue
		}
		k := s.key()
		g, found := groups[k]
		if !found {
			groups[k] = group{len(out), s}
			out = append(out, Activity{s.TaskID, s.Host, s.At, 1, true})
			continue
		}
		a := &out[g.idx]
		a.Count++
		if a.Count == 2 {
			a.NeedsRetest = !sameScope(s, g.latest) || !s.At.Before(g.latest.At)
		}
	}
	return out, nil
}
