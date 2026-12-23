// Compose preview environment cards (docs/proposals/compose-preview-environments.md),
// shared by the run detail「演示环境」tab, the requirement drawer's delivery tab
// and the 执行机器 page's global「演示环境」section.
// The list comes from GET /api/runs/:id/preview-envs, /api/issues/:id/preview-envs
// or, for the global section, GET /api/preview-envs.
const PREVIEW_ENV_STATUS={
  deploying:['部署中','Deploying','info'],
  ready:['可访问','Ready','success'],
  failed:['部署失败','Failed','error'],
  destroying:['销毁中','Destroying','warn'],
  destroyed:['已销毁','Destroyed','muted']
};
function previewEnvT(zh,en){return typeof lfT==='function'?lfT(zh,en):zh}
function previewEnvBadgeHTML(status){
  const [zh,en,tone]=PREVIEW_ENV_STATUS[status]||[status||'未知',status||'Unknown','muted'];
  return `<span class="hui-badge" data-size="sm" data-tone="${tone}"><span class="hui-badge-label">${escapeHTML(previewEnvT(zh,en))}</span></span>`;
}
function previewEnvRepoName(env){
  if(env.repositoryName)return env.repositoryName;
  const repo=(state?.data?.repositories||[]).find(r=>r.id===env.repositoryId);
  return repo?.name||env.repositoryId||'—';
}
// Deploys stuck past the server's takeover window (deploy timeout + margin).
const PREVIEW_ENV_DEPLOY_STALE_MS=40*60*1000;
// Destroy is offered for ready/failed environments, as a retry for a failed
// teardown, and for a deploy whose deployer is gone; empty means no button.
function previewEnvDestroyLabel(env,now=Date.now()){
  if(env.status==='ready'||env.status==='failed')return previewEnvT('销毁','Destroy');
  if(env.status==='destroying'&&env.lastError)return previewEnvT('重试销毁','Retry teardown');
  if(env.status==='deploying'&&now-Date.parse(env.updatedAt||'')>PREVIEW_ENV_DEPLOY_STALE_MS)return previewEnvT('销毁','Destroy');
  return '';
}
// On a run page, an environment a later run or a conversation of the same
// requirement redeployed says so; empty otherwise.
function previewEnvUpdatedByHTML(env,runId){
  if(!runId||!env.lastRunId||env.lastRunId===runId)return '';
  const text=env.conversationId
    ?previewEnvT(`已被对话 ${env.conversationId} 的部署更新`,`Updated by a deploy from conversation ${env.conversationId}`)
    :previewEnvT(`已被运行 ${env.lastRunId} 的部署更新`,`Updated by a deploy from run ${env.lastRunId}`);
  return `<p class="preview-env-note muted">${escapeHTML(text)}</p>`;
}
// publicAccess (the list's public flag): the URL opens directly, so a ready
// environment shows it as a link with a copy button.
// opts.facts adds detail cells (HTML) after the built-in ones; opts.canDestroy
// false hides the destroy button (the global list knows the caller's rights).
// One labelled value in a card; wide spans the full row of its grid.
function previewEnvFieldHTML(label,value,cls=''){
  return `<div class="preview-env-field${cls?` ${cls}`:''}"><span class="preview-env-label">${escapeHTML(label)}</span><div class="preview-env-value">${value}</div></div>`;
}
// The project's access notes and member-visible variables of the injected
// credential (env.access, project readers only). Values are masked; the copy
// button carries the value. Empty when the credential shows nothing.
const PREVIEW_ENV_MASK='••••••••';
function previewEnvSecretHTML(name,value){
  return `<span class="preview-env-secret" title="${escapeHTML(name)}">${PREVIEW_ENV_MASK}</span><button type="button" class="button ghost small" data-preview-env-copy="${escapeHTML(value)}" aria-label="${escapeHTML(previewEnvT(`复制 ${name}`,`Copy ${name}`))}">${escapeHTML(previewEnvT('复制','Copy'))}</button>`;
}
function previewEnvAccessHTML(env){
  const access=env.access;
  if(!access)return '';
  const name=env.credential?.name?previewEnvT(`（凭据 ${env.credential.name}）`,` (credential ${env.credential.name})`):'';
  const notes=(access.notes||[]).map(seg=>seg.variable?previewEnvSecretHTML(seg.variable,seg.value||''):escapeHTML(seg.text||'')).join('');
  const body=notes
    ?`<div class="preview-env-notes">${notes}</div>`
    :(access.variables||[]).map(v=>`<div class="preview-env-variable"><code>${escapeHTML(v.name)}</code>${previewEnvSecretHTML(v.name,v.value)}</div>`).join('');
  if(!body)return '';
  const stale=env.credentialStale?`<p class="preview-env-note muted">${escapeHTML(previewEnvT('凭据在部署后已修改，重新部署后生效','The credential changed after this deploy; redeploy to apply it'))}</p>`:'';
  return previewEnvFieldHTML(previewEnvT('访问说明','Access')+name,body+stale,'preview-env-field-access');
}
function previewEnvCardHTML(env,runId='',publicAccess=false,opts={}){
  const id=escapeHTML(env.id);
  const sha=env.sha?`<code title="${escapeHTML(env.sha)}">${escapeHTML(env.sha.slice(0,8))}</code>`:'';
  const branch=env.branch?`<span title="${escapeHTML(env.branch)}">${escapeHTML(env.branch)}</span>`:'';
  const ref=branch||sha?`<span class="preview-env-ref">${branch}${branch&&sha?'<span aria-hidden="true">·</span>':''}${sha}</span>`:'';
  const live=env.status!=='destroyed'&&env.status!=='destroying';
  const direct=publicAccess&&env.status==='ready'&&/^https?:\/\//.test(env.url||'');
  const url=!env.url||!live?'—':direct
    ?`<a class="preview-env-url" href="${escapeHTML(env.url)}/" target="_blank" rel="noopener noreferrer" title="${escapeHTML(env.url)}">${escapeHTML(env.url)}</a><button type="button" class="button ghost small" data-preview-env-copy-url="${escapeHTML(env.url)}/" aria-label="${escapeHTML(previewEnvT('复制演示环境链接','Copy demo environment link'))}">${escapeHTML(previewEnvT('复制','Copy'))}</button>`
    :`<code class="preview-env-url" title="${escapeHTML(env.url)}">${escapeHTML(env.url)}</code>`;
  const actions=[
    env.status==='ready'&&env.canOpen?`<button type="button" class="button primary small" data-preview-env-open="${id}">${escapeHTML(previewEnvT('打开演示环境','Open demo environment'))}</button>`:'',
    opts.canDestroy!==false&&previewEnvDestroyLabel(env)?`<button type="button" class="button danger-outline small" data-preview-env-destroy="${id}">${escapeHTML(previewEnvDestroyLabel(env))}</button>`:''
  ].join('');
  const error=env.lastError?`<p class="preview-env-error">${escapeHTML(env.lastError)}</p>`:'';
  const head=`<header><div class="preview-env-title"><b>${escapeHTML(previewEnvRepoName(env))}</b>${previewEnvBadgeHTML(env.status)}${ref}</div>${actions?`<div class="preview-env-actions">${actions}</div>`:''}</header>`;
  const access=`<div class="preview-env-access">${previewEnvFieldHTML('URL',url)}${live?previewEnvAccessHTML(env):''}</div>`;
  const meta=opts.facts?`<div class="preview-env-meta">${opts.facts}</div>`:'';
  return `<article class="preview-env-card" data-preview-env="${id}">${head}${access}${meta}${previewEnvUpdatedByHTML(env,runId)}${error}</article>`;
}
// list: undefined while loading, {error} on failure, or the API payload.
// runId marks the run page, where redeployed environments are labelled.
function previewEnvCardsHTML(list,runId=''){
  if(!list)return `<div class="workspace-loading"><span class="workspace-spinner"></span><b>${escapeHTML(previewEnvT('正在读取演示环境','Loading demo environments'))}</b></div>`;
  if(list.error)return `<div class="workspace-unavailable"><span>!</span><b>${escapeHTML(previewEnvT('演示环境加载失败','Failed to load demo environments'))}</b><p>${escapeHTML(list.error)}</p><button class="button ghost small" data-preview-env-refresh>${escapeHTML(previewEnvT('重试','Retry'))}</button></div>`;
  const items=list.items||[];
  if(!items.length){
    const hint=list.enabled===false&&list.reason?list.reason:previewEnvT('「部署演示环境」步骤完成后，每个含 compose 文件的仓库会在这里出现一个环境。','After the demo environment deploy step, each repository with a compose file gets an environment here.');
    return `<div class="workspace-unavailable"><span>◇</span><b>${escapeHTML(previewEnvT('还没有演示环境','No demo environments yet'))}</b><p>${escapeHTML(hint)}</p><button class="button ghost small" data-preview-env-refresh>${escapeHTML(previewEnvT('刷新','Refresh'))}</button></div>`;
  }
  return `<div class="preview-env-list">${items.map(env=>previewEnvCardHTML(env,runId,!!list.public)).join('')}</div>`;
}
async function fetchPreviewEnvs(scope,id){
  try{return await api(`/api/${scope}/${encodeURIComponent(id)}/preview-envs`,{silent:true})}
  catch(err){return {error:String(err?.message||err)}}
}
// The tab is opened before the ticket request so popup blockers keep it.
async function openPreviewEnv(envId,button){
  if(button?.disabled)return;
  if(button)button.disabled=true;
  const tab=window.open('','_blank');
  if(tab)tab.opener=null;
  try{
    const res=await api(`/api/preview-envs/${encodeURIComponent(envId)}/ticket`,{method:'POST',body:'{}'});
    if(tab)tab.location.href=res.url;else window.open(res.url,'_blank','noopener');
  }catch(err){
    tab?.close();
    toast(previewEnvT('打开演示环境失败：','Could not open demo environment: ')+String(err?.message||err),'err');
  }finally{
    if(button)button.disabled=false;
  }
}
async function destroyPreviewEnv(envId,reload){
  const ok=await afConfirm({title:previewEnvT('销毁演示环境','Destroy demo environment'),message:previewEnvT('将停止并删除该演示环境的容器、卷和路由，URL 随之失效。重新运行 LOOP 会以同一地址重建。','Stops and removes the containers, volumes and route of this environment; its URL stops working. Rerunning the LOOP rebuilds it at the same address.'),danger:true,confirmText:previewEnvT('确认销毁','Destroy')});
  if(!ok)return;
  try{
    await api(`/api/preview-envs/${encodeURIComponent(envId)}`,{method:'DELETE'});
    toast(previewEnvT('已开始销毁演示环境','Teardown started'),'ok');
  }catch(err){
    toast(String(err?.message||err),'err');
  }
  reload?.();
}
function bindPreviewEnvCards(host,reload){
  if(!host)return;
  host.querySelectorAll('[data-preview-env-open]').forEach(b=>b.onclick=()=>openPreviewEnv(b.dataset.previewEnvOpen,b));
  host.querySelectorAll('[data-preview-env-copy]').forEach(b=>b.onclick=()=>copyText(b.dataset.previewEnvCopy,previewEnvT('已复制','Copied')));
  host.querySelectorAll('[data-preview-env-copy-url]').forEach(b=>b.onclick=()=>copyText(b.dataset.previewEnvCopyUrl,previewEnvT('演示环境链接已复制','Demo environment link copied')));
  host.querySelectorAll('[data-preview-env-destroy]').forEach(b=>b.onclick=()=>destroyPreviewEnv(b.dataset.previewEnvDestroy,reload));
  host.querySelectorAll('[data-preview-env-refresh]').forEach(b=>b.onclick=()=>reload?.());
}

