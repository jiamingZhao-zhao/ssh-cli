package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/audit"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/exitcode"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/snapshot"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/task"
)

func TestTaskPlanAndReview(t *testing.T) {
	dir := t.TempDir()
	call := func(want int, args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		code := Execute(append([]string{"--config", dir}, args...), strings.NewReader(""), &out, &stderr)
		if code != want {
			t.Fatalf("%v: got %d, want %d: %s %s", args, code, want, out.String(), stderr.String())
		}
		return out.String()
	}
	call(0, "env", "add", "locked", "--max-mode", "standard", "--no-data-outflow")
	for _, env := range []string{"test", "locked"} {
		call(0, "group", "add", env, "--env", env)
		call(0, "host", "add", env+"-box", "--group", env, "--host", "127.0.0.1", "--port", "1", "--user", "private-user", "--agent")
		call(0, "host", "service", "set", env+"-box", "gateway", "--port", "8080", "--log", "/private-path/app.log")
	}
	call(0, "host", "add", "app", "--group", "test", "--host", "127.0.0.1", "--user", "private-user", "--agent")
	call(exitcode.Usage, "task", "fleet", "gateway", "--env", "test", "-H", "test-box,app")
	call(0, "host", "service", "set", "app", "gateway", "--port", "8080")
	for _, hosts := range []string{"test-box,locked-box", "app,app", "unknown", ""} {
		call(exitcode.Usage, "task", "fleet", "gateway", "--env", "test", "-H", hosts)
	}
	call(exitcode.Usage, "task", "fleet", "gateway", "-H", "app")
	call(exitcode.Usage, "task", "fleet", "gateway", "-H", "app", "--env", "test", "--file-offset", "abc")
	var fleet task.FleetPlan
	multi := call(0, "task", "fleet", "gateway", "-H", "test-box,app", "--env", "test", "--agent-mode")
	if err := json.Unmarshal([]byte(multi), &fleet); err != nil || len(fleet.Plans) != 2 || fleet.Plans[0].Host != "app" || strings.Contains(multi, "private-") || !audit.ValidTaskID(fleet.TaskID) {
		t.Fatal(err, multi)
	}
	for _, h := range fleet.Plans {
		if h.TaskID != fleet.TaskID || len(h.Steps) != 3 {
			t.Fatal(h)
		}
	}
	if rows, err := audit.ListNewest(dir, audit.Filter{TaskID: fleet.TaskID}, 1); err != nil || len(rows) > 0 {
		t.Fatal(err, rows)
	}
	capture := call(0, "task", "fleet", "gateway", "-H", "test-box,app", "--env", "test", "--capture", "--task-id", "case-27")
	if strings.Count(capture, "ssh-cli snapshot take") != 2 || strings.Contains(capture, "diagnose") || strings.Contains(capture, "ssh-cli status") || strings.Count(capture, "--task-id case-27") != 4 {
		t.Fatal(capture)
	}
	blocked := call(0, "task", "fleet", "gateway", "-H", "locked-box", "--env", "locked", "--capture")
	if strings.Contains(blocked, "ssh-cli snapshot take") {
		t.Fatal(blocked)
	}
	local := call(0, "task", "fleet", "gateway", "-H", "locked-box", "--env", "locked", "--task-id", "multi-17")
	if strings.Contains(local, "diagnose") || !strings.Contains(local, "policy show") || !strings.Contains(local, "multi-17") {
		t.Fatal(local)
	}
	call(exitcode.Usage, "task", "plan")
	call(exitcode.Usage, "task", "plan", "-H", "test-box,locked-box")
	call(exitcode.Usage, "task", "plan", "-H", "test-box", "--service", "missing")
	call(exitcode.Usage, "task", "plan", "-H", "test-box", "--service", "gateway", "--file-offset", "invalid")
	call(exitcode.Usage, "task", "show", "abc", "--limit", "0")
	for _, bad := range []string{"", "-bad", "a b", "a/b", "a;date", strings.Repeat("z", 65)} {
		call(exitcode.Usage, "status", "-H", "test-box", "--task-id="+bad)
	}
	raw := call(0, "task", "plan", "-H", "test-box", "--service", "gateway", "--file-offset", "+08:00", "--agent-mode")
	var p task.Plan
	if err := json.Unmarshal([]byte(raw), &p); err != nil || !audit.ValidTaskID(p.TaskID) || len(p.Steps) != 3 || p.Steps[0].Remote || !p.Steps[2].Remote || !strings.Contains(raw, "+08:00") || strings.Contains(raw, "private-") || strings.Contains(raw, "127.0.0.1") {
		t.Fatal(raw, err)
	}
	for _, step := range p.Steps {
		if !strings.Contains(strings.Join(step.Argv, " "), "-H test-box --env test --agent-mode --task-id "+p.TaskID) {
			t.Fatal(step)
		}
	}
	call(0, p.Steps[0].Argv[1:]...)
	raw = call(0, "task", "plan", "-H", "locked-box", "--task-id", p.TaskID, "--service", "gateway", "--json")
	var restricted task.Plan
	if err := json.Unmarshal([]byte(raw), &restricted); err != nil || !restricted.NoDataOutflow || len(restricted.Steps) != 1 || restricted.Steps[0].Remote {
		t.Fatal(raw, err)
	}
	if records, err := audit.ListNewest(dir, audit.Filter{TaskID: p.TaskID}, 10); err != nil || len(records) != 0 {
		t.Fatal("plan unexpectedly created task audit", records, err)
	}
	call(exitcode.Denied, "service", "diagnose", "gateway", "-H", "locked-box", "--env", "locked", "--agent-mode", "--task-id", p.TaskID)
	for _, id := range []string{p.TaskID, "other"} {
		_, err := audit.Append(dir, audit.Record{TaskID: id, Host: "test-box", Env: "test", Op: audit.OpStatus, Status: audit.StatusOK, Command: "private-cmd", ResultSummary: "private-output", Reason: "private-reason", Actor: "private-actor", Src: "private-src"})
		if err != nil {
			t.Fatal(err)
		}
	}
	raw = call(0, "task", "show", p.TaskID, "--limit", "2", "--json")
	var view struct {
		Total     int
		Counts    map[string]int
		Truncated bool
		Records   []audit.Record
	}
	if err := json.Unmarshal([]byte(raw), &view); err != nil || view.Total != 4 || view.Counts["denied"] != 3 || !view.Truncated || len(view.Records) != 2 || view.Records[0].Host != "locked-box" || view.Records[1].Host != "test-box" || strings.Contains(raw, "private-") {
		t.Fatal(raw, err)
	}
	call(exitcode.Usage, "task", "list", "--since", "bad")
	if raw := call(0, "task", "list", "--until", "2001-01-01", "--agent-mode"); strings.Contains(raw, p.TaskID) {
		t.Fatal(raw)
	}
	call(exitcode.Usage, "task", "list", "--page-size", "101")
	raw = call(0, "task", "list", "--issues", "--search", "LOCKED", "--agent-mode")
	var page task.Page
	if err := json.Unmarshal([]byte(raw), &page); err != nil || page.Total != 1 || page.Tasks[0].Issues != 3 || page.Tasks[0].TaskID != p.TaskID || strings.Contains(raw, "private-") {
		t.Fatal(raw, err)
	}
	call(exitcode.Usage, "task", "show", p.TaskID, "--markdown", "--limit", "1")
	call(exitcode.Usage, "task", "show", p.TaskID, "--markdown", "-g", "test")
	report := call(0, "task", "show", p.TaskID, "--markdown", "--agent-mode")
	var result struct{ Markdown string }
	if err := json.Unmarshal([]byte(report), &result); err != nil || strings.Contains(report, "private-") || !strings.Contains(result.Markdown, "共 4 条，其中 3 条状态非 ok") {
		t.Fatal(err, report)
	}
	call(exitcode.Usage, "task", "show", p.TaskID, "--redact")
	masked := call(0, "task", "show", p.TaskID, "--markdown", "--redact", "--agent-mode")
	for _, v := range []string{p.TaskID, "test-box", "locked", "taskId", "审计时间"} {
		if strings.Contains(masked, v) {
			t.Fatal(masked)
		}
	}
	if !strings.Contains(masked, "主机-02") {
		t.Fatal(masked)
	}
	raw = call(0, "audit", "list", "--task-id", p.TaskID, "--json")
	var all struct{ Records []audit.Record }
	if err := json.Unmarshal([]byte(raw), &all); err != nil || len(all.Records) != 4 || all.Records[0].TaskID != p.TaskID || !all.Records[0].AgentMode {
		t.Fatal(raw, err)
	}
}

