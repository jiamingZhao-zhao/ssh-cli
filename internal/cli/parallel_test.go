package cli

import (
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/sshtest"
)

func TestExecParallelMatchesBatchLimits(t *testing.T) {
	ttyCheck = func() bool { return false }
	t.Cleanup(func() { ttyCheck = defaultTTY })

	const batchCommand = "printf parallel-fixture"
	var entered atomic.Int32
	both := make(chan struct{})
	srv, err := sshtest.StartWithExec("tester", "s3cret-par", nil, func(command string) (string, string, int) {
		switch command {
		case batchCommand:
			if entered.Add(1) == 2 {
				close(both)
			}
			select {
			case <-both:
				return "parallel-fixture", "", 0
			case <-time.After(4 * time.Second):
				return "", "parallel fixture timed out waiting for the second host", 1
			}
		case "echo par-ok":
			return "par-ok\n", "", 0
		default:
			return "", "unexpected fixture command", 127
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
	run := func(args ...string) (int, string, string) {
		t.Helper()
		var out, errb strings.Builder
		code := Execute(append([]string{"--config", dir}, args...), strings.NewReader(""), &out, &errb)
		return code, out.String(), errb.String()
	}
	runIn := func(stdin string, args ...string) (int, string, string) {
		t.Helper()
		var out, errb strings.Builder
		code := Execute(append([]string{"--config", dir}, args...), strings.NewReader(stdin), &out, &errb)
		return code, out.String(), errb.String()
	}
	mustOK := func(stdin string, args ...string) {
		t.Helper()
		code, out, errb := runIn(stdin, args...)
		if code != 0 {
			t.Fatalf("%v: %d\n%s\n%s", args, code, out, errb)
		}
	}

	mustOK("", "group", "add", "lab", "--env", "dev")
	mustOK("s3cret-par\n", "host", "add", "a", "--group", "lab", "--host", host, "--port", port, "--user", "tester", "--password-stdin")
	mustOK("s3cret-par\n", "host", "add", "b", "--group", "lab", "--host", host, "--port", port, "--user", "tester", "--password-stdin")

	code, _, errb := run("exec", "--parallel", "0", "-H", "a", "--", "true")
	if code != 250 || !strings.Contains(errb, "--parallel must be from 1 to 4") {
		t.Fatalf("parallel 0: %d %s", code, errb)
	}
	code, _, errb = run("exec", "--parallel", "5", "-H", "a", "--", "true")
	if code != 250 || !strings.Contains(errb, "--parallel must be from 1 to 4") {
		t.Fatalf("parallel 5: %d %s", code, errb)
	}

	code, out, errb := run("exec", "-H", "a", "-H", "b", "--parallel", "2", "--", batchCommand)
	if code != 0 || entered.Load() != 2 || strings.Count(out, "parallel-fixture") != 2 {
		t.Fatalf("both hosts must overlap: code=%d calls=%d\n%s\n%s", code, entered.Load(), out, errb)
	}

	code, out, errb = run("--json", "exec", "-H", "a", "-H", "b", "--parallel", "2", "--", "echo", "par-ok")
	if code != 0 {
		t.Fatalf("json parallel: %d\n%s\n%s", code, out, errb)
	}
	var body struct {
		Results []struct {
			Host   string `json:"host"`
			Stdout string `json:"stdout"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(out), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Results) != 2 {
		t.Fatalf("results: %+v", body.Results)
	}
	seen := map[string]bool{}
	for _, row := range body.Results {
		seen[row.Host] = true
		if !strings.Contains(row.Stdout, "par-ok") {
			t.Fatalf("stdout %s: %q", row.Host, row.Stdout)
		}
	}
	if !seen["a"] || !seen["b"] {
		t.Fatalf("hosts: %+v", body.Results)
	}

	for i := 0; i < 17; i++ {
		alias := fmt.Sprintf("h%02d", i)
		mustOK("s3cret-par\n", "host", "add", alias, "--group", "lab", "--host", "192.0.2.10", "--user", "viewer", "--password-stdin")
	}
	code, _, errb = run("exec", "-g", "lab", "--parallel", "2", "--", "true")
	if code != 250 || !strings.Contains(errb, "at most 16 hosts") {
		t.Fatalf("host cap: %d %s", code, errb)
	}
}
