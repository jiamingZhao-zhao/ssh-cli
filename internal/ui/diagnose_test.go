package ui

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/guard"
)

func TestServiceDiagnosisBoundToHostAndFixedQueries(t *testing.T) {
	dir := t.TempDir()
	raw := "groups:\n  demo:\n    env: dev\n    hosts:\n      box:\n        host: 127.0.0.1\n        port: 1\n        user: demo\n        auth: key\n        identity: /missing-synthetic-key\n"
	if err := os.WriteFile(filepath.Join(dir, "hosts.yaml"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	s := newService(dir, false, "")
	called := 0
	s.diagnose = func(ctx context.Context, gotDir string, h config.ResolvedHost, eff guard.Effective, name, offset string) (any, error) {
		called++
		if _, ok := ctx.Deadline(); !ok || gotDir != dir || h.Alias != "box" || name != "app" || offset != "+08:00" {
			t.Fatal("invalid plan")
		}
		return map[string]string{"unit": "app.service"}, nil
	}
	request := func(body string) int {
		rr := httptest.NewRecorder()
		s.serviceDiagnosisAPI(rr, httptest.NewRequest("POST", "/api/services/diagnose", strings.NewReader(body)))
		return rr.Code
	}
	valid := `{"alias":"box","name":"app","offset":"+08:00"}`
	for _, bad := range []string{valid + valid, `{"alias":"box","name":"app","command":"date"}`, `{"alias":"box","name":"../app"}`, `{"alias":"box","name":"app","path":"/tmp/log"}`, valid + strings.Repeat(" ", 4096)} {
		if request(bad) != 400 {
			t.Fatal("bad input accepted")
		}
	}
	s.diagnosing = true
	if request(valid) != 429 {
		t.Fatal("concurrent diagnosis allowed")
	}
	s.diagnosing = false
	if request(valid) != 200 || s.diagnosing || called != 1 {
		t.Fatal("expected one finished diagnosis")
	}
}
