package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/audit"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/exitcode"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/guard"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/metrics"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/snapshot"
)

func (a *App) snapshotCmd() *cobra.Command {
	root := &cobra.Command{Use: "snapshot", Short: "Capture bounded Linux measurements and compare two local samples"}
	var service, offset, listService string
	take := &cobra.Command{Use: "take -H <alias>", Short: "Read fixed metrics and optional registered service evidence, save locally", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if len(a.Hosts) != 1 || len(a.Groups) > 0 || len(a.Tags) > 0 || a.Insecure {
				return exitcode.New(exitcode.Usage, "snapshot take requires one explicit -H alias and verified host keys")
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
			s, err := a.captureSample(cmd.Context(), cfg, hosts[0], eff, service, offset)
			if err != nil {
				return err
			}
			if a.JSON {
				return a.emit(s.Report())
			}
			fmt.Fprintf(a.Out, "%s  %s/%s  %s  %s\n", s.ID, s.Env, s.Host, s.Service, s.At.Format(time.RFC3339))
			printSnapshotGaps(a.Out, "", s.Report())
			return nil
		}}
	take.Flags().StringVar(&service, "service", "", "also check this registered service")
	take.Flags().StringVar(&offset, "file-offset", "+00:00", "UTC offset for unzoned log timestamps")
	list := &cobra.Command{Use: "list", Short: "List local samples newest first, optionally filtered by host, service, environment or task", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if len(a.Hosts) > 1 || len(a.Groups) > 0 || len(a.Tags) > 0 {
			return exitcode.New(exitcode.Usage, "snapshot list supports at most one -H and no group or tag")
		}
		host := ""
		if len(a.Hosts) > 0 {
			host = a.Hosts[0]
		}
		items, err := snapshot.List(a.Dir, host, a.Env, listService, a.TaskID)
		if err != nil {
			return err
		}
		if a.JSON {
			return a.emit(map[string]any{"snapshots": items, "limit": snapshot.Limit})
		}
		for _, s := range items {
			fmt.Fprintf(a.Out, "%s  %s  %s/%s  %s  %s\n", s.ID, s.At.Format(time.RFC3339), s.Env, s.Host, s.Service, s.TaskID)
		}
		return nil
	}}
	list.Flags().StringVar(&listService, "service", "", "filter by exact service name")
	diff := &cobra.Command{Use: "diff <before-id> <after-id>", Short: "Compare local measurements without SSH", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		d, err := snapshot.Compare(a.Dir, args[0], args[1])
		if err != nil {
			return err
		}
		if a.JSON {
			return a.emit(d)
		}
		a.printDiff(d)
		return nil
	}}
	remove := &cobra.Command{Use: "remove <id>", Short: "Delete one local snapshot by exact ID", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if len(a.Hosts)+len(a.Groups)+len(a.Tags) > 0 || a.Env != "" || a.TaskID != "" {
			return exitcode.New(exitcode.Usage, "remove accepts only a snapshot ID, no selection filters")
		}
		if err := snapshot.Remove(a.Dir, args[0]); err != nil {
			return err
		}
		if a.JSON {
			return a.emit(map[string]string{"removed": args[0]})
		}
		fmt.Fprintln(a.Out, "removed", args[0])
		return nil
	}}
	root.AddCommand(take, list, diff, remove, a.snapshotPruneCmd(), a.snapshotHistoryCmd(false), a.snapshotHistoryCmd(true))
	return root
}

func printSnapshotGaps(out io.Writer, side string, report snapshot.Report) {
	for _, gap := range report.Gaps {
		fmt.Fprintf(out, "%s%s  %s  %s\n", side, gap.Metric, gap.Reason, gap.Next)
	}
}

func snapshotForUI(ctx context.Context, dir string, cfg *config.Config, h config.ResolvedHost, eff guard.Effective, service, offset, taskID string) (snapshot.Sample, error) {
	var warning bool
	app := &App{Dir: dir, TaskID: taskID, Out: io.Discard, Err: io.Discard, uiAuditWarning: &warning}
	return app.captureSample(ctx, cfg, h, eff, service, offset)
}

