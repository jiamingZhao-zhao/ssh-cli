package cli

import (
	"encoding/json"
	"net"
	"strings"
	"testing"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/exitcode"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/sshtest"
)

const receiptFixtureState = "MainPID=0\nLoadState=loaded\nActiveState=failed\nSubState=failed\n"

func TestServiceReceiptSnapshot(t *testing.T) {
	state, reason := parseSystemdServiceSnapshot(strings.ReplaceAll(receiptFixtureState, "\n", "\r\n"))
	if reason != "" || state == nil || state.ActiveState != "failed" || state.MainPID != 0 {
		t.Fatalf("snapshot=%+v reason=%q", state, reason)
	}
	for _, raw := range []string{
		"", "ActiveState=active\n", receiptFixtureState + "MainPID=5\n",
		strings.Replace(receiptFixtureState, "MainPID=0", "MainPID=-1", 1),
		strings.Replace(receiptFixtureState, "LoadState=loaded", "LoadState=not-found", 1),
		strings.Replace(receiptFixtureState, "SubState=failed", "SubState=\x1b[2J", 1),
	} {
		if state, reason := parseSystemdServiceSnapshot(raw); state != nil || reason == "" {
			t.Fatalf("accepted %q: %+v / %s", raw, state, reason)
		}
	}
}

