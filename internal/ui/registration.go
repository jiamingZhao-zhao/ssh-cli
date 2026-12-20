package ui

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/remote"
)

// Bind the draft to its host, route, edit target and the service inventory
// used to assess shared resources. An empty original name means create only.
func registrationVersion(cfg *config.Config, h config.ResolvedHost, original string) string {
	data, _ := json.Marshal([]any{h.Alias, h.Group, h.EnvName, cfg.SessionFingerprint(h), original, h.Host.Services})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func (s *service) registrationAPI(w http.ResponseWriter, r *http.Request) {
	alias, name := r.URL.Query().Get("alias"), r.URL.Query().Get("name")
	cfg, err := config.Load(s.dir)
	if err != nil {
		writeFail(w, err)
		return
	}
	h, ok := cfg.Find(alias)
	if !ok || (name != "" && h.Host.Services[name] == nil) {
		writeErr(w, 404, "主机或服务已变更，请刷新服务目录。")
		return
	}
	// Only an explicit edit reads paths. Never send other services' log paths.
	writeJSON(w, 200, map[string]any{
		"ok": true, "env": h.EnvName, "group": h.Group, "service": h.Host.Services[name],
		"version": registrationVersion(cfg, h, name),
	})
}

var errRegistrationConflict = errors.New("主机或服务登记已变更，草稿已保留。请核对后重新打开编辑。")

func (s *service) saveRegistrationAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Alias, Original, Name, Version string
		Port                           *int
		Logs                           *[]string
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || in.Port == nil || in.Logs == nil || in.Version == "" {
		writeErr(w, 400, "服务登记请求不完整，请重新打开。")
		return
	}
	if !config.ValidName(in.Name) || (in.Original != "" && in.Name != in.Original) {
		writeErr(w, 400, "服务名无效，编辑时不能更名。")
		return
	}
	svc := &config.Service{Port: *in.Port, Logs: *in.Logs}
	if svc.Port < 0 || svc.Port > 65535 || (svc.Port == 0 && len(svc.Logs) == 0) || len(svc.Logs) > 8 {
		writeErr(w, 400, "请填写端口或日志路径。端口范围为 1 至 65535，最多登记 8 个日志文件。")
		return
	}
	for _, p := range svc.Logs {
		if _, err := remote.ValidateRemotePath(p); err != nil || !strings.HasPrefix(p, "/") || strings.IndexFunc(p, unicode.IsControl) >= 0 || strings.TrimSpace(p) != p {
			writeErr(w, 400, "请使用绝对日志路径，不含空格、上级目录或 shell 特殊字符。")
			return
		}
	}
	if len(svc.UniqueLogs()) != len(svc.Logs) {
		writeErr(w, 400, "同一日志文件只能登记一次。")
		return
	}
	// Update reloads under the config lock and applies the same validation
	// and save hooks as host service set. Never write a stale catalog copy.
	err := config.Update(s.dir, func(cfg *config.Config) error {
		h, ok := cfg.Find(in.Alias)
		if !ok || registrationVersion(cfg, h, in.Original) != in.Version {
			return errRegistrationConflict
		}
		if in.Original == "" {
			for key := range h.Host.Services {
				if strings.EqualFold(key, in.Name) {
					return errors.New("同名服务已登记，请从服务目录选择编辑。")
				}
			}
			if len(h.Host.Services) >= 32 {
				return errors.New("这台主机已登记 32 个服务。")
			}
		} else if h.Host.Services[in.Original] == nil {
			return errRegistrationConflict
		}
		if h.Host.Services == nil {
			h.Host.Services = map[string]*config.Service{}
		}
		h.Host.Services[in.Name] = svc
		return nil
	})
	if errors.Is(err, errRegistrationConflict) {
		writeJSON(w, 409, map[string]any{"ok": false, "versionConflict": true, "error": err.Error()})
	} else if err != nil {
		writeFail(w, err)
	} else {
		writeJSON(w, 200, map[string]any{"ok": true})
	}
}
