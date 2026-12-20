package cli

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/audit"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/exitcode"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/guard"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/snapshot"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/sshtest"
)

func TestSnapshotEvidenceNotes(t *testing.T) {
	var r diagnoseReport
	r.Systemd.diagnoseEvidence = diagnoseEvidence{diagnoseUnavailable, "systemd unit not found"}
	r.Port.Number = 8080
	r.Port.diagnoseEvidence = diagnoseEvidence{diagnoseBlocked, "query requires separate confirmation"}
	r.Logs.Sources = []diagnoseLog{
		{Path: "/private-path", Shared: true, Coverage: &logCoverage{Note: scanNoteShort}},
		{Coverage: &logCoverage{Note: scanNoteEarly}},
		{Coverage: &logCoverage{Note: scanNoteNoStamp}},
		{Coverage: &logCoverage{Truncated: true}},
		{diagnoseEvidence: diagnoseEvidence{diagnoseUnavailable, "permission denied by remote account"}},
		{diagnoseEvidence: diagnoseEvidence{diagnoseBlocked, "query denied by policy"}},
		{diagnoseEvidence: diagnoseEvidence{diagnoseUnavailable, "private-error-text"}},
		{Coverage: &logCoverage{Truncated: true}},
	}
	v := 0.0
	s := snapshot.Sample{Service: "web", CPU: &v, Memory: &v, Disks: map[string]int{"/": 0}}
	serviceMeasurements(r, &s)
	if s.Exceptions != nil || s.Covered != 0 || s.Sources != 8 {
		t.Fatal(s)
	}
	report := s.Report()
	got := map[string]int{}
	for _, g := range report.Gaps {
		got[g.Metric+"_"+g.Reason]++
	}
	want := []string{"systemd_unit_not_found", "tcp:8080_confirmation_required", "exceptions15m_shared", "exceptions15m_window_short", "exceptions15m_window_early", "exceptions15m_no_timestamp", "exceptions15m_truncated", "exceptions15m_permission_denied", "exceptions15m_blocked", "exceptions15m_unavailable"}
	if len(got) != len(want) {
		t.Fatal(got)
	}
	for _, key := range want {
		if got[key] != 1 {
			t.Fatal(key, got)
		}
	}
	b, err := json.Marshal(report)
	if err != nil || strings.Contains(string(b), "private-") || !strings.Contains(string(b), "logs_incomplete") {
		t.Fatal(err, string(b))
	}
}

