package ui

import (
	"net/http"
	"strconv"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/audit"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/snapshot"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/task"
)

func (s *service) taskPlanAPI(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	_, host, eff, err := s.hostPlan(q.Get("alias"))
	if err != nil {
		writeFail(w, err)
		return
	}
	plan, err := task.Build(host, eff, "", q.Get("service"), q.Get("offset"))
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"ok": true, "plan": plan})
}

func (s *service) taskSnapshotsAPI(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id := q.Get("taskId")
	if !audit.ValidTaskID(id) {
		writeErr(w, 400, "请提供有效的任务编号。")
		return
	}
	var hosts []string
	if host := q.Get("host"); host != "" {
		hosts = []string{host}
	}
	review := snapshot.ReviewTask(s.dir, id, hosts, "")
	writeJSON(w, 200, map[string]any{"ok": true, "taskId": id, "snapshotReview": review})
}

func (s *service) tasksAPI(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page := 1
	if q.Has("page") {
		page, _ = strconv.Atoi(q.Get("page"))
	}
	if page < 1 {
		writeErr(w, 400, "页码必须为正整数。")
		return
	}
	query := task.Query{NeedsRetest: q.Get("pending") == "true", Search: q.Get("search"), Issues: q.Get("issues") == "true", Page: page, Size: 6}
	if err := query.Window(q.Get("since"), q.Get("until")); err != nil {
		writeErr(w, 400, "任务时间范围无效。")
		return
	}
	p, err := task.Index(s.dir, query)
	if err != nil {
		writeFail(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"ok": true, "result": p})
}

func (s *service) fleetAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Hosts                []string
		Capture              bool
		Env, Service, Offset string
	}
	if !decodeLocalRequest(w, r, &in, "排查计划请求格式不正确。") {
		return
	}
	cfg, err := config.Load(s.dir)
	if err != nil {
		writeFail(w, err)
		return
	}
	p, err := task.Fleet(cfg, in.Hosts, in.Env, in.Service, in.Offset, "", in.Capture)
	if err != nil {
		writeErr(w, 400, "请核对当前清单、主机环境、已登记服务和日志时区。"+err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"ok": true, "plan": p, "text": p.Text()})
}

func (s *service) reportAPI(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id, host := q.Get("taskId"), q.Get("host")
	if !audit.ValidTaskID(id) || host != "" && !config.ValidName(host) {
		writeErr(w, 400, "请核对任务编号与主机别名。")
		return
	}
	var hosts []string
	if host != "" {
		hosts = []string{host}
	}
	if q.Has("redact") && q.Get("redact") != "true" && q.Get("redact") != "false" {
		writeErr(w, 400, "隐藏选项无效。")
		return
	}
	redacted := q.Get("redact") == "true"
	report, err := task.Markdown(s.dir, id, hosts, "", redacted)
	if err != nil {
		writeFail(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	result := map[string]any{"ok": true, "redacted": redacted, "markdown": report}
	if !redacted {
		result["host"] = host
		result["taskId"] = id
	}
	writeJSON(w, 200, result)
}
