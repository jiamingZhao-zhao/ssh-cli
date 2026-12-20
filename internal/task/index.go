package task

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/audit"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/snapshot"
)

type Query struct {
	Search, Env, TaskID string
	Since, Until        time.Time
	Hosts               []string
	Issues, NeedsRetest bool
	Page, Size          int
}

type Summary struct {
	TaskID    string    `json:"taskId"`
	LastAt    time.Time `json:"lastAt"`
	Hosts     []string  `json:"hosts"`
	Audits    int       `json:"audits"`
	Issues    int       `json:"issues"`
	Snapshots int       `json:"snapshots"`
	Pending   int       `json:"pendingTargets"`
}
type Page struct {
	Schema         string    `json:"schema"`
	Tasks          []Summary `json:"tasks"`
	Total          int       `json:"total"`
	Page           int       `json:"page"`
	PageSize       int       `json:"pageSize"`
	HasMore        bool      `json:"hasMore"`
	SnapshotStatus string    `json:"snapshotStatus"`
}

func (q *Query) Window(since, until string) error {
	var err error
	q.Since, q.Until = time.Time{}, time.Time{}
	if since != "" {
		if q.Since, err = audit.ParseBound(since, false); err != nil {
			return err
		}
	}
	if until != "" {
		if q.Until, err = audit.ParseBound(until, true); err != nil {
			return err
		}
	}
	if !q.Since.IsZero() && !q.Until.IsZero() && !q.Since.Before(q.Until) {
		return fmt.Errorf("start must precede end")
	}
	return nil
}

// Index reconstructs the task list from retained local evidence. No task registry.
func Index(dir string, q Query) (Page, error) {
	if q.Page < 1 || q.Size < 1 || q.Size > 100 {
		return Page{}, fmt.Errorf("page must be positive and page size must be 1-100")
	}
	p := Page{Schema: "ssh-cli.tasks.v1", Page: q.Page, PageSize: q.Size, Tasks: []Summary{}, SnapshotStatus: "ok"}
	byID := map[string]*Summary{}
	touch := func(id, host string, at time.Time) *Summary {
		s := byID[id]
		if s == nil {
			s = &Summary{TaskID: id, Hosts: []string{}}
			byID[id] = s
		}
		if at.After(s.LastAt) {
			s.LastAt = at.UTC()
		}
		if config.ValidName(host) && !slices.Contains(s.Hosts, host) {
			s.Hosts = append(s.Hosts, host)
		}
		return s
	}
	f := audit.Filter{Since: q.Since, Until: q.Until, HasSince: !q.Since.IsZero(), HasUntil: !q.Until.IsZero(), Source: audit.SourceCLI, Hosts: q.Hosts, Env: q.Env, TaskID: q.TaskID}
	err := audit.List(dir, f, func(r audit.Record) error {
		if !audit.ValidTaskID(r.TaskID) {
			return nil
		}
		at, _ := audit.ParseStamp(r.Time)
		s := touch(r.TaskID, r.Host, at)
		s.Audits++
		if r.Status != audit.StatusOK {
			s.Issues++
		}
		return nil
	})
	if err != nil {
		return Page{}, err
	}
	activities, err := snapshot.Activities(dir, q.Env, q.TaskID, q.Since, q.Until)
	if err != nil {
		p.SnapshotStatus = "unavailable"
	}
	for _, s := range activities {
		if audit.ValidTaskID(s.TaskID) && (len(q.Hosts) == 0 || slices.Contains(q.Hosts, s.Host)) {
			t := touch(s.TaskID, s.Host, s.At)
			t.Snapshots += s.Count
			if s.NeedsRetest {
				t.Pending++
			}
		}
	}
	term := strings.ToLower(strings.TrimSpace(q.Search))
	for _, s := range byID {
		if q.Issues && s.Issues == 0 || q.NeedsRetest && s.Pending == 0 {
			continue
		}
		sort.Strings(s.Hosts)
		if term != "" && !strings.Contains(strings.ToLower(s.TaskID), term) && !slices.ContainsFunc(s.Hosts, func(h string) bool { return strings.Contains(strings.ToLower(h), term) }) {
			continue
		}
		p.Tasks = append(p.Tasks, *s)
	}
	sort.Slice(p.Tasks, func(i, j int) bool {
		a, b := p.Tasks[i], p.Tasks[j]
		if a.LastAt.Equal(b.LastAt) {
			return a.TaskID < b.TaskID
		}
		return a.LastAt.After(b.LastAt)
	})
	p.Total = len(p.Tasks)
	start := p.Total
	if q.Page-1 <= p.Total/q.Size {
		start = (q.Page - 1) * q.Size
	}
	end := min(start+q.Size, p.Total)
	p.HasMore = end < p.Total
	p.Tasks = p.Tasks[start:end]
	return p, nil
}
