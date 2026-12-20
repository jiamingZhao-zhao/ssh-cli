package snapshot

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/audit"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
)

type Retention struct {
	Days     int    `json:"days"`
	Keep     int    `json:"keep"`
	Host     string `json:"host"`
	Env      string `json:"env"`
	Service  string `json:"service"`
	TaskID   string `json:"taskId"`
	HostOnly bool   `json:"hostOnly"`
}

func (r Retention) Valid() bool {
	for _, name := range []string{r.Host, r.Env, r.Service} {
		if name != "" && !config.ValidName(name) {
			return false
		}
	}
	return r.Days >= 1 && r.Days <= 3650 && r.Keep >= 2 && r.Keep <= Limit && (r.TaskID == "" || audit.ValidTaskID(r.TaskID)) && (!r.HostOnly || r.Service == "")
}

type Candidate struct {
	Reference
	Host    string `json:"host"`
	Env     string `json:"env"`
	Service string `json:"service,omitempty"`
	TaskID  string `json:"taskId,omitempty"`
}
type PrunePlan struct {
	Schema     string      `json:"schema"`
	Rule       Retention   `json:"rule"`
	Total      int         `json:"total"`
	Remaining  int         `json:"remaining"`
	Candidates []Candidate `json:"candidates"`
	Token      string      `json:"token,omitempty"`
	Applied    bool        `json:"applied"`
}

var ErrStalePreview = errors.New("snapshot preview changed or invalid, review a new preview")

func retentionPlan(c collection, r Retention, now time.Time) (PrunePlan, error) {
	if !r.Valid() {
		return PrunePlan{}, errors.New("invalid snapshot retention settings")
	}
	rows := slices.Clone(c.Items)
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].At.After(rows[j].At) })
	out := PrunePlan{Schema: "ssh-cli.snapshot.prune.v1", Rule: r, Total: len(rows), Candidates: []Candidate{}}
	cutoff := now.Add(-time.Duration(r.Days) * 24 * time.Hour)
	type kept struct {
		count    int
		boundary time.Time
	}
	protected := map[targetKey]kept{}
	for _, s := range rows {
		if r.Host != "" && r.Host != s.Host || r.Env != "" && r.Env != s.Env || r.Service != "" && s.Service != r.Service || r.HostOnly && s.Service != "" || r.TaskID != "" && r.TaskID != s.TaskID {
			continue
		}
		key := s.key()
		k := protected[key]
		if k.count < r.Keep {
			protected[key] = kept{k.count + 1, s.At}
			continue
		}
		// Preserve ties at the retention boundary.
		if s.At.Before(k.boundary) && s.At.Before(cutoff) {
			out.Candidates = append(out.Candidates, Candidate{Reference{s.ID, s.At}, s.Host, s.Env, s.Service, s.TaskID})
		}
	}
	out.Remaining = out.Total - len(out.Candidates)
	if len(out.Candidates) > 0 {
		// Bind approval to the complete store, policy and exact ordered candidate list.
		b, err := json.Marshal([]any{c, out})
		if err != nil {
			return PrunePlan{}, err
		}
		out.Token = fmt.Sprintf("%x", sha256.Sum256(b))
	}
	return out, nil
}
func PreviewPrune(dir string, r Retention) (PrunePlan, error) {
	c, err := read(dir)
	if err != nil {
		return PrunePlan{}, err
	}
	return retentionPlan(c, r, time.Now())
}

func ApplyPrune(dir string, r Retention, token string) (PrunePlan, error) {
	var out PrunePlan
	if token == "" {
		return out, ErrStalePreview
	}
	err := update(dir, func(c *collection) error {
		plan, err := retentionPlan(*c, r, time.Now())
		if err != nil {
			return err
		}
		if plan.Token != token || len(plan.Candidates) == 0 {
			return ErrStalePreview
		}
		remove := map[string]bool{}
		for _, s := range plan.Candidates {
			remove[s.ID] = true
		}
		c.Items = slices.DeleteFunc(c.Items, func(s saved) bool { return remove[s.ID] })
		plan.Token = ""
		out = plan
		return nil
	})
	if err != nil {
		return PrunePlan{}, err
	}
	out.Applied = true
	return out, nil
}