func TestTaskSnapshotReview(t *testing.T) {
	dir := t.TempDir()
	show := func(args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		if code := Execute(append([]string{"--config", dir, "task", "show", "incident"}, args...), nil, &out, &stderr); code != 0 {
			t.Fatal(code, stderr.String())
		}
		return out.String()
	}
	for i, host := range []string{"box", "other", "box"} {
		_, err := snapshot.Save(dir, "private-scope", snapshot.Sample{TaskID: "incident", Host: host, Env: "test", At: time.Unix(int64(i+1), 0), Disks: map[string]int{"/private-mount": 10 + i}})
		if err != nil {
			t.Fatal(err)
		}
	}
	var v struct {
		Total          int
		SnapshotReview snapshot.TaskReview
	}
	raw := show("-H", "box", "--limit", "1", "--agent-mode")
	if err := json.Unmarshal([]byte(raw), &v); err != nil || v.Total != 0 || v.SnapshotReview.Total != 2 || len(v.SnapshotReview.Targets) != 1 || v.SnapshotReview.Targets[0].Changes["increased"] != 1 || strings.Contains(raw, "private-") {
		t.Fatal(err, raw)
	}
	if report := show("-H", "box", "--markdown"); strings.Contains(report, "private-") || strings.Contains(report, "other") || !strings.Contains(report, "升高 1") {
		t.Fatal(report)
	}
	if raw := show("--env", "prod", "--json"); strings.Contains(raw, "box") {
		t.Fatal(raw)
	}
	if raw := show("-g", "lab", "--json"); !strings.Contains(raw, "group_filter_unsupported") || strings.Contains(raw, "box") {
		t.Fatal(raw)
	}
	if raw := show(); !strings.Contains(raw, "Snapshots: 3 across 2 targets") || !strings.Contains(raw, "increased=1") {
		t.Fatal(raw)
	}
}

func TestDaemonTaskID(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{Version: 1, Groups: map[string]*config.Group{"g": {Env: "prod", Hosts: map[string]*config.Host{"box": {Host: "127.0.0.1", User: "demo", Deny: []string{"echo"}}}}}}
	if err := config.Save(dir, cfg); err != nil {
		t.Fatal(err)
	}
	app := &App{Dir: dir}
	req := daemonRequest{Alias: "box", TaskID: "trace-2", AgentMode: true, Command: "echo test"}
	reply := app.daemonExec(t.Context(), nil, req)
	records, err := audit.ListNewest(dir, audit.Filter{TaskID: req.TaskID, AgentOnly: true}, 2)
	if err != nil || reply.Outcome != "not_started" || len(records) != 1 || records[0].Status != "denied" {
		t.Fatal(reply, records, err)
	}
	req.TaskID = "bad id"
	if got := app.daemonExec(t.Context(), nil, req); !strings.Contains(got.Error, "invalid task") {
		t.Fatal(got)
	}
}
