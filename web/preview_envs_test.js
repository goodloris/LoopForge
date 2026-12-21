const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const code = fs.readFileSync(path.join(__dirname, 'app/preview-envs.js'), 'utf8');
function load(extra = {}) {
  const context = {
    state: {data: {repositories: [{id: 'repo-a', name: 'merchant-hub'}]}},
    escapeHTML: value => String(value).replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('"', '&quot;'),
    toasts: [],
    calls: [],
    ...extra
  };
  context.toast = (...args) => context.toasts.push(args);
  vm.createContext(context);
  vm.runInContext(code, context);
  return context;
}

(async () => {
  const ctx = load();
  const ready = {id: 'pe-0123456789', repositoryId: 'repo-a', status: 'ready', sha: 'abcdef0123456789', branch: 'feat/x', url: 'http://pe-0123456789.example.test:8088', canOpen: true,
    credential: {id: 'c1', name: 'demo'}, access: {notes: [{text: '后台 admin / '}, {variable: 'DEMO_PASSWORD', value: 'pw<1>'}], variables: [{name: 'DEMO_PASSWORD', value: 'pw<1>'}]}};
  let html = ctx.previewEnvCardsHTML({enabled: true, items: [ready]});
  assert.match(html, /merchant-hub/);
  assert.match(html, /abcdef01/);
  assert.doesNotMatch(html, /abcdef0123456789</, 'SHA is shortened in the cell');
  assert.match(html, /data-preview-env-open="pe-0123456789"/);
  assert.match(html, /data-preview-env-destroy="pe-0123456789"/);
  // Access notes from the credential: text kept, value masked, copy carries it (escaped).
  assert.match(html, /访问说明（凭据 demo）/);
  assert.match(html, /后台 admin \/ <span class="preview-env-secret"/);
  assert.match(html, /data-preview-env-copy="pw&lt;1>"/);
  assert.doesNotMatch(html, />pw&lt;1></, 'the value is never shown in the card text');
  assert.doesNotMatch(html, /管理员账号|preview \//, 'no platform admin account');
  // Without notes, visible variables are listed by name.
  html = ctx.previewEnvCardsHTML({items: [{...ready, access: {variables: [{name: 'DEMO_USER', value: 'admin'}]}}]});
  assert.match(html, /<code>DEMO_USER<\/code><span class="preview-env-secret"/);
  assert.match(ctx.previewEnvCardsHTML({items: [{...ready, credentialStale: true}]}), /重新部署后生效/);
  // No credential or nothing visible: no access block.
  html = ctx.previewEnvCardsHTML({items: [{...ready, access: undefined, credential: undefined}]});
  assert.doesNotMatch(html, /访问说明/);
  html = ctx.previewEnvCardsHTML({items: [ready]});
  assert.match(html, /data-tone="success"/);

  // On the run page an environment redeployed elsewhere says by whom.
  html = ctx.previewEnvCardsHTML({items: [{...ready, lastRunId: 'ws-1', conversationId: 'conv-9'}]}, 'run-1');
  assert.match(html, /已被对话 conv-9 的部署更新/);
  html = ctx.previewEnvCardsHTML({items: [{...ready, lastRunId: 'run-2'}]}, 'run-1');
  assert.match(html, /已被运行 run-2 的部署更新/);
  html = ctx.previewEnvCardsHTML({items: [{...ready, lastRunId: 'run-1'}]}, 'run-1');
  assert.doesNotMatch(html, /部署更新/);
  html = ctx.previewEnvCardsHTML({items: [{...ready, lastRunId: 'ws-1', conversationId: 'conv-9'}]});
  assert.doesNotMatch(html, /部署更新/, 'requirement drawer has no run context');

  // Public access: the ready URL is a link with a copy button; without it
  // (or while deploying) the URL is plain text and opens through the ticket.
  assert.doesNotMatch(html, /<a class="preview-env-url"/);
  html = ctx.previewEnvCardsHTML({public: true, items: [ready]});
  assert.match(html, /<a class="preview-env-url" href="http:\/\/pe-0123456789\.example\.test:8088\/" target="_blank" rel="noopener noreferrer"/);
  assert.match(html, /data-preview-env-copy-url="http:\/\/pe-0123456789\.example\.test:8088\/"/);
  assert.doesNotMatch(ctx.previewEnvCardsHTML({public: true, items: [{...ready, status: 'deploying'}]}), /<a class="preview-env-url"/);
  assert.doesNotMatch(ctx.previewEnvCardsHTML({public: true, items: [{...ready, url: 'javascript:alert(1)'}]}), /<a class="preview-env-url"/);

  // Outsiders: canOpen false and no access block, so no open button.
  html = ctx.previewEnvCardsHTML({items: [{...ready, canOpen: false, access: undefined}]});
  assert.doesNotMatch(html, /data-preview-env-open|访问说明/);

  // Destroyed: no URL, no actions. Deploying: no destroy.
  html = ctx.previewEnvCardsHTML({items: [{...ready, status: 'destroyed'}]});
  assert.doesNotMatch(html, /data-preview-env-(open|destroy)|example\.test/);
  html = ctx.previewEnvCardsHTML({items: [{...ready, status: 'deploying'}]});
  assert.doesNotMatch(html, /data-preview-env-(open|destroy)/);
  assert.match(ctx.previewEnvCardsHTML({enabled: false, reason: '缺少 X', items: []}), /缺少 X/);
  // A failed teardown offers a retry; a deploy stuck past the takeover window can be destroyed.
  html = ctx.previewEnvCardsHTML({items: [{...ready, status: 'destroying', lastError: '销毁失败：x'}]});
  assert.match(html, /data-preview-env-destroy="pe-0123456789">重试销毁</);
  assert.doesNotMatch(ctx.previewEnvCardsHTML({items: [{...ready, status: 'destroying'}]}), /data-preview-env-destroy/);
  html = ctx.previewEnvCardsHTML({items: [{...ready, status: 'deploying', updatedAt: new Date(Date.now() - 41 * 60 * 1000).toISOString()}]});
  assert.match(html, /data-preview-env-destroy/);
  assert.match(ctx.previewEnvCardsHTML(null), /workspace-spinner/);
  assert.match(ctx.previewEnvCardsHTML({error: 'boom'}), /boom/);

  // Open: the tab opens before the ticket request, then navigates to the ticket URL.
  const tab = {opener: 'x', location: {href: ''}, closed: false, close() { this.closed = true; }};
  const opened = [];
  const openCtx = load({
    window: {open: (...args) => { opened.push(args); return tab; }},
    api: async (url, opts) => { assert.equal(opened.length, 1, 'tab opened first'); openCtx.calls.push([url, opts.method]); return {url: 'http://pe.example.test/?__lf=t'}; }
  });
  const button = {disabled: false};
  await openCtx.openPreviewEnv('pe-0123456789', button);
  assert.deepEqual(openCtx.calls, [['/api/preview-envs/pe-0123456789/ticket', 'POST']]);
  assert.equal(tab.opener, null);
  assert.equal(tab.location.href, 'http://pe.example.test/?__lf=t');
  assert.equal(button.disabled, false);

  // A failed ticket closes the blank tab and reports the error.
  const failTab = {location: {}, close() { this.closed = true; }};
  const failCtx = load({window: {open: () => failTab}, api: async () => { throw new Error('HTTP 403'); }});
  await failCtx.openPreviewEnv('pe-0123456789');
  assert.equal(failTab.closed, true);
  assert.match(failCtx.toasts[0][0], /HTTP 403/);

  // Destroy asks first; cancelling sends nothing, confirming deletes and reloads.
  let confirmed = false, reloads = 0;
  const delCtx = load({afConfirm: async () => confirmed, api: async (url, opts) => { delCtx.calls.push([url, opts.method]); return {}; }});
  await delCtx.destroyPreviewEnv('pe-0123456789', () => reloads++);
  assert.equal(delCtx.calls.length, 0);
  confirmed = true;
  await delCtx.destroyPreviewEnv('pe-0123456789', () => reloads++);
  assert.deepEqual(delCtx.calls, [['/api/preview-envs/pe-0123456789', 'DELETE']]);
  assert.equal(reloads, 1);

  // A refused teardown (409) shows the server's reason and still refreshes the card.
  const busyCtx = load({afConfirm: async () => true, api: async () => { throw new Error('预览环境正在销毁，请等待完成'); }});
  await busyCtx.destroyPreviewEnv('pe-0123456789', () => reloads++);
  assert.match(busyCtx.toasts[0][0], /正在销毁/);
  assert.equal(reloads, 2);

  // Global list: source, project and removal rule facts; canDestroy hides the button.
  const ovCtx = load();
  const overview = {enabled: true, conversationTtlSeconds: 0, items: [
    {...ready, id: 'pe-chat', repositoryName: 'shop-web', source: 'conversation', conversationId: 'c-1', conversationTitle: 'Demo <chat>', conversationOwner: 'alice', conversationLive: true, projectId: 'p', projectName: 'Shop', retention: {rule: 'conversation'}, canDestroy: true},
    {...ready, id: 'pe-run', source: 'run', lastRunId: 'run-7', retention: {rule: 'manual'}, canDestroy: false},
    {...ready, id: 'pe-ttl', source: 'conversation', conversationId: 'c-2', conversationOwner: 'bob', conversationLive: true, retention: {rule: 'conversation_ttl', expiresAt: '2026-12-20T08:00:00Z'}, canDestroy: true}
  ]};
  html = ovCtx.previewEnvOverviewHTML(overview);
  assert.match(html, /shop-web/, 'repositoryName from the API wins');
  assert.match(html, /data-preview-env-source="conversation" data-preview-env-source-id="c-1"/);
  assert.match(html, /Demo &lt;chat>/);
  assert.match(html, /对话 <span class="muted">（bob）<\/span>/, 'a conversation without a visible title is plain text');
  assert.doesNotMatch(html, /data-preview-env-source-id="c-2"/);
  assert.match(html, /data-preview-env-source="run" data-preview-env-source-id="run-7"/);
  assert.match(html, /对话存在期间保留/);
  assert.match(html, /仅手动销毁/);
  assert.match(html, /无新部署即回收/);
  assert.match(html, /data-preview-env-destroy="pe-chat"/);
  assert.doesNotMatch(html, /data-preview-env-destroy="pe-run"/);
  html = ovCtx.previewEnvOverviewHTML(overview, 'manual');
  assert.match(html, /pe-run/);
  assert.doesNotMatch(html, /pe-chat/);
  assert.match(ovCtx.previewEnvOverviewHTML({items: []}), /没有运行中的演示环境/);
  assert.match(ovCtx.previewEnvOverviewHTML(overview, 'requirement'), /没有符合这条回收规则的环境/);
  html = ovCtx.previewEnvOverviewHTML({items: [
    {...ready, id: 'pe-gone', source: 'conversation', conversationLive: false, retention: {rule: 'conversation'}},
    {...ready, id: 'pe-kept', source: 'issue', issueId: 'i-1', conversationLive: true, retention: {rule: 'conversation'}}
  ]});
  assert.match(html, /下一轮清理时回收/);
  assert.match(html, /对话归档后按需求规则回收/);
  assert.equal(ovCtx.previewEnvDateText('0001-01-01T00:00:00Z'), '', 'Go zero time is not a date');
  assert.match(ovCtx.previewEnvTTLText(0), /不删除、不归档就一直保留/);
  assert.match(ovCtx.previewEnvTTLText(72 * 3600), /72 小时后回收/);
})().catch(err => { console.error(err); process.exit(1); });
