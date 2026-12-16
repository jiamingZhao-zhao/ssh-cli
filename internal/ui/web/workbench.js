// Extra workspace views share the existing transport, prompts and operation IDs.
const commandExamples = [
  {name: "磁盘空间", body: "df -h"},
  {name: "内存使用", body: "free -h"},
  {name: "查看日志末尾", body: "tail -n {{lines}} {{path}}"}
];

function templateFields(text) {
  return [...new Set(Array.from(text.matchAll(/\{\{([a-zA-Z][a-zA-Z0-9_]{0,39})\}\}/g), m => m[1]))];
}

function expandTemplate(text, values) {
  // Values are single literal tokens, never shell fragments or expansions.
  const command = text.replace(/\{\{([a-zA-Z][a-zA-Z0-9_]{0,39})\}\}/g, (_, key) => {
    const value = values["arg_" + key] || "";
    if (!/^[\p{L}\p{N}_.:/@,+%=-]{1,1024}$/u.test(value)) throw new Error("请填写 " + key + "，参数仅支持单个名称、数字或路径。");
    return value;
  }).trim();
  if (!command || command.includes("{{") || command.includes("}}")) throw new Error("请填写命令，参数格式为 {{name}}。");
  return command;
}

function groupInvestigations(records) {
  const groups = [], last = new Map();
  for (const rec of records) {
    const actor = rec.actor || "cli";
    const key = JSON.stringify([actor, rec.host, rec.env, !!rec.agent_mode]);
    const time = Date.parse(rec.time);
    let group = last.get(key);
    if (!group || !Number.isFinite(time) || Math.abs(group.previous - time) > 15 * 60000) {
      group = { id: rec.id || String(groups.length), host: rec.host, actor, env: rec.env,
        agent: !!rec.agent_mode, newest: rec.time, steps: [], issues: 0 };
      groups.push(group);
      last.set(key, group);
    }
    group.previous = Number.isFinite(time) ? time : Infinity;
    group.steps.unshift(rec);
    if (rec.status !== "ok") group.issues++;
  }
  return groups;
}

function editorLanguage(name) {
  const ext = name.toLowerCase().split(".").pop();
  if (/nginx.*\.conf$/i.test(name)) return "nginx";
  const languages = {sh:"bash",bash:"bash",bashrc:"bash",profile:"bash",zsh:"bash",js:"javascript",ts:"typescript",
    json:"json",jsonl:"json",py:"python",sql:"sql",css:"css",html:"xml",xml:"xml",yml:"yaml",yaml:"yaml",
    ini:"ini",toml:"ini",conf:"ini",cfg:"ini",service:"ini",env:"properties",properties:"properties",md:"markdown",ps1:"powershell"};
  return Object.hasOwn(languages,ext) ? languages[ext] : "";
}

function editorDiff(before, after) {
  // Keep memory/DOM use bounded even for a wholesale replacement of a 5 MiB file.
  if (before.length + after.length > 1000000) return null;
  const changes = EditorTools.diffLines(before, after, {timeout: 150, maxEditLength: 1500});
  if (!changes) return null;
  const rows = [];
  let old = 1, next = 1, added = 0, removed = 0;
  for (const change of changes) {
    const type = change.added ? "add" : change.removed ? "del" : "same";
    const lines = change.value.split("\n");
    if (!lines.at(-1)) lines.pop();
    for (let i = 0; i < lines.length; i++) {
      if (type === "same" && lines.length > 8 && i === 3) {
        const skip = lines.length - 6;
        rows.push({type:"skip", text:"… " + skip + " 行未改动"});
        old += skip; next += skip; i += skip;
      }
      const last = i === lines.length - 1 && !change.value.endsWith("\n");
      rows.push({type, old: change.added ? "" : old++, next: change.removed ? "" : next++,
        text: (change.added ? "+ " : change.removed ? "− " : "  ") + lines[i] + (last ? "  ⟵ 无结尾换行" : "")});
      if (change.added) added++;
      if (change.removed) removed++;
      if (rows.length > 1800) return null;
    }
  }
  return {rows, added, removed};
}

