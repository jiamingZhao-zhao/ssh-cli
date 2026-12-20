package ui

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/snapshot"
)

func TestLocalTaskHandoff(t *testing.T) {
	dir := t.TempDir()
	const inventory = `version: 1
groups:
  lab:
    env: test
    hosts:
      app:
        host: 127.0.0.1
        user: private-user
        auth: key
        identity: /missing-fixture
        services:
          web:
            port: 8080
            logs: [/private-log]
`
	if err := os.WriteFile(filepath.Join(dir, "hosts.yaml"), []byte(inventory), 0600); err != nil {
		t.Fatal(err)
	}
	mux := newService(dir, false, "").routes()
	check := func(method, path, body string, status int) string {
		t.Helper()
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, httptest.NewRequest(method, "/api/tasks"+path, strings.NewReader(body)))
		out := rr.Body.String()
		if rr.Code != status || strings.Contains(out, "private-") || strings.Contains(out, "127.0.0.1") {
			t.Fatal(path, rr.Code, out)
		}
		return out
	}
	const valid = `{"env":"test","service":"web","hosts":["app"],"offset":"+08:00"}`
	check("POST", "/fleet", strings.Replace(valid, "test", "prod", 1), 400)
	check("POST", "/fleet", strings.Replace(valid, "{", `{"execute":true,`, 1), 400)
	if result := check("POST", "/fleet", valid, 200); !strings.Contains(result, "ssh-cli.task.fleet.v1") {
		t.Fatal(result)
	}
	check("GET", "?page=-1", "", 400)
	if result := check("GET", "", "", 200); !strings.Contains(result, `"total":0`) {
		t.Fatal(result)
	}
	for _, host := range []string{"app", "other"} {
		if _, err := snapshot.Save(dir, "private-scope", snapshot.Sample{TaskID: "sample", Host: host, Env: "test", At: time.Now(), Disks: map[string]int{"/private-path": 20}}); err != nil {
			t.Fatal(err)
		}
	}
	if result := check("GET", "?search=APP", "", 200); !strings.Contains(result, `"snapshots":2`) {
		t.Fatal(result)
	}
	if raw := check("GET", "/report?taskId=sample&host=app&redact=true", "", 200); strings.Contains(raw, "sample") || strings.Contains(raw, "app") || !strings.Contains(raw, "主机-01") {
		t.Fatal(raw)
	}
	check("GET", "/report?taskId=../bad", "", 400)
	check("GET", "/report?taskId=sample&host=bad%0Aalias", "", 400)
	if result := check("GET", "/report?taskId=sample&host=app", "", 200); strings.Contains(result, "other") || !strings.Contains(result, "待复测") {
		t.Fatal(result)
	}
	if err := os.WriteFile(filepath.Join(dir, "snapshots.json"), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if result := check("GET", "/report?taskId=sample", "", 200); !strings.Contains(result, "快照库不可用") {
		t.Fatal(result)
	}
}
