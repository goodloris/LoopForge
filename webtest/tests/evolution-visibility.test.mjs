import test from 'node:test';
import assert from 'node:assert/strict';
import { loadApp, sampleBootstrap, settle } from '../lib/load-app.mjs';

// 平台管理 → 功能开关: a fresh platform has the RSI workbench turned off. Its
// sidebar entry stays hidden and a direct #/evolution link falls back home.
test('RSI workbench is hidden until a platform administrator turns it on', async (t) => {
  const { evolutionWorkbenchVisible, ...shell } = sampleBootstrap();
  const app = await loadApp({ hash: '/evolution', routes: [{ path: '/api/bootstrap', body: shell }] });
  t.after(app.close);
  await settle(4);
  const nav = app.document.querySelector('.nav[data-view="evolution"]');
  assert.equal(nav.hidden, true, 'sidebar entry stays hidden');
  assert.notEqual(app.evaluate('state.currentView'), 'evolution', '#/evolution must not open the hidden workbench');
  assert.equal(app.evaluate(`'evolution' in viewTitles()`), false);

  app.evaluate('state.data.evolutionWorkbenchVisible=true;renderEvolutionNav()');
  assert.equal(nav.hidden, false, 'turning it on shows the entry');
  assert.equal(app.evaluate(`'evolution' in viewTitles()`), true, 'and makes #/evolution routable');
});