func TestServiceReceiptCLI(t *testing.T) {
	oldTTY := ttyCheck
	ttyCheck = func() bool { return false }
	t.Cleanup(func() { ttyCheck = oldTTY })

	const unit = "fixture.service"
	const write = "systemctl stop " + unit
	const probe = serviceReceiptProbePrefix + unit
	for _, tc := range []struct {
		name           string
		actionExit     int
		probeExit      int
		probeOutput    string
		confirmFixture bool
		denyProbe      bool
		confirmProbe   bool
		noDataOut      bool
		invalidArgs    []string
		cliExit        int
		sessions       int64
		outcome        string
		wantReason     string
		wantState      bool
		json           bool
		legacy         bool
	}{
		{name: "stop exited 1 but main pid is zero", actionExit: 1, probeOutput: receiptFixtureState, confirmFixture: true, cliExit: 1, sessions: 2, outcome: "completed", wantState: true, json: true},
		{name: "successful text receipt", probeOutput: receiptFixtureState, confirmFixture: true, sessions: 2, outcome: "completed", wantState: true},
		{name: "query nonzero preserves zero operation status", probeExit: 1, confirmFixture: true, sessions: 2, outcome: "completed", wantReason: "state query exited 1", json: true},
		{name: "query output incomplete", probeOutput: "ActiveState=active\n", confirmFixture: true, sessions: 2, outcome: "completed", wantReason: "incomplete or invalid", json: true},
		{name: "missing SSH exit reply is unknown", actionExit: -1, confirmFixture: true, cliExit: exitcode.Connect, sessions: 1, outcome: "unknown", wantReason: "operation completion not confirmed", json: true},
		{name: "probe denied", confirmFixture: true, denyProbe: true, sessions: 1, outcome: "completed", wantReason: "state query denied by policy", json: true},
		{name: "probe requires independent confirmation", confirmFixture: true, confirmProbe: true, sessions: 1, outcome: "completed", wantReason: "requires separate confirmation", json: true},
		{name: "outflow blocked", noDataOut: true, sessions: 1, outcome: "completed", wantReason: "prohibits data outflow", json: true},
		{name: "noninteractive stop blocked", cliExit: exitcode.Denied},
		{name: "legacy json unchanged", confirmFixture: true, sessions: 1, json: true, legacy: true},
		{name: "reject multiple selected hosts", invalidArgs: []string{"-g", "lab", "stop", unit, "--receipt"}, cliExit: exitcode.Usage, wantReason: "exactly one selected host"},
		{name: "reject status receipt", invalidArgs: []string{"-H", "box", "status", unit, "--receipt"}, cliExit: exitcode.Usage, wantReason: "requires a change action"},
		{name: "reject non-service unit", invalidArgs: []string{"-H", "box", "stop", "fixture.timer", "--receipt"}, cliExit: exitcode.Usage, wantReason: "explicit .service unit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, err := sshtest.StartWithExec("tester", "receipt-fixture-only", nil, func(command string) (string, string, int) {
				switch command {
				case write, "systemctl start " + unit:
					return "", "", tc.actionExit
				case probe:
					return tc.probeOutput, "", tc.probeExit
				default:
					t.Errorf("unexpected fixture command: %q", command)
					return "", "", 126
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(srv.Close)
			host, port, err := net.SplitHostPort(srv.Addr)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			run := func(in string, args ...string) (int, string, string) {
				t.Helper()
				var out, errOut strings.Builder
				code := Execute(append([]string{"--config", dir}, args...), strings.NewReader(in), &out, &errOut)
				return code, out.String(), errOut.String()
			}
			ok := func(in string, args ...string) {
				t.Helper()
				if code, out, err := run(in, args...); code != 0 {
					t.Fatalf("%v: %d\n%s\n%s", args, code, out, err)
				}
			}

			env := "dev"
			if tc.noDataOut {
				env = "lab"
				ok("", "env", "add", env, "--max-mode", "standard", "--no-data-outflow")
			}
			ok("", "group", "add", "lab", "--env", env)
			policy := ""
			if tc.denyProbe || tc.confirmProbe {
				policy = "receipt-guard"
				flag := "--deny"
				if tc.confirmProbe {
					flag = "--confirm"
				}
				ok("", "policy", "add", policy, "--mode", "standard", flag, "systemctl show")
			}
			add := func(alias string) {
				args := []string{"host", "add", alias, "--group", "lab", "--host", host, "--port", port, "--user", "tester", "--password-stdin"}
				if policy != "" {
					args = append(args, "--policy", policy)
				}
				ok("receipt-fixture-only\n", args...)
			}
			add("box")

			args := []string{"service", "-H", "box", "--env", env, "stop", unit}
			if !tc.legacy {
				args = append(args, "--receipt")
			}
			if tc.denyProbe || tc.confirmProbe || tc.noDataOut {
				args[5] = "start"
			}
			if tc.confirmFixture {
				// Exercise the existing --yes-on-TTY path with a fake TTY and
				// deterministic loopback fixtures only. No real service runs.
				ttyCheck = func() bool { return true }
				defer func() { ttyCheck = func() bool { return false } }()
				args = append(args, "--yes")
			}
			if tc.json {
				args = append(args, "--json")
			}
			if tc.invalidArgs != nil {
				if tc.invalidArgs[0] == "-g" {
					add("other")
				}
				args = append([]string{"service"}, tc.invalidArgs...)
			}
			code, out, errOut := run("", args...)
			if code != tc.cliExit || srv.Sessions() != tc.sessions {
				t.Fatalf("code=%d sessions=%d expected %d/%d\n%s\n%s", code, srv.Sessions(), tc.cliExit, tc.sessions, out, errOut)
			}
			if tc.outcome == "" && !tc.legacy {
				if strings.Contains(out, "Service state:") || !strings.Contains(errOut, tc.wantReason) {
					t.Fatalf("invalid or refused argument output:\n%s\n%s", out, errOut)
				}
				return
			}
			if !tc.json {
				if !strings.Contains(out, "Operation: remote exit code 0") || !strings.Contains(out, "ActiveState=failed SubState=failed MainPID=0") {
					t.Fatalf("receipt output: %s", out)
				}
				return
			}
			var doc struct {
				Results []struct {
					ExitCode int             `json:"exitCode"`
					Receipt  *serviceReceipt `json:"receipt"`
				}
			}
			if err := json.Unmarshal([]byte(out), &doc); err != nil || len(doc.Results) != 1 || doc.Results[0].ExitCode != code {
				t.Fatalf("invalid service JSON: %v\n%s", err, out)
			}
			r := doc.Results[0].Receipt
			if tc.legacy {
				if r != nil || strings.Contains(out, `"receipt"`) {
					t.Fatalf("legacy output changed: %s", out)
				}
				return
			}
			if r == nil || r.OperationOutcome != tc.outcome || !strings.Contains(r.UnverifiedReason, tc.wantReason) || (r.State != nil) != tc.wantState {
				t.Fatalf("unexpected receipt: %s", out)
			}
			if tc.outcome == "completed" && (r.RemoteExitCode == nil || *r.RemoteExitCode != tc.actionExit) ||
				tc.outcome != "completed" && r.RemoteExitCode != nil {
				t.Fatalf("unexpected remote exit code: %s", out)
			}
			if r.State != nil && (r.State.ActiveState != "failed" || r.State.MainPID != 0) {
				t.Fatalf("negative state not preserved: %s", out)
			}
			if tc.sessions == 2 && !strings.Contains(readAuditDir(t, dir), probe) {
				t.Fatal("state query was not audited")
			}
		})
	}
}
