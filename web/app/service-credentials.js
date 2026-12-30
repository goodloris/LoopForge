// 服务凭据：MCP 用 authType=credential 声明 credentialKind 和 credentialScheme，
// 每个用户在这里保存自己那份（只发给保存时绑定的 MCP 地址）。
function serviceCredentialOrigin(raw) {
  try {
    const url = new URL(String(raw || '').trim());
    return /^https?:$/.test(url.protocol) ? `${url.protocol}//${url.host}` : '';
  } catch { return ''; }
}

// MCP 声明过的凭据名称 → {kind, scheme, origins: Map(地址 → MCP 名称[])}。
function serviceCredentialDeclarations(servers) {
  const out = new Map();
  for (const server of servers || []) {
    if (server.authType !== 'credential' || !server.credentialKind) continue;
    const kind = String(server.credentialKind).trim().toLowerCase();
    const item = out.get(kind) || {kind, scheme:server.credentialScheme || 'bearer', origins:new Map(), ids:new Map()};
    const origin = serviceCredentialOrigin(server.url);
    if (origin) item.origins.set(origin, [...(item.origins.get(origin) || []), server.name || server.id]);
    if (origin && !item.ids.has(origin)) item.ids.set(origin, server.id);
    out.set(kind, item);
  }
  return out;
}

function serviceCredentialsSectionHTML() {
  return `<section class="credential-group" data-credential-group="service" aria-labelledby="credential-group-service">
    <header class="credential-group-title">
      <h2 id="credential-group-service" class="credential-group-heading">服务凭据</h2>
      <p class="credential-group-note">MCP 选择「个人服务凭据」认证时，用你自己的账号访问该服务。凭据加密保存，只发送给绑定的 MCP 地址。</p>
    </header>
    <div class="credential-group-body"><div class="credential-rows" data-service-credential-rows><p class="credential-group-note">正在读取…</p></div></div>
  </section>`;
}

function serviceCredentialUsage(item, decl) {
  if (!decl?.origins.size) return lfT('没有 MCP 使用', 'Not used by any MCP');
  const names = [...decl.origins.values()].flat(), list = names.join(', ');
  if (item && !decl.origins.has(item.origin)) return decl.scheme === 'oauth' ? lfT('MCP 地址已变更，需重新连接', 'The MCP address changed; connect again') : lfT('MCP 地址已变更，需重新输入密码或令牌后保存', 'The MCP address changed; enter the password or token again and save');
  const reached = item ? decl.origins.get(item.origin) || [] : [];
  const missed = names.filter(name => !reached.includes(name));
  if (decl.origins.size === 1) return lfT(`用于 ${names.join('、')}`, `Used by ${list}`);
  if (item && missed.length) return lfT(`用于 ${reached.join('、') || '无'}；${missed.join('、')} 地址不同，收不到这份凭据`, `Used by ${reached.join(', ') || 'none'}; ${missed.join(', ')} use another address and do not receive it`);
  return lfT(`用于 ${names.join('、')}（地址不同，一份凭据只能绑定其中一个）`, `Used by ${list} (different addresses; one credential can be bound to only one)`);
}

async function loadServiceCredentialRows(panel, user) {
  const host = panel?.querySelector('[data-service-credential-rows]');
  if (!host || !user?.id) return;
  const [saved, servers] = await Promise.all([
    api(`/api/users/${encodeURIComponent(user.id)}/service-credentials`, {silent:true}).catch(() => []),
    api('/api/mcp-servers', {silent:true}).catch(() => []),
  ]);
  if (!host.isConnected) return;
  const declared = serviceCredentialDeclarations(servers);
  const byKind = new Map((Array.isArray(saved) ? saved : []).map(item => [item.kind, item]));
  credentialUI().serviceCredentialCount = byKind.size;
  const count = panel.querySelector('[data-credential-configured-count]');
  if (count) count.textContent = credentialConfiguredCount(credentialUser());
  const kinds = [...new Set([...declared.keys(), ...byKind.keys()])].sort();
  if (!kinds.length) {
    host.innerHTML = '<p class="credential-group-note">当前没有需要个人服务凭据的 MCP。</p>';
    return;
  }
  host.innerHTML = kinds.map(kind => {
    const item = byKind.get(kind), decl = declared.get(kind);
    const detail = item ? `${escapeHTML(item.origin)}${item.format === 'oauth' ? ' · ' + lfT('已授权连接', 'Connected') : item.username ? ' · ' + escapeHTML(item.username) : ''}` : lfT('未配置', 'Not configured');
    return `<div class="credential-row${item ? ' is-configured' : ''}"><div class="credential-row-main">
      ${credentialLogo({icon:'key'})}<div class="credential-row-who"><b data-i18n-skip>${escapeHTML(kind)}</b><small><span data-i18n-skip>${detail} · ${escapeHTML(serviceCredentialUsage(item, decl))}</span></small></div>
      <div class="credential-row-end"><button type="button" class="credential-btn ghost credential-row-link" aria-haspopup="dialog" data-service-credential="${escapeHTML(kind)}">${item ? lfT('编辑', 'Edit') : lfT('配置', 'Configure')}${credentialGlyph('chevron-right', 14)}</button></div>
    </div></div>`;
  }).join('');
  hydrateCredentialIcons(host);
  host.onclick = event => {
    const button = event.target.closest('[data-service-credential]');
    if (!button) return;
    const kind = button.dataset.serviceCredential;
    openServiceCredential(user, kind, byKind.get(kind), declared.get(kind), () => loadServiceCredentialRows(panel, user));
  };
}

