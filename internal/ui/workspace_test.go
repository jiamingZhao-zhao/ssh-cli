package ui

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/sshtest"
)

func TestWorkspaceChrome(t *testing.T) {
	dir := t.TempDir()
	h := Handler(dir, false)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "127.0.0.1:9"
	req.Host = "127.0.0.1"
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("page %d", rr.Code)
	}
	body := rr.Body.String()
	start := strings.Index(body, `class="ws"`)
	if start < 0 {
		t.Fatal("terminal view missing")
	}
	rest := body[start:]
	end := strings.Index(rest, `data-view="hosts"`)
	if end < 0 {
		t.Fatal("hosts view missing")
	}
	chunk := rest[:end]
	for _, s := range []string{
		`data-pane="overview"`,
		`data-pane="terminal"`,
		`data-pane="files"`,
		`data-pane="history"`,
		"文件",
		"历史",
		"beginSplit",
		"ws-overview",
		"CPU",
		"内存",
		"ws-download-lane",
		"拖到这里下载",
		"复制路径",
		"打开方式",
		"转到",
		"传输队列",
		"还没有打开的终端",
		"ws-via",
		"清除已完成",
		"workspaceGrid",
		"ws-split",
		"ws-disk-label",
		"ws-disk-mount",
		"diskText",
		"选择下载目录",
		"ws-dl-empty-box",
		"diskMeters",
		"diskMountLabel",
		"pickDownloadDir",
		"ws-file-status",
		`x-show="hasFinishedTransfers()"`,
		"ws-folder",
		"openProc",
		"procShort",
		"ws-proc-row",
		"procRows",
		"ws-proc-empty",
		"ws-dl-head",
		"主机名称：",
		"主机别名：",
		`id="ws-net-chart"`,
		"openDownloadFolder",
		"打开所在目录",
		"fileSize",
		`@click="openProcRow(p)"`,
	} {
		if !strings.Contains(chunk, s) {
			t.Fatalf("workspace missing %s", s)
		}
	}
	if strings.Contains(chunk, `data-pane="commands"`) {
		t.Fatal("command tab is out of scope")
	}
	for _, s := range []string{
		`class="ws-kicker">主机`,
		`class="ws-kicker">进程`,
		`class="ws-kicker">网络`,
		`class="ws-kicker">终端`,
		"网页下载暂限",
		"63 MiB",
		"进程详情",
		`btn btn-outline-secondary btn-sm ws-proc-detail`,
	} {
		if strings.Contains(chunk, s) {
			t.Fatalf("workspace still has %s", s)
		}
	}
	if !strings.Contains(body, "启动命令") || strings.Contains(body, "进程详情") {
		t.Fatal("row detail should show 启动命令 and not 进程详情")
	}
	if strings.Contains(chunk, "ws-row-detail") || strings.Contains(chunk, ">详情<") {
		t.Fatal("process rows should open on row click, without a 详情 link")
	}
	if strings.Contains(chunk, `class="ws-meter" x-show="workspaceLive()"`) || strings.Contains(chunk, "没有磁盘数据") {
		t.Fatal("cpu, memory, swap, and disk meters should stay in the fixed layout")
	}
	if strings.Contains(chunk, "在线") || strings.Contains(chunk, "badge bg-green-lt") || strings.Contains(chunk, "badge bg-secondary-lt") || strings.Contains(chunk, "ws-status") {
		t.Fatal("overview title should not show an online status badge")
	}
	for _, s := range []string{`x-text="overviewTitle()"`, `x-text="overviewStatus()"`, `x-text="overviewIP()"`, `@click="copyOverviewIP()"`, `class="ws-ip"`, `class="ws-conn"`} {
		if !strings.Contains(chunk, s) {
			t.Fatalf("overview header missing %s", s)
		}
	}
	if strings.Contains(chunk, `x-text="overviewAddr()"`) {
		t.Fatal("overview header should not stack user@ip:port")
	}
	if strings.Contains(body, "不套用允许") || strings.Contains(body, "不记按键") {
		t.Fatal("terminal policy blurb should be gone")
	}
	filesAt := strings.Index(chunk, `data-pane="files"`)
	if filesAt < 0 {
		t.Fatal("files pane missing")
	}
	filesPart := chunk[filesAt:]
	if strings.Contains(filesPart, "还没有打开终端") || strings.Contains(filesPart, "打开终端或点「连接」后再列出目录和历史") {
		t.Fatal("files and history should stay blank when nothing is open")
	}
	if strings.Contains(chunk, `placeholder="留空使用本机 Downloads"`) {
		t.Fatal("download dir should be a folder picker, not a typed path")
	}
	for _, s := range []string{"收起菜单", "展开菜单", "navCollapsed", `x-show="!is('terminal')"`, "is-terminal"} {
		if !strings.Contains(body, s) {
			t.Fatalf("shell missing %s", s)
		}
	}
	jsReq := httptest.NewRequest(http.MethodGet, "/app.js", nil)
	jsReq.RemoteAddr = "127.0.0.1:9"
	jsReq.Host = "127.0.0.1"
	jsRR := httptest.NewRecorder()
	h.ServeHTTP(jsRR, jsReq)
	script := jsRR.Body.String()
	for _, s := range []string{"refreshFiles", "loadHistory", "refreshMetrics", "beginSplit", "wsDownload", "wsUpload", "wsSide", "enqueueUploads", "cancelTransfer", "clearFinishedTransfers", "pickDownloadDir", "downloadDirLabel", "useDefaultDownloadDir", "paintNetChart", "openProc", "openProcRow", "procRows", "canOpenDownload", "openDownloadFolder", "fileSize", "abortRead", "postRead", "互相绕回去", "先添加那台跳板并保存", "_sessionWait", "plainBodyMessage", "请求被拒绝：缺少 CSRF，请刷新页面", "navCollapsed", "X-CSRF-Token", "ensureFsRoot", "treeLabel", "diskText", "diskMountLabel", "visibleDisks", "diskMeters", "overviewTitle", "overviewStatus", "overviewIP", "copyOverviewIP", "procShort", "terminalStatusLine", "application/x-ndjson", "readNDJSON", "写入远端", `postJSON("/api/download-dir"`, `postJSON("/api/download-dir/reveal"`, "slice(0, 5)"} {
		if !strings.Contains(script, s) {
			t.Fatalf("app.js missing %s", s)
		}
	}
	if strings.Contains(script, "await res.json()") || strings.Contains(script, "res.json()") {
		t.Fatal("app.js still parses responses with res.json()")
	}
	if strings.Contains(script, "slice(0, 7)") {
		t.Fatal("process table still keeps seven rows")
	}
	if strings.Contains(script, "128 MiB") || strings.Contains(script, "63 MiB") || strings.Contains(script, "new Blob(chunks)") {
		t.Fatal("ui still caps transfers in a browser blob")
	}
	cssReq := httptest.NewRequest(http.MethodGet, "/app.css", nil)
	cssReq.RemoteAddr = "127.0.0.1:9"
	cssReq.Host = "127.0.0.1"
	cssRR := httptest.NewRecorder()
	h.ServeHTTP(cssRR, cssReq)
	style := cssRR.Body.String()
	for _, s := range []string{"border-inline-end: 0", "text-align: center", "pager-jump", "empty-ico", "navbar-folded", "is-terminal .ws", "max-width: none"} {
		if !strings.Contains(style, s) {
			t.Fatalf("app.css missing %s", s)
		}
	}
	procAt := strings.Index(style, ".ws-proc td")
	if procAt < 0 {
		t.Fatal("process table rule missing")
	}
	proc := style[procAt:]
	if end := strings.Index(proc, "}"); end >= 0 {
		proc = proc[:end]
	}
	if strings.Contains(proc, "transparent") {
		t.Fatal("process table still hides grid lines")
	}
	sideAt := strings.Index(style, ".ws-side {")
	if sideAt < 0 {
		t.Fatal("side column rule missing")
	}
	side := style[sideAt:]
	if end := strings.Index(side, "}"); end >= 0 {
		side = side[:end]
	}
	if !strings.Contains(side, "grid-row: 1 / span 3") || !strings.Contains(side, "display: flex") || strings.Contains(side, "--ws-lower") {
		t.Fatal("side column should fill the workspace independently of the file split")
	}
	if strings.Contains(chunk, "ws-dl-foot") || strings.Index(chunk, "ws-dl-head") > strings.Index(chunk, "ws-dl-body") {
		t.Fatal("transfer queue heading should appear above the queue body")
	}
	railAt := strings.Index(style, ".ws-dl-rail {")
	if railAt < 0 {
		t.Fatal("transfer rail rule missing")
	}
	rail := style[railAt:]
	if end := strings.Index(rail, "}"); end >= 0 {
		rail = rail[:end]
	}
	if !strings.Contains(rail, "flex: 1") || strings.Contains(rail, "grid-row: 3") {
		t.Fatal("transfer queue should fill the remaining sidebar height")
	}
}

