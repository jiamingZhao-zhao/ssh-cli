// Package ui is the optional localhost HTTP UI. It is not imported by exec,
// upload, download, or the audit log. Leaving it stopped does not change those paths.
package ui

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/audit"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/catalog"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/confirmgate"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/guard"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/policyhmac"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/session"
	"golang.org/x/crypto/ssh"
)

//go:embed web/*
var webFS embed.FS

// Handler serves the embedded page and the local JSON API.
// When allowRemote is false, requests whose RemoteAddr is not loopback are rejected.
func Handler(dir string, allowRemote bool) http.Handler {
	return HandlerBearer(dir, allowRemote, "")
}

// HandlerBearer is Handler with a fixed API token. An empty token is minted
// when allowRemote is set, so a non-loopback listener is never unauthenticated.
func HandlerBearer(dir string, allowRemote bool, bearer string) http.Handler {
	policyhmac.Install()
	confirmgate.Install()
	s := newService(dir, allowRemote, bearer)
	return s.guard(s.routes())
}

func (s *service) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/session", s.apiSession)
	mux.HandleFunc("GET /api/dashboard", s.dashboardAPI)
	mux.HandleFunc("GET /api/catalog", s.catalog)
	mux.HandleFunc("GET /api/hosts/detail", s.hostDetailAPI)
	mux.HandleFunc("GET /api/services/coverage", s.serviceCoverageAPI)
	mux.HandleFunc("GET /api/services/registration", s.registrationAPI)
	mux.HandleFunc("POST /api/services/registration", s.saveRegistrationAPI)
	mux.HandleFunc("GET /api/snapshots", s.snapshotsAPI)
	mux.HandleFunc("POST /api/snapshots/prune/preview", s.prunePreviewAPI)
	mux.HandleFunc("POST /api/snapshots/prune/apply", s.pruneApplyAPI)
	mux.HandleFunc("GET /api/snapshots/trend", s.snapshotsAPI)
	mux.HandleFunc("GET /api/snapshots/diff", s.snapshotsAPI)
	mux.HandleFunc("POST /api/snapshots/take", s.snapshotsAPI)
	mux.HandleFunc("POST /api/snapshots/remove", s.snapshotsAPI)
	mux.HandleFunc("GET /api/tasks", s.tasksAPI)
	mux.HandleFunc("POST /api/tasks/fleet", s.fleetAPI)
	mux.HandleFunc("GET /api/tasks/report", s.reportAPI)
	mux.HandleFunc("GET /api/tasks/plan", s.taskPlanAPI)
	mux.HandleFunc("GET /api/tasks/snapshots", s.taskSnapshotsAPI)
	mux.HandleFunc("GET /api/audit", s.auditList)
	mux.HandleFunc("GET /api/audit/export", s.auditExportAPI)
	mux.HandleFunc("GET /api/ops", s.opsAPI)
	mux.HandleFunc("GET /api/settings", s.settingsAPI)
	mux.HandleFunc("POST /api/settings", s.settingsUpdateAPI)
	mux.HandleFunc("POST /api/exec/batch", s.batchExecAPI)
	mux.HandleFunc("POST /api/exec/preview", s.execPreviewAPI)
	mux.HandleFunc("GET /api/operations/{id}", s.operationAPI)
	mux.HandleFunc("GET /api/audit/stats", s.auditStatsAPI)
	mux.HandleFunc("GET /api/audit/overview", s.auditOverviewAPI)
	mux.HandleFunc("POST /api/terminal/open", s.terminalOpen)
	mux.HandleFunc("GET /api/terminal/ws", s.terminalWS)
	mux.HandleFunc("POST /api/audit/cleanup", s.auditCleanupAPI)
	mux.HandleFunc("GET /api/sessions", s.sessionsAPI)
	mux.HandleFunc("POST /api/sessions/open", s.sessionOpenAPI)
	mux.HandleFunc("POST /api/sessions/close", s.sessionCloseAPI)
	mux.HandleFunc("POST /api/exec", s.execAPI)
	mux.HandleFunc("POST /api/history", s.historyAPI)
	mux.HandleFunc("POST /api/files/list", s.listAPI)
	mux.HandleFunc("POST /api/files/change", s.fileChangeAPI)
	mux.HandleFunc("POST /api/files/text", s.fileTextAPI)
	mux.HandleFunc("POST /api/files/text/save", s.fileTextAPI)
	mux.HandleFunc("POST /api/services/diagnose", s.serviceDiagnosisAPI)
	mux.HandleFunc("POST /api/metrics", s.metricsAPI)
	mux.HandleFunc("POST /api/metrics/proc", s.procDetailAPI)
	mux.HandleFunc("POST /api/upload", s.uploadAPI)
	mux.HandleFunc("POST /api/download", s.downloadAPI)
	mux.HandleFunc("POST /api/download-dir", s.pickDownloadDirAPI)
	mux.HandleFunc("POST /api/download-dir/reveal", s.revealDownloadAPI)
	mux.HandleFunc("POST /api/relay", s.relayAPI)
	mux.HandleFunc("GET /api/config/export", s.configExportAPI)
	mux.HandleFunc("POST /api/config/import", s.configImportAPI)
	mux.HandleFunc("POST /api/hosts", s.addHost)
	mux.HandleFunc("POST /api/hosts/update", s.updateHost)
	mux.HandleFunc("POST /api/hosts/remove", s.removeHost)
	mux.HandleFunc("POST /api/groups", s.addGroup)
	mux.HandleFunc("POST /api/groups/update", s.updateGroup)
	mux.HandleFunc("POST /api/groups/remove", s.removeGroup)
	mux.HandleFunc("POST /api/groups/tags", s.groupTags)
	mux.HandleFunc("POST /api/policies", s.addPolicy)
	mux.HandleFunc("POST /api/policies/update", s.updatePolicy)
	mux.HandleFunc("POST /api/policies/remove", s.removePolicy)
	mux.HandleFunc("POST /api/envs", s.addEnv)
	mux.HandleFunc("POST /api/envs/update", s.updateEnv)
	mux.HandleFunc("POST /api/envs/remove", s.removeEnv)
	mux.HandleFunc("POST /api/groups/set-env", s.setGroupEnv)
	mux.HandleFunc("GET /api/known-hosts", s.knownHosts)
	mux.HandleFunc("POST /api/known-hosts/remove", s.removeKnownHost)
	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		panic(err)
	}
	files := http.FileServer(http.FS(sub))
	mux.Handle("GET /", files)
	return mux
}

