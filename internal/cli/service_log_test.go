package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/audit"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/guard"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/sshtest"
)

func TestAgentScriptBody(t *testing.T) {
	got, err := agentScriptBody("{\"script\":\"echo hi | wc -l\"}\n", true, true)
	if err != nil || got != "echo hi | wc -l" {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := agentScriptBody("{}", true, true); err == nil || !strings.Contains(err.Error(), "script") {
		t.Fatal(err)
	}
	got, err = agentScriptBody("{ echo hi | wc; }\n", true, true)
	if err != nil || !strings.Contains(got, "|") || !strings.Contains(got, "{") {
		t.Fatalf("%q %v", got, err)
	}
	dir := t.TempDir()
	var out, errout bytes.Buffer
	code := Execute([]string{"--config", dir, "--agent-mode", "exec"}, strings.NewReader(""), &out, &errout)
	if code != 250 || !strings.Contains(out.String()+errout.String(), "script") {
		t.Fatalf("%d %s %s", code, out.String(), errout.String())
	}
}

func TestMaskExecSecrets(t *testing.T) {
	in := "start password=cli-redact-check -Dspring.cloud.nacos.password=cli-redact-check token=zzz\nAuthorization: Bearer abc.def\n"
	var redacted strings.Builder
	writer := &execRedactor{dst: &redacted}
	_, _ = io.WriteString(writer, in)
	writer.finish()
	out := redacted.String()
	for _, secret := range []string{"cli-redact-check", "abc.def", "zzz"} {
		if strings.Contains(out, secret) {
			t.Fatal(out)
		}
	}
	if !strings.Contains(out, "password=[REDACTED]") || !strings.Contains(out, "nacos.password=[REDACTED]") || !strings.Contains(out, "token=[REDACTED]") || !strings.Contains(out, "Authorization: [REDACTED]") {
		t.Fatal(out)
	}
}

func TestServiceLogDiscoveryParsesSharedFile(t *testing.T) {
	ss := "" +
		"State Recv-Q Send-Q Local Address:Port Peer Address:PortProcess\n" +
		"LISTEN 0 128 *:9202 *:* users:((\"java\",pid=321,fd=12))\n" +
		"LISTEN 0 128 [::]:9302 [::]:* users:((\"java\",pid=654,fd=9))\n"
	listeners := parseListeners(ss)
	if len(listeners) != 2 || listeners[0].Port != 9202 || listeners[0].PID != 321 || listeners[1].Port != 9302 || listeners[1].PID != 654 {
		t.Fatalf("%+v", listeners)
	}
	listing := "" +
		"/proc/321/fd:\n" +
		"lrwx------ 1 u u 64 Dec 4 10:00 4 -> /data/logs/error.log\n" +
		"lrwx------ 1 u u 64 Dec 4 10:00 5 -> socket:[1]\n" +
		"/proc/654/fd:\n" +
		"lrwx------ 1 u u 64 Dec 4 10:00 4 -> /data/logs/error.log\n" +
		"lrwx------ 1 u u 64 Dec 4 10:00 5 -> /data/logs/pmis.log\n"
	fds := parseFDListing(listing, 0)
	if len(fds[321]) != 1 || len(fds[654]) != 2 {
		t.Fatalf("%+v", fds)
	}
	one := parseFDListing("lrwx------ 1 u u 64 Dec 4 10:00 4 -> /data/logs/error.log\n", 321)
	if len(one[321]) != 1 {
		t.Fatalf("%+v", one)
	}
	info := parseProcessTable("  321 Ssl 01:02:03 java -jar mes.jar -Dspring.cloud.nacos.password=cli-redact-check\n")
	if info[321].State != "Ssl" || info[321].Command == "" {
		t.Fatalf("%+v", info[321])
	}
	svc := &config.Service{Port: 9202, Logs: []string{"/data/logs/error.log"}}
	sources := sourcesForService(svc, listeners[:1], fds, map[int]logHolder{321: {Service: "mes"}, 654: {Service: "pmis"}})
	if len(sources) != 1 || !sources[0].Shared || !sources[0].Open || !sources[0].Registered || len(sources[0].Holders) != 2 {
		t.Fatalf("%+v", sources)
	}
	if sources[0].Holders[0].Service != "mes" || sources[0].Holders[1].Service != "pmis" {
		t.Fatalf("%+v", sources[0].Holders)
	}
}

func TestServiceDiscoveryStaysReadonly(t *testing.T) {
	env := &config.Env{MaxMode: config.ModeStandard, DefaultPolicy: "standard"}
	group := &config.Group{Env: "test"}
	host := config.ResolvedHost{Alias: "a", Group: "g", EnvName: "test", Env: env, GroupDef: group, Host: &config.Host{Host: "192.0.2.1", User: "u"}}
	cfg := &config.Config{Version: 1, Envs: map[string]*config.Env{"test": env}, Groups: map[string]*config.Group{"g": group}}
	eff, err := guard.Resolve(cfg, host, false)
	if err != nil {
		t.Fatal(err)
	}
	tail, err := logSnapshotCommand("/data/logs/error.log", "", "", "", "", "", 200, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{
		shellCommand([]string{"ss", "-lptn"}),
		processCommand([]int{321, 654}),
		fdCommand([]int{321, 654}),
		tail,
	} {
		dec := guard.DecideQuery(eff, command)
		if !dec.Allowed || dec.NeedsConfirm {
			t.Fatalf("%s allowed=%v confirm=%v %+v", command, dec.Allowed, dec.NeedsConfirm, dec.Findings)
		}
	}
}

func TestHostServiceRegistration(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) (int, string) {
		var out, errout bytes.Buffer
		code := Execute(append([]string{"--config", dir}, args...), strings.NewReader(""), &out, &errout)
		return code, out.String() + errout.String()
	}
	for _, args := range [][]string{
		{"group", "add", "g", "--env", "test"},
		{"host", "add", "a", "--group", "g", "--host", "192.0.2.1", "--user", "u", "--identity", "dummy"},
		{"host", "service", "set", "a", "mes", "--port", "9202", "--log", "/data/logs/error.log"},
		{"host", "service", "set", "a", "pmis", "--port", "9302", "--log", "/data/logs/error.log"},
	} {
		if code, text := run(args...); code != 0 {
			t.Fatalf("%v: %d %s", args, code, text)
		}
	}
	if code, text := run("host", "list", "--json"); code != 0 || !strings.Contains(text, `"mes"`) || !strings.Contains(text, "9202") {
		t.Fatal(code, text)
	}
	if code, text := run("logs", "-H", "a", "--service", "mes", "/tmp/x"); code == 0 || !strings.Contains(text, "--service") {
		t.Fatal(code, text)
	}
	if code, text := run("logs", "-H", "a", "--service", "other"); code == 0 || !strings.Contains(text, "host service set") {
		t.Fatal(code, text)
	}
}

func TestExecRedactsBeforeOutputLimits(t *testing.T) {
	var out strings.Builder
	limit := &outputLimiter{dst: &out, maxLine: 24}
	writer := &execRedactor{dst: limit}
	_, _ = io.WriteString(writer, "header-prefix password=")
	_, _ = io.WriteString(writer, strings.Repeat("x", 80)+"SENSITIVE ")
	_, _ = io.WriteString(writer, "safe suffix TAIL")
	writer.finish()
	_ = limit.Flush()
	if !strings.HasSuffix(out.String(), "TAIL") || strings.Contains(out.String(), "SENSITIVE") || !limit.cut {
		t.Fatalf("output = %q, truncated = %t", out.String(), limit.cut)
	}
}

func TestExecRedactorDropsOversizedLine(t *testing.T) {
	var out strings.Builder
	writer := &execRedactor{dst: &out}
	line := strings.Repeat("x", maxExecRedactionLine+1)
	_, _ = io.WriteString(writer, line+"\nnext line")
	if omitted := writer.finish(); omitted != len(line)+1 || out.String() != "next line" {
		t.Fatalf("omitted = %d, output length = %d", omitted, out.Len())
	}
}

func TestServiceLogsFailedReadHasExitAndAudit(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("mock SSH needs sh")
	}
	srv, err := sshtest.Start("tester", "pass", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	host, port, err := net.SplitHostPort(srv.Addr)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	run := func(input string, args ...string) (int, string, string) {
		var out, errout strings.Builder
		code := Execute(append([]string{"--config", dir}, args...), strings.NewReader(input), &out, &errout)
		return code, out.String(), errout.String()
	}
	logPath := fmt.Sprintf("/ssh-cli-test-missing-service-log-%s.log", port)
	for _, args := range [][]string{
		{"group", "add", "g", "--env", "test"},
		{"host", "add", "box", "--group", "g", "--host", host, "--port", port, "--user", "tester", "--password-stdin"},
		{"host", "service", "set", "box", "mes", "--port", "9202", "--log", logPath},
	} {
		if code, _, stderr := run("pass\n", args...); code != 0 {
			t.Fatalf("setup %v: %d %s", args, code, stderr)
		}
	}
	code, raw, stderr := run("", "logs", "-H", "box", "--service", "mes", "--agent-mode")
	var body struct{ Results []serviceReport }
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatalf("code=%d, stderr=%q: %v, stdout=%q", code, stderr, err, raw)
	}
	if code == 0 || len(body.Results) != 1 || len(body.Results[0].Sources) != 1 || body.Results[0].Sources[0].Error == "" || body.Results[0].Coverage.CoversWindow {
		t.Fatalf("code=%d, stdout=%s, stderr=%s", code, raw, stderr)
	}

	var auditedTail bool
	if err := audit.List(dir, audit.Filter{Hosts: []string{"box"}}, func(record audit.Record) error {
		if record.Op == audit.OpExec && strings.HasPrefix(record.Command, "tail ") && record.ExitCode != nil && *record.ExitCode != 0 {
			auditedTail = true
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !auditedTail {
		t.Fatal("missing audit record for failed tail")
	}
}