function workbench() {
  return {
    monitor: {targets: [], rows: [], busy: false, query: "", auto: false, epoch: 0, timer: 0},
    diagnosis: {alias:"", name:"", offset:"+08:00", busy:false, report:null, error:""},
    historyLog: {alias:"", mode:"agent", page:1, total:0, groups:[], busy:false, error:"", selected:""},
    templates: [], examples: commandExamples,
    recipe: {name:"", body:"", alias:"", args:{}, preview:null, error:"", busy:false, index:-1},
    splitPeer: "", splitRight: "",
    editorView: "edit", editorChanges: null,

    initWorkbench() {
      const saved = this.loadPrefs().templates;
      if (Array.isArray(saved)) this.templates = saved.filter(t => t && typeof t.name === "string" && typeof t.body === "string");
    },

    changeTool(view) {
      if (view !== "monitor") this.stopMonitor();
      if (view !== "diagnose") this.abortRead("diagnosis");
      if (view !== "investigations") this.abortRead("investigations");
      if (view === "investigations") this.loadInvestigations();
    },

    monitorChoices() {
      const q = this.monitor.query.trim().toLowerCase();
      return this.sortedHosts().filter(h => this.hostSearchMatches(h, q));
    },

    clearMonitor() {
      this.stopMonitor();
      this.monitor.targets = [];
      this.monitor.rows = [];
    },

    toggleMonitor(alias) {
      const m = this.monitor;
      if (m.busy) return;
      if (m.targets.includes(alias)) m.targets = m.targets.filter(v => v !== alias);
      else if (m.targets.length < 16) m.targets.push(alias);
      else return this.toast("一次最多查看 16 台主机。", "bad");
      this.stopMonitor();
      m.rows = m.rows.filter(row => m.targets.includes(row.alias));
    },

    monitorSelected() {
      const names = this.selectedAliases().filter(alias => this.hostByAlias(alias));
      if (!names.length || names.length > 16) return this.toast("请选择 1 至 16 台主机。", "bad");
      this.stopMonitor();
      this.monitor.targets = names;
      this.monitor.rows = [];
      this.show("monitor");
    },

    stopMonitor() {
      const m = this.monitor;
      clearTimeout(m.timer);
      this.abortRead("monitor");
      m.epoch++;
      m.busy = m.auto = false;
      for (const row of m.rows) if (row.busy) { row.busy = false; row.metrics = null; row.at = ""; row.error = "已停止"; }
    },

    setMonitorAuto(on) {
      const m = this.monitor;
      m.auto = !!on;
      clearTimeout(m.timer);
      if (on && !m.busy) this.refreshMonitor();
    },

    async refreshMonitor() {
      const m = this.monitor;
      if (m.busy || !m.targets.length || !this.is("monitor")) return;
      clearTimeout(m.timer);
      const signal = this.replaceRead("monitor"), epoch = ++m.epoch;
      m.busy = true;
      const last = new Map(m.rows.map(row => [row.alias, row]));
      m.rows = m.targets.map(alias => ({alias, busy:true, error:"", metrics:last.get(alias)?.metrics || null, at:last.get(alias)?.at || ""}));
      let index = 0;
      const worker = async () => {
        while (epoch === m.epoch && index < m.rows.length) {
          const row = m.rows[index++];
          try {
            if (!this.hostByAlias(row.alias)) throw new Error("主机已移除");
            const data = await this.postRead("/api/metrics", {alias:row.alias}, signal);
            if (epoch !== m.epoch) return;
            if (data.alias !== row.alias || !data.connected) throw new Error("未取得当前主机的快照");
            row.metrics = data;
          } catch (error) {
            if (epoch !== m.epoch) return;
            row.metrics = null;
            row.error = error.message;
          }
          row.busy = false;
          row.at = row.metrics ? new Date().toLocaleTimeString() : "";
        }
      };
      await Promise.all([worker(), worker(), worker()]);
      if (epoch !== m.epoch) return;
      m.busy = false;
      if (m.auto) m.timer = setTimeout(() => this.refreshMonitor(), 30000);
    },

    monitorMeters(data) {
      const disks = (data.disks || []).map(d => ({mount:d.mount, value:this.diskPct(d.percent)}))
        .filter(d => d.value != null).sort((a,b) => b.value - a.value);
      return [{label:"CPU", value:data.cpuPercent}, {label:"内存", value:this.memPct(data.mem)},
        {label:"磁盘 " + (disks.length ? disks[0].mount : ""), value:disks.length ? disks[0].value : null}];
    },

    openDiagnosis(alias) {
      this.diagnosis.alias = alias;
      this.pickDiagnosisHost();
      this.show("diagnose");
    },

    registeredServices() {
      const host = this.hostByAlias(this.diagnosis.alias);
      return (host && host.services) || [];
    },

    selectService(name) {
      this.diagnosis.name = name;
      this.diagnosis.error = "";
      this.diagnosis.report = null;
    },

    pickDiagnosisHost() {
      this.diagnosis.name = this.registeredServices()[0] || "";
      this.diagnosis.report = null;
      this.diagnosis.error = "";
    },

    diagnosticReason(reason) {
      const labels = {
        "host policy prohibits data outflow":"当前主机禁止带回数据",
        "query denied by policy":"策略禁止此项查询",
        "query requires separate confirmation":"这项查询需要单独确认，已跳过",
        "permission denied by remote account":"远端账号没有读取权限",
        "query did not complete":"查询未完成，请检查连接",
        "no TCP port registered":"未登记 TCP 端口",
        "no log path registered":"未登记日志路径",
        "no registered source could be read":"所有已登记的日志均无法读取",
        "all registered sources blocked by policy":"策略禁止读取所有已登记的日志",
        "one or more sources have incomplete or unattributed evidence":"部分日志覆盖不足，或无法归属到所选服务"
      };
      return labels[reason] || reason || "";
    },

    evidenceLabel(state) {
      return ({observed:"已读取", partial:"信息不完整", not_configured:"未配置", blocked:"策略限制", unavailable:"无法读取"})[state] || state;
    },

    async diagnoseService() {
      const d = this.diagnosis;
      if (d.busy || !d.alias || !d.name.trim()) return;
      const signal = this.replaceRead("diagnosis");
      d.busy = true; d.report = null; d.error = "";
      try {
        const data = await this.postRead("/api/services/diagnose", {alias:d.alias, name:d.name.trim(), offset:d.offset.trim()}, signal);
        if (!signal || !signal.aborted) { d.report = data.report; this.noteAudit(d.report); }
      } catch (err) {
        if (err.name !== "AbortError") d.error = err.message;
      } finally { d.busy = false; }
    },

    async loadInvestigations(page) {
      const h = this.historyLog;
      const signal = this.replaceRead("investigations");
      h.page = page || 1; h.busy = true; h.groups = []; h.error = ""; h.total = 0;
      const params = new URLSearchParams({source:"cli", page:String(h.page), pageSize:"100"});
      if (h.alias) params.set("host", h.alias);
      if (h.mode === "agent") params.set("agentMode", "1");
      try {
        const response = await this.readJSON(await this.api("/api/audit?" + params, {signal}));
        if (signal && signal.aborted) return;
        h.total = response.total || 0;
        h.groups = groupInvestigations(response.records || []);
        h.selected = h.groups.length ? h.groups[0].id : "";
      } catch (err) {
        if (err.name !== "AbortError") h.error = err.message;
      } finally { if (!signal || !signal.aborted) h.busy = false; }
    },

    currentInvestigation() {
      return this.historyLog.groups.find(g => g.id === this.historyLog.selected);
    },

    chooseRecipe(item, index) {
      const r = this.recipe;
      if (r.busy || this.execBusy) return;
      Object.assign(r, {name:item ? item.name : "", body:item ? item.body : "", args:{}, preview:null, error:"", index});
    },

    storeRecipes(next) {
      try { this.savePrefs({templates: next}); }
      catch (err) { this.toast("浏览器无法保存收藏。", "bad"); return false; }
      this.templates = next;
      return true;
    },

    saveRecipe() {
      const r = this.recipe, next = this.templates.slice();
      const item = {name:r.name.trim(), body:r.body.trim()};
      if (!item.name || !item.body) { r.error = "请填写收藏名称和命令。"; return; }
      const index = r.index < 0 ? next.length : r.index;
      next[index] = item;
      if (this.storeRecipes(next)) { r.index = index; r.error = ""; this.toast("已保存到当前浏览器。", "good"); }
    },

    async deleteRecipe() {
      const index = this.recipe.index;
      if (index < 0 || !await this.askConfirm("删除收藏「" + this.templates[index].name + "」？")) return;
      if (this.storeRecipes(this.templates.filter((_,i) => i !== index))) this.chooseRecipe(null,-1);
    },

    setRecipeArg(field, value) {
      this.recipe.args["arg_" + field] = value;
      this.recipe.preview = null;
    },

    recipeFields() { return templateFields(this.recipe.body); },

    recipePayload() {
      const r = this.recipe;
      if (!this.hostByAlias(r.alias)) throw new Error("请选择主机。");
      return {alias:r.alias, command:expandTemplate(r.body, r.args), timeout:this.draft.commandTimeout || "30s", allowOutflow:false};
    },

    recipeCurrent() {
      try { return this.recipe.preview && JSON.stringify(this.recipePayload()) === this.recipe.preview.key; }
      catch (err) { return false; }
    },

    async previewRecipe() {
      const r = this.recipe;
      if (r.busy || this.execBusy || this.execUncertain) return;
      r.error = ""; r.preview = null; r.busy = true;
      try {
        const payload = this.recipePayload();
        const data = await this.postRead("/api/exec/preview",payload);
        if (!data.planDigest || !data.hosts || data.hosts.length !== 1 || data.hosts[0].alias !== payload.alias) throw new Error("未收到完整的预检结果。");
        r.preview = {key:JSON.stringify(payload), command:payload.command, host:data.hosts[0], digest:data.planDigest, allowed:data.canExecute};
      } catch (err) { r.error = err.message; }
      finally { r.busy = false; }
    },

    async executeRecipe() {
      const r = this.recipe;
      if (r.busy || this.execBusy || this.execUncertain || !this.recipeCurrent() || !r.preview.allowed) return;
      const payload = {...this.recipePayload(), planDigest:r.preview.digest};
      r.preview = null;
      await this.runExec(payload);
    },

    splitOptions() { return this.termTabs.filter(tab => tab.id !== this.termActive); },

    splitTerminal(peer) {
      if (peer && !this.splitOptions().some(t => t.id === peer)) return;
      this.splitPeer = peer;
      this.splitRight = peer;
      this.layoutPanes();
      this.fitActive(false);
    },

    layoutPanes() {
      termMap.forEach(entry => {
        entry.pane.classList.toggle("active",entry.id === this.termActive);
        entry.pane.classList.toggle("split-peer",entry.id === this.splitPeer);
        entry.pane.classList.toggle("split-right",entry.id === this.splitRight);
        if (entry.pane.dataset) {
          const tab = this.termTabs.find(t => t.id === entry.id);
          if (tab) entry.pane.dataset.caption = this.terminalTabLabel(tab) + "  ·  " + this.terminalTabState(tab);
        }
      });
    },

    editorLanguageName() { return this.textEdit && editorLanguage(this.textEdit.name); },

    reviewFileSave() {
      if (this.editorView !== "diff") { this.editMode("diff"); return; }
      return this.saveFileText();
    },

    editMode(mode) {
      const e = this.textEdit;
      if (!e) return;
      this.editorView = mode;
      this.editorChanges = null;
      if (mode === "diff") this.editorChanges = editorDiff(e.original,e.value);
      if (mode === "highlight") this.$nextTick(() => {
        if (this.textEdit !== e || this.editorView !== mode) return;
        const pre = document.getElementById("code-preview");
        if (!pre) return;
        const lang = editorLanguage(e.name);
        // highlight.js escapes source text. Only its formatted output is HTML.
        if (lang && e.value.length <= 200000) pre.innerHTML = EditorTools.highlight(e.value,lang);
        else pre.textContent = e.value;
      });
    },

    async compareRemote() {
      const e = this.textEdit;
      if (!e || e.busy) return;
      const guard = () => {
        if (this.textEdit !== e || !this.fileScopeCurrent(e.scope)) throw new Error("连接或目录已变化，请保留草稿并重新打开文件。");
      };
      e.busy = true;
      try {
        guard();
        const data = await this.postJSON("/api/files/text",{alias:e.scope.alias, path:e.path},guard);
        guard();
        if (e.fingerprint !== data.fingerprint) throw new Error("主机连接配置已变化，未替换原始版本。");
        this.editorChanges = editorDiff(data.snapshot.content.replace(/\r\n?/g,"\n"), e.value);
        this.editorView = "remote";
        e.conflict = data.snapshot.version !== e.version;
        e.message = e.conflict ? "远端版本已变化。草稿已保留，请复制后重新打开文件并合并修改。" :
          "远端版本与打开时相同。" + (e.uncertain ? "保存结果待核验，请先重新打开文件。" : "");
      } catch (err) { e.message = err.message; }
      finally { e.busy = false; }
    },

    async copyDraft() {
      try { await navigator.clipboard.writeText(this.textEdit.value); this.toast("已复制草稿。", "good"); }
      catch (err) { this.toast("复制失败，请在编辑区手动复制。", "bad"); }
    }
  };
}
