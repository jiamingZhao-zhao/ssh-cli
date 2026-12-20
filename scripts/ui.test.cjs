// Browser-independent regressions; Node is only needed by contributors/CI.
const { test } = require('node:test');
const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { join } = require('node:path');
const vm = require('node:vm');
const source = ['editor-tools.min.js', 'workbench.js', 'app.js'].map(file => readFileSync(join(__dirname, '../internal/ui/web', file), 'utf8')).join('\n');

test('owned UI sources are strict UTF-8 and retain Chinese labels', () => {
  for (const file of ['app.js', 'app.css', 'workbench.js', 'workbench.css', 'index.html']) {
    const bytes = readFileSync(join(__dirname, '../internal/ui/web', file));
    const text = new TextDecoder('utf-8', { fatal: true }).decode(bytes);
    assert.ok(!text.includes('\uFFFD'), file + ' contains a replacement character');
    if (file === 'index.html') {
      for (const label of ['主机名称：', '主机别名：', '传输队列', '文件', '历史']) assert.ok(text.includes(label), label);
      assert.ok(!text.includes('不写入审计'));
    }
  }
});
function deferred() {
  let resolve, reject;
  const promise = new Promise((yes, no) => { resolve = yes; reject = no; });
  return { promise, resolve, reject };
}
function fixture() {
  const timers = [];
  const sandbox = { AbortController, TextDecoder, TextEncoder, Blob, crypto: require('node:crypto').webcrypto,
    document: { hidden: false, addEventListener() {}, getElementById() { return null; } },
    setTimeout(fn) { timers.push(fn); return timers.length; }, clearTimeout(id) { timers[id - 1] = null; } };
  sandbox.window = sandbox;
  sandbox.requestAnimationFrame = sandbox.setTimeout;
  sandbox.cancelAnimationFrame = sandbox.clearTimeout;
  vm.createContext(sandbox); vm.runInContext(source, sandbox);
  const app = sandbox.sshui();
  app.loadAudit = app.loadDashboard = app.loadSessions = () => {};
  return { app, timers, sandbox };
}

test('text editor preserves CRLF and pins saves to the opened host and version', async () => {
  const { app } = fixture();
  const scope = { alias: 'box', dir: '/etc', seq: 1 };
  let current = true, posted;
  app.fileScope = () => scope;
  app.fileScopeCurrent = () => current;
  app.openDialog = (key) => { app.dialog[key] = true; };
  app.restoreDialogFocus = app.refreshFiles = app.toast = () => {};
  app.postJSON = async (path, payload, guard) => {
    guard();
    if (path === '/api/files/text') return { snapshot: { content: 'first\r\n', version: 'revision' }, fingerprint: 'connection', writable: true };
    posted = { path, payload };
    return { outcome: 'completed' };
  };
  await app.openFileText({ name: 'app.conf', path: '/etc/app.conf', size: 7 });
  assert.equal(app.textEdit.value, 'first\n');
  assert.equal(app.dialog.text, true);
  app.textEdit.value = 'changed\n';
  current = false;
  await app.saveFileText();
  assert.equal(posted, undefined);
  assert.match(app.textEdit.message, /未保存/);
  current = true;
  await app.saveFileText();
  assert.equal(posted.path, '/api/files/text/save');
  assert.equal(posted.payload.alias, 'box');
  assert.equal(posted.payload.fingerprint, 'connection');
  assert.equal(posted.payload.version, 'revision');
  assert.equal(posted.payload.content, 'changed\r\n');
  assert.equal(app.textEdit, null);
});

function hostFilterFixture() {
  const f = fixture();
  f.app.catalog = {
    envs: [{ name: 'dev', label: '开发' }, { name: 'test', label: '测试' }, { name: 'prod', label: '生产' }],
    groups: [{ name: 'app-test', label: '应用测试' }, { name: 'app-prod', label: '应用生产' }, { name: 'infra', label: '基础设施' }],
    hosts: [
      { alias: 'test-a', env: 'test', group: 'app-test', host: '192.0.2.10', user: 'deploy', tags: ['web'] },
      { alias: 'test-b', env: 'test', group: 'app-test', host: '192.0.2.11', user: 'deploy', tags: ['worker'] },
      { alias: 'prod-a', env: 'prod', group: 'app-prod', host: '192.0.2.20', user: 'deploy', tags: ['web'] },
      { alias: 'dev-a', env: 'dev', group: 'infra', host: '192.0.2.30', user: 'root', tags: [] }
    ]
  };
  return f;
}

test('quick hosts prioritize exact aliases, pins, sessions and recent CLI records without stale names', () => {
  const { app } = hostFilterFixture();
  const saved = [];
  app.savePrefs = value => saved.push(Array.from(value.pinnedHosts));
  app.sessions = [{ alias: 'test-b' }];
  app.dash.recent = [{ host: 'prod-a' }, { host: 'prod-a' }, { host: 'removed' }];
  app.togglePin('dev-a');
  const aliases = () => Array.from(app.quickHosts(), h => h.alias);
  assert.deepEqual(aliases(), ['dev-a', 'test-b', 'prod-a', 'test-a']);
  app.quickQuery = 'web';
  assert.deepEqual(aliases(), ['prod-a', 'test-a']);
  app.quickQuery = 'TEST-A';
  assert.deepEqual(aliases(), ['test-a']);
  app.view = 'terminal';
  assert.equal(app.terminalHostChoices()[0].alias, 'dev-a');
  assert.equal(aliases()[0], 'dev-a');
  app.togglePin('dev-a');
  assert.deepEqual(saved, [['dev-a'], []]);
  assert.equal(aliases()[0], 'test-b');
});

test('quick search never connects on Enter and keeps batch selection when showing matches', () => {
  const { app } = hostFilterFixture();
  const visits = [];
  app.show = page => visits.push(page);
  app.openTerminal = () => assert.fail('search must not connect');
  app.toggleHost('dev-a', true);
  app.toggleHostFilter('hosts', 'env', 'dev');
  app.quickQuery = 'web';
  app.quickKey({key: 'Enter', isComposing: true});
  assert.equal(visits.length, 0);
  app.quickKey({key: 'Enter'});
  assert.equal(app.hostTotal(), 2);
  assert.match(app.hostSelectionSummary(), /1 台不在当前筛选中/);
  app.quickQuery = '192.0.2.20';
  app.quickKey({key: 'Enter'});
  app.quickKey({key: 'Escape'});
  assert.equal(app.quickQuery, '');
  assert.deepEqual(visits, ['hosts', 'host/prod-a']);
});

test('page checkbox reflects only the currently displayed hosts', () => {
  const { app } = hostFilterFixture();
  const box = {};
  app.toggleHost('test-a', true);
  app.syncPageSelection(box);
  assert.deepEqual(box, {checked: false, indeterminate: true});
  app.toggleHostFilter('hosts', 'env', 'prod');
  app.syncPageSelection(box);
  assert.deepEqual(box, {checked: false, indeterminate: false});
  app.togglePage(true);
  app.syncPageSelection(box);
  assert.deepEqual(box, {checked: true, indeterminate: false});
  app.togglePage(false);
  assert.deepEqual(Array.from(app.selectedAliases()), ['test-a']);
});

test('controlled execution opens a form, protecting drafts and pending operations on other hosts', () => {
  const { app, sandbox } = hostFilterFixture();
  app.show = page => assert.equal(page, 'operate');
  app.toast = () => {};
  app.exec.alias = 'test-a';
  app.exec.allowOutflow = true;
  app.postJSON = () => assert.fail('switching host must not execute');
  sandbox.document.querySelectorAll = () => [{value: '/draft'}];
  app.openControlled('prod-a');
  assert.equal(app.exec.alias, 'test-a');
  sandbox.document.querySelectorAll = () => [];
  app.exec.command = 'draft';
  app.openControlled('prod-a');
  assert.equal(app.exec.alias, 'test-a');
  app.exec.command = '';
  app.execUncertain = true;
  app.openControlled('prod-a');
  assert.equal(app.exec.alias, 'test-a');
  app.execUncertain = false;
  app.openControlled('prod-a');
  assert.equal(app.exec.alias, 'prod-a');
  assert.equal(app.exec.allowOutflow, false);
});

test('quick terminal prefers a connected tab and restores the mobile terminal panel', async () => {
  const { app } = hostFilterFixture();
  const actions = [];
  app.panel = 'files';
  app.termTabs = [{alias:'test-b', state:'closed', id:'old'}, {alias:'test-b', state:'connected', id:'live'}];
  app.show = name => actions.push(name);
  app.showPane = id => actions.push(id);
  app.openTerminal = alias => actions.push('open ' + alias);
  await app.focusTerminal('test-b');
  assert.equal(app.panel, 'terminal');
  assert.deepEqual(actions, ['terminal', 'live']);
  app.termTabs.pop();
  await app.focusTerminal('test-b');
  assert.equal(actions.at(-1), 'open test-b');
});

test('offline target selection changes only the pending host and formats IPv6 with an explicit port', () => {
  const { app } = hostFilterFixture();
  app.onTermHost = app.selectPanel = () => {};
  app.selectWorkspaceTarget('prod-a');
  assert.equal(app.termAlias, 'prod-a');
  app.termTabs = [{alias:'test-b', id:'tab'}];
  app.selectWorkspaceTarget('dev-a');
  assert.equal(app.termAlias, 'prod-a');
  assert.equal(app.hostAddress({host:'2001:db8::42', user:'dev', port:2222}), 'dev@[2001:db8::42]:2222');
  assert.equal(app.hostAddress({host:'[::1]', user:'dev'}), 'dev@[::1]:22');
});

test('reset audit clears both the server filters and local columns in one request', () => {
  const {app} = fixture();
  Object.assign(app.auditFilter, {op:'exec', status:'denied', source:'cli', since:'24h'});
  app.col.host = 'prod';
  app.audit.page = 3;
  let requests = 0;
  app.loadAudit = () => requests++;
  app.resetAudit();
  assert.equal(app.audit.page, 1);
  assert.equal(requests, 1);
  assert.ok(Object.values(app.auditFilter).every(v => !v));
  assert.ok(Object.values(app.col).every(v => !v));
});

test('host facets combine alternatives within each row and intersect environment, group and search', () => {
  const { app } = hostFilterFixture(); app.pages.hosts.page = 3;
  app.toggleHostFilter('hosts', 'env', 'test');
  app.toggleHostFilter('hosts', 'env', 'prod');
  assert.equal(app.hostTotal(), 3); assert.equal(app.pages.hosts.page, 1);
  app.toggleHostFilter('hosts', 'group', 'app-prod');
  assert.deepEqual(Array.from(app.matchHosts(), h => h.alias), ['prod-a']);
  app.q.hosts = 'WEB'; assert.equal(app.hostTotal(), 1);
  app.q.hosts = 'worker'; assert.equal(app.hostTotal(), 0);
  app.clearHostFilters('hosts'); app.q.hosts = '应用生产'; assert.equal(app.hostTotal(), 1);
  app.q.hosts = '开发'; assert.equal(app.matchHosts()[0].alias, 'dev-a');
  app.q.hosts = '192.0.2.11'; assert.equal(app.matchHosts()[0].alias, 'test-b');
  app.clearHostFilters('hosts'); assert.equal(app.hostTotal(), 4);
});

test('facet counts respect the opposite row and hidden batch selections stay explicit', () => {
  const { app } = hostFilterFixture(); app.selected = { 'prod-a': true, 'test-a': true };
  app.toggleHostFilter('hosts', 'env', 'test');
  assert.match(app.hostSelectionSummary(), /已选 2 台.*1 台不在当前筛选中/);
  const groups = app.hostFacetOptions('hosts', 'group');
  assert.equal(groups.find(g => g.value === 'app-test').count, 2);
  assert.equal(groups.find(g => g.value === 'app-prod').count, 0);
  assert.equal(groups.find(g => g.value === 'app-prod').available, true);
  app.toggleHostFilter('hosts', 'group', 'app-prod');
  assert.equal(app.hostTotal(), 0);
  assert.equal(app.hostFacetOptions('hosts', 'env').find(e => e.value === 'prod').count, 1);
  app.toggleHostFilter('hosts', 'group', 'app-prod'); assert.equal(app.hostTotal(), 2);
  assert.equal(app.selectedAliases().length, 2);
});

test('terminal filters are independent and choosing a host does not open or switch a running terminal', () => {
  const { app } = hostFilterFixture(); let closed = 0;
  app.termAlias = 'prod-a'; app.tabAlias = () => 'prod-a';
  app.syncWorkspace = () => assert.fail('changed the running workspace');
  app.mountTerm = () => assert.fail('opened a terminal');
  app.api = () => assert.fail('connected while selecting');
  app.closeHostPicker = () => { closed++; };
  app.toggleHostFilter('hosts', 'env', 'prod');
  app.toggleHostFilter('terminal', 'env', 'test');
  assert.equal(app.terminalHostMatches().length, 2); assert.equal(app.hostTotal(), 1);
  app.chooseTerminalHost('prod-a'); assert.equal(closed, 0);
  app.chooseTerminalHost('test-a'); assert.equal(app.termAlias, 'test-a'); assert.equal(closed, 1);
  assert.equal(app.tabAlias(), 'prod-a');
  app.chooseTerminalHost('removed'); assert.equal(app.termAlias, 'test-a');
  app.clearHostFilters('terminal'); assert.equal(app.termAlias, 'test-a'); assert.equal(app.hostTotal(), 1);
});

test('terminal search Enter requires one match, honors IME, and preserves native text navigation', () => {
  const { app } = hostFilterFixture(); let selected = '', focus = '';
  app.chooseTerminalHost = alias => { selected = alias; };
  const rows = [{ focus: () => { focus = 'first'; } }, { focus() {} }];
  const event = { key: 'Enter', target: { id: 'terminal-host-search' }, currentTarget: { querySelectorAll: () => rows }, preventDefault() {} };
  app.hostPickerKey(event); assert.equal(selected, ''); assert.equal(focus, 'first');
  app.termFilter.query = 'prod-a';
  app.hostPickerKey({ ...event, isComposing: true }); assert.equal(selected, '');
  app.hostPickerKey({ ...event, keyCode: 229 }); assert.equal(selected, '');
  app.hostPickerKey(event); assert.equal(selected, 'prod-a');
  focus = ''; app.hostPickerKey({ ...event, key: 'Home' }); assert.equal(focus, '');
});

test('host choices render in bounded batches and deleted facets are removed after a catalog refresh', () => {
  const { app, sandbox } = hostFilterFixture(); let focused = -1;
  app.catalog.hosts = Array.from({ length: 85 }, (_, i) => ({ alias: 'h' + String(i).padStart(3, '0'), group: 'app-test', env: 'test', tags: [] }));
  sandbox.document.querySelectorAll = () => Array.from({ length: 85 }, (_, i) => ({ focus: () => { focused = i; } }));
  app.$nextTick = fn => fn();
  assert.equal(app.terminalHostChoices().length, 40);
  app.moreTerminalHosts(); assert.equal(app.terminalHostChoices().length, 80); assert.equal(focused, 40);
  app.moreTerminalHosts(); assert.equal(app.terminalHostChoices().length, 85); assert.equal(focused, 80);
  app.hostFilter.env = ['prod', 'removed']; app.termFilter.group = ['app-test', 'removed'];
  app.reconcileHostFilters();
  assert.deepEqual(Array.from(app.hostFilter.env), ['prod']); assert.deepEqual(Array.from(app.termFilter.group), ['app-test']);
  app.clearHostFilters('terminal'); assert.equal(app.hostPickerLimit, 40);
});

