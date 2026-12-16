package cli

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/audit"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/exitcode"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/guard"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/sshtest"
)

func TestServiceDiagnoseTCP(t *testing.T) {
	for _, tc := range []struct {
		raw          string
		found, valid bool
	}{
		{"", false, true}, {"LISTEN 0 128 [::]:8080 [::]:*\n", true, true},
		{"LISTEN 0 128 0.0.0.0:18080 0.0.0.0:*\n", false, true},
		{"LISTEN 0 128 ? *:*\n", false, false},
	} {
		found, valid := diagnoseTCPListening(tc.raw, 8080)
		if found != tc.found || valid != tc.valid {
			t.Fatalf("%q: %t %t", tc.raw, found, valid)
		}
	}
}

func TestServiceDiagnoseCLI(t *testing.T) {
	now := time.Now().UTC()
	line := func(d time.Duration, msg string) string { return now.Add(d).Format(time.RFC3339) + " " + msg + "\n" }
	base := line(-16*time.Minute, "INFO raw-marker") +
		line(-2*time.Minute, "ERROR [gateway] Request failed") +
		"Caused by: java.lang.IllegalStateException: fixture token=private-fixture\n" +
		line(-time.Minute, "ERROR [sibling] other-service-message") +
		line(time.Minute, "INFO future marker")
	for _, tc := range []struct {
		name                                                   string
		state, socket, logfile                                 string
		stderr                                                 string
		deny, noData, shared, unregistered, twoHosts, truncate bool
		code                                                   int
		calls                                                  int64
		stateStatus, portStatus, logStatus                     string
		wantListening                                          *bool
		wantException                                          bool
	}{
		{name: "observed", state: "LoadState=loaded\nActiveState=active\nSubState=running\nMainPID=42\n", socket: "LISTEN 0 10 127.0.0.1:8080 0.0.0.0:*\n", logfile: base, calls: 3, stateStatus: diagnoseObserved, portStatus: diagnoseObserved, logStatus: diagnoseObserved, wantListening: diagnoseBool(true), wantException: true},
		{name: "failed and incomplete logs", state: receiptFixtureState, logfile: line(-time.Minute, "ERROR [gateway] fixture failed"), calls: 3, stateStatus: diagnoseObserved, portStatus: diagnoseObserved, logStatus: diagnosePartial, wantListening: diagnoseBool(false), wantException: true},
		{name: "permissions independently enforced", state: receiptFixtureState, deny: true, stderr: "tail: cannot open: Permission denied", code: exitcode.Denied, calls: 1, stateStatus: diagnoseBlocked, portStatus: diagnoseBlocked, logStatus: diagnoseUnavailable},
		{name: "outflow blocked before SSH", noData: true, code: exitcode.Denied, stateStatus: diagnoseBlocked, portStatus: diagnoseBlocked, logStatus: diagnoseBlocked},
		{name: "unregistered", state: receiptFixtureState, unregistered: true, calls: 1, stateStatus: diagnoseObserved, portStatus: diagnoseMissing, logStatus: diagnoseMissing},
		{name: "shared owner", state: receiptFixtureState, logfile: base, shared: true, calls: 3, stateStatus: diagnoseObserved, portStatus: diagnoseObserved, logStatus: diagnosePartial, wantListening: diagnoseBool(false), wantException: true},
		{name: "bounded incomplete output", state: receiptFixtureState, socket: "LISTEN 0 10 127.0.0.1:8080 0.0.0.0:*\n", logfile: base, truncate: true, code: exitcode.Connect, calls: 3, stateStatus: diagnoseUnavailable, portStatus: diagnoseUnavailable, logStatus: diagnosePartial},
		{name: "two hosts refused", twoHosts: true, code: exitcode.Usage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, err := sshtest.StartWithExec("tester", "diagnose-only", nil, func(command string) (string, string, int) {
				switch command {
				case serviceReceiptProbePrefix + "gateway.service":
					return tc.state, "", 0
				case diagnosePortCommand(8080):
					return tc.socket, "", 0
				case "tail -n 500 -- /tmp/fixture.log":
					if tc.stderr != "" {
						return "", tc.stderr, 1
					}
					return tc.logfile, "", 0
				default:
					t.Errorf("unexpected SSH command: %q", command)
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
				var out, stderr strings.Builder
				c := Execute(append([]string{"--config", dir}, args...), strings.NewReader(in), &out, &stderr)
				return c, out.String(), stderr.String()
			}
			ok := func(in string, args ...string) {
				t.Helper()
				if code, out, err := run(in, args...); code != 0 {
					t.Fatalf("setup %v: %d\n%s\n%s", args, code, out, err)
				}
			}
			env := "dev"
			if tc.noData {
				env = "locked"
				ok("", "env", "add", env, "--max-mode", "standard", "--no-data-outflow")
			}
			ok("", "group", "add", "lab", "--env", env)
			policy := ""
			if tc.deny {
				policy = "fixture-deny"
				ok("", "policy", "add", policy, "--mode", "standard", "--deny", "systemctl show", "--confirm", "ss")
			}
			add := func(name string) {
				args := []string{"host", "add", name, "--group", "lab", "--host", host, "--port", port, "--user", "tester", "--password-stdin"}
				if policy != "" {
					args = append(args, "--policy", policy)
				}
				ok("diagnose-only\n", args...)
			}
			add("box")
			if !tc.unregistered {
				ok("", "host", "service", "set", "box", "gateway", "--port", "8080", "--log", "/tmp/fixture.log")
			}
			if tc.shared {
				ok("", "host", "service", "set", "box", "sibling", "--log", "/tmp/fixture.log")
			}
			args := []string{"service", "diagnose", "-H", "box", "--env", env, "gateway", "--json"}
			if tc.twoHosts {
				add("other")
				args = []string{"service", "diagnose", "-g", "lab", "gateway", "--json"}
			}
			if tc.truncate {
				args = append(args, "--max-output-bytes", "8")
			}
			code, out, stderr := run("", args...)
			if code != tc.code || srv.Sessions() != tc.calls {
				t.Fatalf("code=%d sessions=%d\n%s\n%s", code, srv.Sessions(), out, stderr)
			}
			if tc.twoHosts {
				if !strings.Contains(out, "exactly one selected host") {
					t.Fatal(out)
				}
				return
			}
			var r diagnoseReport
			if err := json.Unmarshal([]byte(out), &r); err != nil {
				t.Fatal(err, out)
			}
			if r.Systemd.Status != tc.stateStatus || r.Port.Status != tc.portStatus || r.Logs.Status != tc.logStatus {
				t.Fatalf("wrong evidence: %s", out)
			}
			if (r.Port.Listening == nil) != (tc.wantListening == nil) || (r.Port.Listening != nil && *r.Port.Listening != *tc.wantListening) {
				t.Fatal(out)
			}
			if tc.wantException && (len(r.Logs.Sources) != 1 || r.Logs.Sources[0].Latest == nil || r.Logs.Sources[0].Latest.Root == "") {
				t.Fatal(out)
			}
			if tc.stderr != "" && !strings.Contains(out, "permission denied") {
				t.Fatal(out)
			}
			if tc.shared && strings.Contains(out, "other-service-message") {
				t.Fatal("sibling exception attributed to gateway")
			}
			for _, secret := range []string{"private-fixture", "raw-marker", "future marker"} {
				if strings.Contains(out+stderr+readAuditDir(t, dir), secret) {
					t.Fatalf("leaked %q", secret)
				}
			}
			if tc.name == "observed" || tc.noData {
				cfg, err := config.Load(dir)
				if err != nil {
					t.Fatal(err)
				}
				selected, ok := cfg.Find("box")
				if !ok {
					t.Fatal("fixture missing")
				}
				eff, err := guard.Resolve(cfg, selected, false)
				if err != nil {
					t.Fatal(err)
				}
				result, err := diagnoseForUI(context.Background(), dir, selected, eff, "gateway", "+08:00")
				if err != nil {
					t.Fatal(err)
				}
				report := result.(diagnoseReport)
				data, err := json.Marshal(report)
				if err != nil || report.Systemd.Status != tc.stateStatus || report.Logs.Status != tc.logStatus || strings.Contains(string(data), "private-fixture") || strings.Contains(string(data), "raw-marker") || strings.Contains(string(data), "latestException") != tc.wantException || srv.Sessions() != 2*tc.calls {
					t.Fatalf("invalid UI diagnosis %s (sessions %d)", data, srv.Sessions())
				}
				logs, err := audit.ListNewest(dir, audit.Filter{Source: audit.SourceUI}, 10)
				if err != nil || len(logs) != 3 || logs[0].AgentMode || logs[0].Host != "box" {
					t.Fatalf("unexpected diagnosis audit %+v %v", logs, err)
				}
			}
			if tc.name == "observed" {
				c, h, e := run("", "service", "diagnose", "-H", "box", "--env", env, "gateway")
				if c != 0 || !strings.Contains(h, "TCP port 8080: listening") || !strings.Contains(h, "Latest match") {
					t.Fatalf("text %d %s %s", c, h, e)
				}
			}
		})
	}
}

func diagnoseBool(v bool) *bool { return &v }

func TestAgentAuditFilter(t *testing.T) {
	app := &App{Dir: t.TempDir(), Err: io.Discard}
	rec := audit.Record{Host: "test", Op: audit.OpExec, Status: audit.StatusOK}
	if err := app.commitAudit(rec, false); err != nil {
		t.Fatal(err)
	}
	app.AgentProfile = true
	rec.Host = "agent"
	if err := app.queryCopy(context.Background()).commitAudit(rec, false); err != nil {
		t.Fatal(err)
	}
	rows, err := audit.QueryPage(app.Dir, audit.Filter{Source: audit.SourceCLI, AgentOnly: true}, 1, 100)
	if err != nil || rows.Total != 1 || rows.Records[0].Host != "agent" {
		t.Fatalf("filtered records %+v %v", rows, err)
	}
	all, err := audit.QueryPage(app.Dir, audit.Filter{Source: audit.SourceCLI}, 1, 100)
	if err != nil || all.Total != 2 {
		t.Fatalf("unfiltered records %+v %v", all, err)
	}
}
