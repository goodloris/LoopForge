const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { createDOM } = require('./hui_fake_dom');

// 平台管理 → 功能开关：RSI工作台和通道管理默认隐藏，所有入口都跟随 bootstrap 的
// evolutionWorkbenchVisible / channelsVisible。
const appCode = fs.readFileSync(path.join(__dirname, 'app.js'), 'utf8');
const html = fs.readFileSync(path.join(__dirname, 'index.html'), 'utf8');
const accessCode = fs.readFileSync(path.join(__dirname, 'app/access.js'), 'utf8');
function extract(code, name) {
  const start = code.indexOf(`function ${name}(`);
  assert.ok(start >= 0, name);
  const lineEnd = code.indexOf('\n', start);
  if (code.slice(start, lineEnd).trimEnd().endsWith('}')) return code.slice(start, lineEnd);
  return code.slice(start, code.indexOf('\n}', start) + 2);
}

(async () => {
  // The sidebar entry starts hidden so it never flashes before bootstrap.
  assert.match(html, /<button class="nav" data-view="evolution" hidden>/);
  assert.match(fs.readFileSync(path.join(__dirname, 'platform.css'), 'utf8'), /\.nav\[data-view="evolution"\]\[hidden\]\{display:none!important\}/);
  assert.match(accessCode, /evolutionWorkbenchVisible\(\)\|\|view!=='evolution'/, 'command palette must skip the hidden workbench');
  assert.match(html, /<button class="nav" data-view="bots" [^>]*hidden>/, 'the channels entry starts hidden too');
  assert.match(fs.readFileSync(path.join(__dirname, 'platform.css'), 'utf8'), /\.nav\[data-view="bots"\]\[hidden\]\{display:none!important\}/);
  assert.match(accessCode, /channelsVisible\(\)\|\|view!=='bots'/, 'command palette must skip hidden channels');

  const dom = createDOM(), w = dom.window;
  w.$ = s => dom.document.querySelector(s); w.$$ = s => [...dom.document.querySelectorAll(s)];
  w.escapeHTML = v => String(v ?? '').replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
  w.lfT = zh => zh;
  w.kbBadge = text => text;
  w.state = {data: {}};
  dom.run(['evolutionWorkbenchVisible', 'renderEvolutionNav', 'channelsVisible', 'renderChannelsNav', 'viewTitles'].map(n => extract(appCode, n)).join('\n'));

  // Routing: a hidden workbench is not a known view, so #/evolution falls back.
  assert.equal(w.viewTitles().evolution, undefined, 'hidden by default');
  w.state.data.evolutionWorkbenchVisible = true;
  assert.equal(w.viewTitles().evolution, 'RSI工作台');

  assert.equal(w.viewTitles().bots, undefined, 'channels hidden by default');
  w.state.data.channelsVisible = true;
  assert.equal(w.viewTitles().bots, '通道管理');
  w.state.data.channelsVisible = false;

  // Sidebar entry follows the switch.
  dom.html('<button class="nav" data-view="evolution" hidden></button><button class="nav" data-view="bots" hidden></button>');
  w.renderEvolutionNav();
  assert.equal(w.$('.nav[data-view="evolution"]').hidden, false);
  w.state.data.evolutionWorkbenchVisible = false;
  w.renderEvolutionNav();
  assert.equal(w.$('.nav[data-view="evolution"]').hidden, true);

  // Run detail: no 反馈问题 / 钉为回归样本 while hidden.
  for (const name of ['evolution.js', 'app/evolution-simple.js', 'app/evolution-review.js', 'app/evolution-story.js']) dom.load(path.join(__dirname, name));
  const run = {id: 'run-1', status: 'failed', executionContext: {projectId: 'p'}};
  const host = dom.html('<div><div class="run-header-meta"></div><div class="run-header-actions"></div></div>');
  w.evoDecorateRunDetail(host, run);
  assert.equal(host.querySelector('[data-evo-feedback]'), null, 'hidden workbench must not add run actions');
  w.state.data.evolutionWorkbenchVisible = true;
  for (const el of host.querySelectorAll('.run-header-meta, .run-header-actions')) el.insertAdjacentHTML = (_pos, markup) => { el.innerHTML = markup + el.innerHTML; };
  w.evoDecorateRunDetail(host, run);
  assert.ok(host.querySelector('[data-evo-feedback]'), 'visible workbench adds run actions');

  // Platform admin card: loads the switch, saves on change, updates the nav at once.
  const calls = [];
  let stored = {evolutionWorkbenchVisible: false, channelsVisible: false};
  w.api = async (url, opt = {}) => {
    calls.push({url, method: opt.method || 'GET', body: opt.body});
    if (opt.method === 'PUT') stored = {...stored, ...JSON.parse(opt.body), updatedBy: 'admin <b>'};
    return stored;
  };
  const toasts = [];
  w.toast = (text, kind) => toasts.push({text, kind});
  dom.load(path.join(__dirname, 'app/platform-features.js'));
  const panel = dom.html(`<div>${w.platformFeaturesHTML()}</div>`);
  await w.loadPlatformFeatures(panel);
  const box = panel.querySelector('input[name="evolutionWorkbenchVisible"]');
  assert.equal(box.checked, false);
  assert.equal(box.disabled, false);
  assert.equal(w.state.data.evolutionWorkbenchVisible, false, 'card reflects the stored value');
  assert.equal(w.$('.nav[data-view="evolution"]').hidden, true);
  box.checked = true;
  await box.onchange();
  const put = calls.find(c => c.method === 'PUT');
  assert.equal(put.url, '/api/platform/features');
  assert.deepEqual(JSON.parse(put.body), {evolutionWorkbenchVisible: true});
  assert.equal(w.state.data.evolutionWorkbenchVisible, true);
  assert.equal(w.$('.nav[data-view="evolution"]').hidden, false, 'admin sees the entry without reloading');
  assert.equal(panel.querySelector('b'), null, 'updatedBy must stay escaped');


  // The channels switch saves only its own field and shows its entry at once.
  const channels = panel.querySelector('input[name="channelsVisible"]');
  assert.equal(channels.checked, false);
  assert.equal(channels.disabled, false);
  assert.equal(w.$('.nav[data-view="bots"]').hidden, true);
  channels.checked = true;
  calls.length = 0;
  await channels.onchange();
  assert.deepEqual(JSON.parse(calls.find(c => c.method === 'PUT').body), {channelsVisible: true});
  assert.equal(w.state.data.channelsVisible, true);
  assert.equal(w.$('.nav[data-view="bots"]').hidden, false, 'admin sees 通道管理 without reloading');
  assert.equal(box.checked, true, 'the RSI switch is untouched');
  assert.equal(toasts.at(-1).text, '已显示通道管理');
  channels.checked = false;
  await channels.onchange();
  assert.equal(w.$('.nav[data-view="bots"]').hidden, true);
  assert.equal(toasts.at(-1).text, '已隐藏通道管理');

  // A failed save puts the box back.
  w.api = async () => { throw new Error('forbidden'); };
  box.checked = false;
  await box.onchange();
  assert.equal(box.checked, true);
  assert.equal(box.disabled, false);
})().catch(err => { console.error(err); process.exit(1); });
