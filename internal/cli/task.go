package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/audit"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/exitcode"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/guard"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/snapshot"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/task"
)

func (a *App) taskCmd() *cobra.Command {
	root := &cobra.Command{Use: "task", Short: "Plan read-only diagnostics and review correlated local audit records"}
	var service, offset string
	plan := &cobra.Command{Use: "plan -H <alias>", Short: "Suggest diagnostic commands without connecting or saving a task", Args: cobra.NoArgs,
		Example: "  ssh-cli task plan -H app --service gateway --file-offset +08:00 --json",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if len(a.Hosts) != 1 || len(a.Groups) > 0 || len(a.Tags) > 0 {
				return exitcode.New(exitcode.Usage, "task plan requires one explicit -H alias and no group or tag")
			}
			cfg, hosts, err := a.loadSelection()
			if err != nil {
				return err
			}
			if len(hosts) != 1 || hosts[0].Alias != a.Hosts[0] {
				return exitcode.New(exitcode.Usage, "expected one matching host")
			}
			eff, err := guard.Resolve(cfg, hosts[0], false)
			if err != nil {
				return err
			}
			p, err := task.Build(hosts[0], eff, a.TaskID, service, offset)
			if err != nil {
				return exitcode.New(exitcode.Usage, "%s", err)
			}
			if a.JSON {
				return a.emit(p)
			}
			_, err = fmt.Fprint(a.Out, p.Text())
			return err
		}}
	plan.Flags().StringVar(&service, "service", "", "include one registered service")
	plan.Flags().StringVar(&offset, "file-offset", "+00:00", "UTC offset for unzoned log timestamps")
	var limit int
	var markdown, redacted bool
	show := &cobra.Command{Use: "show <id>", Short: "Review local CLI audits and snapshot changes, excluding commands, paths and output", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			if !audit.ValidTaskID(id) || limit < 1 || limit > 200 || a.TaskID != "" && a.TaskID != id {
				return exitcode.New(exitcode.Usage, "provide one valid task ID and a limit from 1 to 200")
			}
			if len(a.Tags) > 0 {
				return exitcode.New(exitcode.Usage, "task show does not support tag filtering")
			}
			if redacted && !markdown {
				return exitcode.New(exitcode.Usage, "--redact requires --markdown")
			}
			if markdown {
				if len(a.Groups) > 0 || cmd.Flags().Changed("limit") {
					return exitcode.New(exitcode.Usage, "--markdown covers all retained matches and supports only -H and --env filters")
				}
				report, err := task.Markdown(a.Dir, id, a.Hosts, a.Env, redacted)
				if err != nil {
					return err
				}
				if a.JSON {
					result := map[string]any{"schema": "ssh-cli.task.report.v1", "redacted": redacted, "markdown": report}
					if !redacted {
						result["taskId"] = id
					}
					return a.emit(result)
				}
				_, err = fmt.Fprint(a.Out, report)
				return err
			}
			f := audit.Filter{TaskID: id, Source: audit.SourceCLI, Hosts: a.Hosts, Groups: a.Groups, Env: a.Env}
			// Explicit allowlist. Never include the raw audit record in a handoff.
			type entry struct {
				ID         string `json:"id"`
				Time       string `json:"time"`
				Host       string `json:"host"`
				Env        string `json:"env"`
				Op         string `json:"op"`
				Status     string `json:"status"`
				DurationMS int64  `json:"durationMs"`
				ExitCode   *int   `json:"exitCode,omitempty"`
				Agent      bool   `json:"agentMode"`
			}
			ring := make([]entry, limit)
			total := 0
			counts := map[string]int{}
			err := audit.List(a.Dir, f, func(r audit.Record) error {
				ring[total%limit] = entry{r.ID, r.Time, r.Host, r.Env, r.Op, r.Status, r.DurationMS, r.ExitCode, r.AgentMode}
				counts[r.Status]++
				total++
				return nil
			})
			if err != nil {
				return err
			}
			rows := make([]entry, 0, min(total, limit))
			for i := max(0, total-limit); i < total; i++ {
				rows = append(rows, ring[i%limit])
			}
			// Snapshots record environment and host but not historical group membership.
			review := snapshot.TaskReview{Status: "group_filter_unsupported", Targets: []snapshot.TaskTarget{}}
			if len(a.Groups) == 0 {
				review = snapshot.ReviewTask(a.Dir, id, a.Hosts, a.Env)
			}
			if a.JSON {
				return a.emit(map[string]any{"schema": "ssh-cli.task.review.v1", "snapshotReview": review, "taskId": id, "total": total, "counts": counts, "truncated": total > limit, "records": rows, "fragment": "#investigations/" + id})
			}
			fmt.Fprintf(a.Out, "Task %s · %d audit records · showing last %d\n", id, total, len(rows))
			for _, r := range rows {
				fmt.Fprintf(a.Out, "%s  %s/%s  %s  %s  %dms\n", audit.DisplayTime(r.Time), r.Env, r.Host, r.Op, r.Status, r.DurationMS)
			}
			if review.Status != "ok" {
				fmt.Fprintln(a.Out, "Snapshots:", review.Status)
			} else {
				fmt.Fprintf(a.Out, "Snapshots: %d across %d targets\n", review.Total, len(review.Targets))
				for _, target := range review.Targets {
					fmt.Fprintf(a.Out, "  %s/%s  %s  %s  ", target.Env, target.Host, emptyDash(target.Service), target.Status)
					if target.Previous != nil {
						fmt.Fprintf(a.Out, "%s -> ", target.Previous.ID)
					}
					fmt.Fprint(a.Out, target.Latest.ID)
					for _, change := range []string{"recovered", "regressed", "increased", "decreased", "changed", "same", "unknown"} {
						if n := target.Changes[change]; n > 0 {
							fmt.Fprintf(a.Out, "  %s=%d", change, n)
						}
					}
					fmt.Fprintln(a.Out)
				}
			}
			return nil
		}}
	show.Flags().BoolVar(&redacted, "redact", false, "replace identifiers and omit timestamps from a Markdown report")
	show.Flags().BoolVar(&markdown, "markdown", false, "render a Markdown handoff from all matching local CLI audits and task snapshots")
	show.Flags().IntVar(&limit, "limit", 50, "return the last 1-200 records in chronological order; counts cover all matches")
	root.AddCommand(plan, show, a.taskListCmd(), a.taskFleetCmd())
	return root
}