func newService(dir string, allowRemote bool, bearer string) *service {
	if !allowRemote {
		bearer = ""
	} else if bearer == "" {
		bearer = newToken()
	}
	s := &service{dir: dir, allowRemote: allowRemote, bearer: bearer, sessions: map[string]string{}}
	idle, maxLife := session.DefaultIdle, session.DefaultMaxLife
	if cfg, err := config.Load(dir); err == nil && cfg.Session != nil {
		if d, err := session.ParseWindow(cfg.Session.Idle, session.DefaultIdle); err == nil {
			idle = d
		}
		if d, err := session.ParseWindow(cfg.Session.MaxLife, session.DefaultMaxLife); err == nil {
			maxLife = d
		}
	}
	pool, err := session.New(idle, maxLife, s.dialAlias, s.onSessionClose)
	if err != nil {
		pool, _ = session.New(session.DefaultIdle, session.DefaultMaxLife, s.dialAlias, s.onSessionClose)
	}
	s.pool = pool
	if s.pool != nil {
		s.pool.SetBeforeClose(s.noteMaxLife)
	}
	return s
}

// Serve listens until ctx is cancelled, then shuts the server down.
// The UI process owns the session pool. Cancel closes every session it still holds.
func Serve(ctx context.Context, addr, dir string, allowRemote bool, bearer string, diagnose DiagnoseFunc, capture CaptureFunc) error {
	policyhmac.Install()
	confirmgate.Install()
	if err := audit.Maintain(dir); err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	policyhmac.Install()
	confirmgate.Install()
	s := newService(dir, allowRemote, bearer)
	s.diagnose = diagnose
	s.capture = capture
	defer s.closeSockets()
	loopCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go s.pool.Loop(loopCtx)
	srv := &http.Server{
		Addr:              addr,
		Handler:           s.guard(s.routes()),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()
	select {
	case <-ctx.Done():
		s.closeSockets()
		shut, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shut)
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

type service struct {
	capture         CaptureFunc
	diagnose        DiagnoseFunc
	diagnosing      bool
	dir             string
	allowRemote     bool
	bearer          string
	mu              sync.Mutex
	sessions        map[string]string
	tickets         map[string]termTicket
	terms           map[*wsConn]string
	terminalClients map[*ssh.Client]chan struct{}
	sockets         map[*wsConn]struct{}
	pool            *session.Pool
	opMu            sync.Mutex
	operations      map[string]*operation
	textSaves       map[string]bool
	// A pool close has no HTTP response; retain its audit failure for the UI.
	auditCloseFailed bool
	activeTransfers  int
	activeTerminals  int
	sessionSeen      map[string]time.Time
}

func (s *service) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		// alpine-csp does not eval. xterm and Litepicker inject style elements.
		// Tabler paints select and check icons with data: SVG images.
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:")
		if !s.allowRemote && !remoteLoopback(r.RemoteAddr) {
			http.Error(w, "localhost only", http.StatusForbidden)
			return
		}
		if !s.authorize(w, r) {
			return
		}
		switch r.URL.Path {
		case "/api/snapshots/take", "/api/services/diagnose", "/api/exec", "/api/exec/batch", "/api/upload", "/api/download", "/api/relay", "/api/files/change", "/api/files/text", "/api/files/text/save", "/api/terminal/open":
			if r.Method == http.MethodPost {
				if err := audit.Preflight(s.dir, audit.SourceUI, r.URL.Path); err != nil {
					writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "审计不可写，已阻止操作：" + err.Error(), "outcome": "not_started", "retrySafe": true})
					return
				}
			}
		}
		s.mu.Lock()
		auditCloseFailed := s.auditCloseFailed
		s.mu.Unlock()
		if auditCloseFailed && strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set(auditWarningHeader, "failed")
		}
		next.ServeHTTP(w, r)
	})
}

func remoteLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *service) catalog(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.Load(s.dir)
	if err != nil {
		writeFail(w, err)
		return
	}
	type envView struct {
		Name          string `json:"name"`
		Label         string `json:"label,omitempty"`
		Color         string `json:"color,omitempty"`
		MaxMode       string `json:"maxMode"`
		DefaultPolicy string `json:"defaultPolicy,omitempty"`
		Builtin       bool   `json:"builtin,omitempty"`
	}
	type groupView struct {
		Name           string   `json:"name"`
		Label          string   `json:"label,omitempty"`
		Env            string   `json:"env"`
		Hosts          int      `json:"hosts"`
		Policy         string   `json:"policy,omitempty"`
		Allow          []string `json:"allow,omitempty"`
		AllowSet       bool     `json:"allowSet"`
		Deny           []string `json:"deny,omitempty"`
		Confirm        []string `json:"confirm,omitempty"`
		ProtectedPaths []string `json:"protectedPaths,omitempty"`
	}
	type hostView struct {
		ServiceIndex    []config.ServiceInfo `json:"serviceIndex,omitempty"`
		Services        []string             `json:"services,omitempty"`
		Alias           string               `json:"alias"`
		Group           string               `json:"group"`
		Env             string               `json:"env"`
		Host            string               `json:"host"`
		Port            int                  `json:"port"`
		User            string               `json:"user"`
		AgentKey        string               `json:"agentKey,omitempty"`
		Auth            string               `json:"auth"`
		Tags            []string             `json:"tags,omitempty"`
		Policy          string               `json:"policy,omitempty"`
		Allow           []string             `json:"allow,omitempty"`
		AllowSet        bool                 `json:"allowSet"`
		Deny            []string             `json:"deny,omitempty"`
		Confirm         []string             `json:"confirm,omitempty"`
		Via             string               `json:"via,omitempty"`
		Default         bool                 `json:"default,omitempty"`
		TerminalAllowed bool                 `json:"terminalAllowed"`
		TerminalReason  string               `json:"terminalReason,omitempty"`
	}
	var envs []envView
	for name, e := range cfg.Envs {
		if e == nil {
			continue
		}
		envs = append(envs, envView{
			Name: name, Label: e.Label, Color: e.Color,
			MaxMode: string(e.MaxMode), DefaultPolicy: e.DefaultPolicy,
			Builtin: config.IsBuiltinEnv(name),
		})
	}
	var groups []groupView
	for name, g := range cfg.Groups {
		if g == nil {
			continue
		}
		view := groupView{Name: name, Label: g.Label, Env: g.Env, Hosts: len(g.Hosts), Policy: g.Policy}
		fillRules(&view.Allow, &view.AllowSet, &view.Deny, &view.Confirm, g.Allow, g.Deny, g.Confirm)
		view.ProtectedPaths = append([]string(nil), g.ProtectedPaths...)
		groups = append(groups, view)
	}
	var hosts []hostView
	for alias, h := range cfg.Index() {
		if h.Host == nil {
			continue
		}
		view := hostView{
			Alias: alias, Group: h.Group, Env: h.EnvName,
			Host: h.Host.Host, Port: h.Host.PortOrDefault(), User: h.Host.User,
			AgentKey: h.Host.AgentKey, Auth: authOf(h.Host), Tags: h.Host.Tags, Policy: h.Host.Policy,
			Via:     strings.TrimSpace(h.Host.Via),
			Default: cfg.Default == alias,
		}
		eff, err := guard.Resolve(cfg, h, false)
		if err != nil {
			view.TerminalReason = err.Error()
		} else {
			decision := guard.DecideTerminal(eff)
			view.TerminalAllowed = decision.Allowed
			if !decision.Allowed {
				view.TerminalReason = decisionText(decision)
			}
		}
		view.ServiceIndex = h.Host.ServiceIndex()
		for name := range h.Host.Services {
			view.Services = append(view.Services, name)
		}
		sort.Strings(view.Services)
		fillRules(&view.Allow, &view.AllowSet, &view.Deny, &view.Confirm, h.Host.Allow, h.Host.Deny, h.Host.Confirm)
		hosts = append(hosts, view)
	}
	policies := policyCatalog(cfg)
	if envs == nil {
		envs = []envView{}
	}
	if groups == nil {
		groups = []groupView{}
	}
	if hosts == nil {
		hosts = []hostView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"envs": envs, "groups": groups, "hosts": hosts, "policies": policies})
}