test('host picker releases its resize observer and ignores a stale close event after reopening', () => {
  const { app, sandbox } = hostFilterFixture(); let observers = 0, disconnected = 0;
  const dialog = { open: false, showModal() { this.open = true; }, close() { this.open = false; } };
  sandbox.document.getElementById = id => id === 'terminal-host-picker' ? dialog : null;
  sandbox.ResizeObserver = class { constructor() { observers++; } observe() {} disconnect() { disconnected++; } };
  app.$nextTick = () => {}; app.view = 'terminal';
  app.openHostPicker(); app.openHostPicker(); assert.equal(observers, 1);
  app.closeHostPicker(); assert.equal(disconnected, 1); assert.equal(app.hostPickerOpen, false);
  app.openHostPicker(); app.hostPickerClosed();
  assert.equal(app.hostPickerOpen, true); assert.equal(disconnected, 1);
  app.closeHostPicker(); assert.equal(disconnected, 2); assert.equal(app.hostPickerOpen, false);
});

function connected(app) {
  app.view = 'terminal'; app.termAlias = app.explicitAlias = 'a'; app.files.alias = 'a';
  app.startMetrics = () => {};
}

test('later directory wins even if the old transport ignores abort', async () => {
  const { app } = fixture(); connected(app);
  const slow = deferred(), fast = deferred();
  app.postRead = (_url, body) => body.path === '/slow' ? slow.promise : fast.promise;
  app.ensureFsRoot = () => {};
  const first = app.listFiles('/slow'), second = app.listFiles('/fast');
  assert.equal(app.filesLoading, true);
  fast.resolve({ path: '/fast', entries: [] }); await second;
  slow.resolve({ path: '/slow', entries: [] }); await first;
  assert.equal(app.files.path, '/fast'); assert.equal(app.filesLoading, false);
});

test('old history error cannot overwrite files after changing pane', async () => {
  const { app } = fixture(); connected(app);
  const history = deferred();
  app.postRead = (url) => url === '/api/history' ? history.promise : Promise.resolve({ path: '/', entries: [] });
  const pending = app.loadHistory('a');
  app.showFiles(); await app.listFiles('/');
  history.reject(new Error('old history error')); await pending;
  assert.equal(app.errors.files, ''); assert.equal(app.files.mode, 'files');
});

test('root response from an earlier host visit cannot contaminate a later visit', async () => {
  const { app } = fixture(); connected(app);
  const old = deferred(), fresh = deferred(); let calls = 0;
  app.postRead = () => (++calls === 1 ? old.promise : fresh.promise);
  app.refreshFiles = () => {};
  const pending = app.ensureFsRoot();
  app.termAlias = app.explicitAlias = 'b'; app.syncWorkspace();
  app.termAlias = app.explicitAlias = 'a'; app.syncWorkspace();
  const current = app.ensureFsRoot();
  fresh.resolve({ path: '/', entries: [{ path: '/new', name: 'new', dir: true }] }); await current;
  old.resolve({ path: '/', entries: [{ path: '/old', name: 'old', dir: true }] }); await pending;
  assert.ok(app.treeRows().some(row => row.path === '/new'));
  assert.ok(!app.treeRows().some(row => row.path === '/old'));
});

test('refresh keeps selection and scroll; navigation clears them', async () => {
  const { app, sandbox } = fixture(); connected(app);
  const list = { clientHeight: 200, scrollTop: 90 };
  sandbox.document.querySelector = selector => selector === '.ws-table-wrap' ? list : null;
  app.files.path = '/work'; app.selectedPath = '/work/a';
  app.ensureFsRoot = () => {};
  app.postRead = async (_url, body) => ({ path: body.path, entries: [{ path: '/work/a', name: 'a' }] });
  await app.listFiles('/work');
  assert.equal(app.selectedPath, '/work/a'); assert.equal(list.scrollTop, 90);
  await app.listFiles('/other');
  assert.equal(app.selectedPath, ''); assert.equal(list.scrollTop, 0);
});

test('host switch restores selection and scroll independently', () => {
  const { app, sandbox } = fixture(); connected(app);
  const list = { clientHeight: 200, scrollTop: 90 };
  sandbox.document.querySelector = selector => selector === '.ws-table-wrap' ? list : null;
  app.refreshFiles = () => {};
  app.files.path = '/work'; app.selectedPath = '/work/a';
  app.termAlias = app.explicitAlias = 'b'; app.syncWorkspace();
  list.scrollTop = 20;
  app.termAlias = app.explicitAlias = 'a'; app.syncWorkspace();
  assert.equal(list.scrollTop, 90); assert.equal(app.selectedPath, '/work/a');
});

test('monitoring failure retains terminal state and labels old samples', () => {
  const { app } = fixture(); connected(app);
  app.termTabs = [{ id: 't', alias: 'a', state: 'connected' }]; app.termActive = 't';
  app.metrics.alias = 'a'; app.metricsUpdated = 1000; app.metricsClock = 31000;
  app.errors.metrics = 'read timeout';
  assert.equal(app.overviewStatus(), '在线'); assert.match(app.metricsCaption(), /未更新.*30 秒前/);
  app.clearLivePanes(); assert.equal(app.metricsUpdated, 0); assert.equal(app.errors.metrics, '');
});

test('NDJSON requires a final result and decodes Chinese across byte boundaries', async () => {
  const { sandbox } = fixture();
  const response = text => {
    const bytes = Buffer.from(text); let i = 0;
    return { body: { getReader: () => ({ read: async () => i < bytes.length ? { value: bytes.subarray(i, ++i), done: false } : { done: true } }) } };
  };
  const result = await sandbox.readNDJSON(response('{"loaded":2,"total":2}\n{"ok":true,"local":"中文目录"}'), () => {});
  assert.equal(result.local, '中文目录');
  await assert.rejects(sandbox.readNDJSON(response('{"loaded":2,"total":2}\n')), /未确认/);
  await assert.rejects(sandbox.readNDJSON({ text: async () => '{"loaded":2}' }), /未确认/);
});

function uploadFixture() {
  const ctx = fixture(), requests = [];
  ctx.sandbox.FormData = class { set() {} };
  ctx.sandbox.sessionStorage = { getItem: () => '' };
  ctx.sandbox.XMLHttpRequest = class {
    constructor() { this.upload = {}; requests.push(this); }
    open() {} setRequestHeader() {} send() {}
    abort() { this.onabort(); }
  };
  return { ...ctx, requests };
}

test('100 percent local upload waits for remote completion and ignores late local progress', async () => {
  const { app, requests } = uploadFixture();
  const pending = app.uploadOne('a', { name: '中文.txt', size: 100 }, '/work');
  const xhr = requests[0];
  xhr.upload.onprogress({ lengthComputable: true, loaded: 120, total: 120 });
  app.flushTransferProgress();
  assert.equal(app.transfers[0].active, true); assert.match(app.transferDetail(app.transfers[0]), /等待远端确认/);
  xhr.responseText = '{"loaded":40,"total":100}\n'; xhr.onprogress();
  xhr.upload.onprogress({ lengthComputable: true, loaded: 120, total: 120 });
  app.flushTransferProgress();
  assert.equal(app.transfers[0].loaded, 40); assert.equal(app.transfers[0].label, '写入远端');
  xhr.status = 200; xhr.responseText += '{"ok":true}\n'; await xhr.onload(); await pending;
  assert.equal(app.transfers[0].label, '完成'); assert.equal(app.transfers[0].active, false);
});

test('cancelled upload cannot be revived by late progress or success', async () => {
  const { app, requests } = uploadFixture();
  const pending = app.uploadOne('a', { name: 'a', size: 100 }, '/work');
  const xhr = requests[0]; app.cancelTransfer(app.transfers[0].id); await pending;
  xhr.responseText = '{"loaded":100,"total":100}\n'; xhr.onprogress();
  xhr.status = 200; xhr.responseText += '{"ok":true}'; await xhr.onload();
  assert.equal(app.transfers[0].active, false); assert.equal(app.transfers[0].label, '已请求取消');
  assert.match(app.transfers[0].error, /核验/);
});

test('cancel while overwrite confirmation is pending never sends a second request', async () => {
  const { app, requests } = uploadFixture(), answer = deferred();
  app.askConfirm = () => answer.promise;
  const pending = app.uploadOne('a', { name: 'a', size: 100 }, '/work');
  const xhr = requests[0]; xhr.status = 409; xhr.responseText = '{"ok":false,"needsOverwrite":true}';
  const onload = xhr.onload(); app.cancelTransfer(app.transfers[0].id);
  answer.resolve(true); await onload; await pending;
  assert.equal(requests.length, 1); assert.equal(app.transfers[0].label, '已取消');
});

test('missing upload result stays uncertain with a persistent explanation', async () => {
  const { app, requests } = uploadFixture();
  const pending = app.uploadOne('a', { name: 'a', size: 100 }, '/work');
  const xhr = requests[0]; xhr.status = 200; xhr.responseText = '{"loaded":100,"total":100}\n';
  await xhr.onload(); await pending;
  assert.equal(app.transfers[0].label, '结果待确认'); assert.match(app.transfers[0].error, /不要直接重试/);
});

test('single command double click sends once and never retries a lost reply', async () => {
  const { app } = fixture(), reply = deferred(); let calls = 0;
  app.postJSON = () => { calls++; return reply.promise; };
  app.exec.command = 'echo once';
  const pending = app.runExec(); await app.runExec(); assert.equal(calls, 1);
  reply.reject(new Error('lost reply')); await pending;
  assert.equal(calls, 1); assert.equal(app.execBusy, false); assert.match(app.errors.operate, /不要直接重复执行/);
});

test('terminal resize debounces, focuses on explicit switch, and ignores hidden panes', () => {
  const { app, sandbox, timers } = fixture(); let fits = 0, focuses = 0;
  const pane = { classList: { contains: () => true }, clientWidth: 800, clientHeight: 400 };
  const entry = { id: 't', ready: true, pane, ws: { readyState: 1, send: () => assert.fail('fit must not duplicate onResize') },
    fit: { fit() { fits++; } }, term: { focus() { focuses++; } } };
  sandbox.entry = entry; vm.runInContext("termMap.set('t', entry)", sandbox);
  app.view = 'terminal'; app.termActive = 't';
  app.fitActive(); app.fitActive(true); app.fitActive();
  for (const timer of timers.splice(0)) if (timer) timer();
  assert.equal(fits, 1); assert.equal(focuses, 1);
  pane.clientWidth = 0; app.fitActive(); timers.at(-1)(); assert.equal(fits, 1);
});

test('incomplete command result does not clear the command or look successful', async () => {
  const { app } = fixture();
  app.postJSON = async () => ({ ok: true }); app.exec.command = 'echo once';
  await app.runExec();
  assert.equal(app.exec.command, 'echo once'); assert.equal(app.operateOut, '');
  assert.match(app.errors.operate, /未收到完整执行结果.*不要直接重复执行/);
});

function jsonReply(data, status = 200) {
  return { ok: status >= 200 && status < 300, status, headers: { get: () => '' }, text: async () => JSON.stringify(data) };
}

test('file prompt locks its host even when the user switches away and back', async () => {
  const { app } = fixture(); connected(app); app.files.path = '/work';
  const prompt = deferred(); let writes = 0;
  app.ask = () => prompt.promise; app.postJSON = async () => { writes++; };
  app.refreshFiles = () => {};
  const pending = app.createEntry('file');
  app.termAlias = app.explicitAlias = 'b'; app.syncWorkspace();
  app.termAlias = app.explicitAlias = 'a'; app.syncWorkspace();
  prompt.resolve('中文.txt'); await pending;
  assert.equal(writes, 0); assert.equal(app.fileAction.uncertain, false);
  assert.match(app.fileAction.message, /操作已取消/);
});

test('delete confirmation cannot follow a directory change', async () => {
  const { app } = fixture(); connected(app); app.files.path = '/work';
  app.menu.entry = { path: '/work/a', name: 'a' };
  const prompt = deferred(); let writes = 0;
  app.askConfirm = () => prompt.promise; app.postJSON = async () => { writes++; };
  const pending = app.deleteEntry(); app.files.path = '/other';
  prompt.resolve(true); await pending; assert.equal(writes, 0);
});

test('file prompt cannot survive reconnecting the same terminal tab', async () => {
  const { app, entry } = terminalFixture(); app.view = 'terminal'; app.files.path = '/work'; app.termTabs[0].state = 'connected';
  const prompt = deferred(); app.ask = () => prompt.promise;
  app.postJSON = () => assert.fail('reconnected workspace must cancel the old write');
  const pending = app.createEntry('file'); entry.generation++;
  prompt.resolve('new'); await pending; assert.equal(app.fileAction.uncertain, false);
});

test('file policy confirmation rechecks scope before the second HTTP request', async () => {
  const { app, sandbox } = fixture(); connected(app); app.files.path = '/work'; app.csrf = 'csrf';
  sandbox.sessionStorage = { getItem: () => '' }; let calls = 0;
  sandbox.fetch = async () => { calls++; return jsonReply({ needsConfirm: true, confirm: 'a' }, 409); };
  app.ask = async (label) => { if (label.includes('请输入')) app.files.path = '/other'; return 'new'; };
  await app.createEntry('file');
  assert.equal(calls, 1); assert.equal(app.fileAction.uncertain, false);
});

test('file authentication confirmation also rechecks scope before retry', async () => {
  const { app, sandbox } = fixture(); connected(app); app.files.path = '/work'; app.csrf = 'csrf';
  sandbox.sessionStorage = { getItem: () => '', setItem() {} }; let calls = 0;
  sandbox.fetch = async () => { calls++; return jsonReply({}, 401); };
  app.ask = async (label) => { if (label.includes('Bearer')) app.files.path = '/other'; return 'new'; };
  await app.createEntry('file'); assert.equal(calls, 1); assert.equal(app.fileAction.uncertain, false);
});

test('file action suppresses duplicate dialogs and preserves failed input for editing', async () => {
  const { app } = fixture(); connected(app); app.files.path = '/work';
  const prompt = deferred(); let prompts = 0, writes = 0;
  app.ask = () => { prompts++; return prompt.promise; };
  app.postJSON = async () => { writes++; const err = new Error('invalid name'); err.outcome = 'not_started'; throw err; };
  const pending = app.createEntry('file'); await app.createEntry('file');
  assert.equal(prompts, 1); prompt.resolve('bad/name'); await pending;
  assert.equal(writes, 1); assert.equal(app.fileAction.name, 'bad/name'); assert.equal(app.fileAction.uncertain, false);
  app.ask = async (_label, initial) => { assert.equal(initial, 'bad/name'); return null; };
  await app.editFileAction(app.fileAction); assert.equal(writes, 1);
});

