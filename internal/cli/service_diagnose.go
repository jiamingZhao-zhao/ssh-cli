package cli

import (
	"context"
	"fmt"
	"io"
	"path"
	"strings"
	"time"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/audit"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/exitcode"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/guard"
)

const (
	diagnoseObserved    = "observed"
	diagnosePartial     = "partial"
	diagnoseUnavailable = "unavailable"
	diagnoseBlocked     = "blocked"
	diagnoseMissing     = "not_configured"
)

type diagnoseEvidence struct {
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

type diagnoseLog struct {
	diagnoseEvidence
	Path     string          `json:"path"`
	Shared   bool            `json:"shared,omitempty"`
	Coverage *logCoverage    `json:"coverage,omitempty"`
	Latest   *exceptionGroup `json:"latestException,omitempty"`
}

type diagnoseReport struct {
	AuditWarning bool   `json:"auditWarning,omitempty"`
	Host         string `json:"host"`
	Env          string `json:"env"`
	Service      string `json:"service"`
	Unit         string `json:"unit"`
	Registered   bool   `json:"registered"`
	Systemd      struct {
		diagnoseEvidence
		State *systemdServiceSnapshot `json:"state,omitempty"`
	} `json:"systemd"`
	Port struct {
		diagnoseEvidence
		Number    int   `json:"number,omitempty"`
		Listening *bool `json:"listening,omitempty"`
	} `json:"port"`
	Logs struct {
		diagnoseEvidence
		From    string        `json:"from"`
		Until   string        `json:"until"`
		Sources []diagnoseLog `json:"sources,omitempty"`
	} `json:"logs"`
}

func (a *App) serviceDiagnoseCmd() *cobra.Command {
	var unit, offset string
	cmd := &cobra.Command{
		Use:     "diagnose <name>",
		Short:   "Read systemd state, the registered TCP port and recent registered logs",
		Example: "  ssh-cli service diagnose -H demo-host --env preprod gateway --file-offset +08:00",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if !config.ValidName(name) {
				return exitcode.New(exitcode.Usage, "invalid service name %q", name)
			}
			loc, err := logZone(offset)
			if err != nil {
				return err
			}
			cfg, hosts, err := a.loadSelection()
			if err != nil {
				a.auditSelectionError(a.auditMeta(audit.OpService, "service diagnose", "", ""), hosts, err)
				return err
			}
			if len(hosts) != 1 {
				return exitcode.New(exitcode.Usage, "service diagnose requires exactly one selected host")
			}
			host := hosts[0]
			key, svc, registered := lookupService(host.Host, name)
			if registered {
				name = key
			}
			u := unit
			if u == "" {
				u = name
				if !strings.HasSuffix(u, ".service") {
					u += ".service"
				}
			}
			if !logName.MatchString(u) || !strings.HasSuffix(u, ".service") || strings.HasSuffix(u, "@.service") {
				return exitcode.New(exitcode.Usage, "provide one explicit systemd .service unit")
			}
			eff, err := guard.Resolve(cfg, host, false)
			if err != nil {
				return exitcode.New(exitcode.Usage, "%s", err)
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
			defer cancel()
			copy := a.queryCopy(ctx)
			copy.MaxLineBytes = diagnoseLimit(copy.MaxLineBytes, 4096)
			copy.MaxOutputBytes = diagnoseLimit(copy.MaxOutputBytes, 128<<10)
			r, code := copy.diagnoseService(planned{host: host, eff: eff}, name, u, svc, loc, time.Now())
			if a.JSON {
				if err := a.emit(r); err != nil {
					return err
				}
			} else {
				fmt.Fprint(a.Out, r.text())
			}
			if code != exitcode.OK {
				return exitcode.Silent(code)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&unit, "unit", "", "explicit systemd .service unit if different from the registered name")
	cmd.Flags().StringVar(&offset, "file-offset", "+00:00", "UTC offset for file timestamps without a zone")
	return cmd
}

// UI requests have isolated state. Only the configured service name (or an
// explicit unit stem) and log timestamp offset come from the browser.
func diagnoseForUI(ctx context.Context, dir string, host config.ResolvedHost, eff guard.Effective, name, offset string) (any, error) {
	loc, err := logZone(offset)
	if err != nil {
		return nil, err
	}
	key, svc, registered := lookupService(host.Host, name)
	if registered {
		name = key
	}
	unit := name
	if !strings.HasSuffix(unit, ".service") {
		unit += ".service"
	}
	if !config.ValidName(name) || !logName.MatchString(unit) || strings.HasSuffix(unit, "@.service") {
		return nil, fmt.Errorf("invalid systemd service name")
	}
	var auditWarning bool
	app := &App{Dir: dir, OperationContext: ctx, uiAuditWarning: &auditWarning, MaxLineBytes: 4096, MaxOutputBytes: 128 << 10, Out: io.Discard, Err: io.Discard}
	report, _ := app.diagnoseService(planned{host: host, eff: eff}, name, unit, svc, loc, time.Now())
	report.AuditWarning = auditWarning
	return report, nil
}

func diagnoseLimit(value, maximum int) int {
	if value <= 0 || value > maximum {
		return maximum
	}
	return value
}

// Each fixed query is admitted and audited independently. An unavailable
// probe must not turn into an empty result or suppress unrelated evidence.
func (a *App) diagnoseProbe(p planned, command string, systemd bool) (commandOutput, diagnoseEvidence, int) {
	if a.OperationContext != nil && a.OperationContext.Err() != nil {
		return commandOutput{}, diagnoseEvidence{diagnoseUnavailable, "diagnosis interrupted"}, exitcode.Connect
	}
	meta := a.auditMeta(audit.OpService, command, "", "")
	if systemd {
		// Exact fixed systemctl show command, using the same status capability
		// and command gate as service --receipt. No allow-list is changed.
		p.dec = guard.Merge(guard.DecideService(p.eff, "status"), guard.Decide(p.eff, command))
	} else {
		p.dec = guard.DecideQuery(p.eff, command)
	}
	reason := ""
	switch {
	case p.eff.NoDataOut:
		reason = "host policy prohibits data outflow"
	case !p.dec.Allowed:
		reason = "query denied by policy"
	case p.dec.NeedsConfirm:
		reason = "query requires separate confirmation"
	}
	if reason != "" {
		a.logDenial(meta, p.host, &p.dec, reason)
		return commandOutput{}, diagnoseEvidence{diagnoseBlocked, reason}, exitcode.Denied
	}
	started := time.Now()
	rows, err := a.runCommands(p, []string{command}, 5*time.Second, false)
	if err != nil || len(rows) != 1 {
		if err == nil {
			err = exitcode.New(exitcode.Connect, "query did not complete")
		}
		// Do not emit or audit remote output or transport response text.
		c := exitcode.From(err)
		if c < exitcode.Connect {
			c = exitcode.Connect
		}
		failure := exitcode.New(c, "query did not complete")
		_ = a.auditHost(meta, p, started, c, failure, failure.Error())
		return commandOutput{}, diagnoseEvidence{diagnoseUnavailable, failure.Error()}, c
	}
	row := rows[0]
	reason = probeFailure(row)
	if err := a.auditHost(meta, p, started, row.ExitCode, nil, reason); err != nil {
		return commandOutput{}, diagnoseEvidence{diagnoseUnavailable, "could not audit query"}, exitcode.From(err)
	}
	if reason != "" {
		return commandOutput{}, diagnoseEvidence{diagnoseUnavailable, reason}, exitcode.Connect
	}
	return row, diagnoseEvidence{Status: diagnoseObserved}, exitcode.OK
}

func probeFailure(row commandOutput) string {
	reason := ""
	switch {
	case strings.Contains(strings.ToLower(row.Stderr), "permission denied"), strings.Contains(strings.ToLower(row.Stderr), "operation not permitted"):
		reason = "permission denied by remote account"
	case row.ExitCode != 0:
		reason = fmt.Sprintf("query exited %d", row.ExitCode)
	case row.Stderr != "":
		reason = "query reported a warning or error on stderr"
	}
	return reason
}

func (a *App) diagnoseService(p planned, name, unit string, svc *config.Service, loc *time.Location, now time.Time) (diagnoseReport, int) {
	r := diagnoseReport{Host: p.host.Alias, Env: p.host.EnvName, Service: name, Unit: unit, Registered: svc != nil}
	start := now.Add(-15 * time.Minute)
	r.Logs.From, r.Logs.Until = formatLogTime(start, time.UTC), formatLogTime(now, time.UTC)
	row, state, code := a.diagnoseProbe(p, serviceReceiptProbePrefix+unit, true)
	r.Systemd.diagnoseEvidence = state
	if state.Status == diagnoseObserved {
		var reason string
		if row.Truncated {
			reason = "systemd output was truncated"
		} else {
			r.Systemd.State, reason = parseSystemdServiceSnapshot(row.Stdout)
		}
		if reason != "" {
			r.Systemd.diagnoseEvidence = diagnoseEvidence{diagnoseUnavailable, reason}
			code = preferCode(code, exitcode.Connect)
		}
	}
	r.Port.diagnoseEvidence = diagnoseEvidence{diagnoseMissing, "no TCP port registered"}
	if svc != nil && svc.Port > 0 {
		r.Port.Number = svc.Port
		row, evidence, probeCode := a.diagnoseProbe(p, diagnosePortCommand(svc.Port), false)
		r.Port.diagnoseEvidence = evidence
		code = preferCode(code, probeCode)
		if evidence.Status == diagnoseObserved {
			listening, valid := diagnoseTCPListening(row.Stdout, svc.Port)
			if !valid || row.Truncated {
				r.Port.diagnoseEvidence = diagnoseEvidence{diagnoseUnavailable, "socket output incomplete or unrecognized"}
				code = preferCode(code, exitcode.Connect)
			} else {
				r.Port.Listening = &listening
			}
		}
	}
	r.Logs.diagnoseEvidence = diagnoseEvidence{diagnoseMissing, "no log path registered"}
	if svc == nil || len(svc.Logs) == 0 {
		return r, code
	}
	r.Logs.diagnoseEvidence = diagnoseEvidence{Status: diagnoseObserved}
	readCount, blockedCount := 0, 0
	for _, file := range svc.UniqueLogs() {
		src := diagnoseLog{Path: file, Shared: diagnoseSharedLog(p.host.Host, name, file)}
		command, err := logSnapshotCommand(file, "", "", "", "", "", 500, now)
		if err != nil {
			src.diagnoseEvidence = diagnoseEvidence{diagnoseUnavailable, "invalid registered log path"}
			code = preferCode(code, exitcode.Usage)
		} else {
			row, evidence, probeCode := a.diagnoseProbe(p, command, false)
			src.diagnoseEvidence = evidence
			code = preferCode(code, probeCode)
			if evidence.Status == diagnoseObserved {
				readCount++
				src.summarize(row, name, serviceNames(p.host.Host, name), loc, start, now)
			}
		}
		if src.Status == diagnoseBlocked {
			blockedCount++
		}
		if src.Status != diagnoseObserved || src.Shared {
			r.Logs.diagnoseEvidence = diagnoseEvidence{diagnosePartial, "one or more sources have incomplete or unattributed evidence"}
		}
		r.Logs.Sources = append(r.Logs.Sources, src)
	}
	if readCount == 0 {
		r.Logs.diagnoseEvidence = diagnoseEvidence{diagnoseUnavailable, "no registered source could be read"}
		if blockedCount == len(r.Logs.Sources) {
			r.Logs.diagnoseEvidence = diagnoseEvidence{diagnoseBlocked, "all registered sources blocked by policy"}
		}
	}
	return r, code
}

func diagnosePortCommand(port int) string {
	return fmt.Sprintf("ss -H -ltn 'sport = :%d'", port)
}

func diagnoseTCPListening(stdout string, port int) (bool, bool) {
	found := false
	for _, line := range strings.Split(stdout, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if fields[0] != "LISTEN" || listenPort(fields) == 0 {
			return false, false
		}
		if listenPort(fields) == port {
			found = true
		}
	}
	return found, true
}

func diagnoseSharedLog(host *config.Host, name, file string) bool {
	for other, svc := range host.Services {
		if strings.EqualFold(other, name) || svc == nil {
			continue
		}
		for _, otherFile := range svc.Logs {
			if path.Clean(file) == path.Clean(otherFile) {
				return true
			}
		}
	}
	return false
}

func (s *diagnoseLog) summarize(row commandOutput, name string, names []string, loc *time.Location, start, end time.Time) {
	w := &logOutput{dst: io.Discard, opts: logOutputOptions{
		redact: true, summary: true, zone: loc, since: start, until: end, serviceNames: names,
	}}
	if row.Truncated {
		s.diagnoseEvidence = diagnoseEvidence{diagnosePartial, "log output was truncated; exception summary omitted"}
		s.Coverage = &logCoverage{
			RequestedSince: formatLogTime(start, loc), RequestedUntil: formatLogTime(end, loc),
			Truncated: true, Note: s.Reason,
		}
		return
	}
	_, _ = w.Write([]byte(audit.Scrub(row.Stdout)))
	w.finish(true)
	cov := w.coverage(row.Truncated)
	s.Coverage = &cov
	switch {
	case !cov.CoversWindow:
		s.diagnoseEvidence = diagnoseEvidence{diagnosePartial, cov.Note}
	case s.Shared:
		s.diagnoseEvidence = diagnoseEvidence{diagnosePartial, "shared file; only attributed exceptions are shown"}
	}
	for _, group := range w.groups {
		if s.Shared && !strings.EqualFold(group.Owner, name) {
			continue
		}
		// Never emit raw log lines, trace IDs or active terminal controls.
		group.TraceID = ""
		group.Root = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
				return -1
			}
			return r
		}, audit.Scrub(group.Root))
		s.Latest = &group
		break
	}
}

