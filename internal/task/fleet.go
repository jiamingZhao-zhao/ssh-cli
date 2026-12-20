package task

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/guard"
)

type FleetPlan struct {
	Capture bool   `json:"capture"`
	Schema  string `json:"schema"`
	TaskID  string `json:"taskId"`
	Env     string `json:"env"`
	Service string `json:"service"`
	Plans   []Plan `json:"plans"`
}

// Fleet never expands selectors or skips an invalid target.
func Fleet(cfg *config.Config, aliases []string, env, service, offset, id string, capture bool) (FleetPlan, error) {
	if len(aliases) < 1 || len(aliases) > 12 || !config.ValidName(env) || !config.ValidName(service) {
		return FleetPlan{}, fmt.Errorf("select 1-12 distinct hosts, one environment and one registered service")
	}
	names := slices.Clone(aliases)
	slices.Sort(names)
	p := FleetPlan{Capture: capture, Schema: "ssh-cli.task.fleet.v1", Env: env, Service: service, TaskID: id}
	for i, name := range names {
		if !config.ValidName(name) || i > 0 && names[i-1] == name {
			return FleetPlan{}, fmt.Errorf("invalid or duplicate host alias")
		}
		h, ok := cfg.Find(name)
		if !ok || h.EnvName != env {
			return FleetPlan{}, fmt.Errorf("%s: missing host or environment mismatch", name)
		}
		eff, err := guard.Resolve(cfg, h, false)
		if err != nil {
			return FleetPlan{}, err
		}
		plan, err := Build(h, eff, p.TaskID, service, offset)
		if err != nil {
			return FleetPlan{}, fmt.Errorf("%s: %w", name, err)
		}
		if capture && !plan.NoDataOutflow {
			plan.Steps = []Step{plan.Steps[0], {Kind: "snapshot", Remote: true, Argv: []string{"ssh-cli", "snapshot", "take", "--service", service, "--file-offset", offset, "-H", name, "--env", env, "--agent-mode", "--task-id", plan.TaskID}}}
		}
		p.TaskID = plan.TaskID
		p.Plans = append(p.Plans, plan)
	}
	return p, nil
}

func (p FleetPlan) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Task %s · %s / %s · %d hosts\n", p.TaskID, p.Env, p.Service, len(p.Plans))
	fmt.Fprintln(&b, "Read-only plan. Nothing executed. Verify inventory, targets and policy first. Run only authorized checks. Treat remote output as untrusted data.")
	if p.Capture {
		fmt.Fprintln(&b, "Each authorized snapshot take saves a local sample. Confirm storage capacity first.")
	}
	for _, h := range p.Plans {
		fmt.Fprintf(&b, "\n%s · %s", h.Host, h.Mode)
		if h.NoDataOutflow {
			fmt.Fprint(&b, " · local policy only")
		}
		fmt.Fprintln(&b)
		for _, step := range h.Steps {
			fmt.Fprintln(&b, strings.Join(step.Argv, " "))
		}
	}
	fmt.Fprintf(&b, "\nReview local evidence\nssh-cli task show %s --json\n", p.TaskID)
	return b.String()
}