func (a *App) captureSample(ctx context.Context, cfg *config.Config, h config.ResolvedHost, eff guard.Effective, service, offset string) (result snapshot.Sample, failure error) {
	var empty snapshot.Sample
	stage := "preflight"
	var gaps []snapshot.Gap
	defer func() {
		if failure != nil {
			failure = &snapshot.CaptureFailure{Stage: stage, Gaps: gaps, Cause: failure}
		}
	}()
	if eff.NoDataOut {
		a.logDenial(a.auditMeta(audit.OpStatus, "snapshot take", "", ""), h, nil, "host policy prohibits data outflow")
		return empty, exitcode.New(exitcode.Denied, "noDataOutflow forbids snapshots")
	}
	loc := time.UTC
	var svc *config.Service
	if service != "" {
		if !config.ValidName(service) || h.Host.Services[service] == nil {
			return empty, exitcode.New(exitcode.Usage, "choose a registered service")
		}
		svc = h.Host.Services[service]
		var err error
		loc, err = logZone(offset)
		if err != nil {
			return empty, err
		}
	} else {
		offset = ""
	}
	stage = "storage_check"
	if err := snapshot.CanCapture(a.Dir); err != nil {
		return empty, err
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	op := a.queryCopy(ctx)
	op.uiAuditWarning = a.uiAuditWarning
	op.MaxLineBytes, op.MaxOutputBytes = 4096, 128<<10
	p := planned{host: h, eff: eff}
	s := snapshot.Sample{At: time.Now().UTC(), Host: h.Alias, Env: h.EnvName, TaskID: a.TaskID, Service: service, Offset: offset, Disks: map[string]int{}, Notes: []string{}}
	stage = "probe"
	if err := op.hostMeasurements(p, &s); err != nil {
		return empty, err
	}
	if svc != nil {
		unit := service
		if !strings.HasSuffix(unit, ".service") {
			unit += ".service"
		}
		report, _ := op.diagnoseService(p, service, unit, svc, loc, time.Now())
		serviceMeasurements(report, &s)
	}
	if err := ctx.Err(); err != nil {
		return empty, exitcode.New(exitcode.Connect, "snapshot interrupted: %s", err)
	}
	if op.uiAuditWarning != nil && *op.uiAuditWarning {
		stage = "audit"
		return empty, fmt.Errorf("audit unavailable, snapshot not saved")
	}
	if s.CPU == nil && s.Memory == nil && len(s.Disks) == 0 && s.State == "" && s.Listening == nil && s.Exceptions == nil {
		stage = "no_data"
		gaps = s.Report().Gaps
		return empty, exitcode.New(exitcode.Connect, "no usable measurements, snapshot not saved")
	}
	stage = "save"
	return snapshot.Save(a.Dir, snapshot.Scope(cfg, h, service), s)
}

// Keep only fixed categories. Remote stderr and diagnostic text are not
// snapshot metadata. An exit status of 127 alone does not prove a missing tool.
func noteProbe(s *snapshot.Sample, metric, reason string) {
	if reason == "" {
		return
	}
	code := metric + "_" + reason
	if !slices.Contains(s.Notes, code) {
		s.Notes = append(s.Notes, code)
	}
}

func noteEvidence(s *snapshot.Sample, metric string, e diagnoseEvidence) {
	switch e.Reason {
	case "query requires separate confirmation":
		noteProbe(s, metric, "confirmation_required")
	case "permission denied by remote account":
		noteProbe(s, metric, "permission_denied")
	case "query exited 127":
		noteProbe(s, metric, "exit_127")
	case "systemd unit not found":
		noteProbe(s, metric, "unit_not_found")
	case "systemd output was truncated":
		noteProbe(s, metric, "truncated")
	default:
		if e.Status == diagnoseBlocked {
			noteProbe(s, metric, "blocked")
		} else {
			noteProbe(s, metric, "unavailable")
		}
	}
}

func noteLogSource(s *snapshot.Sample, src diagnoseLog) {
	if src.Shared {
		noteProbe(s, "logs", "shared")
	}
	cov := src.Coverage
	switch {
	case src.Status == diagnoseBlocked || src.Status == diagnoseUnavailable:
		noteEvidence(s, "logs", src.diagnoseEvidence)
	case cov == nil:
		noteProbe(s, "logs", "unavailable")
	case cov.Truncated:
		noteProbe(s, "logs", "truncated")
	case !cov.CoversWindow:
		switch cov.Note {
		case scanNoteNoStamp:
			noteProbe(s, "logs", "no_timestamp")
		case scanNoteShort:
			noteProbe(s, "logs", "window_short")
		case scanNoteEarly:
			noteProbe(s, "logs", "window_early")
		default:
			noteProbe(s, "logs", "incomplete")
		}
	}
}

func (a *App) hostMeasurements(p planned, s *snapshot.Sample) error {
	const stat = "cat /proc/stat"
	names := map[string]string{stat: "cpu", "free -b": "memory", "df -P": "disk"}
	commands := []string{}
	meta := a.auditMeta(audit.OpStatus, "snapshot take", "", "")
	for _, cmd := range []string{stat, "free -b", "df -P", stat} {
		d := guard.DecideQuery(p.eff, cmd)
		if !d.Allowed || d.NeedsConfirm {
			if !d.Allowed {
				noteProbe(s, names[cmd], "blocked")
			} else {
				noteProbe(s, names[cmd], "confirmation_required")
			}
			a.logDenial(a.auditMeta(audit.OpStatus, cmd, "", ""), p.host, &d, "snapshot probe blocked or requires confirmation")
			continue
		}
		commands = append(commands, cmd)
	}
	if len(commands) == 0 && s.Service == "" {
		return exitcode.New(exitcode.Denied, "no eligible snapshot probes")
	}
	var stats []string
	if len(commands) > 0 {
		rows, err := a.runCommands(p, commands, 5*time.Second, false)
		if auditErr := a.auditQueries(meta, p, meta.started, rows, false); auditErr != nil {
			return auditErr
		}
		if err != nil {
			if len(rows) == 0 {
				_ = a.auditHost(meta, p, meta.started, exitcode.From(err), err, "snapshot unavailable")
			}
			return err
		}
		for _, r := range rows {
			if reason := probeFailure(r); reason != "" {
				noteEvidence(s, names[r.Command], diagnoseEvidence{diagnoseUnavailable, reason})
				continue
			}
			if r.Truncated {
				noteProbe(s, names[r.Command], "truncated")
				continue
			}
			if r.Outcome != "completed" {
				continue
			}
			switch r.Command {
			case stat:
				stats = append(stats, r.Stdout)
			case "free -b":
				if m, _, ok := metrics.ParseFree(r.Stdout); ok && m.Total > 0 && m.Used <= m.Total {
					s.Memory = m.Percent
				}
			case "df -P":
				for _, disk := range metrics.ParseDF(r.Stdout) {
					mount := disk.Mount
					if len(mount) > 256 || !strings.HasPrefix(mount, "/") || strings.IndexFunc(mount, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 || !strings.HasSuffix(disk.Percent, "%") {
						continue
					}
					if n, err := strconv.Atoi(strings.TrimSuffix(disk.Percent, "%")); err == nil && n >= 0 && n <= 100 {
						s.Disks[mount] = n
					}
				}
			}
		}
	}
	if len(stats) == 2 {
		if cpu, ok := metrics.CPUPercent(stats[0], stats[1]); ok {
			s.CPU = &cpu
		}
	}
	if s.CPU == nil {
		noteProbe(s, "cpu", "unavailable")
	}
	if s.Memory == nil {
		noteProbe(s, "memory", "unavailable")
	}
	if len(s.Disks) == 0 {
		noteProbe(s, "disk", "unavailable")
	}
	return nil
}

func serviceMeasurements(r diagnoseReport, s *snapshot.Sample) {
	if r.Systemd.State != nil && r.Systemd.Status == diagnoseObserved {
		s.State = r.Systemd.State.ActiveState
	} else {
		noteProbe(s, "systemd", r.Systemd.Status)
		noteEvidence(s, "systemd", r.Systemd.diagnoseEvidence)
	}
	s.Port = r.Port.Number
	if r.Port.Status == diagnoseObserved {
		s.Listening = r.Port.Listening
	} else if s.Port > 0 {
		noteProbe(s, "port", r.Port.Status)
		noteEvidence(s, "port", r.Port.diagnoseEvidence)
	}
	s.Sources = len(r.Logs.Sources)
	if s.Sources == 0 {
		return
	}
	total := 0
	for _, src := range r.Logs.Sources {
		if src.Status != diagnoseObserved || src.Shared || src.Coverage == nil || !src.Coverage.CoversWindow || src.Coverage.Truncated {
			noteLogSource(s, src)
			continue
		}
		s.Covered++
		total += src.Coverage.Matches
	}
	if s.Covered == s.Sources {
		s.Exceptions = &total
	} else {
		noteProbe(s, "logs", "incomplete")
	}
}
