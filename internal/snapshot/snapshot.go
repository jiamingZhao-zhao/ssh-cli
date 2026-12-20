// Package snapshot stores bounded observations shared by the CLI and workbench.
// Only typed measurements are persisted, never probe output or log messages.
package snapshot

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/fsutil"
)

const Limit = 200
const schema = "ssh-cli.snapshots.v1"

type Sample struct {
	ID         string         `json:"id"`
	At         time.Time      `json:"at"`
	Host       string         `json:"host"`
	Env        string         `json:"env"`
	TaskID     string         `json:"taskId,omitempty"`
	Service    string         `json:"service,omitempty"`
	Offset     string         `json:"offset,omitempty"`
	CPU        *float64       `json:"cpuPercent"`
	Memory     *float64       `json:"memoryPercent"`
	Disks      map[string]int `json:"diskPercent"`
	State      string         `json:"state,omitempty"`
	Port       int            `json:"port,omitempty"`
	Listening  *bool          `json:"listening,omitempty"`
	Sources    int            `json:"logSources,omitempty"`
	Covered    int            `json:"coveredSources,omitempty"`
	Exceptions *int           `json:"exceptions15m,omitempty"`
	Notes      []string       `json:"notes"`
}
type saved struct {
	Scope string `json:"scope"`
	Sample
}
type collection struct {
	Schema string  `json:"schema"`
	Items  []saved `json:"items"`
}

func path(dir string) string { return filepath.Join(dir, "snapshots.json") }
func read(dir string) (collection, error) {
	var c collection
	f, err := os.Open(path(dir))
	if errors.Is(err, os.ErrNotExist) {
		return collection{Schema: schema}, nil
	}
	if err != nil {
		return c, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return c, err
	}
	if info.Size() > 8<<20 {
		return c, errors.New("snapshot store exceeds 8 MiB")
	}
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if dec.Decode(&c) != nil || dec.Decode(new(any)) != io.EOF || c.Schema != schema || len(c.Items) > Limit {
		return c, errors.New("invalid or unsupported snapshot store")
	}
	seen := make(map[string]bool, len(c.Items))
	for _, item := range c.Items {
		_, err := hex.DecodeString(item.ID)
		if len(item.ID) != 20 || err != nil || seen[item.ID] || item.Scope == "" || item.Host == "" || item.At.IsZero() {
			return c, errors.New("invalid or duplicate snapshot record")
		}
		seen[item.ID] = true
	}
	return c, nil
}

// CanCapture avoids remote reads when the local store is already unusable.
// Save checks capacity again under the lock to cover concurrent writers.
func CanCapture(dir string) error {
	c, err := read(dir)
	if err != nil {
		return err
	}
	return checkCapacity(c)
}

func checkCapacity(c collection) error {
	if len(c.Items) >= Limit {
		return fmt.Errorf("snapshot limit %d reached, remove an old sample first", Limit)
	}
	return nil
}