type policyView struct {
	BuiltinDifference *catalog.BuiltinDifference `json:"builtinDifference,omitempty"`
	Name              string                     `json:"name"`
	Builtin           bool                       `json:"builtin"`
	Overridden        bool                       `json:"overridden,omitempty"`
	Mode              string                     `json:"mode,omitempty"`
	Allow             []string                   `json:"allow,omitempty"`
	AllowSet          bool                       `json:"allowSet"`
	Deny              []string                   `json:"deny,omitempty"`
	Confirm           []string                   `json:"confirm,omitempty"`
}

func fillRules(allow *[]string, allowSet *bool, deny, confirm *[]string, srcAllow *[]string, srcDeny, srcConfirm []string) {
	if srcAllow != nil {
		*allowSet = true
		*allow = append([]string(nil), (*srcAllow)...)
	}
	if len(srcDeny) > 0 {
		*deny = append([]string(nil), srcDeny...)
	}
	if len(srcConfirm) > 0 {
		*confirm = append([]string(nil), srcConfirm...)
	}
}

func policyCatalog(cfg *config.Config) []policyView {
	var out []policyView
	seen := map[string]bool{}
	for _, name := range guard.BuiltinNames() {
		seen[name] = true
		if cfg.Policies != nil {
			if p, ok := cfg.Policies[name]; ok && p != nil {
				v := policyViewFrom(name, p, true, true)
				v.BuiltinDifference = catalog.CompareBuiltin(name, p)
				out = append(out, v)
				continue
			}
		}
		if p, ok := guard.BuiltinPolicy(name); ok {
			out = append(out, policyViewFrom(name, p, true, false))
		}
	}
	var custom []string
	for name, p := range cfg.Policies {
		if p == nil || seen[name] {
			continue
		}
		custom = append(custom, name)
	}
	sort.Strings(custom)
	for _, name := range custom {
		out = append(out, policyViewFrom(name, cfg.Policies[name], false, false))
	}
	if out == nil {
		out = []policyView{}
	}
	return out
}