// 从报错或 MCP 卡片跳到设置页并打开该凭据（行是异步加载的，等它出现）；
// kind 为空时只定位到服务凭据区块。
function gotoServiceCredential(kind) {
  switchView('settings');
  const started = performance.now();
  const open = () => {
    const button = kind && document.querySelector(`#credentialPanel [data-service-credential="${CSS.escape(kind)}"]`);
    if (button) { button.scrollIntoView({block:'nearest'}); button.click(); return; }
    const section = document.querySelector('#credentialPanel [data-credential-group="service"]');
    if (!kind && section) { section.scrollIntoView({block:'start'}); return; }
    if (performance.now() - started < 5000) setTimeout(open, 100);
    else document.querySelector('#credentialPanel [data-credential-group="service"]')?.scrollIntoView({block:'nearest'});
  };
  open();
}

// 地址只取自声明这个名称的 MCP，用户不能手填：凭据只是限定发给哪个 MCP。
function serviceCredentialOriginField(saved, decl) {
  const origins = [...(decl?.origins.keys() || [])];
  const hint = '这是 MCP 服务的接入地址，通常不是你平时打开该系统的网址。凭据只会发给这个地址（协议、主机、端口）。';
  const readonly = (value, note) => `<label class="credential-field"><span>MCP 地址</span><div class="credential-input is-plain"><input name="origin" type="text" readonly value="${escapeHTML(value)}"></div><small>${escapeHTML(note)}</small></label>`;
  if (!origins.length) return readonly(saved?.origin || '', '已经没有 MCP 使用这个名称，这份凭据不会再被发送，可以删除。');
  if (origins.length === 1) return readonly(origins[0], hint);
  const current = origins.includes(saved?.origin) ? saved.origin : origins[0];
  return `<label class="credential-field"><span>MCP 地址</span><div class="credential-input is-plain"><select name="origin" class="git-http-select">${origins.map(origin => `<option value="${escapeHTML(origin)}"${origin === current ? ' selected' : ''}>${escapeHTML(origin)} · ${escapeHTML(decl.origins.get(origin).join('、'))}</option>`).join('')}</select></div><small><span>多个 MCP 使用这个名称但地址不同，一份凭据只能绑定其中一个。</span> <span>${escapeHTML(hint)}</span></small></label>`;
}