test('lost file result blocks later writes until the user verifies it', async () => {
  const { app } = fixture(); connected(app); app.files.path = '/work'; let calls = 0;
  app.ask = async () => 'new'; app.postJSON = async () => { calls++; throw new Error('lost reply'); };
  await app.createEntry('file'); await app.createEntry('dir');
  assert.equal(calls, 1); assert.equal(app.fileAction.uncertain, true);
  app.askConfirm = async () => false; await app.clearFileAction(); assert.ok(app.fileAction);
  app.askConfirm = async () => true; await app.clearFileAction(); assert.equal(app.fileAction, null);
});

test('completed file change selects the returned path and refresh failure never invites replay', async () => {
  const { app } = fixture(); connected(app); app.files.path = '/work';
  app.ask = async () => '中文.txt'; app.postJSON = async () => ({ outcome: 'completed', path: '/work/中文.txt' });
  app.listFiles = async () => { app.files.entries = [{ path: '/work/中文.txt' }]; };
  await app.createEntry('file'); assert.equal(app.selectedPath, '/work/中文.txt'); assert.equal(app.fileAction.done, true);
  app.listFiles = async () => { throw new Error('read failed'); };
  await app.createEntry('file'); assert.equal(app.fileAction.done, true); assert.ok(!app.fileAction.uncertain);
  assert.match(app.errors.files, /操作已完成.*刷新失败/);
});

test('late file result stays associated with its original host and leaves the new directory alone', async () => {
  const { app } = fixture(); connected(app); app.files.path = '/work'; const reply = deferred(), started = deferred();
  app.ask = async () => 'new'; app.postJSON = () => { started.resolve(); return reply.promise; };
  app.listFiles = () => assert.fail('must not refresh the new host');
  const pending = app.createEntry('file'); await started.promise;
  app.termAlias = app.explicitAlias = 'b'; app.files.path = '/new-host'; app.workspaceSeq++;
  reply.resolve({ outcome: 'completed', path: '/work/new' }); await pending;
  assert.match(app.fileAction.message, /已完成：a/); assert.equal(app.files.path, '/new-host');
});

test('single command queries the original ID without replay and retains edits made meanwhile', async () => {
  const { app } = fixture(); let writes = 0, queried;
  app.exec.alias = 'a'; app.exec.command = 'echo once';
  app.postJSON = async () => { writes++; throw new Error('lost reply'); };
  await app.runExec(); const id = app.execOperationID; await app.runExec();
  assert.equal(writes, 1); assert.equal(app.execUncertain, true);
  app.exec.command = 'echo next'; app.exec.alias = 'b';
  app.api = async (url) => { queried = url; return jsonReply({ state: 'complete', result: { outcome: 'completed', exitCode: 7, stdout: 'once', auditWarning: 'failed' } }); };
  await app.checkExecResult();
  assert.equal(queried, '/api/operations/' + id); assert.equal(writes, 1); assert.equal(app.execUncertain, false);
  assert.equal(app.exec.command, 'echo next'); assert.match(app.operateOut, /a · echo once.*\nexit 7\nonce/);
  assert.match(app.auditWarning, /审计写入失败/);
});

test('unknown, running and expired single results never unlock execution', async () => {
  const { app } = fixture(); app.execUncertain = true; app.execOperationID = '0123456789abcdef';
  for (const [status, data] of [[200, { state: 'running' }], [404, { ok: false, error: 'expired' }],
    [200, { state: 'unknown', result: { outcome: 'completed', exitCode: 0 } }],
    [200, { state: 'complete', result: { outcome: 'unknown', error: 'transport failed' } }]]) {
    app.api = async () => jsonReply(data, status); await app.checkExecResult(); assert.equal(app.execUncertain, true);
  }
});

test('batch result with a transport-unknown row still requires verification', async () => {
  const { app } = fixture(); app.batchUncertain = true; app.batchOperationID = '0123456789abcdef';
  app.api = async () => jsonReply({ state: 'complete', result: { results: [{ alias: 'a', ok: false, outcome: 'unknown', error: 'lost connection' }] } });
  await app.checkBatchResult(); assert.equal(app.batchUncertain, true);
});

test('session failure before single execution is safe to edit without verification', async () => {
  const { app, sandbox } = fixture(); let writes = 0;
  app.ensureSession = async () => { throw new Error('session failed'); };
  sandbox.fetch = async () => { writes++; };
  await app.runExec(); assert.equal(writes, 0); assert.equal(app.execUncertain, false);
});

test('audit warning persists across successful reads and streaming upload completion', async () => {
  const { app } = fixture();
  await app.parseJSON(jsonReply({ results: [{ auditWarning: 'failed' }] }));
  await app.parseJSON(jsonReply({ ok: true })); assert.match(app.auditWarning, /审计写入失败/);
  const upload = uploadFixture(); const pending = upload.app.uploadOne('a', { name: 'a', size: 1 }, '/work');
  const xhr = upload.requests[0]; xhr.status = 200; xhr.responseText = '{"ok":true,"auditWarning":"failed"}\n';
  await xhr.onload(); await pending; assert.match(upload.app.auditWarning, /审计写入失败/);
  assert.equal(upload.app.transfers[0].label, '完成');
});

test('terminal audit warning does not disconnect a ready PTY', async () => {
  const { app, entry, sockets, control } = terminalFixture();
  await app.connectTerm(entry); control(sockets[0], 'ready'); control(sockets[0], 'audit_warning');
  assert.equal(entry.ready, true); assert.equal(app.termTabs[0].state, 'connected'); assert.match(app.auditWarning, /审计写入失败/);
});

function terminalFixture(realFit) {
  const ctx = fixture(), sockets = [], output = [];
  const { app, sandbox } = ctx;
  sandbox.location = { protocol: 'http:', host: 'localhost' };
  sandbox.WebSocket = class {
    constructor() { this.readyState = 1; this.bufferedAmount = 0; this.sent = []; sockets.push(this); }
    send(data) { this.sent.push(typeof data === 'string' ? data : Buffer.from(data)); }
    close() { this.readyState = 3; if (this.onclose) this.onclose({ code: 1000 }); }
  };
  const entry = { id: 't', alias: 'a', generation: 0, ready: false, input: [], inputBytes: 0, inputTimer: 0,
    pane: { classList: { toggle() {} }, remove() {} },
    term: { options: {}, cols: 80, rows: 24, write(data) { output.push(data); }, dispose() { this.disposed = true; } } };
  sandbox.entry = entry; vm.runInContext("termMap.set('t', entry)", sandbox);
  app.termTabs = [{ id: 't', alias: 'a', state: 'closed', ordinal: 1, error: '' }]; app.termActive = 't';
  app.postJSON = async () => ({ ticket: 'fixture' });
  app.syncWorkspace = () => {};
  if (!realFit) app.fitActive = () => {};
  const control = (ws, state, category, message) => ws.onmessage({ data: JSON.stringify({ type: 'terminal', state, category, message }) });
  return { ...ctx, entry, sockets, output, control };
}

test('WebSocket upgrade and terminal output cannot mark an unready PTY online', async () => {
  const { app, entry, sockets, control } = terminalFixture();
  await app.connectTerm(entry); const ws = sockets[0]; ws.onopen();
  assert.equal(app.termTabs[0].state, 'connecting'); assert.equal(entry.term.options.disableStdin, true);
  ws.onmessage({ data: new TextEncoder().encode('pre-ready data').buffer });
  assert.equal(app.termTabs[0].state, 'connecting');
  control(ws, 'ready');
  assert.equal(app.termTabs[0].state, 'connected'); assert.equal(entry.term.options.disableStdin, false);
});

test('connection error keeps its category and cannot be cleared by another tab output', async () => {
  const { app, entry, sockets, control } = terminalFixture();
  await app.connectTerm(entry); const ws = sockets[0];
  control(ws, 'error', 'auth', 'authentication failed'); ws.close();
  assert.match(app.terminalError(), /认证失败/);
  const first = app.termTabs[0];
  app.termTabs.push({ id: 'other', alias: 'b', state: 'connected', error: '' });
  app.markTabIdle('other');
  assert.equal(app.termTabs[0].error, first.error);
  app.showPane('other'); assert.equal(app.terminalError(), '');
  app.showPane('t'); assert.match(app.terminalError(), /认证失败/);
});

test('reconnect preserves the terminal and discards old connection events and queued input', async () => {
  const { app, entry, sockets, output, control } = terminalFixture();
  await app.connectTerm(entry); const old = sockets[0], late = old.onmessage;
  control(old, 'ready'); output.push('old output');
  old.bufferedAmount = 200000; app.queueTerminalInput(entry, 'must not replay'); old.close();
  await app.reconnectTerminal();
  assert.equal(entry.term.disposed, undefined); assert.ok(output.includes('old output'));
  assert.ok(output.some(text => typeof text === 'string' && text.includes('新的 shell')));
  assert.equal(app.termTabs.length, 1); assert.equal(app.termTabs[0].id, 't');
  assert.equal(entry.inputBytes, 0); assert.equal(sockets[1].sent.length, 0);
  late({ data: JSON.stringify({ type: 'terminal', state: 'ready' }) });
  assert.equal(app.termTabs[0].state, 'connecting'); control(sockets[1], 'ready');
  assert.equal(app.termTabs[0].state, 'connected');
});

test('closing during ticket acquisition cannot create a hidden socket', async () => {
  const { app, entry, sockets } = terminalFixture(), ticket = deferred();
  app.postJSON = () => ticket.promise;
  const pending = app.connectTerm(entry); app.closeTab('t');
  ticket.resolve({ ticket: 'late' }); await pending;
  assert.equal(sockets.length, 0); assert.equal(app.termTabs.length, 0); assert.equal(entry.term.disposed, true);
});

test('large UTF-8 paste is chunked below the server limit and preserves following input', async () => {
  const { app, entry, sockets, control, timers } = terminalFixture();
  await app.connectTerm(entry); control(sockets[0], 'ready');
  const text = '中文🙂'.repeat(140000); // 1.4 MB, above the server's per-message limit.
  app.queueTerminalInput(entry, text); app.queueTerminalInput(entry, 'pwd\r');
  for (let i = 0; i < timers.length; i++) { assert.ok(i < 1000); if (timers[i]) timers[i](); }
  const chunks = sockets[0].sent;
  assert.ok(chunks.length > 1); assert.ok(chunks.every(chunk => chunk.length <= 32768));
  assert.equal(Buffer.concat(chunks).toString('utf8'), text + 'pwd\r'); assert.equal(entry.inputBytes, 0);
});

test('input queue is bounded and an oversized paste sends no partial command', async () => {
  const { app, entry, sockets, control } = terminalFixture();
  await app.connectTerm(entry); control(sockets[0], 'ready');
  app.queueTerminalInput(entry, 'x'.repeat((4 << 20) + 1));
  assert.equal(sockets[0].sent.length, 0); assert.equal(entry.inputBytes, 0);
  assert.match(app.toasts.at(-1).text, /本次输入未发送/);
  sockets[0].bufferedAmount = 200000; app.queueTerminalInput(entry, 'pending');
  assert.equal(sockets[0].sent.length, 0); assert.equal(entry.inputBytes, 7);
  app.closeTab('t'); assert.equal(entry.inputTimer, 0); assert.equal(entry.inputBytes, 0);
});

test('closing active tab selects its neighbor; same-host labels remain distinct', () => {
  const { app } = terminalFixture();
  app.termTabs = [{ id: 'left', alias: 'a', ordinal: 1 }, { id: 't', alias: 'a', ordinal: 2 }, { id: 'right', alias: 'b', ordinal: 1 }, { id: 'last', alias: 'c', ordinal: 1 }];
  assert.notEqual(app.terminalTabLabel(app.termTabs[0]), app.terminalTabLabel(app.termTabs[1]));
  app.closeTab('t'); assert.equal(app.termActive, 'right');
});

test('ready terminal fitting does not steal focus from a form', () => {
  const { app, sandbox, timers } = fixture(); let focuses = 0;
  const entry = { id: 't', ready: true, pane: { clientWidth: 800, clientHeight: 400, classList: { contains: () => true }, contains: () => false },
    fit: { fit() {} }, term: { focus() { focuses++; } } };
  sandbox.entry = entry; vm.runInContext("termMap.set('t', entry)", sandbox);
  sandbox.document.activeElement = { matches: () => true };
  app.view = 'terminal'; app.termActive = 't'; app.fitActive(true); timers.at(-1)();
  assert.equal(focuses, 0);
});

test('terminal size and collapsed file preference survive reload with bounds', () => {
  const { app, sandbox } = fixture(); let saved = '{"termFontSize":20,"filesCollapsed":true}';
  sandbox.localStorage = { getItem: () => saved, setItem: (_key, value) => { saved = value; } };
  sandbox.document.documentElement = { setAttribute() {} };
  app.applyStored(); assert.equal(app.termFontSize, 20); assert.equal(app.filesCollapsed, true);
  app.fitActive = () => {}; app.changeTermFont(20); app.toggleFiles();
  assert.equal(app.termFontSize, 22); assert.equal(JSON.parse(saved).filesCollapsed, false);
  saved = '{"termFontSize":500}'; const fresh = sandbox.sshui(); fresh.applyStored(); assert.equal(fresh.termFontSize, 14);
});

test('arrow navigation switches adjacent tabs without moving focus into the shell', () => {
  const { app, sandbox } = terminalFixture(); let focused = '', requested;
  app.termTabs.push({ id: 'other', alias: 'b', ordinal: 1 });
  sandbox.document.getElementById = id => ({ focus() { focused = id; } });
  app.fitActive = value => { requested = value; };
  app.terminalTabKey({ key: 'ArrowRight', target: { closest: () => ({}) }, preventDefault() {} });
  assert.equal(app.termActive, 'other'); assert.equal(focused, 'tab-other'); assert.equal(requested, false);
  app.terminalTabKey({ key: 'Home', target: { closest: () => ({}) }, preventDefault() {} });
  assert.equal(app.termActive, 't');
});

test('explicit copy uses selected text without sending shell input', async () => {
  const { app, entry, sandbox, sockets, control } = terminalFixture(); let copied;
  await app.connectTerm(entry); control(sockets[0], 'ready');
  entry.term.hasSelection = () => true; entry.term.getSelection = () => '中文输出';
  sandbox.navigator = { clipboard: { writeText: async text => { copied = text; } } };
  await app.copyTerminal(); assert.equal(copied, '中文输出'); assert.equal(sockets[0].sent.length, 0);
});

test('disconnect reports discarded input and reconnect never replays it', async () => {
  const { app, entry, sockets, control } = terminalFixture();
  await app.connectTerm(entry); control(sockets[0], 'ready');
  sockets[0].bufferedAmount = 200000; app.queueTerminalInput(entry, 'partial command'); sockets[0].close();
  assert.match(app.terminalError(), /部分内容可能已到达远端.*不会自动重发/);
  assert.equal(entry.inputBytes, 0); await app.reconnectTerminal(); assert.equal(sockets[1].sent.length, 0);
});

