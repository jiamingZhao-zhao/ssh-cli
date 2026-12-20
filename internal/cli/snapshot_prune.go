package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/exitcode"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/snapshot"
)

func (a *App) snapshotPruneCmd() *cobra.Command {
	var rule snapshot.Retention
	var token string
	cmd := &cobra.Command{Use: "prune", Short: "Preview old local snapshots, or apply the exact reviewed selection", Args: cobra.NoArgs,
		Example: "  ssh-cli snapshot prune --older-than-days 30 --keep 3 --json",
		RunE: func(cmd *cobra.Command, args []string) error {
			rule.Env, rule.TaskID = a.Env, a.TaskID
			if len(a.Hosts) == 1 {
				rule.Host = a.Hosts[0]
			}
			if len(a.Hosts) > 1 || len(a.Groups)+len(a.Tags) > 0 || !rule.Valid() || cmd.Flags().Changed("apply") && token == "" {
				return exitcode.New(exitcode.Usage, "choose at most one host, 1-3650 days, keep 2-200, and use --apply only with a preview token")
			}
			var p snapshot.PrunePlan
			var err error
			if token == "" {
				p, err = snapshot.PreviewPrune(a.Dir, rule)
			} else {
				p, err = snapshot.ApplyPrune(a.Dir, rule, token)
			}
			if err != nil {
				return err
			}
			if a.JSON {
				return a.emit(p)
			}
			for _, s := range p.Candidates {
				fmt.Fprintf(a.Out, "%s  %s  %s/%s  %s  %s\n", s.ID, s.At.UTC().Format("2006-01-02 15:04Z"), s.Env, s.Host, emptyDash(s.Service), emptyDash(s.TaskID))
			}
			action := "Preview only"
			if p.Applied {
				action = "Removed"
			}
			fmt.Fprintf(a.Out, "%s · %d of %d · remaining %d\n", action, len(p.Candidates), p.Total, p.Remaining)
			if p.Token != "" {
				fmt.Fprintf(a.Out, "After verifying all IDs, repeat with the same options and --apply %s (permanent)\n", p.Token)
			}
			return nil
		}}
	cmd.Flags().IntVar(&rule.Days, "older-than-days", 30, "only samples older than this many 24-hour periods (1-3650)")
	cmd.Flags().IntVar(&rule.Keep, "keep", 2, "minimum retained per task, host, environment and service (2-200)")
	cmd.Flags().StringVar(&rule.Service, "service", "", "exact service name")
	cmd.Flags().BoolVar(&rule.HostOnly, "host-only", false, "only samples without a service")
	cmd.Flags().StringVar(&token, "apply", "", "permanently remove the exact preview using its token")
	return cmd
}
