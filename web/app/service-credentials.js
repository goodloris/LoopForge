// 服务凭据：MCP 用 authType=credential 声明 credentialKind 和 credentialScheme，
// 每个用户在这里保存自己那份（只发给保存时绑定的服务地址）。
function serviceCredentialOrigin(raw) {
  try {
    const url = new URL(String(raw || '').trim());
    return /^https?:$/.test(url.protocol) ? `${url.protocol}//${url.host}` : '';
  } catch { return ''; }
}

// MCP 声明过的凭据名称 → {scheme, origin, servers}；同名多个 MCP 时取第一个的地址作默认值。
function serviceCredentialDeclarations(servers) {
  const out = new Map();
  for (const server of servers || []) {
    if (server.authType !== 'credential' || !server.credentialKind) continue;
    const kind = String(server.credentialKind).trim().toLowerCase();
    const item = out.get(kind) || {kind, scheme:server.credentialScheme || 'bearer', origin:serviceCredentialOrigin(server.url), servers:[]};
    item.servers.push(server.name || server.id);
    out.set(kind, item);
  }
  return out;
}

function serviceCredentialsSectionHTML() {
  return `<section class="credential-group" data-credential-group="service" aria-labelledby="credential-group-service">
    <header class="credential-group-title">
      <h2 id="credential-group-service" class="credential-group-heading">服务凭据</h2>
      <p class="credential-group-note">MCP 选择“个人服务凭据”认证时，用你自己的账号访问该服务。凭据加密保存，只发送给绑定的服务地址。</p>
    </header>
    <div class="credential-group-body"><div class="credential-rows" data-service-credential-rows><p class="credential-group-note">正在读取…</p></div></div>
  </section>`;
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
  const kinds = [...new Set([...declared.keys(), ...byKind.keys()])].sort();
  if (!kinds.length) {
    host.innerHTML = '<p class="credential-group-note">当前没有需要个人服务凭据的 MCP。</p>';
    return;
  }
  host.innerHTML = kinds.map(kind => {
    const item = byKind.get(kind), decl = declared.get(kind);
    const detail = item ? `${escapeHTML(item.origin)}${item.username ? ' · ' + escapeHTML(item.username) : ''}` : '未配置';
    const usedBy = decl ? `用于 ${escapeHTML(decl.servers.join('、'))}` : '没有 MCP 使用';
    return `<div class="credential-row${item ? ' is-configured' : ''}"><div class="credential-row-main">
      ${credentialLogo({icon:'key'})}<div class="credential-row-who"><b>${escapeHTML(kind)}</b><small><span>${detail} · ${usedBy}</span></small></div>
      <div class="credential-row-end"><button type="button" class="credential-btn ghost credential-row-link" aria-haspopup="dialog" data-service-credential="${escapeHTML(kind)}">${item ? '编辑' : '配置'}${credentialGlyph('chevron-right', 14)}</button></div>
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

function openServiceCredential(user, kind, saved, decl, onChange) {
  if ($('#serviceCredentialDialog')?.open) return;
  const opener = document.activeElement;
  const endpoint = `/api/users/${encodeURIComponent(user.id)}/service-credentials`;
  const basic = (decl?.scheme || (saved?.username ? 'basic' : 'bearer')) === 'basic';
  const dialog = document.createElement('dialog');
  dialog.id = 'serviceCredentialDialog';
  dialog.className = 'git-ssh-dialog';
  dialog.setAttribute('aria-labelledby', 'serviceCredentialTitle');
  dialog.innerHTML = `
    <header class="git-ssh-dialog-head">
      <h2 id="serviceCredentialTitle">服务凭据 · ${escapeHTML(kind)}</h2>
      <button type="button" class="credential-btn ghost icon" data-service-close aria-label="关闭">${credentialGlyph('close', 16)}</button>
    </header>
    <p class="git-ssh-description">${basic ? '平台按 HTTP Basic 认证发送用户名和密码。' : '平台按 Bearer 令牌发送。'}调用时以你的身份访问该服务，修改后下一次调用即生效。</p>
    <form class="git-ssh-key-form">
      ${credentialFieldHTML({label:'服务地址', name:'origin', type:'text', value:saved?.origin || decl?.origin || '', placeholder:'https://mcp.example.com', hint:'凭据只会发给这个地址（协议、主机、端口）的 MCP。'})}
      ${basic ? credentialFieldHTML({label:'用户名', name:'username', type:'text', value:saved?.username || '', placeholder:'登录用户名', hint:null}) : ''}
      ${credentialFieldHTML({label:basic ? '密码' : '令牌', name:'secret', placeholder:saved ? '留空保留现有值' : '', hint:'保存后不再显示。智能体运行时能读到 MCP 配置中的认证头，请只用于可信的 MCP。'})}
      <p class="git-ssh-status" role="status"></p>
      <footer class="git-ssh-form-actions">
        ${saved ? '<button type="button" class="credential-btn secondary" data-service-delete>删除</button>' : ''}
        <button type="button" class="credential-btn secondary" data-service-close>取消</button>
        <button type="submit" class="credential-btn primary">保存</button>
      </footer>
    </form>`;
  const form = dialog.querySelector('form'), status = dialog.querySelector('.git-ssh-status');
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
  form.onsubmit = event => {
    event.preventDefault();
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
}