test('reconnect snapshots a full-screen application before returning to the normal buffer', async () => {
  const { app, entry, output } = terminalFixture();
  entry.term.rows = 2;
  entry.term.buffer = { active: { type: 'alternate', getLine: i => ({ translateToString: () => 'vim line ' + i }) } };
  await app.reconnectTerminal();
  const text = output.join(''); assert.match(text, /全屏画面.*\r\nvim line 0\r\nvim line 1/);
});
test('slow metrics complete before next refresh is scheduled', async () => {
  const { app, timers } = fixture(), response = deferred();
  app.view = 'terminal'; app.explicitAlias = app.termAlias = 'a';
  let calls = 0;
  app.postRead = async () => { calls++; return response.promise; };
  const pending = app.refreshMetrics();
  app.startMetrics(); await app.refreshMetrics();
  assert.equal(calls, 1); assert.equal(timers.length, 0);
  response.resolve({ alias: 'a', connected: true }); await pending;
  assert.equal(app.metrics.connected, true); assert.equal(timers.length, 1);
  app.stopMetrics();
});
test('host detail ignores an older response even when transport ignores abort', async () => {
  const { app } = fixture(), first = deferred(), second = deferred();
  app.api = (url) => url.includes('first') ? first.promise : second.promise;
  app.readJSON = async (data) => data;
  app.currentHost = 'first'; const p = app.loadHost();
  app.currentHost = 'second'; const q = app.loadHost();
  second.resolve({ host: { alias: 'second' } }); await q;
  first.resolve({ host: { alias: 'first' } }); await p;
  assert.equal(app.detail.host.alias, 'second');
});
test('batch click twice sends one request; a lost reply blocks re-execution', async () => {
  const { app } = fixture(), response = deferred();
  app.selectedAliases = () => ['a']; app.batchCommand = 'echo once';
  app.batchPreview = { canExecute: true, planDigest: 'plan' };
  app.batchPreviewKey = JSON.stringify(app.batchPayload());
  let calls = 0;
  app.api = () => { calls++; return response.promise; };
  const pending = app.submitBatch(); await app.submitBatch();
  assert.equal(calls, 1);
  response.reject(new Error('lost reply')); await pending;
  assert.equal(app.batchUncertain, true);
  await app.submitBatch(); assert.equal(calls, 1);
});
test('closed terminal is not a live workspace', () => {
  const { app } = fixture();
  app.termTabs = [{ id: 'one', alias: 'a', state: 'connected' }]; app.termActive = 'one';
  assert.equal(app.liveAlias(), 'a');
  app.setTabState('one', 'closed'); assert.equal(app.liveAlias(), '');
  assert.equal(app.terminalState(), '已断开');
});
test('host switch restores each host directory independently', () => {
  const { app } = fixture();
  app.view = 'terminal'; app.explicitAlias = app.termAlias = 'a';
  app.refreshFiles = app.startMetrics = () => {};
  app.files.alias = 'a'; app.files.path = '/work/a'; app.pathDraft = '/work/a';
  app.explicitAlias = app.termAlias = 'b'; app.syncWorkspace();
  app.files.path = '/work/b'; app.pathDraft = '/work/b';
  app.explicitAlias = app.termAlias = 'a'; app.syncWorkspace();
  assert.equal(app.files.path, '/work/a'); assert.equal(app.pathDraft, '/work/a');
});
test('file tree anchors at / and shows basenames', async () => {
  const { app } = fixture();
  app.termTabs = [{ id: 't', alias: 'a', state: 'connected' }];
  app.termActive = 't';
  const paths = [];
  app.postRead = async (_url, body) => {
    paths.push(body.path);
    if (body.path === '/') {
      return { path: '/', home: '/root', entries: [
        { name: 'bin', path: '/bin', dir: true },
        { name: 'mnt', path: '/mnt', dir: true },
        { name: 'root', path: '/root', dir: true }
      ] };
    }
    return { path: '/root', home: '/root', entries: [
      { name: '.ansible', path: '/root/.ansible', dir: true }
    ] };
  };
  app.tree['/root'] = { name: '/root', open: false, loaded: false, dirs: [] };
  await app.listFiles('/root');
  assert.equal(app.treeRoot, '/');
  assert.equal(app.tree['/root'].name, 'root');
  const rows = app.treeRows();
  assert.equal(rows.find((row) => row.path === '/root').name, 'root');
  assert.ok(rows.some((row) => row.path === '/bin' && row.name === 'bin'));
  assert.ok(rows.some((row) => row.path === '/mnt' && row.name === 'mnt'));
  assert.equal(rows.some((row) => row.name === '/root'), false);
  assert.ok(paths.includes('/'));
});
test('overview shows disk bytes, top 5 memory rows, and a short command', () => {
  const { app, sandbox } = fixture();
  const disk = { mount: '/', percent: '28%', used: '10485760', size: '41943040' };
  assert.equal(app.diskText(disk), '28% · 10.0 GB / 40.0 GB');
  app.procSort = { key: 'mem', dir: 'desc' };
  app.metrics.procs = [];
  for (let i = 0; i < 8; i++) {
    app.metrics.procs.push({ pid: String(i + 1), rss: (i + 1) * 1000, cpu: '1', comm: '/usr/lib/jvm/java -jar /data/web/ag.jar', args: 'java -jar /data/web/ag.jar extra' });
  }
  const rows = app.sortedProcs();
  assert.equal(rows.length, 5);
  assert.equal(rows[0].rss, 8000);
  assert.equal(rows[4].rss, 4000);
  assert.equal(app.procShort(rows[0]), 'java');
  assert.equal(app.procShort({ comm: 'nginx: master process /usr/sbin/nginx' }), 'nginx:');
  const detail = app.transferDetail({ loaded: 3 * 1024 * 1024, total: 10 * 1024 * 1024, active: true, label: '下载中' });
  assert.equal(detail, '30% · 3.0 MB / 10.0 MB · 下载中');
  assert.equal(sandbox.lastJSONObject('{"loaded":1,"total":2}\n{"ok":true,"local":"/tmp/a"}\n').local, '/tmp/a');
});
test('process table stays five rows when overview data is missing', () => {
  const { app } = fixture();
  app.metrics = { procs: [] };
  let rows = app.procRows();
  assert.equal(rows.length, 5);
  assert.equal(rows.every((row) => row.empty), true);
  app.metrics.procs = [{ pid: '9', rss: 1000, cpu: '1', comm: 'nginx' }];
  rows = app.procRows();
  assert.equal(rows.length, 5);
  assert.equal(rows.filter((row) => !row.empty).length, 1);
  assert.equal(rows[0].pid, '9');
  assert.equal(app.canOpenDownload({ active: true, kind: 'download', local: '/tmp/a' }), false);
  assert.equal(app.canOpenDownload({ active: false, kind: 'upload', local: '/tmp/a' }), false);
  assert.equal(app.canOpenDownload({ active: false, kind: 'download', local: '/tmp/a' }), true);
  app.metrics.disks = [];
  const meters = app.diskMeters();
  assert.equal(meters.length, 1);
  assert.equal(app.diskText(meters[0]), '—');
  assert.equal(app.memText(null), '—');
  assert.equal(app.pct(null), '—');
});
test('overview separates hostname and alias and copies the displayed address', async () => {
  const { app, sandbox } = fixture();
  app.catalog.hosts = [{ alias: 'hn-test-105', user: 'root', host: '10.4.85.105', port: 22 }];
  app.termAlias = 'hn-test-105';
  app.metrics = { alias: 'hn-test-105', connected: true, hostname: 'ecs-8025-0001', user: 'root', address: '10.4.85.105', port: 22 };
  assert.equal(app.overviewTitle(), 'ecs-8025-0001');
  assert.equal(app.panelAlias(), 'hn-test-105');
  assert.equal(app.overviewStatus(), '在线');
  assert.equal(app.overviewStatusClass(), 'is-online');
  assert.equal(app.overviewIP(), '10.4.85.105');
  assert.equal(app.overviewAddr(), 'root@10.4.85.105:22');
  app.metrics.connected = false;
  assert.equal(app.overviewStatus(), '未连接');
  app.metrics.hostname = '';
  assert.equal(app.overviewTitle(), '—');
  app.metrics.alias = 'other'; app.metrics.hostname = 'other-host'; app.metrics.address = '192.0.2.2';
  assert.equal(app.overviewTitle(), '—');
  assert.equal(app.overviewIP(), '10.4.85.105');
  app.termTabs = [{ id: 't1', alias: 'hn-test-105', state: 'closed' }];
  app.termActive = 't1';
  assert.equal(app.overviewStatus(), '已断开');
  assert.equal(app.overviewStatusClass(), 'is-closed');
  let copied;
  sandbox.navigator = { clipboard: { async writeText(value) { copied = value; } } };
  await app.copyOverviewIP();
  assert.equal(copied, '10.4.85.105');
});

test('terminal state overrides stale connected metrics', () => {
  const { app } = fixture();
  app.metrics = { alias: 'a', connected: true };
  app.termTabs = [{ id: 't', alias: 'a', state: 'connected' }]; app.termActive = 't';
  for (const [state, label, color] of [
    ['connecting', '连接中', 'is-connecting'], ['connected', '在线', 'is-online'],
    ['closed', '已断开', 'is-closed'], ['expired', '已到期', 'is-closed']
  ]) {
    app.setTabState('t', state);
    assert.equal(app.overviewStatus(), label); assert.equal(app.overviewStatusClass(), color);
  }
});

test('workspace uses a responsive third by default and retains a manual split', () => {
  const { app, sandbox } = fixture();
  assert.match(app.workspaceGrid(), /33\.333vh/);
  sandbox.innerHeight = 900;
  sandbox.document.querySelector = () => ({ getBoundingClientRect: () => ({ height: 300 }) });
  sandbox.document.body = { style: {} };
  const handlers = {};
  sandbox.addEventListener = (name, fn) => { handlers[name] = fn; };
  sandbox.removeEventListener = () => {};
  let prefs;
  app.savePrefs = (patch) => { prefs = patch; }; app.fitActive = () => {};
  app.beginSplit('lower', { clientX: 0, clientY: 600 });
  handlers.mousemove({ clientX: 0, clientY: 550 }); handlers.mouseup();
  assert.equal(app.ws.lower, 350); assert.equal(prefs.wsLower, 350);
  assert.match(app.workspaceGrid(), /350px/);
  app.ws.lower = 9999; assert.match(app.workspaceGrid(), /4096px/);
  sandbox.innerHeight = 2160;
  sandbox.document.querySelector = () => ({ getBoundingClientRect: () => ({ height: 720 }) });
  app.ws.lower = null;
  app.beginSplit('lower', { clientX: 0, clientY: 1440 });
  handlers.mousemove({ clientX: 0, clientY: 1439 }); handlers.mouseup();
  assert.equal(app.ws.lower, 721); assert.equal(prefs.wsLower, 721);
});

test('network graph uses sampled rates, keeps hosts separate and marks missing data', () => {
  const { app } = fixture();
  app.explicitAlias = app.termAlias = 'a'; app.metrics.alias = 'a';
  app.pushNet('a', { connected: true, netRx: 9999999, netTx: 9999999, netRxRate: 2048, netTxRate: 0 });
  assert.equal(app.netRateText('rx'), '2.0 KB/s');
  assert.equal(app.netRateText('tx'), '0 B/s');
  app.pushNet('b', { connected: true, netRxRate: 9000, netTxRate: 9000 });
  assert.equal(app.netRateText('rx'), '2.0 KB/s');
  app.errors.metrics = 'timeout'; assert.equal(app.netRateText('rx'), '—');
  app.errors.metrics = '';
  app.pushNet('a', { connected: true, netRxRate: 0, netTxRate: 0, notes: ['net: denied by policy'] });
  assert.equal(app.netRateText('rx'), '—');
  app.pushNet('a', { connected: false, netRxRate: 20, netTxRate: 20 });
  assert.equal(app.netRateText('tx'), '—');
  for (let i = 0; i < 30; i++) app.pushNet('a', { connected: true, netRxRate: i, netTxRate: i });
  assert.equal(app.netSeries.a.length, 24);
});

test('network canvas preserves gaps and genuine zero rates', () => {
  const { app, sandbox } = fixture();
  let chart;
  sandbox.document.getElementById = () => ({});
  sandbox.document.documentElement = { getAttribute: () => 'light' };
  sandbox.Chart = class {
    constructor(_canvas, config) { chart = this; this.data = config.data; }
    update() {}
  };
  app.pushNet('a', { connected: true, netRxRate: 0, netTxRate: 2048 });
  assert.equal(chart.data.datasets[0].data[0], 0);
  assert.equal(chart.data.datasets[1].data[0], 2048);
  app.pushNet('a', { connected: true, notes: ['net: unavailable'] });
  assert.equal(chart.data.datasets[0].data[1], null);
  assert.equal(chart.data.datasets[1].data[1], null);
});
test('clear button only applies when a transfer is finished', () => {
  const { app } = fixture();
  assert.equal(app.hasFinishedTransfers(), false);
  assert.equal(app.downloadDirLabel(), '默认 Downloads');
  app.transfers = [{ id: '1', active: true }];
  assert.equal(app.hasFinishedTransfers(), false);
  app.transfers = [{ id: '1', active: false, label: '完成' }, { id: '2', active: true }];
  assert.equal(app.hasFinishedTransfers(), true);
  app.clearFinishedTransfers();
  assert.equal(app.transfers.length, 1);
  assert.equal(app.transfers[0].id, '2');
  app.downloadDir = '/tmp/out';
  assert.equal(app.downloadDirLabel(), '/tmp/out');
  app.downloadDir = '';
  assert.equal(app.downloadDirLabel(), '默认 Downloads');
});
test('transfers do not keep a browser byte cap', () => {
  assert.equal(source.includes('128 MiB'), false);
  assert.equal(source.includes('63 MiB'), false);
  assert.equal(source.includes('new Blob(chunks)'), false);
});

test('multiple upload batches share one worker and pending files are visible immediately', async () => {
  const { app } = fixture(); connected(app); app.files.path = '/work'; app.ensureSession = async () => {};
  app.listFiles = async () => {}; const releases = [], order = []; let active = 0, peak = 0;
  app.uploadOne = async (_alias, file, _dest, id) => {
    active++; peak = Math.max(peak, active); order.push(file.name);
    await new Promise(resolve => releases.push(resolve)); active--;
    app.finishTransfer(id, { label: '完成' });
  };
  const first = app.enqueueUploads([{ name: 'one' }, { name: 'two' }], '/work');
  const second = app.enqueueUploads([{ name: 'three' }], '/work');
  assert.equal(app.transfers.length, 3); assert.equal(app.transfers.filter(t => t.queued).length, 2);
  for (let i = 0; i < 3; i++) {
    while (releases.length <= i) await new Promise(resolve => setImmediate(resolve));
    releases[i]();
  }
  await Promise.all([first, second]); assert.equal(peak, 1); assert.deepEqual(order, ['one', 'two', 'three']);
});

