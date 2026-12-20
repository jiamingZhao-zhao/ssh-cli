package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
)

func TestServiceListLocal(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{Version: 1, Groups: map[string]*config.Group{"lab": {Env: "test", Hosts: map[string]*config.Host{
		"alpha": {Host: "127.0.0.1", User: "private", Services: map[string]*config.Service{
			"gateway": {Port: 8080, Logs: []string{"/private/log", "/private//log"}},
			"web":     {Port: 8080, Logs: []string{"/private/./log"}},
			"other":   {Port: 7000, Logs: []string{"/other"}},
		}},
		"beta": {Host: "127.0.0.1", User: "private", Services: map[string]*config.Service{"worker": {Port: 4040}}},
	}}}}
	if err := config.Save(dir, cfg); err != nil {
		t.Fatal(err)
	}
	type result struct {
		Services []config.ServiceInfo
		Total    int
		HasMore  bool
	}
	run := func(args ...string) result {
		t.Helper()
		var out, serr strings.Builder
		rc := Execute(append([]string{"--config", dir, "service", "list", "--agent-mode"}, args...), nil, &out, &serr)
		var res result
		if rc != 0 || strings.Contains(out.String(), "private") || json.Unmarshal([]byte(out.String()), &res) != nil {
			t.Fatal(rc, out.String(), serr.String())
		}
		return res
	}
	peers := run("--shared-with", "gateway", "-H", "alpha")
	if peers.Total != 1 || peers.Services[0].Name != "web" || strings.Join(peers.Services[0].PortPeers, ",") != "gateway" || strings.Join(peers.Services[0].LogPeers, ",") != "gateway" {
		t.Fatal(peers)
	}
	if r := run("--shared-with", "gateway", "-H", "beta"); r.Total != 0 {
		t.Fatal(r)
	}
	r := run("--attention", "--page-size", "1")
	if r.Total != 3 || len(r.Services) != 1 || !r.HasMore || !r.Services[0].SharedPort || r.Services[0].Logs != 1 || r.Services[0].SharedLogs != 1 {
		t.Fatal(r)
	}
	if r := run("--search", "GATEWAY", "--port", "8080", "-H", "alpha"); r.Total != 1 {
		t.Fatal(r)
	}
	if r := run("--port", "8080", "-H", "beta"); r.Total != 0 {
		t.Fatal(r)
	}
	if r := run("--page", "99999999"); len(r.Services) != 0 {
		t.Fatal(r)
	}
}
