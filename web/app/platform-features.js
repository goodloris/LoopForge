const platformFeaturesEndpoint = '/api/platform/features';

// 平台管理 → 功能开关。平台级的界面开关，存在 platform_settings 里，
// 保存后各用户下次加载页面生效（bootstrap 下发 evolutionWorkbenchVisible、
// channelsVisible）。
//
// RSI工作台默认隐藏：自动改进只适用于运行能被隔离回放的 LOOP（不绑定代码
// 仓库、只有 Agent / 审批节点），大多数代码交付 LOOP 用不上。开关只管显示，
// 已开启的自动进化策略和进化 API 不受影响。
//
// 通道管理默认隐藏：开关只管界面入口，已有 Bot 配置照常收发消息与通知。
//
// 可用渠道（botChannels）决定新建通道时能选哪些渠道，默认只开飞书；至少保留
// 一个。关闭渠道只影响新建，已有的该渠道 Bot 照常运行、可以编辑。
const platformBotChannelOptions = [
  ['feishu', () => lfT('飞书', 'Feishu')],
  ['wecom', () => lfT('企业微信', 'WeCom')],
  ['wecom_webhook', () => lfT('企业微信群机器人', 'WeCom group webhook')],
  ['dingtalk', () => lfT('钉钉', 'DingTalk')],
];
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
        <label class="platform-check">
          <input type="checkbox" name="channelsVisible">
          <span>${lfT('显示通道管理', 'Show channels')}</span>
        </label>
        <small class="platform-field-hint">${lfT(
          '默认隐藏。隐藏只影响界面入口（侧边栏、命令面板，以及 LOOP 设置和定时任务里的通知通道选择器，有历史配置时只读展示），已配置的 Bot 照常收发消息与通知。',
          'Hidden by default. Hiding only removes the entries (sidebar, command palette, and the notification channel picker in LOOP settings and AI schedules, which stays read-only where a channel is already set); Bots already configured keep receiving messages and sending notifications.',
        )}</small>
        <fieldset class="platform-check-group" data-bot-channels>
          <legend>${lfT('可用渠道', 'Available channels')}</legend>
          ${platformBotChannelOptions.map(([id, label]) => `<label class="platform-check"><input type="checkbox" name="botChannel" value="${id}"><span>${label()}</span></label>`).join('')}
        </fieldset>
        <small class="platform-field-hint">${lfT(
          '新建通道时可以选择的渠道，默认只开飞书，至少保留一个。通道管理的说明文字随之只列出打开的渠道。关闭渠道只影响新建，已有的该渠道 Bot 照常运行、可以编辑。',
          'The channels a new channel can use. Only Feishu is on by default, and at least one must stay on. The channels page only mentions the channels that are on. Turning a channel off only stops new Bots on it; existing ones keep running and stay editable.',
        )}</small>
        <div class="platform-admin-row" data-features-meta><div class="platform-admin-info" data-i18n-skip></div></div>
      </form>
    </section>`;
}

// Each switch: its bootstrap field, the nav renderer that applies it at once,
// and the toast shown after saving.
const platformFeatureSwitches = [
  {name: 'evolutionWorkbenchVisible', nav: 'renderEvolutionNav', shown: () => lfT('已显示 RSI工作台', 'RSI workbench shown'), hidden: () => lfT('已隐藏 RSI工作台', 'RSI workbench hidden')},
  {name: 'channelsVisible', nav: 'renderChannelsNav', shown: () => lfT('已显示通道管理', 'Channels shown'), hidden: () => lfT('已隐藏通道管理', 'Channels hidden')},
];

async function loadPlatformFeatures(host) {
  const card = host.querySelector('#platformFeaturesCard');
  if (!card) return;
  const fields = platformFeatureSwitches
    .map(spec => ({spec, field: card.querySelector(`input[name="${spec.name}"]`)}))
    .filter(item => item.field);
  const meta = card.querySelector('[data-features-meta] .platform-admin-info');

  const channelFields = [...card.querySelectorAll('input[name="botChannel"]')];

  function render(view) {
    const open = Array.isArray(view.botChannels) ? view.botChannels : ['feishu'];
    for (const field of channelFields) field.checked = open.includes(field.value);
    if (state.data) state.data.botChannels = open;
    meta.innerHTML = view.updatedBy
      ? `<small>${lfT('最后修改', 'Last changed by')}：${escapeHTML(view.updatedBy)}${view.updatedAt ? ` · ${escapeHTML(new Date(view.updatedAt).toLocaleString())}` : ''}</small>`
      : '';
    for (const {spec, field} of fields) {
      field.checked = view[spec.name] === true;
      // The admin's own page follows the switch at once; others see it on reload.
      if (state.data) state.data[spec.name] = field.checked;
      if (typeof globalThis[spec.nav] === 'function') globalThis[spec.nav]();
    }
  }

  for (const {spec, field} of fields) {
    field.disabled = true;
    field.onchange = async () => {
      const wanted = field.checked;
      field.disabled = true;
      try {
        render(await api(platformFeaturesEndpoint, {method: 'PUT', body: JSON.stringify({[spec.name]: wanted})}));
        toast(wanted ? spec.shown() : spec.hidden(), 'ok');
      } catch (error) {
        field.checked = !wanted;
        toast(error.message, 'err');
      } finally {
        field.disabled = false;
      }
    };
  }
  for (const field of channelFields) {
    field.disabled = true;
    field.onchange = async () => {
      const wanted = channelFields.filter(f => f.checked).map(f => f.value);
      if (!wanted.length) {
        field.checked = true;
        toast(lfT('至少打开一个渠道', 'Keep at least one channel on'), 'warn');
        return;
      }
      channelFields.forEach(f => { f.disabled = true; });
      try {
        render(await api(platformFeaturesEndpoint, {method: 'PUT', body: JSON.stringify({botChannels: wanted})}));
        toast(lfT('已更新可用渠道', 'Available channels updated'), 'ok');
      } catch (error) {
        field.checked = !field.checked;
        toast(error.message, 'err');
      } finally {
        channelFields.forEach(f => { f.disabled = false; });
      }
    };
  }
  try {
    render(await api(platformFeaturesEndpoint, {silent: true}));
    for (const {field} of fields) field.disabled = false;
    for (const field of channelFields) field.disabled = false;
  } catch (error) {
    meta.innerHTML = `<small class="bot-record-error">${escapeHTML(error.message)}</small>`;
  }
}
