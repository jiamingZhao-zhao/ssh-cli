package cli

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/exitcode"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/snapshot"
)

func (a *App) snapshotHistoryCmd(trend bool) *cobra.Command {
	var q snapshot.Selection
	var limit int
	cmd := &cobra.Command{Use: "latest -H <alias> --env <env>", Short: "Compare the newest local snapshot pair for an exact target", Args: cobra.NoArgs}
	if trend {
		cmd.Use = "trend -H <alias> --env <env>"
		cmd.Short = "Review a bounded series of comparable local measurements"
		cmd.Flags().IntVar(&limit, "limit", 12, "maximum samples (2-50)")
	}
	cmd.Flags().StringVar(&q.Anchor, "anchor", "", "use this exact snapshot ID as the endpoint instead of target flags")
	cmd.Flags().StringVar(&q.Service, "service", "", "registered service (default host resources only)")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if len(a.Tags)+len(a.Groups) > 0 || q.Anchor == "" && (len(a.Hosts) != 1 || a.Env == "") || q.Anchor != "" && (len(a.Hosts) > 0 || a.Env != "" || a.TaskID != "" || q.Service != "") || trend && (limit < 2 || limit > 50) {
			return exitcode.New(exitcode.Usage, "use one -H and --env, or --anchor alone; trend limit must be 2-50")
		}
		if q.Anchor == "" {
			q.Host, q.Env, q.TaskID = a.Hosts[0], a.Env, a.TaskID
		}
		if !trend {
			latest, err := snapshot.LatestPair(a.Dir, q)
			if err != nil {
				return err
			}
			if a.JSON {
				return a.emit(latest)
			}
			fmt.Fprintf(a.Out, "Comparison: %s\n", latest.Status)
			if latest.Latest != nil {
				fmt.Fprintf(a.Out, "Latest: %s\n", latest.Latest.ID)
			}
			if latest.Diff != nil {
				a.printDiff(*latest.Diff)
			}
			return nil
		}
		series, err := snapshot.Trend(a.Dir, q, limit)
		if err != nil {
			return err
		}
		if a.JSON {
			return a.emit(series)
		}
		fmt.Fprintf(a.Out, "Samples: %d · boundary: %s\n", len(series.Points), series.Stop)
		for _, p := range series.Points {
			fmt.Fprintf(a.Out, "%s  %s  cpu%%=%s memory%%=%s maxDisk%%=%s exceptions15m=%s listening=%s\n", p.At.Format(time.RFC3339), p.ID, pointText(p.CPU), pointText(p.Memory), pointText(p.PeakDisk), pointText(p.Exceptions), pointText(p.Listening))
		}
		return nil
	}
	return cmd
}
func pointText[T any](p *T) string {
	if p == nil {
		return "?"
	}
	return fmt.Sprint(*p)
}

func (a *App) printDiff(d snapshot.Diff) {
	for _, row := range d.Rows {
		fmt.Fprintf(a.Out, "%-22s %12s -> %-12s  %s\n", row.Metric, emptyDash(row.Before), emptyDash(row.After), row.Change)
	}
	printSnapshotGaps(a.Out, "before ", d.Before)
	printSnapshotGaps(a.Out, "after ", d.After)
}