func (r diagnoseReport) text() string {
	var out strings.Builder
	fmt.Fprintf(&out, "Service %s (%s) on %s [%s]\n", r.Service, r.Unit, r.Host, r.Env)
	fmt.Fprintf(&out, "  Systemd: %s", r.Systemd.Status)
	if r.Systemd.State != nil {
		fmt.Fprintf(&out, " (%s)", r.Systemd.State)
	} else if r.Systemd.Reason != "" {
		fmt.Fprintf(&out, " (%s)", r.Systemd.Reason)
	}
	fmt.Fprintf(&out, "\n  TCP port")
	if r.Port.Number != 0 {
		fmt.Fprintf(&out, " %d", r.Port.Number)
	}
	if r.Port.Listening != nil {
		if *r.Port.Listening {
			fmt.Fprintln(&out, ": listening (owner not checked)")
		} else {
			fmt.Fprintln(&out, ": not listening")
		}
	} else {
		fmt.Fprintf(&out, ": %s (%s)\n", r.Port.Status, r.Port.Reason)
	}
	fmt.Fprintf(&out, "  Logs (last 15m): %s", r.Logs.Status)
	if r.Logs.Reason != "" {
		fmt.Fprintf(&out, " (%s)", r.Logs.Reason)
	}
	fmt.Fprintln(&out)
	for _, src := range r.Logs.Sources {
		fmt.Fprintf(&out, "    %s: %s", src.Path, src.Status)
		if src.Reason != "" {
			fmt.Fprintf(&out, " (%s)", src.Reason)
		}
		fmt.Fprintln(&out)
		if src.Latest != nil {
			fmt.Fprintf(&out, "      Latest match %s: %s\n", src.Latest.Last, src.Latest.Root)
		}
	}
	return out.String()
}