test('queued upload cancellation releases the file without opening a request', async () => {
  const { app, requests } = uploadFixture(); connected(app); app.files.path = '/work';
  app.ensureSession = async () => {}; app.listFiles = async () => {};
  const pending = app.enqueueUploads([{ name: 'one', size: 1 }, { name: 'two', size: 1 }], '/work');
  const queued = app.transfers.find(t => t.queued); app.cancelTransfer(queued.id);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(requests.length, 1); requests[0].status = 200; requests[0].responseText = '{"ok":true}';
  await requests[0].onload(); const results = await pending;
  assert.equal(requests.length, 1); assert.equal(results[1].active, false); assert.equal(results[1].label, '已取消');
});

test('cancel batch affects its running and pending items and lets the next batch continue', async () => {
  const { app, requests } = uploadFixture(); connected(app); app.files.path = '/work';
  app.ensureSession = async () => {}; app.listFiles = async () => {};
  const first = app.enqueueUploads([{ name: 'one', size: 1 }, { name: 'two', size: 1 }], '/work');
  const second = app.enqueueUploads([{ name: 'next', size: 1 }], '/work');
  await new Promise(resolve => setImmediate(resolve));
  app.cancelBatch(app.transfers[0].batch);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(requests.length, 2); assert.equal(app.transfers[1].label, '已取消');
  requests[1].status = 200; requests[1].responseText = '{"ok":true}'; await requests[1].onload();
  await Promise.all([first, second]); assert.equal(app.transfers[2].label, '完成');
  assert.equal(app.transferNeedsVerification(app.transfers[0]), true);
});

test('cancel during session preparation cannot start a late transfer', async () => {
  const { app, requests } = uploadFixture(); connected(app); app.files.path = '/work'; const session = deferred();
  app.ensureSession = () => session.promise; app.listFiles = async () => {};
  const pending = app.enqueueUploads([{ name: 'one', size: 1 }], '/work'); app.cancelTransfer(app.transfers[0].id);
  session.resolve(); await pending; assert.equal(requests.length, 0); assert.equal(app.transfers[0].label, '已取消');
});

test('cancelling an already-finished XHR awaiting confirmation releases the global worker', async () => {
  const { app, requests } = uploadFixture(); connected(app); app.files.path = '/work';
  app.ensureSession = async () => {}; app.listFiles = async () => {}; const answer = deferred(); app.askConfirm = () => answer.promise;
  const pending = app.enqueueUploads([{ name: 'one', size: 1 }, { name: 'two', size: 1 }], '/work');
  await new Promise(resolve => setImmediate(resolve));
  const xhr = requests[0]; xhr.status = 409; xhr.responseText = '{"ok":false,"needsOverwrite":true,"path":"/work/one"}';
  const prompt = xhr.onload(); xhr.abort = () => {}; // Native DONE XHR.abort emits no abort event.
  app.cancelTransfer(app.transfers[0].id); await new Promise(resolve => setImmediate(resolve));
  assert.equal(requests.length, 2); answer.resolve(true); await prompt;
  assert.equal(requests.length, 2); requests[1].status = 200; requests[1].responseText = '{"ok":true}'; await requests[1].onload(); await pending;
});

test('upload form submits once and keeps user edits made while queued', async () => {
  const { app, sandbox } = fixture(), result = deferred();
  const file = { name: 'one', size: 1 }, fields = { alias: 'a', remote: '/old', confirm: '', file };
  sandbox.FormData = class { constructor() { this.fields = { ...fields }; } get(key) { return this.fields[key]; } };
  let requests = 0, reset = 0;
  app.enqueueUploads = () => { requests++; return result.promise; };
  const ev = { target: { reset() { reset++; } } }; const pending = app.upload(ev); await app.upload(ev);
  fields.remote = '/new'; result.resolve([{ label: '完成' }]); await pending;
  assert.equal(requests, 1); assert.equal(reset, 0); assert.equal(app.uploadBusy, false);
});

test('downloads wait behind uploads and preserve their selected destination', async () => {
  const { app } = fixture(); connected(app); app.files.path = '/work'; app.ensureSession = async () => {};
  app.listFiles = async () => {}; const release = deferred(); let target;
  app.uploadOne = async (_a, _f, _p, id) => { await release.promise; app.finishTransfer(id, { label: '完成' }); };
  app.downloadOne = async (entry, alias, id, local) => { target = { entry, alias, local }; app.finishTransfer(id, { label: '完成' }); };
  const upload = app.enqueueUploads([{ name: 'one' }], '/work'); app.downloadDir = '/original';
  const entry = { path: '/source/one', name: 'one' }; const download = app.wsDownload(entry);
  app.downloadDir = '/changed'; entry.path = '/changed'; app.explicitAlias = app.termAlias = 'b';
  assert.equal(target, undefined); release.resolve(); await Promise.all([upload, download]);
  assert.equal(target.local, '/original'); assert.equal(target.alias, 'a'); assert.equal(target.entry.path, '/source/one');
});

test('clearing history and automatic pruning never discard unresolved transfers', async () => {
  const { app } = fixture();
  app.patchTransfer('unknown', { active: false, label: '结果待确认', needsVerification: true });
  for (let i = 0; i < 160; i++) app.finishTransfer('done' + i, { label: '完成' });
  assert.equal(app.transfers.length, 101); assert.equal(app.transfers[0].id, 'unknown');
  app.clearFinishedTransfers(); assert.equal(app.transfers.length, 1); assert.equal(app.hasFinishedTransfers(), false);
  app.askConfirm = async () => false; await app.verifyTransfer('unknown'); assert.equal(app.transfers.length, 1);
  app.askConfirm = async () => true; await app.verifyTransfer('unknown'); app.clearFinishedTransfers(); assert.equal(app.transfers.length, 0);
});

test('queue admission is bounded and never evicts unknown results to make room', () => {
  const { app } = fixture(); app.toast = () => {};
  app.transfers = Array.from({ length: 256 }, (_, i) => ({ id: String(i), needsVerification: true }));
  assert.equal(app.canQueueTransfers(1), false); assert.equal(app.transfers.length, 256);
});

test('progress bursts coalesce and late progress cannot revive a completed row', async () => {
  const { app, requests, timers } = uploadFixture();
  const pending = app.uploadOne('a', { name: 'a', size: 100 }, '/work'); const xhr = requests[0];
  for (let i = 1; i <= 100; i++) xhr.upload.onprogress({ lengthComputable: true, loaded: i, total: 100 });
  assert.equal(timers.filter(Boolean).length, 1); assert.equal(app.transfers[0].loaded, 0);
  app.flushTransferProgress(); assert.equal(app.transfers[0].loaded, 100); assert.equal(app.transfers[0].active, true);
  xhr.status = 200; xhr.responseText = '{"ok":true}'; await xhr.onload(); await pending;
  xhr.upload.onprogress({ lengthComputable: true, loaded: 1, total: 100 }); app.flushTransferProgress();
  assert.equal(app.transfers[0].label, '完成'); assert.equal(app.transfers[0].active, false);
});

test('partial remote write reported as an error is retained for verification', async () => {
  const { app, requests } = uploadFixture(); const pending = app.uploadOne('a', { name: 'a', size: 100 }, '/work');
  requests[0].status = 400; requests[0].responseText = '{"ok":false,"outcome":"unknown","error":"write failed"}';
  await requests[0].onload(); await pending; app.clearFinishedTransfers();
  assert.equal(app.transfers.length, 1); assert.equal(app.transferNeedsVerification(app.transfers[0]), true);
});

test('cancel just after an overwrite retry requires verification even before progress arrives', async () => {
  const { app, requests } = uploadFixture(); app.askConfirm = async () => true;
  const pending = app.uploadOne('a', { name: 'a', size: 100 }, '/work');
  requests[0].status = 409; requests[0].responseText = '{"ok":false,"needsOverwrite":true,"path":"/work/a"}';
  await requests[0].onload(); assert.equal(requests.length, 2);
  app.cancelTransfer(app.transfers[0].id); await pending;
  assert.equal(app.transferNeedsVerification(app.transfers[0]), true);
});

test('upload authentication retries only after a known 401 and cancellation stops a late retry', async () => {
  const { app, requests, sandbox } = uploadFixture(); let token;
  sandbox.sessionStorage.setItem = (key, value) => { if (key === 'sshCliBearer') token = value; }; app.ask = async () => 'new-token';
  const pending = app.uploadOne('a', { name: 'a', size: 1 }, '/work');
  requests[0].status = 401; requests[0].responseText = 'unauthorized'; await requests[0].onload();
  assert.equal(requests.length, 2); assert.equal(token, 'new-token');
  app.cancelTransfer(app.transfers[0].id); await pending; assert.equal(app.transferNeedsVerification(app.transfers[0]), true);
  const second = uploadFixture(), answer = deferred(); second.app.ask = () => answer.promise;
  second.sandbox.sessionStorage.setItem = () => {};
  const stopped = second.app.uploadOne('a', { name: 'a', size: 1 }, '/work'); second.requests[0].status = 401;
  const prompt = second.requests[0].onload(); second.app.cancelTransfer(second.app.transfers[0].id);
  answer.resolve('token'); await prompt; await stopped; assert.equal(second.requests.length, 1);
  assert.equal(second.app.transferNeedsVerification(second.app.transfers[0]), false);
});

test('expired session refreshes credentials only for an explicitly rejected request', async () => {
  const { app, sandbox } = fixture(); app.csrf = 'old';
  sandbox.sessionStorage = { getItem: () => '' }; const calls = [];
  sandbox.fetch = async (url, opts) => {
    calls.push([url, opts && opts.headers && opts.headers['X-CSRF-Token']]);
    if (url === '/api/session') return jsonReply({ ok: true, csrf: 'new' });
    if (calls.length === 1) { const reply = jsonReply({}, 403); reply.headers.get = key => key === 'X-SSH-CLI-Session-Expired' ? '1' : ''; return reply; }
    return jsonReply({ ok: true });
  };
  await app.api('/write', { method: 'POST', body: '{}' });
  assert.deepEqual(calls.map(row => row[0]), ['/write', '/api/session', '/write']);
  assert.equal(calls[2][1], 'new');
  let denied = 0; sandbox.fetch = async () => { denied++; return jsonReply({}, 403); };
  await app.api('/write', { method: 'POST', body: '{}' }); assert.equal(denied, 1);
});

test('reload restores verification metadata without file bytes, secrets, commands or replay', () => {
  const { app, sandbox } = fixture(); const storage = new Map();
  sandbox.sessionStorage = { setItem: (key, value) => storage.set(key, value), getItem: key => storage.get(key) };
  app.execOperationID = 'operation_123456789'; app.execUncertain = true; app.exec.command = 'secret-command';
  app.transfers = [{ id: 'up1', alias: 'a', name: 'file', remote: '/work', kind: 'upload', started: true, active: true, file: 'PRIVATE_BYTES' }];
  app.persistPending(); const saved = storage.get('sshCliPending');
  assert.ok(!saved.includes('PRIVATE_BYTES')); assert.ok(!saved.includes('secret-command'));
  app.transfers = []; app.execUncertain = false; app.restorePending();
  assert.equal(app.transfers.length, 1); assert.equal(app.transfers[0].active, false); assert.equal(app.transfers[0].needsVerification, true);
  assert.equal(app.execUncertain, true); assert.equal(app.execOperationID, 'operation_123456789');
  app.transfers[0].needsVerification = false; app.transfers[0].label = '已核验'; app.execUncertain = false;
  app.persistPending(); assert.equal(JSON.parse(storage.get('sshCliPending')).transfers.length, 0);
});

test('terminal search is scoped to the active tab and never sends shell input', () => {
  const { app, sandbox } = fixture(); const calls = [];
  vm.runInContext('termMap.set("a", { search: { findNext: (s) => { window.searchCalls.push(s); return false; }, findPrevious: () => true, clearDecorations() {} }, term: { focus() {} } });', Object.assign(sandbox, { searchCalls: calls }));
  app.termActive = 'a'; app.termSearch.text = 'needle'; app.searchTerminal(false);
  assert.deepEqual(calls, ['needle']); assert.equal(app.termSearch.found, false);
  app.termActive = 'missing'; app.searchTerminal(false); assert.equal(calls.length, 1);
});

test('terminal shortcuts leave IME, AltGr, keyup and ordinary shell keys alone', () => {
  const { app } = fixture(); let search = 0, copy = 0, prevented = 0;
  app.openTermSearch = () => search++; app.copyTerminal = () => copy++;
  const base = { type: 'keydown', key: 'f', ctrlKey: true, shiftKey: true, preventDefault() { prevented++; } };
  for (const patch of [{ isComposing: true }, { keyCode: 229 }, { altKey: true }, { type: 'keyup' }, { shiftKey: false }]) {
    assert.equal(app.terminalKey({}, { ...base, ...patch }), true);
  }
  assert.equal(search + copy + prevented, 0);
  assert.equal(app.terminalKey({}, base), false);
  assert.equal(app.terminalKey({}, { ...base, key: 'c' }), false);
  assert.equal(search, 1); assert.equal(copy, 1); assert.equal(prevented, 2);
});

test('search input waits until IME composition completes', () => {
  const { app } = fixture(); let searches = 0;
  app.searchTerminal = () => searches++;
  app.searchTerminalEvent({ isComposing: true }, false, true);
  app.searchTerminalEvent({ keyCode: 229 }, false, false);
  assert.equal(searches, 0);
  app.searchTerminalEvent({}, false, true); assert.equal(searches, 1);
});

test('selecting agent auth in the host form never submits disabled credentials', async () => {
  const { app } = fixture(); let body;
  app.hostForm = { ...app.blankHost(), alias: 'a', group: 'g', host: 'example', user: 'u', agent: true, agentKey: 'SHA256:pin', password: 'disabled-password', identity: 'disabled-key' };
  app.postJSON = async (_url, value) => { body = value; }; app.closeDialogs = app.loadCatalog = () => {};
  await app.saveHost();
  assert.equal(body.agent, true); assert.equal(body.agentKey, 'SHA256:pin');
  assert.equal(body.password, undefined); assert.equal(body.identity, undefined);
});

test('resize sends only the latest dimensions, deduplicates and cannot reach a replacement socket', () => {
  const { app, entry, timers } = terminalFixture(); const sent = [];
  entry.ws = { readyState: 1, send: value => sent.push(JSON.parse(value)) };
  app.queueTerminalResize(entry, 80, 24); app.queueTerminalResize(entry, 100, 32);
  assert.equal(timers.length, 1); timers[0]();
  assert.deepEqual(sent, [{ type: 'resize', cols: 100, rows: 32 }]);
  app.queueTerminalResize(entry, 100, 32); timers[1](); assert.equal(sent.length, 1);
  app.queueTerminalResize(entry, 120, 40); const late = timers[2];
  entry.generation++; app.clearTerminalResize(entry);
  entry.ws = { readyState: 1, send: () => assert.fail('old resize reached new socket') };
  late(); assert.equal(entry.resizeTimer, 0);
});

