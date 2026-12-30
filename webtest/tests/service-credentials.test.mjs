import test from 'node:test';
import assert from 'node:assert/strict';
import { loadApp } from '../lib/load-app.mjs';

test('service credential dialog locks the address to the MCP that declares it', async (t) => {
  const app = await loadApp({ dispatchReady: false });
  t.after(app.close);
  const field = (servers, saved) => {
    const box = app.document.createElement('div');
    box.innerHTML = app.evaluate(`serviceCredentialOriginField(${JSON.stringify(saved || null)}, serviceCredentialDeclarations(${JSON.stringify(servers)}).get('jira'))`);
    return box.querySelector('[name="origin"]');
  };
  const mcp = (name, url) => ({ id: name, name, url, authType: 'credential', credentialKind: 'Jira', credentialScheme: 'basic' });

  const one = field([mcp('a', 'http://127.0.0.1:8766/mcp')]);
  assert.equal(one.tagName, 'INPUT');
  assert.equal(one.readOnly, true);
  assert.equal(one.value, 'http://127.0.0.1:8766');

  const two = field([mcp('a', 'https://a.example/mcp'), mcp('b', 'https://b.example:8443/mcp')], { origin: 'https://b.example:8443' });
  assert.equal(two.tagName, 'SELECT');
  assert.deepEqual([...two.options].map(o => o.value), ['https://a.example', 'https://b.example:8443']);
  assert.equal(two.value, 'https://b.example:8443');

  const orphan = app.document.createElement('div');
  orphan.innerHTML = app.evaluate(`serviceCredentialOriginField({origin:'https://old.example'}, undefined)`);
  assert.equal(orphan.querySelector('[name="origin"]').readOnly, true);

  const usage = app.evaluate(`serviceCredentialUsage({origin:'https://a.example'}, serviceCredentialDeclarations(${JSON.stringify([mcp('a', 'https://a.example/mcp'), mcp('b', 'https://b.example/mcp')])}).get('jira'))`);
  assert.match(usage, /b 地址不同，收不到这份凭据/);
  assert.deepEqual(app.evaluate(`credentialHint('MCP x 需要服务凭据 "jira"：请在「个人设置 → 服务凭据」中配置')`).field, 'serviceCredential:jira');
});

test('service credential dialog asks for the secret again when the MCP address changed', async (t) => {
  const app = await loadApp({ dispatchReady: false });
  t.after(app.close);
  const decl = `serviceCredentialDeclarations([{id:'a',name:'a',url:'https://new.example/mcp',authType:'credential',credentialKind:'jira',credentialScheme:'basic'}]).get('jira')`;
  app.evaluate(`openServiceCredential({id:1}, 'jira', {kind:'jira',origin:'https://old.example',username:'u'}, ${decl})`);
  let dialog = app.document.querySelector('#serviceCredentialDialog');
  assert.equal(dialog.querySelector('[data-service-rebind]').hidden, false);
  assert.match(dialog.querySelector('[data-service-rebind]').textContent, /old\.example.*new\.example/);
  assert.equal(dialog.querySelector('[name="secret"]').required, true);
  dialog.close();

  app.evaluate(`openServiceCredential({id:1}, 'jira', {kind:'jira',origin:'https://new.example',username:'u'}, ${decl})`);
  dialog = app.document.querySelector('#serviceCredentialDialog');
  assert.equal(dialog.querySelector('[data-service-rebind]').hidden, true);
  assert.equal(dialog.querySelector('[name="secret"]').required, false);
  dialog.close();

  app.evaluate(`openServiceCredential({id:1}, 'gone', {kind:'gone',origin:'https://old.example'}, undefined)`);
  dialog = app.document.querySelector('#serviceCredentialDialog');
  assert.equal(dialog.querySelector('[type="submit"]'), null);
  assert.equal(dialog.querySelector('[name="secret"]'), null);
  assert.ok(dialog.querySelector('[data-service-delete]'));
});

test('凭据管理 points personal accounts at 服务凭据', async (t) => {
  const app = await loadApp({ dispatchReady: false });
  t.after(app.close);
  const button = app.document.querySelector('#projectCredentialsView [data-goto-credential="serviceCredential:"]');
  assert.ok(button, 'link to service credentials');
  app.evaluate(`window.__views=[];switchView=v=>window.__views.push(v)`);
  button.click();
  assert.equal(app.evaluate('window.__views[0]'), 'settings');
});

test('OAuth service credentials connect through the browser instead of a password', async (t) => {
  const app = await loadApp({ dispatchReady: false });
  t.after(app.close);
  let posted;
  app.router.post('/api/users/1/service-credentials/metabase/oauth', (req) => { posted = req.body; return { authorizeUrl: 'https://metabase.example/oauth/authorize?x=1' }; });
  const decl = `serviceCredentialDeclarations([{id:'mb',name:'metabase',url:'https://metabase.example/api/metabase-mcp',authType:'credential',credentialKind:'metabase',credentialScheme:'oauth'}]).get('metabase')`;
  app.evaluate(`openServiceCredential({id:1}, 'metabase', undefined, ${decl})`);
  const dialog = app.document.querySelector('#serviceCredentialDialog');
  assert.equal(dialog.querySelector('[name="secret"]'), null);
  assert.equal(dialog.querySelector('[name="username"]'), null);
  assert.match(dialog.querySelector('[type="submit"]').textContent, /连接/);
  assert.equal(dialog.querySelector('[name="origin"]').value, 'https://metabase.example');
});