func policyViewFrom(name string, p *config.Policy, builtin, overridden bool) policyView {
	view := policyView{Name: name, Builtin: builtin, Overridden: overridden}
	if p == nil {
		return view
	}
	view.Mode = string(p.Mode)
	fillRules(&view.Allow, &view.AllowSet, &view.Deny, &view.Confirm, p.Allow, p.Deny, p.Confirm)
	return view
}

func (s *service) auditList(w http.ResponseWriter, r *http.Request) {
	f, err := filterFromQuery(r)
	if err != nil {
		writeFail(w, err)
		return
	}
	page, size := 1, audit.DefaultPageSize
	if raw := strings.TrimSpace(r.URL.Query().Get("page")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			writeFail(w, fmt.Errorf("invalid page"))
			return
		}
		page = n
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("pageSize")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			writeFail(w, fmt.Errorf("invalid pageSize"))
			return
		}
		size = n
	}
	pg, err := audit.QueryPage(s.dir, f, page, size)
	if err != nil {
		writeFail(w, err)
		return
	}
	stats, err := audit.Stat(s.dir)
	if err != nil {
		writeFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"records": pg.Records, "page": pg.Page, "pageSize": pg.PageSize, "total": pg.Total, "stats": stats,
	})
}

func (s *service) addHost(w http.ResponseWriter, r *http.Request) {
	draft, err := draftFromRequest(r)
	if err != nil {
		writeFail(w, err)
		return
	}
	if err := AddHost(s.dir, draft); err != nil {
		writeFail(w, err)
		return
	}
	s.reconcile()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *service) updateHost(w http.ResponseWriter, r *http.Request) {
	draft, err := draftFromRequest(r)
	if err != nil {
		writeFail(w, err)
		return
	}
	if err := UpdateHost(s.dir, draft); err != nil {
		writeFail(w, err)
		return
	}
	s.reconcile()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *service) removeHost(w http.ResponseWriter, r *http.Request) {
	draft, err := draftFromRequest(r)
	if err != nil {
		writeFail(w, err)
		return
	}
	if err := RemoveHost(s.dir, draft.Alias); err != nil {
		writeFail(w, err)
		return
	}
	s.reconcile()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func filterFromQuery(r *http.Request) (audit.Filter, error) {
	q := r.URL.Query()
	f := audit.Filter{
		Hosts:     splitCSV(q.Get("host")),
		Groups:    splitCSV(q.Get("group")),
		Env:       strings.TrimSpace(q.Get("env")),
		Status:    strings.TrimSpace(q.Get("status")),
		Op:        strings.TrimSpace(q.Get("op")),
		TaskID:    q.Get("taskId"),
		AgentOnly: q.Get("agentMode") == "1",
		Source:    strings.TrimSpace(q.Get("source")),
	}
	if f.TaskID != "" && !audit.ValidTaskID(f.TaskID) {
		return audit.Filter{}, fmt.Errorf("invalid task id")
	}
	if f.Source != "" && !audit.ValidSource(f.Source) {
		return audit.Filter{}, fmt.Errorf("invalid source")
	}
	if f.Status != "" && !audit.ValidStatus(f.Status) {
		return audit.Filter{}, fmt.Errorf("invalid status")
	}
	if f.Op != "" && !audit.ValidOp(f.Op) {
		return audit.Filter{}, fmt.Errorf("invalid op")
	}
	if s := strings.TrimSpace(q.Get("since")); s != "" {
		t, err := audit.ParseBound(s, false)
		if err != nil {
			return audit.Filter{}, err
		}
		f.Since, f.HasSince = t, true
	}
	if s := strings.TrimSpace(q.Get("until")); s != "" {
		t, err := audit.ParseBound(s, true)
		if err != nil {
			return audit.Filter{}, err
		}
		f.Until, f.HasUntil = t, true
	}
	return f, nil
}

func draftFromRequest(r *http.Request) (HostDraft, error) {
	raw, err := readRaw(r)
	if err != nil {
		return HostDraft{}, err
	}
	return draftFromMap(raw)
}

func draftFromMap(raw map[string]json.RawMessage) (HostDraft, error) {
	var d HostDraft
	if v, ok := raw["alias"]; ok {
		_ = json.Unmarshal(v, &d.Alias)
	}
	if v, ok := raw["group"]; ok {
		d.HasGroup = true
		_ = json.Unmarshal(v, &d.Group)
	}
	if v, ok := raw["host"]; ok {
		d.HasAddress = true
		_ = json.Unmarshal(v, &d.Address)
	}
	if v, ok := raw["port"]; ok {
		d.HasPort = true
		var n int
		if err := json.Unmarshal(v, &n); err != nil {
			var s string
			if err2 := json.Unmarshal(v, &s); err2 != nil {
				return HostDraft{}, fmt.Errorf("invalid port")
			}
			parsed, err3 := strconv.Atoi(strings.TrimSpace(s))
			if err3 != nil {
				return HostDraft{}, fmt.Errorf("invalid port")
			}
			n = parsed
		}
		d.Port = &n
	}
	if v, ok := raw["user"]; ok {
		d.HasUser = true
		_ = json.Unmarshal(v, &d.User)
	}
	if v, ok := raw["password"]; ok {
		d.HasPassword = true
		if err := json.Unmarshal(v, &d.Password); err != nil {
			return HostDraft{}, fmt.Errorf("invalid password")
		}
	}
	if v, ok := raw["identity"]; ok {
		d.HasIdentity = true
		_ = json.Unmarshal(v, &d.Identity)
	}
	if v, ok := raw["agentKey"]; ok {
		d.HasAgentKey = true
		if json.Unmarshal(v, &d.AgentKey) != nil {
			return HostDraft{}, fmt.Errorf("invalid agentKey")
		}
	}
	if v, ok := raw["agent"]; ok {
		var agent bool
		if json.Unmarshal(v, &agent) != nil || !agent {
			return HostDraft{}, fmt.Errorf("agent must be true; use a password or identity to switch authentication")
		}
		d.Agent, d.HasAgent = true, true
	}
	if v, ok := raw["via"]; ok {
		d.HasVia = true
		if err := json.Unmarshal(v, &d.Via); err != nil {
			return HostDraft{}, fmt.Errorf("invalid via")
		}
	}
	if v, ok := raw["policy"]; ok {
		d.HasPolicy = true
		_ = json.Unmarshal(v, &d.Policy)
	}
	if v, ok := raw["tags"]; ok {
		d.HasTags = true
		var list []string
		if err := json.Unmarshal(v, &list); err == nil {
			d.Tags = list
		} else {
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				return HostDraft{}, fmt.Errorf("invalid tags")
			}
			d.Tags = splitCSV(s)
		}
	}
	if err := fillRuleFields(raw, &d.Allow, &d.Deny, &d.Confirm, &d.HasAllow, &d.HasDeny, &d.HasConfirm); err != nil {
		return HostDraft{}, err
	}
	d.Actor = "ui"
	if s, ok, err := rawString(raw, "humanConfirm"); err != nil {
		return HostDraft{}, err
	} else if ok {
		d.HumanConfirm = s
	}
	if v, ok := raw["setDefault"]; ok {
		d.SetDefault = truthy(v)
	}
	if v, ok := raw["clearTags"]; ok {
		d.ClearTags = truthy(v)
	}
	return d, nil
}