test('terminal fit skips work when measured dimensions are unchanged', () => {
  const { app, sandbox, timers } = fixture(); let fits = 0;
  sandbox.entry = { id: 't', pane: { classList: { contains: () => true }, clientWidth: 800, clientHeight: 400 },
    term: { cols: 80, rows: 24 }, fit: { proposeDimensions: () => ({ cols: 80, rows: 24 }), fit: () => fits++ } };
  vm.runInContext('termMap.set("t", entry)', sandbox); app.termActive = 't'; app.view = 'terminal';
  app.fitActive(); timers[0](); assert.equal(fits, 0);
  sandbox.entry.term.rows = 20; app.fitActive(); timers[1](); assert.equal(fits, 1);
});

test('search text and result labels remain independent across terminal tabs', () => {
  const { app, entry, sandbox } = terminalFixture(); app.$nextTick = fn => fn();
  entry.searchState = { open: true, text: 'alpha', found: true, index: 0, count: 2 };
  entry.search = { findNext: () => true, clearDecorations() {} };
  sandbox.other = { id: 'other', searchState: { open: false, text: 'beta', found: false, index: -1, count: 0 }, pane: { classList: { toggle() {} } } };
  vm.runInContext('termMap.set("other", other)', sandbox);
  Object.assign(app.termSearch, entry.searchState);
  app.showPane('other'); assert.equal(app.termSearch.text, 'beta'); assert.equal(app.searchResultText(), '无匹配');
  app.showPane('t'); assert.equal(app.termSearch.text, 'alpha'); assert.equal(app.searchResultText(), '1 / 2');
  app.termSearch.count = 200; app.termSearch.index = -1; assert.equal(app.searchResultText(), '— / 200+');
});

test('reopening an already open search does not advance to another match', () => {
  const { app, entry } = terminalFixture(); let searches = 0;
  entry.search = { findNext: () => { searches++; return true; } };
  entry.searchState = { open: true, text: 'same', found: true, index: 4, count: 10 };
  Object.assign(app.termSearch, entry.searchState);
  app.searchTerminal(false, true); assert.equal(searches, 0); assert.equal(app.searchResultText(), '5 / 10');
  app.termSearch.text = 'new'; app.searchTerminal(false, true); assert.equal(searches, 1);
});

test('tab wheel scrolling keeps browser zoom and native horizontal scrolling intact', () => {
  const { app } = fixture(), target = { scrollWidth: 800, clientWidth: 300, scrollLeft: 0 }; let prevented = 0;
  const ev = { currentTarget: target, deltaY: 3, deltaX: 0, deltaMode: 1, preventDefault: () => prevented++ };
  app.scrollTerminalTabs(ev); assert.equal(target.scrollLeft, 48); assert.equal(prevented, 1);
  app.scrollTerminalTabs({ ...ev, ctrlKey: true }); app.scrollTerminalTabs({ ...ev, deltaX: 5 });
  assert.equal(target.scrollLeft, 48); assert.equal(prevented, 1);
});

test('Delete closes a focused terminal tab and restores focus to its neighbor', () => {
  const { app, sandbox } = terminalFixture(); let focused = '';
  app.termTabs.push({ id: 'other', alias: 'b', state: 'connected' });
  app.$nextTick = fn => fn(); sandbox.document.getElementById = id => ({ focus: () => { focused = id; } });
  app.terminalTabKey({ key: 'Delete', target: { closest: () => true }, preventDefault() {} });
  assert.equal(app.termActive, 'other'); assert.equal(focused, 'tab-other');
});

test('closing a searched tab keeps the neighbor search intact and delayed fit cannot steal tab focus', () => {
  const { app, entry, sandbox, timers } = terminalFixture(true); let focused = '', terminalFocus = 0;
  app.termSearch = { open: true, text: 'old', found: true, index: 3, count: 9 };
  sandbox.other = { id: 'other', searchState: { open: false, text: 'neighbor', found: true, index: 1, count: 2 },
    focusAfterFit: true, ready: true, pane: { clientWidth: 800, clientHeight: 400, classList: { toggle() {}, contains: () => true }, contains: () => false },
    fit: { fit() {} }, term: { cols: 80, rows: 24, focus: () => terminalFocus++ } };
  vm.runInContext('termMap.set("other", other)', sandbox);
  app.termTabs.push({ id: 'other', alias: 'b', state: 'connected' }); app.view = 'terminal';
  app.$nextTick = fn => fn();
  sandbox.document.getElementById = id => ({ focus: () => { focused = id; sandbox.document.activeElement = { matches: () => false }; } });
  app.closeTab(entry.id, true);
  for (const fn of timers) if (fn) fn();
  assert.equal(app.termSearch.text, 'neighbor'); assert.equal(app.termSearch.index, 1); assert.equal(app.termSearch.open, false);
  assert.equal(focused, 'tab-other'); assert.equal(terminalFocus, 0);
});

test('terminal failure, disconnect, connecting and expiry expose the correct retry state', async () => {
  const { app, entry, sockets, control } = terminalFixture();
  await app.connectTerm(entry); assert.equal(app.canReconnectTerminal(), false);
  control(sockets[0], 'error', 'auth', 'rejected'); sockets[0].close();
  assert.equal(app.terminalState(), '连接失败'); assert.equal(app.canReconnectTerminal(), true);
  await app.connectTerm(entry); control(sockets[1], 'ready'); sockets[1].close();
  assert.equal(app.terminalState(), '已断开');
  app.setTabState('t', 'expired'); assert.equal(app.terminalState(), '已到期'); assert.equal(app.canReconnectTerminal(), true);
});

test('file keyboard navigation ignores IME and nested controls and reveals selection after the event', () => {
  const { app } = fixture(); let opened = '', listed = '', revealed = 0, later;
  const list = { querySelector: () => ({ scrollIntoView: () => revealed++ }) };
  app.files.entries = [{ path: '/a', dir: true }, { path: '/b' }]; app.files.parent = '/';
  app.openEntry = e => { opened = e.path; }; app.listFiles = p => { listed = p; };
  app.$nextTick = fn => { later = fn; };
  const ev = { key: 'ArrowDown', currentTarget: list, target: list, preventDefault() {} };
  app.fileListKey({ ...ev, isComposing: true }); assert.equal(app.selectedPath, '');
  app.fileListKey({ ...ev, target: {} }); assert.equal(app.selectedPath, '');
  app.fileListKey(ev); assert.equal(app.selectedPath, '/a'); ev.currentTarget = null; later(); assert.equal(revealed, 1);
  app.fileListKey({ ...ev, currentTarget: list, key: 'End' }); assert.equal(app.selectedPath, '/b');
  app.fileListKey({ ...ev, currentTarget: list, key: 'Enter' }); assert.equal(opened, '/b');
  app.fileListKey({ ...ev, currentTarget: list, altKey: true, key: 'ArrowUp' }); assert.equal(listed, '/');
});

test('path editing does not navigate during composition and Escape restores the current directory', async () => {
  const { app } = fixture(); app.files.path = '/work'; app.pathDraft = '/new'; app.pathError = 'bad';
  app.listFiles = () => assert.fail('IME Enter navigated'); await app.jumpPath({ isComposing: true });
  let blurred = false; app.cancelPathEdit({ target: { blur: () => { blurred = true; } }, preventDefault() {} });
  assert.equal(app.pathDraft, '/work'); assert.equal(app.pathError, ''); assert.equal(blurred, true);
});

test('split drag coalesces mouse moves and releases the layout lock on window blur', () => {
  const { app, sandbox, timers } = fixture(), handlers = {}; let saves = 0;
  sandbox.document.querySelector = () => ({ getBoundingClientRect: () => ({ height: 300 }) });
  sandbox.document.body = { style: { cursor: 'auto', userSelect: 'text' } }; sandbox.innerHeight = 900;
  sandbox.addEventListener = (name, fn) => { handlers[name] = fn; };
  sandbox.removeEventListener = name => { delete handlers[name]; };
  app.saveSplit = () => saves++; app.fitActive = () => {};
  app.beginSplit('lower', { clientX: 0, clientY: 600 });
  handlers.mousemove({ clientX: 0, clientY: 550 }); handlers.mousemove({ clientX: 0, clientY: 500 });
  assert.equal(timers.length, 1); assert.equal(app.ws.lower, null);
  handlers.blur(); assert.equal(app.ws.lower, 400); assert.equal(saves, 1);
  assert.equal(sandbox.document.body.style.cursor, 'auto'); assert.equal(sandbox.document.body.style.userSelect, 'text');
  assert.equal(Object.keys(handlers).length, 0); assert.equal(app._endSplit, null);
});

test('transfer summary distinguishes queued, active and unknown; 100 percent still awaits commit', () => {
  const { app } = fixture();
  app.transfers = [{ active: true }, { active: true, started: true }, { label: '结果待确认', needsVerification: true }, { label: '完成' }];
  assert.equal(app.transferSummary(), '1 运行 · 1 排队 · 1 待核验');
  assert.match(app.transferDetail({ active: true, started: true, loaded: 100, total: 100, label: '写入远端' }), /等待远端提交确认/);
});

test('network gaps remain distinct from genuine zero traffic and failed polling adds a gap', async () => {
  const { app } = fixture(); connected(app); app.metrics.alias = 'a';
  app.pushNet('a', { connected: true, netSampled: true, netRxRate: 0, netTxRate: 0 });
  assert.equal(app.netSeries.a.at(-1).rxRate, 0);
  app.pushNet('a', { connected: true, netSampled: false, netRxRate: 0, netTxRate: 0 });
  assert.equal(app.netSeries.a.at(-1).rxRate, null);
  app.postRead = async () => { throw new Error('timeout'); }; await app.refreshMetrics();
  assert.equal(app.netSeries.a.length, 3); assert.equal(app.netSeries.a.at(-1).rxRate, null);
});

test('cancelled HTTP authentication is not mistaken for an accepted command or download', async () => {
  const { app, sandbox } = fixture(); app.csrf = 'csrf';
  sandbox.sessionStorage = { getItem: () => '' }; sandbox.fetch = async () => jsonReply({}, 401);
  app.ask = async () => null;
  await app.wsDownload({ path: '/source/a', name: 'a' }, 'a');
  assert.equal(app.transferNeedsVerification(app.transfers[0]), false); assert.equal(app.transfers[0].label, '失败');
  app.exec.alias = 'a'; app.exec.command = 'echo once'; await app.runExec();
  assert.equal(app.execUncertain, false); assert.equal(app.exec.command, 'echo once');
});

test('terminal acknowledges binary byte counts only after consumption and never on a replacement socket', async () => {
  const { app, entry, sockets, control } = terminalFixture(); const callbacks = [];
  entry.term.write = (_data, callback) => { if (callback) callbacks.push(callback); };
  await app.connectTerm(entry); control(sockets[0], 'ready', 'output_ack');
  sockets[0].onmessage({ data: new TextEncoder().encode('中文').buffer }); assert.equal(sockets[0].sent.length, 0);
  callbacks.shift()(); assert.deepEqual(JSON.parse(sockets[0].sent[0]), { type: 'output_ack', bytes: 6 });
  sockets[0].onmessage({ data: new Uint8Array(100).buffer }); sockets[0].close(); await app.reconnectTerminal();
  callbacks.shift()(); assert.equal(sockets[1].sent.length, 0); assert.equal(sockets[0].sent.length, 1);
});

test('wide directory listings do not create thousands of placeholder nodes', () => {
  const { app } = fixture(); app.files.path = '/work';
  app.noteTree('/work', Array.from({ length: 2000 }, (_, i) => ({ dir: true, name: 'd' + i, path: '/work/d' + i })));
  assert.ok(Object.keys(app.tree).length < 5); assert.equal(app.treeRows().length, 2002);
});

test('collapsing a loading directory prevents duplicate requests and late reopening', async () => {
  const { app } = fixture(); connected(app); app.files.path = '/work'; app.noteTree('/work', [{ path: '/work/child', dir: true, name: 'child' }]);
  const reply = deferred(); let requests = 0; app.postRead = () => { requests++; return reply.promise; };
  const row = { path: '/work/child', name: 'child' }; const pending = app.toggleTree(row);
  await app.toggleTree(row); await app.toggleTree(row); await app.toggleTree(row);
  reply.resolve({ path: row.path, entries: [{ path: '/work/child/deep', dir: true }] }); await pending;
  assert.equal(requests, 1); assert.equal(app.tree[row.path].open, false); assert.equal(app.tree[row.path].pending, false);
  assert.ok(!app.treeRows().some(item => item.path === '/work/child/deep'));
});

test('a directory read finishing after a host switch clears the original cache busy state', async () => {
  const { app } = fixture(); connected(app); app.files.path = '/work'; app.noteTree('/work', []);
  const reply = deferred(); app.postRead = () => reply.promise;
  const pending = app.toggleTree({ path: '/work/child', name: 'child' }); const original = app.tree['/work/child'];
  app.rememberWorkspace(); app.tree = {}; app.workspaceSeq++; app.termAlias = app.explicitAlias = 'b';
  reply.resolve({ path: '/work/child', entries: [] }); await pending;
  assert.equal(original.pending, false); assert.equal(app.tree['/work/child'], undefined);
});

test('directory cache evicts old branches while retaining the current path and visible reloadable rows', () => {
  const { app } = fixture(); app.files.path = '/current/deep'; app.noteTree('/current/deep', []);
  for (let i = 0; i < 50; i++) app.noteTree('/old' + i, []);
  assert.ok(Object.keys(app.tree).length <= 32); assert.ok(app.tree['/current']); assert.ok(app.tree['/current/deep']);
  assert.equal(app.tree['/old0'], undefined); assert.ok(app.treeRows().some(row => row.path === '/old0' && !row.open));
});

test('workspace cache respects aggregate entry budget and retains the most recently used host', () => {
  const { app } = fixture();
  for (let i = 0; i < 12; i++) {
    app.files = { alias: 'h' + i, entries: Array.from({ length: 2000 }, () => ({})) };
    app.tree = {}; app.rememberWorkspace();
  }
  assert.ok(Object.keys(app.workspaceCache).length <= 8); assert.ok(app.workspaceCache.h11);
  assert.equal(app.workspaceCache.h0, undefined);
});

test('builtin policy differences retain allow semantics and complete restrictions', () => {
  const { app } = fixture();
  const rows = app.policyDifferenceRows({ builtinDifference: { changedFields:['allow','protectedPaths','capabilities'],current:{allowEmpty:true,protectedPaths:['/srv/private'],download:false},builtin:{allowUniversal:true,download:true} } });
  assert.match(rows[0].current, /全部拒绝/); assert.match(rows[0].builtin, /不限制/);
  assert.equal(rows[1].current, '/srv/private'); assert.match(rows[1].builtin, /无|未设置/);
  assert.match(rows[2].current, /"download":false/); assert.match(rows[2].builtin, /"download":true/);
  assert.equal(app.policyDifferenceRows({}).length, 0);
});