// Global list on the 执行机器 page (GET /api/preview-envs): every live
// environment the caller may read, with what deployed it and the rule that
// will tear it down.
const PREVIEW_ENV_RETENTION={
  conversation:['对话存在期间保留','Kept while the conversation exists','success'],
  conversation_ttl:['对话存在且未超期','Kept while the conversation exists, until it expires','info'],
  requirement:['需求结束或 MR 合并后回收','Removed when the requirement ends or its MRs merge','info'],
  manual:['仅手动销毁','Manual teardown only','warn']
};
function previewEnvDateText(value){
  const d=new Date(value||'');
  // Go sends an unset time as 0001-01-01T00:00:00Z.
  if(Number.isNaN(d.getTime())||d.getUTCFullYear()<2000)return '';
  const p=n=>String(n).padStart(2,'0');
  return `${d.getFullYear()}/${p(d.getMonth()+1)}/${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}
// item gives the context the rule alone does not say: a conversation that is
// already gone (the next sweep removes the environment), or a requirement
// environment kept by its conversation (the requirement's rule applies again
// once the conversation is archived).
function previewEnvRetentionHTML(retention,item={}){
  const [zh,en,tone]=PREVIEW_ENV_RETENTION[retention?.rule]||[retention?.rule||'—',retention?.rule||'—','muted'];
  const expires=retention?.rule==='conversation_ttl'&&previewEnvDateText(retention.expiresAt);
  const conversationRule=retention?.rule==='conversation'||retention?.rule==='conversation_ttl';
  const text=item.source==='conversation'&&conversationRule&&!item.conversationLive
    ?previewEnvT('对话已归档或删除，下一轮清理时回收','The conversation is archived or deleted; the next sweep removes it')
    :expires?previewEnvT(`${expires} 无新部署即回收`,`removed at ${expires} without a new deploy`)
    :item.source==='issue'&&retention?.rule==='conversation'?previewEnvT('对话归档后按需求规则回收','After the conversation is archived, the requirement rule applies')
    :'';
  const note=text?`<span class="preview-env-note muted">${escapeHTML(text)}</span>`:'';
  return `<span class="hui-badge" data-size="sm" data-tone="${tone}"><span class="hui-badge-label">${escapeHTML(previewEnvT(zh,en))}</span></span>${note}`;
}
// The source cell: a button that opens the requirement, run or conversation;
// a conversation the caller may not open (no title) is plain text.
function previewEnvSourceHTML(item){
  const button=(kind,id,label)=>`<button type="button" class="button ghost small preview-env-source" title="${escapeHTML(label)}" data-preview-env-source="${kind}" data-preview-env-source-id="${escapeHTML(id)}" data-preview-env-project="${escapeHTML(item.projectId||'')}">${escapeHTML(label)}</button>`;
  if(item.source==='issue')return button('issue',item.issueId,previewEnvT('需求：','Requirement: ')+(item.issueTitle||item.issueId));
  if(item.source==='conversation'){
    const owner=item.conversationOwner?` <span class="muted">${escapeHTML(previewEnvT(`（${item.conversationOwner}）`,`(${item.conversationOwner})`))}</span>`:'';
    if(item.conversationTitle)return button('conversation',item.conversationId,previewEnvT('对话：','Conversation: ')+item.conversationTitle)+owner;
    return escapeHTML(previewEnvT('对话','Conversation'))+owner;
  }
  return item.lastRunId?button('run',item.lastRunId,previewEnvT('运行 ','Run ')+item.lastRunId):'—';
}
function previewEnvOverviewFactsHTML(item){
  const fact=previewEnvFieldHTML;
  return fact(previewEnvT('来源','Source'),previewEnvSourceHTML(item),'preview-env-field-source')
    +fact(previewEnvT('项目','Project'),escapeHTML(item.projectName||item.projectId||'—'))
    +fact(previewEnvT('回收规则','Removal'),previewEnvRetentionHTML(item.retention,item),'preview-env-field-retention')
    +fact(previewEnvT('最近部署','Last deploy'),escapeHTML(previewEnvDateText(item.deployedAt)||'—'));
}
// The conversation rule of this deployment, shown above the list.
function previewEnvTTLText(seconds){
  if(seconds===0)return previewEnvT('对话预览：对话不删除、不归档就一直保留。','Conversation previews: kept until the conversation is deleted or archived.');
  const hours=Math.round((seconds||0)/3600);
  return previewEnvT(`对话预览：最后一次部署 ${hours} 小时后回收，删除或归档对话时立即回收。`,`Conversation previews: removed ${hours} hours after the last deploy, or at once when the conversation is deleted or archived.`);
}
// list: undefined while loading, {error} on failure, or the API payload.
// rule filters by retention rule; empty shows all.
function previewEnvOverviewHTML(list,rule=''){
  if(!list||list.error)return previewEnvCardsHTML(list);
  const items=(list.items||[]).filter(item=>!rule||item.retention?.rule===rule);
  if(!items.length){
    const hint=rule?previewEnvT('没有符合这条回收规则的环境。','No environment matches this removal rule.'):(list.enabled===false&&list.reason?list.reason:previewEnvT('LOOP 或对话部署预览后，环境会出现在这里。','Environments appear here once a LOOP or a conversation deploys a preview.'));
    return `<div class="workspace-unavailable"><span>◇</span><b>${escapeHTML(previewEnvT('没有运行中的演示环境','No live demo environments'))}</b><p>${escapeHTML(hint)}</p><button class="button ghost small" data-preview-env-refresh>${escapeHTML(previewEnvT('刷新','Refresh'))}</button></div>`;
  }
  return `<div class="preview-env-list">${items.map(item=>previewEnvCardHTML(item,'',!!list.public,{facts:previewEnvOverviewFactsHTML(item),canDestroy:item.canDestroy})).join('')}</div>`;
}
async function fetchPreviewEnvOverview(){
  try{return await api('/api/preview-envs',{silent:true})}
  catch(err){return {error:String(err?.message||err)}}
}
function openPreviewEnvSource(kind,id,projectId){
  if(kind==='issue')openIssueDetail(id);
  else if(kind==='run')openRunFromId(id,{forceRuns:true});
  else if(kind==='conversation')openChatSessionInWorkbench(id,projectId);
}
function bindPreviewEnvOverview(host,reload){
  if(!host)return;
  bindPreviewEnvCards(host,reload);
  host.querySelectorAll('[data-preview-env-source]').forEach(b=>b.onclick=()=>openPreviewEnvSource(b.dataset.previewEnvSource,b.dataset.previewEnvSourceId,b.dataset.previewEnvProject));
}
