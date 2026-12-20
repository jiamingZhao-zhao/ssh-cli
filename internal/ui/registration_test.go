package ui

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
)

func TestLocalRegistration(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{Version: 1, Groups: map[string]*config.Group{"lab": {Env: "test", Hosts: map[string]*config.Host{
		"box": {Host: "127.0.0.1", Port: 1, User: "test", Auth: "key", Identity: "/missing-local-key", Services: map[string]*config.Service{
			"gateway": {Port: 8080, Logs: []string{"/app/a.log"}},
			"worker":  {Logs: []string{"/other/hidden.log"}},
		}},
		"other": {Host: "127.0.0.1", Port: 1, User: "test", Auth: "agent"},
	}}}}
	if err := config.Save(dir, cfg); err != nil {
		t.Fatal(err)
	}
	mux := newService(dir, false, "").routes()
	request := func(method, query string, payload any, want int) string {
		t.Helper()
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, httptest.NewRequest(method, "/api/services/registration"+query, strings.NewReader(string(body))))
		if rr.Code != want {
			t.Fatalf("got %d want %d: %s", rr.Code, want, rr.Body.String())
		}
		return rr.Body.String()
	}
	version := func(alias, name string) string {
		t.Helper()
		raw := request("GET", "?alias="+alias+"&name="+name, nil, 200)
		var out struct{ Version string }
		if json.Unmarshal([]byte(raw), &out) != nil || out.Version == "" || strings.Contains(raw, "hidden.log") || strings.Contains(raw, "missing-local-key") || strings.Contains(raw, "/app/a.log") != (name == "gateway") {
			t.Fatal(raw)
		}
		return out.Version
	}
	disk := func() string {
		b, err := os.ReadFile(filepath.Join(dir, config.FileName))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	request("GET", "?alias=box&name=missing", nil, 404)
	original := disk()
	newVersion := version("box", "")
	input := map[string]any{"alias": "box", "original": "", "name": "api", "version": newVersion, "port": 8090, "logs": []string{}}
	for _, v := range []struct {
		k     string
		value any
	}{
		{"version", ""}, {"alias", "unknown"}, {"command", "date"}, {"name", "GATEWAY"}, {"name", "bad name"},
		{"port", 0}, {"port", 65536}, {"port", -1}, {"port", nil}, {"logs", nil},
		{"logs", []string{"/a", "/./a"}}, {"logs", []string{"relative"}}, {"logs", []string{"/a/../b"}},
		{"logs", []string{"/a;date"}}, {"logs", []string{"/a", "/b", "/c", "/d", "/e", "/f", "/g", "/h", "/i"}},
	} {
		old, has := input[v.k]
		input[v.k] = v.value
		want := 400
		if v.k == "alias" {
			want = 409
		}
		request("POST", "", input, want)
		if has {
			input[v.k] = old
		} else {
			delete(input, v.k)
		}
	}
	if disk() != original {
		t.Fatal("invalid request changed config")
	}
	input["version"] = version("other", "")
	request("POST", "", input, 409)
	input["version"] = newVersion
	request("POST", "", input, 200)
	request("POST", "", input, 409)
	input["original"] = "gateway"
	input["name"] = "gateway"
	input["port"] = 0
	input["logs"] = []string{"/new.log"}
	input["version"] = version("box", "gateway")
	if err := config.Update(dir, func(c *config.Config) error {
		h, _ := c.Find("box")
		h.Host.Services["gateway"].Port = 9001
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	original = disk()
	if body := request("POST", "", input, 409); !strings.Contains(body, "versionConflict") || disk() != original {
		t.Fatal(body)
	}
	input["version"] = version("box", "gateway")
	if err := config.Update(dir, func(c *config.Config) error {
		h, _ := c.Find("box")
		h.Host.Port = 2
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	request("POST", "", input, 409)
	input["version"] = version("box", "gateway")
	if err := config.Update(dir, func(c *config.Config) error {
		h, _ := c.Find("other")
		h.Host.Port = 77
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	request("POST", "", input, 200)
	loaded, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	box, _ := loaded.Find("box")
	other, _ := loaded.Find("other")
	services := box.Host.Services
	if len(services) != 3 || services["gateway"].Port != 0 || services["gateway"].Logs[0] != "/new.log" || services["api"].Port != 8090 || services["worker"].Logs[0] != "/other/hidden.log" || box.Host.Port != 2 || other.Host.Port != 77 {
		t.Fatal("service update lost another edit")
	}
}