func (a *App) taskListCmd() *cobra.Command {
	var q task.Query
	var since, until string
	cmd := &cobra.Command{Use: "list", Short: "Find recent tasks in local CLI audits and snapshots", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(a.Groups)+len(a.Tags) > 0 || q.Page < 1 || q.Size < 1 || q.Size > 100 {
				return exitcode.New(exitcode.Usage, "use a positive page, page size 1-100 and only -H or --env for scope")
			}
			if err := q.Window(since, until); err != nil {
				return exitcode.New(exitcode.Usage, "%s", err)
			}
			q.Hosts, q.Env, q.TaskID = a.Hosts, a.Env, a.TaskID
			p, err := task.Index(a.Dir, q)
			if err != nil {
				return err
			}
			if a.JSON {
				return a.emit(p)
			}
			fmt.Fprintf(a.Out, "Tasks: %d · page %d · snapshots: %s\n", p.Total, p.Page, p.SnapshotStatus)
			for _, t := range p.Tasks {
				fmt.Fprintf(a.Out, "%s  %s  %v  audits=%d non-ok=%d snapshots=%d pending=%d\n", t.LastAt.Format("2006-01-02 15:04Z"), t.TaskID, t.Hosts, t.Audits, t.Issues, t.Snapshots, t.Pending)
			}
			return nil
		}}
	cmd.Flags().StringVar(&since, "since", "", "include evidence since a timestamp, local date or duration ago (24h)")
	cmd.Flags().StringVar(&until, "until", "", "exclude evidence at or after this timestamp (a local date includes the entire day)")
	cmd.Flags().StringVar(&q.Search, "search", "", "match part of a task ID or host alias, ignoring case")
	cmd.Flags().BoolVar(&q.NeedsRetest, "needs-retest", false, "only tasks with at least one snapshot target lacking a comparable pair")
	cmd.Flags().BoolVar(&q.Issues, "issues", false, "only tasks with a non-ok CLI audit")
	cmd.Flags().IntVar(&q.Page, "page", 1, "page number, newest first")
	cmd.Flags().IntVar(&q.Size, "page-size", 20, "tasks per page (1-100)")
	return cmd
}

func (a *App) taskFleetCmd() *cobra.Command {
	var offset string
	var capture bool
	cmd := &cobra.Command{Use: "fleet <service> -H <alias> --env <env>", Short: "Plan one service investigation across 1-12 explicit hosts without connecting", Args: cobra.ExactArgs(1),
		Example: "  ssh-cli task fleet gateway -H web1,web2 --env test --file-offset +08:00 --agent-mode",
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(a.Groups)+len(a.Tags) > 0 {
				return exitcode.New(exitcode.Usage, "task fleet requires explicit -H aliases")
			}
			cfg, err := config.Load(a.Dir)
			if err != nil {
				return err
			}
			p, err := task.Fleet(cfg, a.Hosts, a.Env, args[0], offset, a.TaskID, capture)
			if err != nil {
				return exitcode.New(exitcode.Usage, "%s", err)
			}
			if a.JSON {
				return a.emit(p)
			}
			_, err = fmt.Fprint(a.Out, p.Text())
			return err
		}}
	cmd.Flags().BoolVar(&capture, "capture", false, "suggest snapshot take instead of status and diagnose (no execution)")
	cmd.Flags().StringVar(&offset, "file-offset", "+00:00", "UTC offset for unzoned log timestamps")
	return cmd
}
