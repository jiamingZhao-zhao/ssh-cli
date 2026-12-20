package task

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/audit"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/snapshot"
)

// Only render validated identifiers, timestamps, fixed labels and counts.
func Markdown(dir, id string, hosts []string, env string, redacted bool) (string, error) {
	if !audit.ValidTaskID(id) {
		return "", fmt.Errorf("invalid task ID")
	}
	labels := map[string]map[string]string{}
	label := func(kind, v string) string {
		if !config.ValidName(v) {
			return "—"
		}
		if redacted {
			if labels[kind] == nil {
				labels[kind] = map[string]string{}
			}
			if labels[kind][v] == "" {
				labels[kind][v] = fmt.Sprintf("%s-%02d", kind, len(labels[kind])+1)
			}
			v = labels[kind][v]
		}
		return "`" + v + "`"
	}
	type totals struct{ count, issues int }
	byHost := map[string]*totals{}
	total, issues := 0, 0
	var first, last time.Time
	err := audit.List(dir, audit.Filter{TaskID: id, Source: audit.SourceCLI, Hosts: hosts, Env: env}, func(r audit.Record) error {
		k := label("环境", r.Env) + " / " + label("主机", r.Host)
		if byHost[k] == nil {
			byHost[k] = &totals{}
		}
		if at, err := audit.ParseStamp(r.Time); err == nil {
			if first.IsZero() || at.Before(first) {
				first = at
			}
			if at.After(last) {
				last = at
			}
		}
		byHost[k].count++
		total++
		if r.Status != audit.StatusOK {
			byHost[k].issues++
			issues++
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	review := snapshot.ReviewTask(dir, id, hosts, env)
	var b strings.Builder
	fmt.Fprintf(&b, "# 排查交接 · %s\n\n", label("任务", id))
	if redacted {
		b.WriteString("> 已替换标识符并隐藏时间。编号仅在本报告内有效。\n\n")
	}
	scope := []string{}
	if env != "" {
		scope = append(scope, "环境 "+label("环境", env))
	}
	for _, h := range hosts {
		scope = append(scope, "主机 "+label("主机", h))
	}
	if len(scope) == 0 {
		scope = append(scope, "全部主机与环境")
	}
	fmt.Fprintf(&b, "范围 · %s · 仅统计本地保留的记录\n\n", strings.Join(scope, "、"))
	fmt.Fprintf(&b, "## CLI 审计\n\n共 %d 条，其中 %d 条状态非 ok。包含 Agent 与手动操作。\n\n", total, issues)
	if !redacted && !first.IsZero() {
		fmt.Fprintf(&b, "审计时间 · %s → %s\n\n", first.UTC().Format(time.RFC3339), last.UTC().Format(time.RFC3339))
	}
	keys := []string{}
	for k := range byHost {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := byHost[k]
		fmt.Fprintf(&b, "- %s · %d 条，非 ok %d 条\n", k, v.count, v.issues)
	}
	if len(keys) > 0 {
		b.WriteString("\n")
	}
	b.WriteString("## 任务快照\n\n")
	if review.Status != "ok" {
		b.WriteString("快照库不可用，变化情况未知。\n")
	} else {
		fmt.Fprintf(&b, "共 %d 条，涉及 %d 个目标。每个目标仅比较最近两次。\n", review.Total, len(review.Targets))
	}
	stamp := func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05Z") }
	for _, t := range review.Targets {
		title := label("环境", t.Env) + " / " + label("主机", t.Host)
		if t.Service != "" {
			title += " / " + label("服务", t.Service)
		}
		fmt.Fprintf(&b, "\n### %s · %d 条\n\n", title, t.Count)
		if !redacted {
			if t.Previous != nil {
				fmt.Fprintf(&b, "%s → ", stamp(t.Previous.At))
			}
			fmt.Fprintf(&b, "%s\n\n", stamp(t.Latest.At))
		}
		switch t.Status {
		case "single":
			b.WriteString("只有一次采样，待复测。\n")
		case "same_time":
			b.WriteString("采样时间相同，无法判断先后。\n")
		case "scope_changed":
			b.WriteString("采样范围变化，无法直接比较。\n")
		case "compared":
			changes := []string{}
			for _, pair := range [][2]string{{"regressed", "恶化"}, {"recovered", "恢复"}, {"increased", "升高"}, {"decreased", "降低"}, {"changed", "变化"}, {"same", "不变"}, {"unknown", "未知"}} {
				if n := t.Changes[pair[0]]; n > 0 {
					changes = append(changes, fmt.Sprintf("%s %d", pair[1], n))
				}
			}
			fmt.Fprintf(&b, "指标 · %s\n", strings.Join(changes, " · "))
		default:
			b.WriteString("变化未知。\n")
		}
	}
	b.WriteString("\n> 快照可能来自 CLI 或工作台。审计状态反映操作结果，不能据此判定服务健康。缺少记录或指标时请核实。\n")
	return b.String(), nil
}
