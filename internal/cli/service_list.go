package cli

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/exitcode"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/snapshot"
)

func (a *App) serviceListCmd() *cobra.Command {
	var query, peer string
	var port, page, size int
	var attention bool
	cmd := &cobra.Command{Use: "list", Short: "Find registered services across inventory without SSH", Args: cobra.NoArgs,
		Example: "  ssh-cli service list --search gateway --env test --agent-mode",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if peer != "" && !config.ValidName(peer) {
				return exitcode.New(exitcode.Usage, "provide an exact registered service name")
			}
			if port < 0 || port > 65535 || page < 1 || size < 1 || size > 200 {
				return exitcode.New(exitcode.Usage, "use port 0..65535, page >= 1 and page-size 1..200")
			}
			cfg, err := config.Load(a.Dir)
			if err != nil {
				return err
			}
			type row struct {
				config.ServiceInfo
				Host  string `json:"host"`
				Group string `json:"group"`
				Env   string `json:"env"`
			}
			items := []row{}
			q := strings.ToLower(strings.TrimSpace(query))
			for alias, h := range cfg.Index() {
				if h.Host == nil || a.Env != "" && h.EnvName != a.Env || len(a.Hosts) > 0 && !containsText(a.Hosts, alias) || len(a.Groups) > 0 && !containsText(a.Groups, h.Group) || len(a.Tags) > 0 && !overlapText(a.Tags, h.Host.Tags) {
					continue
				}
				for _, v := range h.Host.ServiceIndex() {
					if peer != "" && !containsText(v.PortPeers, peer) && !containsText(v.LogPeers, peer) {
						continue
					}
					if port != 0 && v.Port != port || attention && v.Port != 0 && v.Logs > 0 && v.SharedLogs == 0 && !v.SharedPort {
						continue
					}
					if q != "" && !strings.Contains(strings.ToLower(strings.Join([]string{v.Name, alias, h.Group, h.EnvName}, " ")), q) {
						continue
					}
					items = append(items, row{v, alias, h.Group, h.EnvName})
				}
			}
			sort.Slice(items, func(i, j int) bool {
				if items[i].Name != items[j].Name {
					return items[i].Name < items[j].Name
				}
				return items[i].Host < items[j].Host
			})
			total := len(items)
			start := total
			if page-1 <= total/size {
				start = (page - 1) * size
			}
			items = items[start:min(total, start+size)]
			if a.JSON {
				return a.emit(map[string]any{"schema": "ssh-cli.services.v1", "services": items, "total": total, "page": page, "pageSize": size, "hasMore": start+len(items) < total})
			}
			rows := [][]string{}
			for _, v := range items {
				p := "-"
				if v.Port > 0 {
					p = fmt.Sprint(v.Port)
				}
				rows = append(rows, []string{v.Name, v.Host, v.Env, v.Group, p, fmt.Sprint(v.Logs), emptyDash(strings.Join(v.LogPeers, ",")), emptyDash(strings.Join(v.PortPeers, ","))})
			}
			a.table([]string{"SERVICE", "HOST", "ENV", "GROUP", "PORT", "LOGS", "LOG PEERS", "PORT PEERS"}, rows)
			fmt.Fprintf(a.Out, "page %d, %d of %d registrations\n", page, len(items), total)
			return nil
		}}
	cmd.Flags().StringVar(&peer, "shared-with", "", "find other services sharing a port or log with this exact service on the same host")
	cmd.Flags().StringVar(&query, "search", "", "match service, host, group or environment")
	cmd.Flags().IntVar(&port, "port", 0, "exact registered TCP port (0 = all)")
	cmd.Flags().BoolVar(&attention, "attention", false, "only missing port/logs or shared port/logs")
	cmd.Flags().IntVar(&page, "page", 1, "page number")
	cmd.Flags().IntVar(&size, "page-size", 50, "items per page (1..200)")
	return cmd
}

func (a *App) serviceCoverageCmd() *cobra.Command {
	var q snapshot.CoverageQuery
	cmd := &cobra.Command{Use: "coverage", Short: "Check registered services against recent local snapshots without SSH", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(a.Groups)+len(a.Tags) > 0 || a.TaskID != "" || q.MaxAge < time.Second || q.Page < 1 || q.Size < 1 || q.Size > 100 || q.Service != "" && !config.ValidName(q.Service) {
				return exitcode.New(exitcode.Usage, "use -H, --env or --service, age >= 1s, page >= 1 and page size 1-100")
			}
			cfg, err := config.Load(a.Dir)
			if err != nil {
				return err
			}
			q.Hosts, q.Env = a.Hosts, a.Env
			p, err := snapshot.Coverage(a.Dir, cfg, q, time.Now())
			if err != nil {
				return err
			}
			if a.JSON {
				return a.emit(p)
			}
			var rows [][]string
			for _, r := range p.Rows {
				last := "-"
				if r.Last != nil {
					last = r.Last.At.Format(time.RFC3339)
				}
				rows = append(rows, []string{r.Service, r.Host, r.Env, r.Status, last, emptyDash(strings.Join(r.Signals, ","))})
			}
			a.table([]string{"SERVICE", "HOST", "ENV", "EVIDENCE", "LAST", "SIGNALS"}, rows)
			fmt.Fprintf(a.Out, "Local evidence only · page %d · %d matches\n", p.Page, p.Total)
			return nil
		}}
	cmd.Flags().DurationVar(&q.MaxAge, "max-age", 24*time.Hour, "maximum observation age")
	cmd.Flags().BoolVar(&q.Attention, "attention", false, "only missing, outdated, incompatible or flagged observations")
	cmd.Flags().StringVar(&q.Service, "service", "", "exact service name")
	cmd.Flags().IntVar(&q.Page, "page", 1, "page number")
	cmd.Flags().IntVar(&q.Size, "page-size", 50, "services per page (1-100)")
	return cmd
}
