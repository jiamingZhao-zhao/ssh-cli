package cli

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/audit"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/exitcode"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/guard"
)

type serviceReceipt struct {
	OperationOutcome string                  `json:"operationOutcome"`
	RemoteExitCode   *int                    `json:"remoteExitCode,omitempty"`
	State            *systemdServiceSnapshot `json:"state,omitempty"`
	UnverifiedReason string                  `json:"unverifiedReason,omitempty"`
}

type systemdServiceSnapshot struct {
	LoadState   string `json:"loadState"`
	ActiveState string `json:"activeState"`
	SubState    string `json:"subState"`
	MainPID     uint64 `json:"mainPid"`
}

const serviceReceiptProbePrefix = "systemctl show --no-pager --all --property=LoadState,ActiveState,SubState,MainPID -- "

func (a *App) collectServiceReceipt(p planned, unit string, outputs []commandOutput, runErr error, timeout time.Duration) serviceReceipt {
	r := serviceReceipt{OperationOutcome: "unknown", UnverifiedReason: "operation completion not confirmed"}
	if len(outputs) == 0 || outputs[0].Outcome == "not_started" {
		r.OperationOutcome, r.UnverifiedReason = "not_started", "operation did not start"
		return r
	}
	if runErr != nil || outputs[0].Outcome != "completed" || outputs[0].ExitCode < 0 {
		return r
	}
	r.OperationOutcome, r.RemoteExitCode = "completed", &outputs[0].ExitCode
	if p.eff.NoDataOut {
		r.UnverifiedReason = "host policy prohibits data outflow"
		return r
	}
	probe := serviceReceiptProbePrefix + unit
	meta := a.auditMeta(audit.OpService, probe, "", "")
	p.dec = guard.Merge(guard.DecideService(p.eff, "status"), guard.Decide(p.eff, probe))
	if !p.dec.Allowed || p.dec.NeedsConfirm {
		r.UnverifiedReason = "state query denied by policy or requires separate confirmation"
		a.logDenial(meta, p.host, &p.dec, "")
		return r
	}

	start := time.Now()
	rows, err := a.runCommands(p, []string{probe}, min(timeout, 5*time.Second), false)
	switch {
	case err != nil || len(rows) != 1:
		r.UnverifiedReason = "state query did not report completion"
		if err == nil {
			err = exitcode.New(exitcode.Connect, "%s", r.UnverifiedReason)
		}
	case rows[0].ExitCode != 0:
		r.UnverifiedReason = fmt.Sprintf("state query exited %d", rows[0].ExitCode)
	case rows[0].Truncated:
		r.UnverifiedReason = "state query output was truncated"
	default:
		r.State, r.UnverifiedReason = parseSystemdServiceSnapshot(rows[0].Stdout)
	}
	code := exitcode.From(err)
	if err == nil {
		code = rows[0].ExitCode
	}
	summary := r.UnverifiedReason
	if r.State != nil {
		summary = r.State.String()
	}
	if auditErr := a.auditHost(meta, p, start, code, err, summary); auditErr != nil {
		r.State, r.UnverifiedReason = nil, "could not audit state query"
	}
	return r
}

var systemdStateToken = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

func parseSystemdServiceSnapshot(raw string) (*systemdServiceSnapshot, string) {
	const invalid = "incomplete or invalid systemd state"
	values := make(map[string]string, 4)
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		key, value, ok := strings.Cut(strings.TrimSuffix(line, "\r"), "=")
		switch key {
		case "LoadState", "ActiveState", "SubState", "MainPID":
			if _, dup := values[key]; !ok || dup {
				return nil, invalid
			}
			values[key] = value
		default:
			return nil, invalid
		}
	}
	load, active, sub := values["LoadState"], values["ActiveState"], values["SubState"]
	pid, err := strconv.ParseUint(values["MainPID"], 10, 32)
	if load == "not-found" {
		return nil, "systemd unit not found"
	}
	if err != nil || !systemdStateToken.MatchString(load) || !systemdStateToken.MatchString(active) || !systemdStateToken.MatchString(sub) {
		return nil, invalid
	}
	return &systemdServiceSnapshot{LoadState: load, ActiveState: active, SubState: sub, MainPID: pid}, ""
}

func (s systemdServiceSnapshot) String() string {
	return fmt.Sprintf("LoadState=%s ActiveState=%s SubState=%s MainPID=%d", s.LoadState, s.ActiveState, s.SubState, s.MainPID)
}

func (r serviceReceipt) String() string {
	operation := "outcome unknown"
	switch r.OperationOutcome {
	case "completed":
		operation = fmt.Sprintf("remote exit code %d", *r.RemoteExitCode)
	case "not_started":
		operation = "not started"
	}
	state := "unverified (" + r.UnverifiedReason + ")"
	if r.State != nil {
		state = r.State.String()
	}
	return "Operation: " + operation + "\nService state: " + state
}
