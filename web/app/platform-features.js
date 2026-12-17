const platformFeaturesEndpoint = '/api/platform/features';

// 平台管理 → 功能开关。平台级的界面开关，存在 platform_settings 里，
// 保存后各用户下次加载页面生效（bootstrap 下发 evolutionWorkbenchVisible）。
//
// RSI工作台默认隐藏：自动改进只适用于运行能被隔离回放的 LOOP（不绑定代码
// 仓库、只有 Agent / 审批节点），大多数代码交付 LOOP 用不上。开关只管显示，
// 已开启的自动进化策略和进化 API 不受影响。
function platformFeaturesHTML() {
  return `
    <section class="platform-admin-main-card" id="platformFeaturesCard">
      <div class="platform-admin-head">
        <div class="platform-admin-head-meta">
          <h2>${lfT('功能开关', 'Features')}</h2>
          <p>${lfT('控制平台上对所有成员显示的功能入口，保存后成员刷新页面即生效。', 'Controls which features every member sees. Members see the change after reloading the page.')}</p>
        </div>
      </div>
      <form class="platform-shared-key-form" autocomplete="off">
        <label class="platform-check">
          <input type="checkbox" name="evolutionWorkbenchVisible">
          <span>${lfT('显示 RSI工作台', 'Show the RSI workbench')}</span>
        </label>
        <small class="platform-field-hint">${lfT(
          '默认隐藏。自动改进只适用于不绑定代码仓库、只有 Agent 和审批节点的 LOOP。隐藏只影响界面入口（侧边栏、命令面板、运行详情的「反馈问题 / 钉为回归样本」），已开启的自动进化策略仍会在后台运行。',
          'Hidden by default. Automatic improvement only works for LOOPs without a code repository and with only Agent and approval steps. Hiding only removes the entries (sidebar, command palette, and the run detail "Report an issue / Pin as regression sample" buttons); automatic evolution policies already turned on keep running in the background.',
        )}</small>
        <div class="platform-admin-row" data-features-meta><div class="platform-admin-info" data-i18n-skip></div></div>
      </form>
    </section>`;
}

async function loadPlatformFeatures(host) {
  const card = host.querySelector('#platformFeaturesCard');
  if (!card) return;
  const field = card.querySelector('input[name="evolutionWorkbenchVisible"]');
  const meta = card.querySelector('[data-features-meta] .platform-admin-info');

  function render(view) {
    field.checked = view.evolutionWorkbenchVisible === true;
    meta.innerHTML = view.updatedBy
      ? `<small>${lfT('最后修改', 'Last changed by')}：${escapeHTML(view.updatedBy)}${view.updatedAt ? ` · ${escapeHTML(new Date(view.updatedAt).toLocaleString())}` : ''}</small>`
      : '';
    // The admin's own page follows the switch at once; others see it on reload.
    if (state.data) state.data.evolutionWorkbenchVisible = field.checked;
    if (typeof renderEvolutionNav === 'function') renderEvolutionNav();
  }

  field.disabled = true;
  field.onchange = async () => {
    const wanted = field.checked;
    field.disabled = true;
    try {
      render(await api(platformFeaturesEndpoint, {method: 'PUT', body: JSON.stringify({evolutionWorkbenchVisible: wanted})}));
      toast(wanted ? lfT('已显示 RSI工作台', 'RSI workbench shown') : lfT('已隐藏 RSI工作台', 'RSI workbench hidden'), 'ok');
    } catch (error) {
      field.checked = !wanted;
      toast(error.message, 'err');
    } finally {
      field.disabled = false;
    }
  };
  try {
    render(await api(platformFeaturesEndpoint, {silent: true}));
    field.disabled = false;
  } catch (error) {
    meta.innerHTML = `<small class="bot-record-error">${escapeHTML(error.message)}</small>`;
  }
}