func workspacePathFixture(t *testing.T, path string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"alias": "box", "path": path, "source": "cli"})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestWorkspaceListHistoryMetrics(t *testing.T) {
	srv, err := sshtest.Start("tester", "ui-secret", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		done := make(chan struct{})
		go func() {
			srv.Close()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	})
	host, port, err := net.SplitHostPort(srv.Addr)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	h := Handler(dir, false)
	post := func(path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:9"
		req.Host = "127.0.0.1"
		req.Header.Set("Content-Type", "application/json")
		attachCSRF(t, h, req)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}
	if rr := post("/api/groups", `{"name":"sandbox","env":"dev"}`); rr.Code != 200 {
		t.Fatalf("group %d %s", rr.Code, rr.Body.String())
	}
	add := `{"alias":"box","group":"sandbox","host":"` + host + `","port":` + port + `,"user":"tester","password":"ui-secret"}`
	if rr := post("/api/hosts", add); rr.Code != 200 {
		t.Fatalf("host %d %s", rr.Code, rr.Body.String())
	}

	listDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(listDir, "note.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	rr := post("/api/files/list", workspacePathFixture(t, listDir))
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), "note.txt") {
		t.Fatalf("list %d %s", rr.Code, rr.Body.String())
	}
	miss := post("/api/files/list", workspacePathFixture(t, filepath.Join(listDir, "nope")))
	if miss.Code == 200 {
		t.Fatalf("missing list %s", miss.Body.String())
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.WriteFile(filepath.Join(home, ".bash_history"), []byte("echo password=ui-secret\nuptime\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rr = post("/api/history", `{"alias":"box","lines":20,"source":"cli"}`)
	if rr.Code != 200 {
		t.Fatalf("history %d %s", rr.Code, rr.Body.String())
	}
	var hist struct {
		Found  bool     `json:"found"`
		Lines  []string `json:"lines"`
		Source string   `json:"source"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &hist); err != nil {
		t.Fatal(err)
	}
	if !hist.Found || hist.Source != "" || strings.Contains(strings.Join(hist.Lines, "\n"), "ui-secret") {
		t.Fatalf("history body %#v", hist)
	}
	text := readAuditMaybe(t, dir)
	if !strings.Contains(text, `"op":"history"`) || !strings.Contains(text, `"op":"list"`) || !strings.Contains(text, `"source":"ui"`) || strings.Contains(text, "ui-secret") {
		t.Fatalf("workspace file/history audit\n%s", text)
	}

	if closed := post("/api/sessions/close", `{"alias":"box"}`); closed.Code != 200 {
		t.Fatalf("close %d %s", closed.Code, closed.Body.String())
	}
	empty := t.TempDir()
	t.Setenv("HOME", empty)
	rr = post("/api/history", `{"alias":"box","source":"ui"}`)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"found":false`) || !strings.Contains(rr.Body.String(), `"status":"empty"`) {
		t.Fatalf("empty history %d %s", rr.Code, rr.Body.String())
	}

	metrics := post("/api/metrics", `{"alias":"box","source":"cli"}`)
	if metrics.Code != 200 || !strings.Contains(metrics.Body.String(), `"connected":true`) {
		t.Fatalf("metrics %d %s", metrics.Code, metrics.Body.String())
	}
	text = readAuditMaybe(t, dir)
	if !strings.Contains(text, `"op":"metrics"`) || !strings.Contains(text, `"source":"ui"`) {
		t.Fatalf("metrics audit\n%s", text)
	}

	if rr := post("/api/policies", `{"name":"tight","mode":"readonly","allow":["uptime"]}`); rr.Code != 200 {
		t.Fatalf("policy %d %s", rr.Code, rr.Body.String())
	}
	if rr := post("/api/groups/update", `{"name":"sandbox","policy":"tight"}`); rr.Code != 200 {
		t.Fatalf("group %d %s", rr.Code, rr.Body.String())
	}
	denied := post("/api/history", `{"alias":"box","source":"ui"}`)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("forged source did not keep policy %d %s", denied.Code, denied.Body.String())
	}
	deniedList := post("/api/files/list", `{"alias":"box","path":".","source":"ui"}`)
	if deniedList.Code != http.StatusForbidden {
		t.Fatalf("list policy %d %s", deniedList.Code, deniedList.Body.String())
	}
	browser := func(path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:9"
		req.Host = "127.0.0.1"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://127.0.0.1")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Sec-Fetch-Dest", "empty")
		req.Header.Set("Sec-Fetch-Mode", "cors")
		attachCSRF(t, h, req)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}
	allowed := browser("/api/history", `{"alias":"box","source":"cli"}`)
	if allowed.Code != 200 {
		t.Fatalf("browser history should skip policy %d %s", allowed.Code, allowed.Body.String())
	}
	text = readAuditMaybe(t, dir)
	if !strings.Contains(text, `"op":"history"`) || !strings.Contains(text, `"source":"ui"`) {
		t.Fatalf("browser history audit\n%s", text)
	}
}