func TestSnapshotLifecycle(t *testing.T) {
	var recovered, partial, emptyProbe atomic.Bool
	var seq atomic.Int32
	srv, err := sshtest.StartWithExec("tester", "fixture", nil, func(cmd string) (string, string, int) {
		if emptyProbe.Load() {
			return "", "private-error", 127
		}
		switch cmd {
		case "cat /proc/stat":
			n := seq.Add(1)
			return fmt.Sprintf("cpu %d 0 0 %d 0 0 0 0\n", n*2, n*8), "", 0
		case "free -b":
			if partial.Load() {
				return "", "private-free-error", 127
			}
			return "Mem: 1000 330 670\n", "", 0
		case "df -P":
			return "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sda1 100 81 19 81% /data\n", "", 0
		case serviceReceiptProbePrefix + "gateway.service":
			if recovered.Load() {
				return "LoadState=loaded\nActiveState=active\nSubState=running\nMainPID=42\n", "", 0
			}
			return "LoadState=loaded\nActiveState=failed\nSubState=failed\nMainPID=0\n", "", 0
		case diagnosePortCommand(8080):
			if recovered.Load() {
				return "LISTEN 0 10 127.0.0.1:8080 0.0.0.0:*\n", "", 0
			}
			return "", "", 0
		case "tail -n 500 -- /tmp/private.log":
			if partial.Load() {
				return "", "private-file: Permission denied", 1
			}
			now := time.Now()
			return now.Add(-20*time.Minute).Format(time.RFC3339) + " INFO private-message\n" + now.Add(-time.Minute).Format(time.RFC3339) + " ERROR private-exception\n" + now.Add(time.Minute).Format(time.RFC3339) + " INFO private-marker\n", "", 0
		default:
			t.Errorf("unexpected command %s", cmd)
			return "", "", 1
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
	run := func(want int, args ...string) string {
		t.Helper()
		var out, stderr strings.Builder
		got := Execute(append([]string{"--config", dir}, args...), strings.NewReader("fixture\n"), &out, &stderr)
		if got != want {
			t.Fatalf("%v got %d want %d: %s %s", args, got, want, out.String(), stderr.String())
		}
		return out.String()
	}
	run(0, "group", "add", "lab", "--env", "dev")
	run(0, "host", "add", "box", "--group", "lab", "--host", host, "--port", port, "--user", "tester", "--password-stdin")
	run(0, "host", "service", "set", "box", "gateway", "--port", "8080", "--log", "/tmp/private.log", "--log", "/tmp/./private.log")
	run(exitcode.Usage, "snapshot", "take")
	run(exitcode.Usage, "snapshot", "take", "-H", "box", "--service", "missing")
	take := func() snapshot.Sample {
		raw := run(0, "snapshot", "take", "-H", "box", "--service", "gateway", "--task-id", "case-1", "--agent-mode")
		var s snapshot.Sample
		if err := json.Unmarshal([]byte(raw), &s); err != nil || s.ID == "" || s.CPU == nil || *s.CPU != 20 || s.Memory == nil || *s.Memory != 33 || s.Disks["/data"] != 81 || s.Exceptions == nil || *s.Exceptions != 1 {
			t.Fatal(raw, err)
		}
		return s
	}
	x := take()
	recovered.Store(true)
	y := take()
	before := srv.Sessions()
	raw := run(0, "snapshot", "diff", x.ID, y.ID, "--json")
	if strings.Count(raw, "\"recovered\"") != 2 {
		t.Fatal(raw)
	}
	run(exitcode.Usage, "snapshot", "diff", y.ID, x.ID)
	data, err := os.ReadFile(filepath.Join(dir, "snapshots.json"))
	if err != nil || strings.Contains(string(data), "private-") || strings.Contains(string(data), "private.log") {
		t.Fatal(err, string(data))
	}
	run(0, "snapshot", "remove", x.ID)
	if strings.Contains(run(0, "snapshot", "list", "--json"), x.ID) {
		t.Fatal("removed sample visible")
	}
	if srv.Sessions() != before {
		t.Fatal("local operations dialed SSH")
	}
	records, err := audit.ListNewest(dir, audit.Filter{AgentOnly: true, TaskID: "case-1"}, 50)
	if err != nil || len(records) != 14 {
		t.Fatal(err, len(records))
	}
	// A workbench retest joins the same snapshot history, without inflating
	// CLI counts or impersonating the Agent.
	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	box, ok := cfg.Find("box")
	if !ok {
		t.Fatal("missing test host")
	}
	eff, err := guard.Resolve(cfg, box, false)
	if err != nil {
		t.Fatal(err)
	}
	linked, err := snapshotForUI(t.Context(), dir, cfg, box, eff, "gateway", "+00:00", "case-1")
	if err != nil || linked.TaskID != "case-1" {
		t.Fatal(linked, err)
	}
	uiRecords, err := audit.ListNewest(dir, audit.Filter{Source: audit.SourceUI, TaskID: "case-1"}, 50)
	if err != nil || len(uiRecords) != 7 {
		t.Fatal(err, len(uiRecords))
	}
	for _, rec := range uiRecords {
		if rec.AgentMode || rec.Actor != "ui" {
			t.Fatal(rec)
		}
	}
	var review struct {
		Total          int
		SnapshotReview snapshot.TaskReview
	}
	result := run(0, "task", "show", "case-1", "--agent-mode")
	if err := json.Unmarshal([]byte(result), &review); err != nil || review.Total != 14 || review.SnapshotReview.Total != 2 || len(review.SnapshotReview.Targets) != 1 {
		t.Fatal(err, result)
	}
	pair := review.SnapshotReview.Targets[0]
	if pair.Status != "compared" || pair.Latest.ID != linked.ID || pair.Previous.ID != y.ID || pair.Offset != "+00:00" {
		t.Fatal(pair)
	}
	// Partial evidence remains usable. Expose only typed reasons and never
	// include remote error text in the saved sample or rendered suggestions.
	partial.Store(true)
	raw = run(0, "snapshot", "take", "-H", "box", "--service", "gateway", "--agent-mode")
	var sample snapshot.Report
	if err := json.Unmarshal([]byte(raw), &sample); err != nil || len(sample.Gaps) != 2 || sample.Gaps[0].Reason != "exit_127" || sample.Gaps[1].Reason != "permission_denied" || sample.Exceptions != nil || strings.Contains(raw, "private-") {
		t.Fatal(err, raw)
	}
	plain := run(0, "snapshot", "diff", y.ID, sample.ID)
	if !strings.Contains(plain, "after memory  exit_127") || !strings.Contains(plain, "after exceptions15m  permission_denied") || strings.Contains(plain, "private-") {
		t.Fatal(plain)
	}
	data, err = os.ReadFile(filepath.Join(dir, "snapshots.json"))
	if err != nil || strings.Contains(string(data), "private-") || strings.Contains(string(data), `"gaps"`) {
		t.Fatal(err, string(data))
	}
	emptyProbe.Store(true)
	prior, err := snapshot.List(dir, "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	raw = run(exitcode.Connect, "snapshot", "take", "-H", "box", "--agent-mode")
	var failure struct {
		Capture snapshot.CaptureFailure
		OK      bool
	}
	now, err := snapshot.List(dir, "", "", "", "")
	if err != nil || len(now) != len(prior) || json.Unmarshal([]byte(raw), &failure) != nil || failure.OK || failure.Capture.Stage != "no_data" || len(failure.Capture.Gaps) != 3 || strings.Contains(raw, "private-error") {
		t.Fatal(raw, err)
	}
	before = srv.Sessions()
	run(0, "env", "add", "locked", "--max-mode", "standard", "--no-data-outflow")
	run(0, "group", "add", "private", "--env", "locked")
	run(0, "host", "add", "blocked", "--group", "private", "--host", host, "--port", port, "--user", "tester", "--agent")
	run(exitcode.Denied, "snapshot", "take", "-H", "blocked")
	if srv.Sessions() != before || strings.Contains(run(0, "snapshot", "list", "--json"), "blocked") {
		t.Fatal("blocked sample connected or saved")
	}
}

func TestSnapshotHistory(t *testing.T) {
	dir := t.TempDir()
	call := func(code int, args ...string) string {
		t.Helper()
		var out, stderr strings.Builder
		if got := Execute(append([]string{"--config", dir, "--agent-mode", "snapshot"}, args...), nil, &out, &stderr); got != code {
			t.Fatal(got, out.String(), stderr.String())
		}
		return out.String()
	}
	call(exitcode.Usage, "latest", "-H", "box")
	call(exitcode.Usage, "trend", "--anchor", "a", "--env", "test")
	call(exitcode.Usage, "trend", "-H", "box", "--env", "test", "--limit", "51")
	if !strings.Contains(call(0, "latest", "-H", "box", "--env", "test"), "empty") {
		t.Fatal("empty history")
	}
	var last snapshot.Sample
	for i, scope := range []string{"private-old", "private-current", "private-current", "private-current"} {
		var err error
		zero := 0
		last, err = snapshot.Save(dir, scope, snapshot.Sample{At: time.Unix(int64(i+1), 0), Host: "box", Env: "test", TaskID: "case", Service: "web", Disks: map[string]int{"/private-mount": 50 + i}, Exceptions: &zero, Sources: 2, Covered: i})
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 && !strings.Contains(call(0, "latest", "--anchor", last.ID), "scope_changed") {
			t.Fatal("crossed scope")
		}
	}
	raw := call(0, "trend", "-H", "box", "--env", "test", "--service", "web")
	var series snapshot.Series
	if err := json.Unmarshal([]byte(raw), &series); err != nil || len(series.Points) != 3 || series.Stop != "scope_changed" || strings.Contains(raw, "private-") || series.Points[0].Exceptions != nil || series.Points[1].Exceptions == nil || *series.Points[2].PeakDisk != 53 {
		t.Fatal(err, raw)
	}
	var latest snapshot.Latest
	raw = call(0, "latest", "--anchor", last.ID)
	if err := json.Unmarshal([]byte(raw), &latest); err != nil || latest.Status != "compared" || latest.Diff.After.ID != last.ID {
		t.Fatal(raw, err)
	}
	other, err := snapshot.Save(dir, "private-current", snapshot.Sample{At: time.Unix(5, 0), Host: "box", Env: "test", TaskID: "other", Service: "web"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(call(0, "latest", "-H", "box", "--env", "test", "--service", "web"), "task_changed") {
		t.Fatal("crossed task")
	}
	if !strings.Contains(call(0, "trend", "--anchor", other.ID), "end") {
		t.Fatal("expected only selected task")
	}
}

func TestPruneCommand(t *testing.T) {
	dir := t.TempDir()
	for i := range 4 {
		if _, err := snapshot.Save(dir, "private-scope", snapshot.Sample{TaskID: "case", Host: "box", Env: "test", At: time.Unix(int64(i+1), 0)}); err != nil {
			t.Fatal(err)
		}
	}
	run := func(want int, args ...string) snapshot.PrunePlan {
		t.Helper()
		var out, stderr strings.Builder
		if code := Execute(append([]string{"--config", dir, "snapshot", "prune", "--task-id", "case", "--agent-mode"}, args...), nil, &out, &stderr); code != want {
			t.Fatal(code, out.String(), stderr.String())
		}
		var plan snapshot.PrunePlan
		if err := json.Unmarshal([]byte(out.String()), &plan); err != nil {
			t.Fatal(err)
		}
		return plan
	}
	run(exitcode.Usage, "--keep", "1")
	run(exitcode.Usage, "--apply=")
	run(exitcode.Usage, "-H", "box,other")
	p := run(0)
	if len(p.Candidates) != 2 || p.Token == "" || p.Applied {
		t.Fatal(p)
	}
	if applied := run(0, "--apply", p.Token); !applied.Applied || applied.Remaining != 2 {
		t.Fatal(applied)
	}
	if p = run(0); p.Total != 2 || p.Token != "" {
		t.Fatal(p)
	}
}