func truthy(v json.RawMessage) bool {
	var b bool
	if json.Unmarshal(v, &b) == nil {
		return b
	}
	var s string
	if json.Unmarshal(v, &s) == nil {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "1", "true", "on", "yes":
			return true
		}
	}
	return false
}

func splitCSV(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func authOf(h *config.Host) string {
	if h == nil {
		return "unset"
	}
	if h.Auth != "" {
		return h.Auth
	}
	if h.Identity != "" {
		return "key"
	}
	if h.PasswordRef != "" {
		return "password"
	}
	return "unset"
}

func (s *service) addGroup(w http.ResponseWriter, r *http.Request) {
	raw, err := readRaw(r)
	if err != nil {
		writeFail(w, err)
		return
	}
	draft, err := groupFromMap(raw)
	if err != nil {
		writeFail(w, err)
		return
	}
	if err := AddGroup(s.dir, draft); err != nil {
		writeFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *service) updateGroup(w http.ResponseWriter, r *http.Request) {
	raw, err := readRaw(r)
	if err != nil {
		writeFail(w, err)
		return
	}
	draft, err := groupFromMap(raw)
	if err != nil {
		writeFail(w, err)
		return
	}
	if err := UpdateGroup(s.dir, draft); err != nil {
		writeFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *service) removeGroup(w http.ResponseWriter, r *http.Request) {
	raw, err := readRaw(r)
	if err != nil {
		writeFail(w, err)
		return
	}
	name, err := nameFromMap(raw)
	if err != nil {
		writeFail(w, err)
		return
	}
	if err := RemoveGroup(s.dir, name); err != nil {
		writeFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *service) groupTags(w http.ResponseWriter, r *http.Request) {
	raw, err := readRaw(r)
	if err != nil {
		writeFail(w, err)
		return
	}
	group, add, remove, err := tagEditFromMap(raw)
	if err != nil {
		writeFail(w, err)
		return
	}
	if err := ApplyGroupTags(s.dir, group, add, remove); err != nil {
		writeFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *service) addPolicy(w http.ResponseWriter, r *http.Request) {
	s.writePolicy(w, r, AddPolicy)
}

func (s *service) updatePolicy(w http.ResponseWriter, r *http.Request) {
	s.writePolicy(w, r, UpdatePolicy)
}

func (s *service) writePolicy(w http.ResponseWriter, r *http.Request, fn func(string, PolicyDraft) error) {
	raw, err := readRaw(r)
	if err != nil {
		writeFail(w, err)
		return
	}
	draft, err := policyFromMap(raw)
	if err != nil {
		writeFail(w, err)
		return
	}
	if err := fn(s.dir, draft); err != nil {
		writeFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *service) removePolicy(w http.ResponseWriter, r *http.Request) {
	raw, err := readRaw(r)
	if err != nil {
		writeFail(w, err)
		return
	}
	name, err := nameFromMap(raw)
	if err != nil {
		writeFail(w, err)
		return
	}
	phrase, _, err := rawString(raw, "humanConfirm")
	if err != nil {
		writeFail(w, err)
		return
	}
	if err := catalog.RemovePolicyConfirmed(s.dir, name, phrase, "ui"); err != nil {
		writeFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *service) addEnv(w http.ResponseWriter, r *http.Request) {
	raw, err := readRaw(r)
	if err != nil {
		writeFail(w, err)
		return
	}
	draft, err := envFromMap(raw)
	if err != nil {
		writeFail(w, err)
		return
	}
	if !draft.HasMaxMode {
		writeErr(w, http.StatusBadRequest, "maxMode must be readonly, standard, or admin")
		return
	}
	if err := AddEnv(s.dir, draft); err != nil {
		writeFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *service) updateEnv(w http.ResponseWriter, r *http.Request) {
	raw, err := readRaw(r)
	if err != nil {
		writeFail(w, err)
		return
	}
	draft, err := envFromMap(raw)
	if err != nil {
		writeFail(w, err)
		return
	}
	if err := UpdateEnv(s.dir, draft); err != nil {
		writeFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *service) removeEnv(w http.ResponseWriter, r *http.Request) {
	raw, err := readRaw(r)
	if err != nil {
		writeFail(w, err)
		return
	}
	name, err := nameFromMap(raw)
	if err != nil {
		writeFail(w, err)
		return
	}
	if err := RemoveEnv(s.dir, name); err != nil {
		writeFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"ok": false, "error": msg})
}

func writeFail(w http.ResponseWriter, err error) {
	var ce *confirmgate.Error
	if errors.As(err, &ce) {
		writeJSON(w, http.StatusConflict, map[string]any{
			"ok": false, "needsConfirm": true, "confirm": ce.Phrase, "error": ce.Error(),
		})
		return
	}
	writeErr(w, http.StatusBadRequest, err.Error())
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	if w.Header().Get(auditWarningHeader) != "" {
		if fields, ok := v.(map[string]any); ok {
			fields["auditWarning"] = "failed"
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}