test('a corrected policy restore phrase replaces the rejected phrase on retry', async () => {
  const { app } = fixture(); const requests=[]; const phrases=['wrong','readonly'];
  app.ensureSession=async()=>{}; app.parseJSON=async response=>response.body;
  app.ask=async()=>phrases.shift();
  app.api=async (url,options)=>{ const payload=JSON.parse(options.body);requests.push(payload);return payload.humanConfirm==='readonly' ? {status:200,ok:true,body:{ok:true}} : {status:409,ok:false,body:{needsConfirm:true,confirm:'readonly',error:'restore would widen'}}; };
  await app.postJSON('/api/policies/remove',{name:'readonly'});
  assert.equal(requests.length,3);assert.equal(requests[1].humanConfirm,'wrong');assert.equal(requests[2].humanConfirm,'readonly');
});

test('recipes persist only the template and require a current, allowed host plan', async () => {
  const { app } = hostFilterFixture();
  let saved, sent;
  app.toast = () => {};
  app.savePrefs = patch => { saved = JSON.stringify(patch); };
  app.runExec = async plan => { sent = plan; };
  app.chooseRecipe({ name: 'log', body: 'tail -n {{lines}} {{path}}' }, -1);
  app.recipe.alias = 'test-a';
  app.setRecipeArg('lines', '42');
  app.setRecipeArg('path', '/tmp/sample.log');
  app.saveRecipe();
  assert.doesNotMatch(saved, /42|sample|test-a/);
  let allowed = false;
  app.postRead = async (path, body) => {
    assert.equal(path, '/api/exec/preview');
    assert.equal(body.command, 'tail -n 42 /tmp/sample.log');
    return { planDigest: 'plan', hosts: [{alias:body.alias}], canExecute:allowed };
  };
  await app.previewRecipe(); await app.executeRecipe(); assert.equal(sent, undefined);
  allowed = true;
  await app.previewRecipe();
  app.recipe.alias = 'test-b';
  await app.executeRecipe(); assert.equal(sent, undefined);
  await app.previewRecipe();
  app.setRecipeArg('path', 'first; echo second');
  await app.previewRecipe(); await app.executeRecipe();
  assert.ok(app.recipe.error); assert.equal(sent, undefined);
  app.setRecipeArg('path', '/tmp/sample.log');
  await app.previewRecipe(); await app.executeRecipe();
  assert.equal(sent.planDigest, 'plan');
  assert.equal(sent.alias, 'test-b'); assert.equal(sent.allowOutflow, false);
  assert.equal(app.recipe.preview, null);
});

test('monitor caps workers, isolates host failures and ignores canceled results', async () => {
  const { app } = hostFilterFixture();
  app.view = 'monitor';
  app.catalog.hosts.forEach(h => app.toggleMonitor(h.alias));
  const gate = deferred();
  let calls = 0;
  app.postRead = async (_, {alias}) => {
    calls++;
    await gate.promise;
    if (alias === 'prod-a') throw Error('blocked');
    return {alias, connected:true};
  };
  const pending = app.refreshMonitor();
  assert.equal(calls, 3);
  gate.resolve(); await pending;
  assert.equal(calls, 4);
  assert.equal(app.monitor.rows[2].error, 'blocked');
  assert.equal(app.monitor.rows[3].metrics.alias, 'dev-a');
  const meters = app.monitorMeters({disks:[{mount:'/',percent:'10%'},{mount:'/data',percent:'91%'}]});
  assert.equal(meters[2].value, 91);
  const second = app.refreshMonitor();
  app.changeTool('home'); await second;
  assert.equal(calls, 7);
  assert.ok(app.monitor.rows.every(r => !r.metrics && !r.busy));
});

test('service diagnosis submits only the selected service and ignores canceled evidence', async () => {
  const { app } = hostFilterFixture();
  app.catalog.hosts[0].services = ['web'];
  app.diagnosis.alias = 'test-a'; app.pickDiagnosisHost();
  const gate = deferred();
  let sent;
  app.postRead = async (path, payload) => { sent = {path,payload}; return gate.promise; };
  const request = app.diagnoseService();
  assert.equal(sent.path, '/api/services/diagnose');
  assert.deepEqual({...sent.payload}, {alias:'test-a', name:'web', offset:'+08:00'});
  app.changeTool('home');
  gate.resolve({report:{unit:'web.service'}}); await request;
  assert.equal(app.diagnosis.report, null);
});

test('timeline respects agent, host, actor and inactivity boundaries in newest-first pages', () => {
  const { sandbox } = fixture();
  const step = {actor:'a', host:'h', env:'dev', agent_mode:true, status:'ok'};
  const groups = sandbox.groupInvestigations([{}, {host:'b'}, {actor:'b'}, {agent_mode:false}, {status:'denied'}, {}]
    .map((change, i) => ({...step, id:String(i), ...change, time:new Date(1800000000000 - (i === 5 ? 21 : i)*60000).toISOString()})));
  assert.equal(groups.length, 5);
  assert.deepEqual(Array.from(groups[0].steps, s => s.id), ['4','0']);
  assert.equal(groups[0].issues, 1);
});

test('split terminals keep physical order on focus and collapse after closing either tab', () => {
  for (const id of ['t','u']) {
    const { app, sandbox } = terminalFixture();
    app.termTabs.push({id:'u',alias:'b',state:'connected'});
    vm.runInContext("termMap.set('u', {...entry, id:'u', alias:'b'})", sandbox);
    app.splitTerminal('u');
    app.showPane('u', false);
    assert.equal(app.splitRight, 'u'); assert.equal(app.splitPeer, 't');
    app.closeTab(id);
    assert.equal(app.splitPeer, ''); assert.equal(app.splitRight, '');
    assert.equal(app.termActive, id === 't' ? 'u' : 't');
  }
});

test('editor handles bounded diffs and escapes untrusted syntax preview text', () => {
  const { sandbox } = fixture();
  const diff = sandbox.editorDiff('a\nb\nc\n', 'a\nB\nc');
  assert.equal(diff.added, 2); assert.equal(diff.removed, 2);
  assert.match(diff.rows.at(-1).text, /无结尾换行/);
  assert.equal(sandbox.editorDiff('a'.repeat(1000001), ''), null);
  assert.equal(sandbox.editorLanguage('constructor'), '');
  const html = sandbox.EditorTools.highlight('<img src="file">', 'xml');
  assert.ok(!html.includes('<img')); assert.match(html, /&lt;/);
});

test('review never writes, conflicts keep the draft and remote comparisons never rebase it', async () => {
  const { app } = fixture();
  app.textEdit = {scope:{alias:'test-a'}, fingerprint:'host', version:'base', path:'/tmp/f', writable:true, original:'old', value:'draft'};
  app.fileScopeCurrent = () => true;
  let writes = 0;
  app.postJSON = async path => {
    if (path === '/api/files/text') return {fingerprint:'host',snapshot:{content:'new',version:'changed'}};
    writes++;
    throw Object.assign(Error('conflict'), {versionConflict:true});
  };
  await app.reviewFileSave();
  assert.equal(writes, 0); assert.equal(app.editorView, 'diff');
  await app.reviewFileSave();
  assert.equal(app.textEdit.conflict, true);
  await app.compareRemote();
  assert.equal(app.editorView, 'remote'); assert.match(app.editorChanges.rows[0].text, /new/);
  await app.saveFileText();
  assert.equal(writes, 1); assert.equal(app.textEdit.version, 'base');
  assert.equal(app.textEdit.value, 'draft');
});

test('tasks correlate across hosts and time while concurrent investigations stay separate', () => {
  const {sandbox}=fixture();
  const groups=sandbox.groupInvestigations([
    {id:'a', host:'api',task_id:'inc-2',time:'2026-01-01T08:00:00Z',agent_mode:true,status:'ok'},
    {id:'b', host:'api',task_id:'inc-3',time:'2026-01-01T07:59:00Z',agent_mode:true,status:'ok'},
    {id:'c', host:'api',time:'2026-01-01T07:58:00Z',agent_mode:true,status:'ok'},
    {id:'d', host:'web',task_id:'inc-2',time:'2026-01-01T06:00:00Z',agent_mode:false,status:'denied'}
  ]);
  assert.equal(groups.length,3);
  assert.deepEqual(Array.from(groups[0].steps,s=>s.id),['d','a']);
  assert.deepEqual(Array.from(groups[0].hosts),['api','web']);
  assert.equal(groups[0].issues,1);
});

test('task filter reaches the audit API before pagination and rejects malformed links',async()=>{
  const {app,sandbox}=fixture();
  sandbox.URLSearchParams=URLSearchParams;
  let url;
  app.api=async path=>{url=path;return {};};
  app.readJSON=async()=>({total:0,records:[]});
  app.selectTask('incident.9');
  await app.loadInvestigations(2);
  const params=new URL(url,'http://localhost').searchParams;
  assert.equal(params.get('taskId'),'incident.9');
  assert.equal(params.get('source'),'cli');
  assert.equal(params.get('page'),'2');
  assert.equal(params.has('agentMode'),false);
  app.selectTask('bad/id');
  url=null;
  await app.loadInvestigations();
  assert.equal(url,null);
  assert.ok(app.historyLog.error);
  assert.equal(app.readHash('#investigations/%').view,'home');
});

test('plans only request local metadata and never reuse a stale target or service', async()=>{
  const {app,sandbox}=hostFilterFixture();
  sandbox.URLSearchParams=URLSearchParams;
  app.openDialog=()=>{};
  app.catalog.hosts[0].services=['gateway'];
  app.openTask('test-a','gateway');
  const req=deferred();
  let url;
  app.api=async (path,opts)=>{url=path;assert.equal(opts.method,undefined);return req.promise;};
  app.readJSON=async data=>data;
  const loading=app.buildTask();
  assert.match(url,/tasks\/plan\?alias=test-a&service=gateway&offset=%2B08%3A00/);
  app.openTask('test-b','gateway');
  req.resolve({plan:{host:'test-a',taskId:'ticket',service:'gateway',steps:[{}]}});
  await loading;
  assert.equal(app.taskDraft.service,'');
  assert.equal(app.taskPrompt(),'');
  app.taskDraft.plan={host:'test-b',env:'test',taskId:'ticket',steps:[{argv:['ssh-cli','policy','show']}],noDataOutflow:true};
  assert.match(app.taskPrompt(),/仅核对本地策略/);
  assert.doesNotMatch(app.taskPrompt(),/task show|ssh-cli status/);
  app.resetTaskHost();
  assert.equal(app.taskDraft.plan,null);
});

test('snapshot baseline pairs only compatible service and zone, missing data stays unknown',async()=>{
 const {app,sandbox}=hostFilterFixture();
 sandbox.URLSearchParams=URLSearchParams;
 const a={id:'new',host:'test-a',env:'test',service:'gateway',offset:'+08:00',at:'2026-01-01T00:00:00.125Z',port:8080,logSources:1};
 app.samples.items=[a,{...a,id:'other',service:'auth'},{...a,id:'wrong',offset:'+00:00'},{...a,id:'old',at:'2026-01-01T00:00:00Z'}];
 let path;
 app.api=async url=>{path=url;return {}};
 app.readJSON=async()=>({diff:{rows:[]}});
 await app.pickSamples();
 assert.equal(path,'/api/snapshots/diff?from=old&to=new');
 assert.equal(app.singleMeasurements().find(x=>x.key==='tcp:8080').value,'—');
 assert.equal(app.singleMeasurements().at(-1).value,'证据不足');
 app.samples.alias='test-b';
 app.sampleTargetChanged(true);
 assert.equal(app.samples.diff,null);
 assert.equal(app.samples.from,'');
 assert.equal(app.samples.to,'');
});

test('a late local comparison cannot replace a newer selection',async()=>{
 const {app,sandbox}=fixture();
 sandbox.URLSearchParams=URLSearchParams;
 const pending=deferred();
 app.api=async url=>url.includes('from=A')?pending.promise:{diff:{id:'new'}};
 app.readJSON=async data=>data;
 Object.assign(app.samples,{from:'A',to:'B'});
 const old=app.compareSamples();
 app.samples.from='C';await app.compareSamples();
 pending.resolve({diff:{id:'old'}});await old;
 assert.equal(app.samples.diff.id,'new');
});

test('service directory filters local declarations by port and shared resources',()=>{
 const {app}=hostFilterFixture();
 app.catalog.hosts[0].serviceIndex=[{name:'web',port:80,logs:1,sharedLogs:1},{name:'api',port:8080,logs:1}];
 app.catalog.hosts[1].serviceIndex=[{name:'worker',logs:1}];
 app.directory.query='80';
 assert.equal(app.serviceRows().length,1);
 app.directory.query='';app.directory.attention=true;
 assert.deepEqual(Array.from(app.serviceRows(),x=>x.name),['web','worker']);
});

function registrationFixture() {
  const {app,sandbox}=hostFilterFixture();
  sandbox.URLSearchParams=URLSearchParams;
  app.openDialog=key=>{app.dialog[key]=true};
  app.toast=app.restoreDialogFocus=()=>{};
  app.readJSON=async data=>data;
  app.catalog.hosts[0].services=['gateway'];
  app.api=async()=>({version:'v1',group:'app-test',env:'test',service:{port:8080,logs:['/app.log']}});
  return app;
}

test('service registration previews removals, rejects invalid and duplicate paths and cancels locally',async()=>{
  const app=registrationFixture();
  let writes=0;
  app.postJSON=async()=>{writes++};
  await app.openRegistration({alias:'test-a',name:'gateway'});
  assert.equal(app.canRegister(),false);
  const d=app.registration;
  d.port='65536';
  assert.equal(app.canRegister(),false);
  d.port='8081';
  d.logs='/app.log\n/./app.log';
  assert.match(app.registrationProblem(),/重复/);
  await app.saveRegistration();
  d.logs='/'+'字'.repeat(171);
  assert.match(app.registrationProblem(),/512/);
  d.logs='/app/../bad';
  assert.equal(app.canRegister(),false);
  d.logs='/new.log';
  assert.deepEqual(Array.from(app.registrationChanges(),x=>x.kind),['port','remove','add']);
  app.closeDialogs();
  assert.equal(writes,0);
  assert.equal(app.registration.logs,'');
  assert.equal(app.registration.version,'');
});

test('stale registration reads cannot move a draft to a different host',async()=>{
  const app=registrationFixture(),pending=deferred();
  app.api=async url=>url.includes('test-a')?pending.promise:{version:'new',group:'app-test',env:'test'};
  app.diagnosis.alias='test-a';
  const old=app.openRegistration();
  app.registration.alias='test-b';
  await app.readRegistration();
  pending.resolve({version:'old'});
  await old;
  assert.equal(app.registration.version,'new');
  let sent,refreshes=0;
  app.loadCatalog=async()=>refreshes++;
  app.postJSON=async(path,body)=>{assert.equal(path,'/api/services/registration');sent=body};
  Object.assign(app.registration,{name:'worker',logs:'/worker.log'});
  await app.saveRegistration();
  assert.equal(sent.alias,'test-b');
  assert.equal(sent.version,'new');
  assert.equal(sent.port,0);
  assert.equal(sent.original,'');
  assert.equal(refreshes,1);
  assert.equal(app.diagnosis.alias,'test-b');
  assert.equal(app.diagnosis.name,'worker');
  assert.equal(app.dialog.registration,false);
});

