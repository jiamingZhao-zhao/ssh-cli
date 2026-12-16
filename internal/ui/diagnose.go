package ui

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/guard"
)

// DiagnoseFunc lets the web server use the CLI's fixed, individually gated
// probes without taking a dependency on the command package.
type DiagnoseFunc func(context.Context, string, config.ResolvedHost, guard.Effective, string, string) (any, error)

func (s *service) serviceDiagnosisAPI(w http.ResponseWriter, r *http.Request) {
	var body struct{ Alias, Name, Offset string }
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF || !config.ValidName(body.Name) {
		writeErr(w, 400, "请选择有效的主机和服务名称。")
		return
	}
	if s.diagnose == nil {
		writeErr(w, 503, "当前工作台未启用服务诊断。")
		return
	}
	_, h, eff, err := s.hostPlan(body.Alias)
	if err != nil {
		writeFail(w, err)
		return
	}
	s.mu.Lock()
	if s.diagnosing {
		s.mu.Unlock()
		writeErr(w, 429, "另一个服务正在诊断，请稍后再试。")
		return
	}
	s.diagnosing = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.diagnosing = false; s.mu.Unlock() }()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	report, err := s.diagnose(ctx, s.dir, h, eff, body.Name, body.Offset)
	if err != nil {
		writeFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "report": report})
}