func update(dir string, change func(*collection) error) error {
	return fsutil.WithLock(dir, func() error {
		c, err := read(dir)
		if err != nil {
			return err
		}
		if err = change(&c); err != nil {
			return err
		}
		b, err := json.Marshal(c)
		if err != nil {
			return err
		}
		if len(b) > 8<<20 {
			return errors.New("snapshot storage full, remove an old sample first")
		}
		return fsutil.WriteAtomic(path(dir), b, 0600)
	})
}
func Save(dir, scope string, s Sample) (Sample, error) {
	if scope == "" || s.Host == "" || s.At.IsZero() {
		return Sample{}, errors.New("missing snapshot target or timestamp")
	}
	var id [10]byte
	if _, err := rand.Read(id[:]); err != nil {
		return Sample{}, err
	}
	s.ID = hex.EncodeToString(id[:])
	err := update(dir, func(c *collection) error {
		if err := checkCapacity(*c); err != nil {
			return err
		}
		c.Items = append(c.Items, saved{scope, s})
		return nil
	})
	if err != nil {
		return Sample{}, err
	}
	return s, nil
}
func List(dir, host, env, service, taskID string) ([]Report, error) {
	c, err := read(dir)
	if err != nil {
		return nil, err
	}
	out := []Report{}
	for _, s := range c.Items {
		if (host == "" || s.Host == host) && (env == "" || s.Env == env) && (service == "" || s.Service == service) && (taskID == "" || s.TaskID == taskID) {
			out = append(out, s.Sample.Report())
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out, nil
}
func Remove(dir, id string) error {
	return update(dir, func(c *collection) error {
		for i, s := range c.Items {
			if s.ID == id && id != "" {
				c.Items = append(c.Items[:i], c.Items[i+1:]...)
				return nil
			}
		}
		return errors.New("snapshot not found")
	})
}

type Row struct {
	Metric string   `json:"metric"`
	Before string   `json:"before"`
	After  string   `json:"after"`
	Change string   `json:"change"`
	Delta  *float64 `json:"delta,omitempty"`
}
type Diff struct {
	Schema string `json:"schema"`
	Before Report `json:"before"`
	After  Report `json:"after"`
	Rows   []Row  `json:"rows"`
}

func Compare(dir, from, to string) (Diff, error) {
	c, err := read(dir)
	if err != nil {
		return Diff{}, err
	}
	var x, y saved
	for _, s := range c.Items {
		if s.ID == from {
			x = s
		}
		if s.ID == to {
			y = s
		}
	}
	if x.ID == "" || y.ID == "" {
		return Diff{}, errors.New("snapshot not found")
	}
	return compareSaved(x, y)
}

var errTargetChanged = errors.New("snapshot target, connection, service settings or timezone changed")

func sameScope(x, y saved) bool {
	return x.Scope != "" && x.Scope == y.Scope && x.Host == y.Host && x.Env == y.Env && x.Service == y.Service && x.Offset == y.Offset && x.Port == y.Port
}
func compareSaved(x, y saved) (Diff, error) {
	if !sameScope(x, y) {
		return Diff{}, errTargetChanged
	}
	if !x.At.Before(y.At) {
		return Diff{}, errors.New("select an earlier baseline and a later sample")
	}
	d := Diff{Schema: "ssh-cli.snapshot.diff.v1", Before: x.Sample.Report(), After: y.Sample.Report()}
	number := func(metric string, a, b *float64, suffix string) {
		r := Row{Metric: metric, Change: "unknown"}
		format := func(v *float64) string {
			if v == nil {
				return ""
			}
			return strconv.FormatFloat(math.Round(*v*10)/10, 'f', -1, 64) + suffix
		}
		r.Before, r.After = format(a), format(b)
		if a != nil && b != nil {
			delta := (math.Round(*b*10) - math.Round(*a*10)) / 10
			r.Delta = &delta
			switch {
			case delta > 0:
				r.Change = "increased"
			case delta < 0:
				r.Change = "decreased"
			default:
				r.Change = "same"
			}
		}
		d.Rows = append(d.Rows, r)
	}
	number("cpu", x.CPU, y.CPU, "%")
	number("memory", x.Memory, y.Memory, "%")
	mounts := map[string]bool{}
	for m := range x.Disks {
		mounts[m] = true
	}
	for m := range y.Disks {
		mounts[m] = true
	}
	keys := []string{}
	for m := range mounts {
		keys = append(keys, m)
	}
	sort.Strings(keys)
	disk := func(s saved, m string) *float64 {
		if n, ok := s.Disks[m]; ok {
			v := float64(n)
			return &v
		}
		return nil
	}
	if len(keys) == 0 {
		number("disk", nil, nil, "%")
	}
	for _, m := range keys {
		number("disk:"+m, disk(x, m), disk(y, m), "%")
		d.Before.checkMount(m)
		d.After.checkMount(m)
	}
	state := func(metric, a, b, ok, bad string) {
		r := Row{Metric: metric, Before: a, After: b, Change: "unknown"}
		switch {
		case a == "" || b == "":
		case a == b:
			r.Change = "same"
		case a == ok && (b == bad || b == "failed"):
			r.Change = "regressed"
		case b == ok && (a == bad || a == "failed"):
			r.Change = "recovered"
		default:
			r.Change = "changed"
		}
		d.Rows = append(d.Rows, r)
	}
	if x.Service != "" {
		state("systemd", x.State, y.State, "active", "inactive")
		if x.Port > 0 {
			port := func(s saved) string {
				if s.Listening == nil {
					return ""
				}
				if *s.Listening {
					return "listening"
				}
				return "closed"
			}
			state("tcp:"+strconv.Itoa(x.Port), port(x), port(y), "listening", "closed")
		}
		if x.Sources > 0 || y.Sources > 0 {
			count := func(s saved) *float64 {
				if s.Exceptions == nil || s.Covered != s.Sources {
					return nil
				}
				v := float64(*s.Exceptions)
				return &v
			}
			number("exceptions15m", count(x), count(y), "")
		}
	}
	return d, nil
}
