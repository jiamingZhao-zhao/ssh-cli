package ui

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/audit"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/guard"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/snapshot"
)

type CaptureFunc func(context.Context, string, *config.Config, config.ResolvedHost, guard.Effective, string, string, string) (snapshot.Sample, error)

func (s *service) snapshotsAPI(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	switch r.URL.Path {
	case "/api/snapshots":
		items, err := snapshot.List(s.dir, "", "", "", "")
		if err != nil {
			writeFail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "items": items, "limit": snapshot.Limit})
	case "/api/snapshots/trend":
		series, err := snapshot.Trend(s.dir, snapshot.Selection{Anchor: q.Get("anchor")}, 12)
		if err != nil {
			writeErr(w, 400, "快照不可用，请刷新历史。")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "series": series})
	case "/api/snapshots/diff":
		d, err := snapshot.Compare(s.dir, q.Get("from"), q.Get("to"))
		if err != nil {
			writeFail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "diff": d})
	case "/api/snapshots/remove":
		var in struct{ ID string }
		if !decodeSample(w, r, &in) {
			return
		}
		if err := snapshot.Remove(s.dir, in.ID); err != nil {
			writeFail(w, err)
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	case "/api/snapshots/take":
		var in struct{ Alias, Service, Offset, TaskID, ExpectedEnv string }
		if !decodeSample(w, r, &in) {
			return
		}
		if in.TaskID != "" && !audit.ValidTaskID(in.TaskID) {
			writeErr(w, 400, "任务编号无效，请使用字母或数字开头的 1 到 64 位编号。")
			return
		}
		if s.capture == nil {
			writeErr(w, 503, "快照采集不可用")
			return
		}
		cfg, h, eff, err := s.hostPlan(in.Alias)
		if err != nil {
			writeFail(w, err)
			return
		}
		if in.ExpectedEnv != "" && in.ExpectedEnv != h.EnvName {
			writeErr(w, 409, "主机环境已变化，请刷新清单并重新选择目标。")
			return
		}
		s.mu.Lock()
		if s.diagnosing {
			s.mu.Unlock()
			writeErr(w, 429, "已有采集或诊断正在进行")
			return
		}
		s.diagnosing = true
		s.mu.Unlock()
		defer func() { s.mu.Lock(); s.diagnosing = false; s.mu.Unlock() }()
		item, err := s.capture(r.Context(), s.dir, cfg, h, eff, in.Service, in.Offset, in.TaskID)
		if err != nil {
			var failure *snapshot.CaptureFailure
			if errors.As(err, &failure) {
				writeJSON(w, 400, map[string]any{"ok": false, "error": err.Error(), "capture": failure})
				return
			}
			writeFail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "item": item.Report()})
	}
}
func decodeSample(w http.ResponseWriter, r *http.Request, in any) bool {
	return decodeLocalRequest(w, r, in, "快照请求格式不正确")
}

func decodeLocalRequest(w http.ResponseWriter, r *http.Request, in any, message string) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if dec.Decode(in) != nil || dec.Decode(new(any)) != io.EOF {
		writeErr(w, 400, message)
		return false
	}
	return true
}

func (s *service) serviceCoverageAPI(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	age, err := time.ParseDuration(q.Get("age"))
	page, _ := strconv.Atoi(q.Get("page"))
	name := q.Get("service")
	if err != nil || age < time.Second || page < 1 || name != "" && !config.ValidName(name) {
		writeErr(w, 400, "请核对时段、页码和服务名称。")
		return
	}
	cfg, err := config.Load(s.dir)
	if err != nil {
		writeFail(w, err)
		return
	}
	p, err := snapshot.Coverage(s.dir, cfg, snapshot.CoverageQuery{MaxAge: age, Attention: q.Get("attention") == "true", Env: q.Get("env"), Service: name, Page: page, Size: 6}, time.Now())
	if err != nil {
		writeErr(w, 500, "无法读取快照库，暂时无法判断覆盖情况。")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "result": p})
}

func (s *service) prunePreviewAPI(w http.ResponseWriter, r *http.Request) {
	var rule snapshot.Retention
	if !decodeLocalRequest(w, r, &rule, "清理预览格式错误。") {
		return
	}
	if !rule.Valid() {
		writeErr(w, 400, "请核对清理范围和保留规则。")
		return
	}
	plan, err := snapshot.PreviewPrune(s.dir, rule)
	if err != nil {
		writeFail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "plan": plan})
}

func (s *service) pruneApplyAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Rule  snapshot.Retention
		Token string
	}
	if !decodeLocalRequest(w, r, &in, "请先预览清理结果。") {
		return
	}
	if !in.Rule.Valid() || in.Token == "" {
		writeErr(w, 400, "缺少有效预览。")
		return
	}
	plan, err := snapshot.ApplyPrune(s.dir, in.Rule, in.Token)
	if errors.Is(err, snapshot.ErrStalePreview) {
		writeErr(w, 409, "快照或规则已变化，本次未删除。请重新预览。")
		return
	}
	if err != nil {
		writeFail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "plan": plan})
}