function openServiceCredential(user, kind, saved, decl, onChange) {
  if ($('#serviceCredentialDialog')?.open) return;
  const opener = document.activeElement;
  const endpoint = `/api/users/${encodeURIComponent(user.id)}/service-credentials`;
  const basic = (decl?.scheme || (saved?.username ? 'basic' : 'bearer')) === 'basic';
  const orphan = !decl?.origins.size;
  const oauth = (decl?.scheme || (saved?.format === 'oauth' ? 'oauth' : '')) === 'oauth';
  const dialog = document.createElement('dialog');
  dialog.id = 'serviceCredentialDialog';
  dialog.className = 'git-ssh-dialog';
  dialog.setAttribute('aria-labelledby', 'serviceCredentialTitle');
  dialog.innerHTML = `
    <header class="git-ssh-dialog-head">
      <h2 id="serviceCredentialTitle">服务凭据 · ${escapeHTML(kind)}</h2>
      <button type="button" class="credential-btn ghost icon" data-service-close aria-label="关闭">${credentialGlyph('close', 16)}</button>
    </header>
    <p class="git-ssh-description">${oauth ? '<span>点「连接」后在浏览器里登录该服务并同意授权，平台加密保存访问令牌并自动续期。</span> <span>调用时以你的身份访问该服务，权限不超过你在该服务里的权限。</span>' : `<span>${basic ? '平台按 HTTP Basic 认证发送用户名和密码。' : '平台按 Bearer 令牌发送。'}</span> <span>调用时以你的身份访问该服务，修改后下一次调用即生效。</span>`}</p>
    <form class="git-ssh-key-form">
      ${serviceCredentialOriginField(saved, decl)}
      <div class="credential-note is-warn" data-service-rebind hidden>${credentialGlyph('alert', 14)}<span></span></div>
      ${orphan || !oauth ? '' : `<p class="git-ssh-description" data-service-oauth-status>${saved?.format === 'oauth' ? lfT('已授权连接。授权失效或要换账号时，点「重新连接」。', 'Connected. Click “Reconnect” if the authorization expires or to switch accounts.') : lfT('尚未连接。', 'Not connected yet.')}</p>`}
      ${orphan || oauth ? '' : `${basic ? credentialFieldHTML({label:'用户名', name:'username', type:'text', value:saved?.username || '', placeholder:'登录用户名', hint:null}) : ''}
      ${credentialFieldHTML({label:basic ? '密码' : '令牌', name:'secret', placeholder:saved ? '留空保留现有值' : '', hint:'加密保存，保存后不再显示，调用时原样发给上面的地址；非 HTTPS 地址会明文传输。智能体运行时能读到 MCP 配置中的认证头，请只用于可信的 MCP。'})}`}
      <p class="git-ssh-status" role="status"></p>
      <footer class="git-ssh-form-actions">
        ${saved ? '<button type="button" class="credential-btn secondary" data-service-delete>删除</button>' : ''}
        <button type="button" class="credential-btn secondary" data-service-close>取消</button>
        ${orphan ? '' : `<button type="submit" class="credential-btn primary">${oauth ? (saved?.format === 'oauth' ? lfT('重新连接', 'Reconnect') : lfT('连接', 'Connect')) : '保存'}</button>`}
      </footer>
    </form>`;
  const form = dialog.querySelector('form'), status = dialog.querySelector('.git-ssh-status');
  // 地址变了就必须重新输入密码，旧密码不跟着 MCP 换地址。
  const syncRebind = () => {
    const notice = form.querySelector('[data-service-rebind]'), secret = form.elements.secret;
    const moved = !!saved && !orphan && !oauth && form.elements.origin.value !== saved.origin;
    notice.hidden = !moved;
    notice.querySelector('span').textContent = moved ? lfT(`MCP 地址已从 ${saved.origin} 变为 ${form.elements.origin.value}。确认这个 MCP 可信后，重新输入${basic ? '密码' : '令牌'}再保存。`, `The MCP address changed from ${saved.origin} to ${form.elements.origin.value}. If you trust this MCP, enter the ${basic ? 'password' : 'token'} again and save.`) : '';
    if (secret) { secret.required = !saved || moved; secret.placeholder = secret.required ? '' : lfT('留空保留现有值', 'Leave blank to keep the current value'); }
  };
  form.elements.origin.addEventListener('change', syncRebind);
  const run = async (method, path, body) => {
    status.textContent = '';
    form.querySelectorAll('button').forEach(button => { button.disabled = true; });
    try {
      await api(path, {method, ...(body ? {body:JSON.stringify(body)} : {})});
      dialog.close();
      toast(method === 'DELETE' ? '服务凭据已删除' : '服务凭据已保存');
      onChange?.();
    } catch (error) {
      status.textContent = error.message;
      form.querySelectorAll('button').forEach(button => { button.disabled = false; });
    }
  };
  form.onsubmit = async event => {
    event.preventDefault();
    if (oauth) {
      status.textContent = lfT('正在跳转到授权页…', 'Opening the authorization page…');
      form.querySelectorAll('button').forEach(button => { button.disabled = true; });
      try {
        const {authorizeUrl} = await api(`${endpoint}/${encodeURIComponent(kind)}/oauth`, {method:'POST', body:JSON.stringify({mcpId:decl.ids.get(form.elements.origin.value) || ''})});
        location.href = authorizeUrl;
      } catch (error) {
        status.textContent = error.message;
        form.querySelectorAll('button').forEach(button => { button.disabled = false; });
      }
      return;
    }
    const body = {kind, origin:form.elements.origin.value.trim(), secret:form.elements.secret.value};
    if (basic) body.username = form.elements.username.value.trim();
    return run('PUT', endpoint, body);
  };
  dialog.onclick = event => {
    if (event.target.closest('[data-service-close]')) dialog.close();
    if (event.target.closest('[data-service-delete]')) run('DELETE', `${endpoint}/${encodeURIComponent(kind)}`);
    const eye = event.target.closest('[data-credential-eye]');
    if (eye) toggleCredentialSecret(eye);
  };
  dialog.addEventListener('close', () => { form.reset(); dialog.remove(); opener?.focus?.({preventScroll:true}); });
  document.body.append(dialog);
  dialog.showModal();
  hydrateCredentialIcons(dialog);
  syncRebind();
  [...form.querySelectorAll('input:not([readonly]),select')].find(el => !el.value || el.name === 'secret')?.focus();
}