test('registration conflicts keep input and prevent resubmitting a stale edit',async()=>{
  const app=registrationFixture(),pending=deferred();
  await app.openRegistration({alias:'test-a',name:'gateway'});
  let n=0;
  app.postJSON=()=>{n++;return pending.promise};
  app.registration.port='8123';
  const save=app.saveRegistration();
  app.closeDialogs();
  assert.equal(app.dialog.registration,true);
  pending.reject(Object.assign(new Error('配置已变更'),{versionConflict:true}));
  await save;
  assert.equal(app.registration.port,'8123');
  assert.equal(app.registration.error,'配置已变更');
  await app.saveRegistration();
  assert.equal(n,1);
});

test('task snapshots follow host and task, independent of audit source and page',async()=>{
  const {app,sandbox}=fixture();
  sandbox.URLSearchParams=URLSearchParams;
  app.selectTask('incident-42');
  Object.assign(app.historyLog,{mode:'agent',alias:'test-a'});
  const requests=[];
  app.api=async path=>{
    requests.push(path);
    return path.startsWith('/api/tasks/') ? {taskId:'incident-42',snapshotReview:{status:'ok',total:2,targets:[{status:'compared',changes:{unknown:1,recovered:1}}]}} : {records:[],total:0};
  };
  app.readJSON=async data=>data;
  await app.loadInvestigations(2);
  assert.ok(requests.includes('/api/tasks/snapshots?taskId=incident-42&host=test-a'));
  assert.equal(app.historyLog.groups.length,0);
  assert.equal(app.taskSamples.total,2);
  assert.deepEqual(Array.from(app.taskSampleStatus(app.taskSamples.targets[0]),x=>x.key),['recovered','unknown']);
  app.selectTask('');
  await app.loadInvestigations();
  assert.equal(requests.length,3);
  assert.equal(app.taskSamples.total,0);
});

test('task snapshot reads discard superseded targets and keep audit results on store failure',async()=>{
  const {app,sandbox}=fixture();
  sandbox.URLSearchParams=URLSearchParams;
  const stale=deferred();
  app.api=async path=>path.startsWith('/api/audit') ? {total:1,records:[{id:'a',host:'box'}]} :
    path.includes('taskId=old') ? stale.promise : {taskId:'new',snapshotReview:{status:'unavailable'}};
  app.readJSON=async data=>data;
  app.selectTask('old');
  const first=app.loadInvestigations();
  app.selectTask('new');
  await app.loadInvestigations();
  stale.resolve({taskId:'old',snapshotReview:{status:'ok',total:2,targets:[{}]}});
  await first;
  assert.equal(app.historyLog.total,1);
  assert.equal(app.taskSamples.total,0);
  assert.match(app.taskSamples.error,/无法读取/);
});

test('task comparison requires both selected IDs and the same task, without fallback after deletion',async()=>{
  const {app,sandbox}=fixture();
  sandbox.URLSearchParams=URLSearchParams;
  app.selectTask('test');
  const pair={status:'compared',latest:{id:'b'},previous:{id:'a'}};
  const late=deferred();
  app.api=async path=>{assert.equal(path,'/api/snapshots/diff?from=a&to=b');return late.promise};
  app.readJSON=async data=>data;
  const old=app.toggleTaskDiff(pair);
  await app.toggleTaskDiff(pair);
  late.resolve({diff:{before:{taskId:'test',id:'a'},after:{taskId:'test',id:'b'}}});
  await old;
  assert.equal(app.taskSamples.detail,null);
  app.api=async()=>({diff:{before:{taskId:'other',id:'a'},after:{taskId:'test',id:'b'}}});
  await app.toggleTaskDiff(pair);
  assert.match(app.taskSamples.detailError,/不一致/);
  await app.toggleTaskDiff(pair);
  app.api=async()=>{throw Error('snapshot not found')};
  await app.toggleTaskDiff(pair);
  assert.match(app.taskSamples.detailError,/已删除/);
  assert.equal(app.taskSamples.detail,null);
});

test('task retest restores host, service and timezone, excluding snapshots from other tasks or environments',async()=>{
  const {app,sandbox}=hostFilterFixture();
  sandbox.URLSearchParams=URLSearchParams;
  app.catalog.hosts[0].services=['gateway'];
  app.selectTask('case-9');
  let view='',posted;
  app.show=v=>view=v;
  app.toast=()=>{};
  const target={host:'test-a',env:'test',service:'gateway',offset:'+00:00'};
  const baseline={...target,id:'old',taskId:'case-9'};
  app.samples.items=[{...baseline,id:'other-env',env:'prod'},{...baseline,id:'other-task',taskId:'case-10'},baseline];
  app.openTaskCapture(target);
  assert.equal(view,'snapshots');
  assert.equal(app.samples.offset,'+00:00');
  assert.equal(app.samples.taskId,'case-9');
  assert.deepEqual(Array.from(app.sampleChoices(),x=>x.id),['old']);
  await app.pickSamples();
  assert.equal(app.samples.from,'');
  app.api=async url=>{assert.equal(url,'/api/snapshots/diff?from=old&to=new');return {diff:{rows:[]}}};
  app.readJSON=async data=>data;
  app.postRead=async(url,body)=>{
    assert.equal(url,'/api/snapshots/take');
    posted=body;
    return {item:{...baseline,id:'new'}};
  };
  await app.captureSample();
  assert.deepEqual({...posted},{alias:'test-a',expectedEnv:'test',service:'gateway',offset:'+00:00',taskId:'case-9'});
  assert.equal(app.samples.from,'old');
  assert.equal(app.samples.to,'new');
  app.samples.service='';
  app.sampleTargetChanged(false);
  assert.equal(app.samples.taskId,'');
});

test('first task target selection keeps the ID, subsequent switches and navigation clear it',()=>{
  const {app}=hostFilterFixture();
  app.show=app.toast=app.stopMonitor=()=>{};
  app.selectTask('incident-42');
  app.openTaskCapture();
  app.samples.alias='test-a';
  app.sampleTargetChanged(true);
  app.samples.service='gateway';
  app.sampleTargetChanged(false);
  assert.equal(app.samples.taskId,'incident-42');
  app.samples.alias='test-b';
  app.sampleTargetChanged(true);
  assert.equal(app.samples.taskId,'');
  app.changeSampleTask('case-1');
  app.changeTool('home');
  assert.equal(app.samples.taskId,'');
  app.openSnapshots('test-b');
  assert.equal(app.samples.taskId,'');
});

test('task capture rejects missing targets and malformed IDs before submitting',async()=>{
  const {app}=hostFilterFixture();
  let opened=0,writes=0;
  app.show=()=>opened++;
  app.toast=()=>{};
  app.postRead=async()=>{writes++};
  app.selectTask('case-1');
  app.openTaskCapture({host:'test-a',service:'missing',env:'test'});
  app.openTaskCapture({host:'test-a',env:'prod'});
  assert.equal(opened,0);
  app.samples.alias='test-a';
  for(const bad of ['bad/id','a'.repeat(65),' a','bad id']){
    app.changeSampleTask(bad);
    assert.ok(app.sampleTaskError());
    await app.captureSample();
  }
  assert.equal(writes,0);
  app.changeSampleTask('');
  assert.equal(app.sampleTaskError(),'');
});

test('snapshot explanations retain the side of each gap, merge equal causes and ignore untrusted hints',()=>{
  const {app}=fixture();
  const shared={metric:'exceptions15m',reason:'shared',next:'private-text'};
  const rows=app.sampleGapRows({gaps:[shared,{metric:'memory',reason:'exit_127'}]},
    {gaps:[shared,{metric:'exceptions15m',reason:'window_short'},{metric:'cpu',reason:'constructor'}]});
  assert.deepEqual(Array.from(rows,x=>x.side),['两次','基线','复测','复测']);
  assert.match(rows[0].title,/共用/);
  assert.match(rows[1].title,/127/);
  assert.match(rows[2].hint,/500/);
  assert.match(rows[3].title,/未取得/);
  assert.doesNotMatch(JSON.stringify(rows),/private-text/);
  assert.equal(app.sampleGapRows({gaps:[shared]})[0].side,'本次');
  assert.equal(app.sampleGapRows(undefined,{}).length,0);
});

test('failed capture separates missing evidence from storage and preserves history',async()=>{
  const {app}=hostFilterFixture();
  Object.assign(app.samples,{alias:'test-a',items:[{id:'prior'}]});
  app.postRead=async()=>{throw Object.assign(Error('private'),{capture:{stage:'no_data',gaps:[{metric:'cpu',reason:'blocked'}]}})};
  await app.captureSample();
  assert.match(app.samples.error,/未保存快照/);
  assert.match(app.samples.error,/策略限制/);
  assert.doesNotMatch(app.samples.error,/private/);
  assert.equal(app.samples.items.length,1);
  assert.match(app.captureError({capture:{stage:'save'}}),/保存失败/);
});

test('service hints name distinct port and log peers without paths',()=>{
  const {app}=fixture();
  assert.equal(app.serviceHints({port:80,logs:1,sharedPort:true,sharedLogs:1,portPeers:['api'],logPeers:['jobs','web']}),'端口共用 api · 日志共用 jobs、web');
});

test("recent tasks keep the newest search and support snapshot-only history", async () => {
  const {app,sandbox}=hostFilterFixture();
  sandbox.URLSearchParams=URLSearchParams;
  const late=deferred();
  app.readJSON=async x=>x;
  app.api=async url=>url.includes("issues=true") ? {result:{tasks:[{taskId:"snap",audits:0}]}} : late.promise;
  const first=app.findTasks(1);
  app.recent.issues=true;
  await app.findTasks(1);
  late.resolve({result:{tasks:[]}});
  await first;
  assert.equal(app.recent.result.tasks[0].taskId,"snap");
  app.closeDialogs=()=>{};
  app.show=path=>assert.equal(path,"investigations/snap");
  app.resumeTask("snap");
});

test("changing fleet scope drops hosts and invalidates pending plans",async()=>{
 const {app}=hostFilterFixture();
 app.catalog.hosts=[{alias:"a",env:"dev",serviceIndex:[{name:"web"}]},{alias:"b",env:"test",serviceIndex:[{name:"web"}]}];
 Object.assign(app.fleet,{env:"dev",service:"web",hosts:["a"]});
 assert.equal(app.fleetHosts().length,1);
 const late=deferred();
 app.postRead=()=>late.promise;
 const pending=app.planFleet();
 app.fleet.env="test";app.changeFleetScope(true);
 late.resolve({plan:{taskId:"old",env:"dev",service:"web",plans:[{host:"a"}]},text:"stale"});
 await pending;
 assert.equal(app.fleet.hosts.length,0);
 assert.equal(app.fleet.text,"");
 assert.equal(app.fleet.error,"");
 assert.equal(app.fleetHosts()[0].alias,"b");
});

test("report matches exact task and host, never reuses an old preview",async()=>{
 const {app,sandbox}=hostFilterFixture();
 sandbox.URLSearchParams=URLSearchParams;
 app.openDialog=()=>{};
 app.readJSON=async x=>x;
 Object.assign(app.historyLog,{taskId:"incident",alias:"a"});
 app.api=async url=>{assert.match(url,/taskId=incident&host=a/);return {taskId:"incident",host:"a",markdown:"current"}};
 await app.openReport();
 assert.equal(app.handoff.text,"current");
 app.api=async()=>({taskId:"incident",host:"b",markdown:"wrong"});
 await app.openReport();
 assert.equal(app.handoff.text,"");
 assert.ok(app.handoff.error);
});

test("switching to a masked handoff discards a late unmasked response",async()=>{
 const {app,sandbox}=hostFilterFixture();
 sandbox.URLSearchParams=URLSearchParams;
 app.openDialog=()=>{};
 app.readJSON=async x=>x;
 app.historyLog.taskId="sensitive";
 const late=deferred();
 app.api=url=>url.includes("redact=true")?{redacted:true,markdown:"safe"}:late.promise;
 const old=app.openReport();
 await app.openReport(true);
 late.resolve({taskId:"sensitive",host:"",markdown:"private"});
 await old;
 assert.equal(app.handoff.text,"safe");
 assert.equal(app.handoff.redacted,true);
});

test("pending retest filter includes incompatible pairs beyond the first three targets",async()=>{
 const {app,sandbox}=hostFilterFixture();
 sandbox.URLSearchParams=URLSearchParams;
 app.taskSamples.targets=["compared","compared","compared","single","same_time","scope_changed"].map(status=>({status}));
 app.taskSamples.pending=true;
 assert.equal(app.taskSampleTargets().length,3);
 assert.equal(app.taskSampleTargets()[0].status,"single");
 app.recent.since="168h";app.recent.pending=true;
 let request;
 app.api=url=>{request=url;return {result:{tasks:[]}}};
 app.readJSON=async x=>x;
 await app.findTasks(1);
 assert.match(request,/since=168h&pending=true/);
});

test("trend distinguishes missing metrics, actual zero and the fixed endpoint",()=>{
 const {app}=hostFilterFixture();
 app.trend.points=[{id:"a",cpuPercent:null},{id:"b",cpuPercent:0},{id:"c",cpuPercent:57}];
 app.trend.anchor="c";app.samples.to="c";app.samples.items=app.trend.points;
 app.formatTime=()=>"t";
 const rows=app.trendRows();
 assert.equal(rows[0].label,"未知");assert.equal(rows[1].label,"0%");assert.equal(rows[2].width,"57%");
 app.closeDialogs=()=>{};app.compareSamples=()=>{};
 app.compareTrend("c");assert.equal(app.samples.from,"");
 app.compareTrend("b");assert.equal(app.samples.from,"b");
});

test("coverage requires a current registration before prefilling capture",()=>{
 const {app}=hostFilterFixture();
 app.catalog.hosts=[{alias:"a",env:"test",services:["web"]}];
 let selected;
 app.closeDialogs=()=>{};app.openSnapshots=(...args)=>{selected=args};
 app.prepareCapture({env:"prod",host:"a",service:"web"});
 assert.ok(app.coverage.error);assert.equal(selected,undefined);
 app.prepareCapture({env:"test",host:"a",service:"web"});
 assert.equal(selected[1],"web");
 assert.match(app.coverageLabel({status:"current",signals:["port_closed"]}),/未监听/);
});

test("prune preview honors the selected task, never reuses approval or retries a lost apply",async()=>{
 const {app}=hostFilterFixture();
 app.catalog.hosts=[{alias:"a",env:"test"}];
 app.samples.alias="a";app.samples.taskId="incident";
 app.openDialog=()=>{};
 let calls=0;
 app.postRead=async(url,body)=>{
   if(url.endsWith("/apply")){calls++;throw Error("lost")}
   assert.equal(body.hostOnly,true);assert.equal(body.taskId,"incident");assert.equal(body.env,"test");
   return {plan:{token:"test",rule:body,candidates:[{id:"123"}]}};
 };
 await app.openPrune();await app.applyPrune();assert.equal(calls,0);
 app.prune.accepted=true;await app.previewPrune();assert.equal(app.prune.accepted,false);
 app.prune.accepted=true;await app.applyPrune();await app.applyPrune();
 assert.equal(calls,1);assert.equal(app.prune.plan,null);assert.match(app.prune.error,/勿自动重试/);
});
