// Package task builds local, non-executing handoffs shared by CLI and UI.
package task

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/audit"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/guard"
)

type Step struct {
	Kind   string   `json:"kind"`
	Remote bool     `json:"remote"`
	Argv   []string `json:"argv"`
}

type Plan struct {
	Schema        string      `json:"schema"`
	TaskID        string      `json:"taskId"`
	Host          string      `json:"host"`
	Env           string      `json:"env"`
	Mode          config.Mode `json:"mode"`
	NoDataOutflow bool        `json:"noDataOutflow"`
	Services      []string    `json:"services"`
	Service       string      `json:"service,omitempty"`
	Steps         []Step      `json:"steps"`
	Review        []string    `json:"review"`
	Fragment      string      `json:"fragment"`
}

// Only safe, validated identifiers and fixed options may enter the copyable argv.
// Deliberately omit addresses, paths, free-form annotations and authentication data.
func Build(h config.ResolvedHost, eff guard.Effective, id, service, offset string) (Plan, error) {
	if h.Host == nil || !config.ValidName(h.Alias) || !config.ValidName(h.EnvName) || (id != "" && !audit.ValidTaskID(id)) {
		return Plan{}, fmt.Errorf("invalid host, environment or task ID")
	}
	if id == "" {
		var raw [8]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return Plan{}, err
		}
		id = "t-" + hex.EncodeToString(raw[:])
	}
	p := Plan{Schema: "ssh-cli.task.plan.v1", TaskID: id, Host: h.Alias, Env: h.EnvName, Mode: eff.Mode, NoDataOutflow: eff.NoDataOut, Services: []string{}, Fragment: "#investigations/" + id, Review: []string{"ssh-cli", "task", "show", id, "--json"}}
	for name, svc := range h.Host.Services {
		if svc != nil && config.ValidName(name) {
			p.Services = append(p.Services, name)
		}
	}
	sort.Strings(p.Services)
	if service != "" {
		if !config.ValidName(service) || h.Host.Services[service] == nil {
			return Plan{}, fmt.Errorf("choose a registered service on this host")
		}
		zone, err := time.Parse("-07:00", offset)
		if err != nil || len(offset) != 6 || zone.Format("-07:00") != offset {
			return Plan{}, fmt.Errorf("invalid file offset, use +08:00 or +00:00")
		}
		p.Service = service
	}
	add := func(kind string, remote bool, args ...string) {
		argv := append([]string{"ssh-cli"}, args...)
		argv = append(argv, "-H", h.Alias, "--env", h.EnvName, "--agent-mode", "--task-id", id)
		p.Steps = append(p.Steps, Step{kind, remote, argv})
	}
	add("policy", false, "policy", "show")
	if !eff.NoDataOut {
		add("status", true, "status")
		if service != "" {
			add("service", true, "service", "diagnose", service, "--file-offset", offset)
		}
	}
	return p, nil
}

func (p Plan) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Task %s  ·  %s / %s  ·  %s\n", p.TaskID, p.Env, p.Host, p.Mode)
	fmt.Fprintln(&b, "Read-only suggestions for this inventory. Nothing executed. Check target and policy before remote reads.")
	if p.NoDataOutflow {
		fmt.Fprintln(&b, "Data outflow prohibited. Only local policy review is included.")
	}
	for _, step := range p.Steps {
		fmt.Fprintln(&b, strings.Join(step.Argv, " "))
	}
	fmt.Fprintln(&b, "Review local audit records after running the checks")
	fmt.Fprintln(&b, strings.Join(p.Review, " "))
	return b.String()
}
