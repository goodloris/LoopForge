const assert = require('node:assert/strict');
const path = require('node:path');
const { createDOM } = require('./hui_fake_dom');

// Proposal and issue titles must not leak the "#" digit mask used for
// clustering, and a proposal must not be named after an arbitrary cluster.
(async () => {
  const dom=createDOM(),w=dom.window;
  w.$=s=>dom.document.querySelector(s);w.$$=s=>[...dom.document.querySelectorAll(s)];
  w.state={projectFilter:'p'};
  w.escapeHTML=v=>String(v??'').replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
  w.kbBadge=(text,tone)=>`<span class="badge ${tone}">${text}</span>`;
  w.lfT=zh=>zh;
  for(const name of ['evolution.js','app/evolution-simple.js','app/evolution-review.js','app/evolution-story.js'])dom.load(path.join(__dirname,name));
  const api=dom.run('({evo,evoClusterText,evoIssueRows,evoPrimaryIssueRow,evoStoryProblemText})');

  const cluster=(id,label,runs,count,occurrences,lastSeenAt)=>({id,kind:'sop_detection',label,runs,count,occurrences,lastSeenAt});
  const minor=cluster('1b68c0','工具调用失败 · Inspect unavailable error contract change 调用 # 次，失败 # 次',1,1,
    [{runId:'r1',detail:'工具调用失败 · Inspect unavailable error contract change 调用 1 次，失败 1 次',createdAt:'2026-12-04T08:54:57Z'}],'2026-12-04T08:54:57Z');
  const major=cluster('ff0001','工具调用失败 · Run focused Visa plugin behavior tests 调用 # 次，失败 # 次',2,3,
    [{runId:'r2',detail:'工具调用失败 · Run focused Visa plugin behavior tests 调用 2 次，失败 2 次',createdAt:'2026-12-06T00:00:00Z'},
     {runId:'r3',detail:'工具调用失败 · Run focused Visa plugin behavior tests 调用 3 次，失败 3 次',createdAt:'2026-12-07T00:00:00Z'}],'2026-12-07T00:00:00Z');
  const finding={id:'evf-1',title:'角色「语义评审 B」在 2 次运行中出现 1 次节点失败、14 条 LOOP 自动检测问题',status:'open',clusters:[minor,major]};
  api.evo.findings=[finding];

  // Titles come from the latest real occurrence, not the masked label.
  assert.equal(api.evoClusterText(major),'工具调用失败 · Run focused Visa plugin behavior tests 调用 3 次，失败 3 次');
  for(const r of api.evoIssueRows())assert.doesNotMatch(r.title,/#/,'issue titles must not show the digit mask');
  assert.equal(api.evoClusterText({label:'legacy # label'}),'legacy # label','legacy clusters without occurrences keep their label');
  assert.equal([...api.evoClusterText({occurrences:[{detail:'x'.repeat(200)}]})].length,80,'long details are trimmed');

  // The proposal stands for the cluster affecting most runs, not the first hash.
  const primary=api.evoPrimaryIssueRow('evf-1','evp-1');
  assert.equal(primary.c.id,'ff0001');
  assert.equal(api.evoPrimaryIssueRow('missing'),null);

  // A failed proposal without a review is titled after the whole finding when
  // the finding has several clusters; a single-cluster finding keeps its row title.
  const failed={id:'evp-1',findingId:'evf-1',status:'failed',title:'提案生成失败'};
  assert.equal(api.evoStoryProblemText({row:primary},failed),finding.title);
  const single={...primary,f:{...finding,clusters:[major]}};
  assert.equal(api.evoStoryProblemText({row:single},failed),primary.title);
  assert.equal(api.evoStoryProblemText({row:primary},{...failed,review:{problem:'评审缺少版本比对'}}),'评审缺少版本比对','a model review problem still wins');
})().catch(err=>{console.error(err);process.exit(1)});
