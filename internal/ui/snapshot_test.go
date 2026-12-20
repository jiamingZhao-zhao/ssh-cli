package ui

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/guard"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/snapshot"
)

func TestTaskSnapshotsAPI(t *testing.T) {
	dir := t.TempDir()
	for i, host := range []string{"box", "other", "box"} {
		if _, err := snapshot.Save(dir, "private-scope", snapshot.Sample{TaskID: "case", Host: host, At: time.Unix(int64(i+1), 0), Disks: map[string]int{"/private-mount": 10 + i}}); err != nil {
			t.Fatal(err)
		}
	}
	mux := newService(dir, false, "").routes()
	get := func(query string, want int) string {
		t.Helper()
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, httptest.NewRequest("GET", "/api/tasks/snapshots?"+query, nil))
		if rr.Code != want {
			t.Fatal(rr.Code, rr.Body.String())
		}
		return rr.Body.String()
	}
	get("", 400)
	get("taskId=bad/name", 400)
	raw := get("taskId=case&host=box", 200)
	if !strings.Contains(raw, `"total":2`) || !strings.Contains(raw, `"increased":1`) || strings.Contains(raw, "private-") || strings.Contains(raw, "other") {
		t.Fatal(raw)
	}
	if raw = get("taskId=Case", 200); !strings.Contains(raw, `"targets":[]`) {
		t.Fatal(raw)
	}
}

func TestSnapshotAPI(t *testing.T) {
	dir := t.TempDir()
	raw := "groups:\n  demo:\n    env: dev\n    hosts:\n      box:\n        host: 127.0.0.1\n        port: 1\n        user: demo\n        auth: key\n        identity: /missing-synthetic-key\n"
	if err := os.WriteFile(filepath.Join(dir, "hosts.yaml"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	s := newService(dir, false, "")
	var ids []string
	s.capture = func(ctx context.Context, root string, cfg *config.Config, h config.ResolvedHost, eff guard.Effective, name, offset, taskID string) (snapshot.Sample, error) {
		if root != dir || h.Alias != "box" || name != "" {
			t.Fatal("bad target")
		}
		v := float64(10 + len(ids))
		item, err := snapshot.Save(root, cfg.SessionFingerprint(h), snapshot.Sample{Host: h.Alias, Env: h.EnvName, TaskID: taskID, CPU: &v, At: time.Unix(int64(len(ids)+1), 0)})
		ids = append(ids, item.ID)
		return item, err
	}
	request := func(method, path, body string, want int) string {
		t.Helper()
		rr := httptest.NewRecorder()
		s.routes().ServeHTTP(rr, httptest.NewRequest(method, "/api/snapshots"+path, strings.NewReader(body)))
		if rr.Code != want {
			t.Fatalf("%s: %d %s", path, rr.Code, rr.Body.String())
		}
		return rr.Body.String()
	}
	request("GET", "/take", "", 404)
	request("POST", "/take", `{"alias":"box","command":"date"}`, 400)
	request("POST", "/take", `{"alias":"box","taskId":"bad/id"}`, 400)
	request("POST", "/take", `{"alias":"box","taskId":"case-1","expectedEnv":"prod"}`, 409)
	if len(ids) != 0 {
		t.Fatal("invalid task or environment reached capture")
	}
	s.diagnosing = true
	request("POST", "/take", `{"alias":"box"}`, 429)
	s.diagnosing = false
	request("POST", "/take", `{"alias":"box"}`, 200)
	linked := request("POST", "/take", `{"alias":"box","taskId":"case-1","expectedEnv":"dev"}`, 200)
	if !strings.Contains(linked, `"taskId":"case-1"`) || snapshot.ReviewTask(dir, "case-1", nil, "").Total != 1 {
		t.Fatal(linked)
	}
	got := request("GET", "/diff?from="+ids[0]+"&to="+ids[1], "", 200)
	if !strings.Contains(got, "increased") || strings.Contains(got, "scope") {
		t.Fatal(got)
	}
	request("POST", "/remove", `{"id":"`+ids[0]+`"}`, 200)
	got = request("GET", "", "", 200)
	if strings.Contains(got, ids[0]) || !strings.Contains(got, ids[1]) || len(ids) != 2 {
		t.Fatal(got)
	}
}

func TestPruneEndpoints(t *testing.T) {
	dir := t.TempDir()
	mux := newService(dir, false, "").routes()
	request := func(path, body string, status int) string {
		t.Helper()
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, httptest.NewRequest("POST", "/api/snapshots/prune/"+path, strings.NewReader(body)))
		if rr.Code != status {
			t.Fatal(rr.Code, rr.Body.String())
		}
		return rr.Body.String()
	}
	request("preview", `{"days":30,"keep":2,"token":"bad"}`, 400)
	request("apply", `{"rule":{"days":30,"keep":2}}`, 400)
	request("apply", `{"rule":{"days":30,"keep":2},"token":"stale"}`, 409)
	raw := request("preview", `{"days":30,"keep":2}`, 200)
	if !strings.Contains(raw, `"applied":false`) || !strings.Contains(raw, `"candidates":[]`) {
		t.Fatal(raw)
	}
}
