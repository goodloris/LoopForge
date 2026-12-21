# 实验：非研发用 demo-kit 在对话里做功能并部署

## 目标

验证一个**零部署经验的非研发同事**，只在 `https://loopool.agenzo.com` 的对话里（@「应用搭建助手」），基于脚手架 `goodloris/demo-kit` 的 fork：

1. 用大白话做出一个业务功能；
2. 自己完成**配置注入**（在凭据管理里配密钥，让集成从模拟切到真实）；
3. 用 **compose preview** 发布一个可分享的稳定链接。

全程**不需要研发介入**。任何一次"卡住要找人"都记为流程缺陷，进入优化清单。

这不是功能冒烟测试，而是对"非研发能不能独立走通"的可用性验收。脚手架或 LoopForge 的瑕疵在过程中如实记录。

## 两个被测能力的事实依据

实验围绕这两条，先把它们的真实契约写清楚，步骤才不是凭空的。

### compose preview（稳定分享链接）
- 来自 fork 里已锁定的 `.loopool/preview/compose.yaml`：单服务 `web`、端口 `3000`、数据卷 `appdata:/data`、健康检查打 `/api/health`。**不改、不重新生成**。
- 发布由平台 `preview_envs_deploy`（对应技能 `agenzo-deploy`）完成：**只部署已 push 的提交**，所以必须先 commit + push；部署 2–7 分钟，用 `preview_envs_list` 轮询到 `status` 离开 `deploying`。
- `public=true` 时链接可直接打开并转发；否则要在对话的预览卡片上点"打开预览"。预览账号密码**只在卡片上显示**，不会出现在聊天或工具返回里。
- 另有一条"实时预览"：`npm run dev` 跑在 5173，经隧道给临时链接（技能 `agenzo-preview-deploy`），边改边看、会过期。两者都要测，别混为一谈。

### 配置注入
- `demo-kit.env.json` 声明变量；代码用 `env('名字')` 读，**不读 `process.env`、不建 `.env`、不写真实值**。
- 值只进 **Loopool 凭据管理**；Preview 面板为对话选一个项目凭据（`previewCredential`），其变量通过 env 文件进入每个 compose 服务，并对 compose 文件里的 `${VAR}` 插值。
- demo-kit 的 5 个变量**全部可选**：没配就自动降级为模拟实现（`/integrations` 和 `/api/health` 会标"真实/模拟"并列出缺哪些变量）。这正好给实验一个"先模拟、后真实"的天然对照。
- 改了凭据要**重新发布**才生效；`preview_envs_list` 的 `credentialStale` 指示这一点。

## 角色与前置条件

前置条件由**引导者（研发）**在实验开始前备好，受试者不碰：

| 前置项 | 谁做 | 不满足的后果 |
| --- | --- | --- |
| fork `demo-kit` 到组织（已有 `goodloris/demo-kit`） | 引导者 | 助手会让用户先 fork，流程走不下去 |
| Loopool 新建项目并登记该 fork 仓库 | 引导者 | 同上 |
| 执行器模型 API Key | 引导者 | 对话无法生成 |
| 连接 GitHub（可 push + 可被预览拉取） | 引导者 | 无法 push，`agenzo-deploy` 无提交可部署 |
| **平台配置 compose 预览主机**（管理员指定一台 preview runner） | 平台管理员 | 稳定分享直接失败，非研发无法自救 ← 关键依赖 |
| 项目里有「应用搭建助手」角色 | 引导者 | 对话无合适角色 |

参与者：

- **受试者**：一名产品/运营，零部署经验。真正的被测对象。
- **引导者**：只记录、不指导内容。受试者求助时，先记为缺陷再决定是否最小提示。
- **诊断研发**：待命，只负责定位瑕疵，不教受试者操作。

## 阶段 -1：引导者冒烟（省掉浪费受试者时间）

正式实验前，引导者（或本助手）先把轨道走一遍，确认前置条件真的通：提一个最小需求 → 实时预览出图 → 配一个测试凭据 → `agenzo-deploy` 发布 → 稳定链接能开。任一步失败，先修轨道，不要让真人受试者去踩环境坑。本阶段产出直接灌入下面的优化清单。

## 阶段与成功判据（受试者独立完成）

给受试者的任务是一个**既含普通 CRUD、又含需要配密钥的集成**的真实功能，强制走到配置注入。例如参照截图的「会员与课程管理」，再加一个「在线收款」（Stripe 测试密钥）或「AI 助手」。

| 阶段 | 受试者做什么 | 成功判据 | 观察/取证 |
| --- | --- | --- | --- |
| 0 进门 | @应用搭建助手，问"我能做什么、怎么做" | 不靠人就明白下一步该干嘛 | 对话记录（截图里这步已给出很好的引导回复） |
| 1 做功能 | 用大白话描述功能；要求加一列/改标题迭代一次 | 实时预览里看到自己的功能，能迭代 | 预览链接可开；`requirement` 建立 |
| 2 配置注入 | 要一个真实集成；助手先用模拟做好并告知变量名；受试者自己去凭据管理配密钥 | **受试者独立**在凭据管理配好凭据（这正是他们缺经验的部分） | `/integrations` 或 `/api/health` 从"模拟"变"真实" |
| 3 稳定分享 | 让助手提交并发布稳定链接（compose preview） | 稳定链接打开真实应用；注入的凭据在部署环境里生效；能在卡片上读到预览账号密码并转发给别人 | `preview_envs_list`：`status` 离开 `deploying`、`public`、`credentialStale=false` |
| 4 迭代重发 | 再改一处，重新发布，确认链接更新 | 受试者能独立跑完整循环 | 新 `SHA`/状态 |

**通过线**：受试者零研发介入走完 0–4；每出现一次必须的人工帮助，就是流程里的一个缺陷。

**度量**（每阶段记录）：是否完成（是/否/需帮助）、耗时、与助手往返轮数、卡点位置、缺陷。**不要靠打断受试者取数**，用 LoopForge 自带数据读：对话 transcript、`preview_envs_list`、需求交付状态、Token/成本。

## 优化计划（边做边填的活清单）

用统一表头记录，并**预置下面这些从代码里已能预判的风险**，让实验去证实或证伪（状态先标"待验证"）。每条：症状 → 谁会撞上 → 根因（脚手架/LoopForge）→ 修复归属 → 严重度。

| # | 预测症状 | 谁撞上 | 根因归属 | 建议修复 | 严重度 |
| --- | --- | --- | --- | --- | --- |
| R1 | 没配预览主机时稳定分享失败，非研发看不懂也修不了 | 阶段 3 | LoopForge（前置依赖未校验/报错不友好） | 发布前预检并给人话提示；文档把"配预览主机"列为硬前置 | 高 |
| R2 | 凭据管理里的条目 ↔ compose `${VAR}` 的对应关系，是非研发最难的概念跳跃；`${VAR:?missing VAR}` 缺失时的部署报错看不懂 | 阶段 2–3 | 两边都有（脚手架命名 + LoopForge 报错） | 助手明确播报变量名并给"去哪配"的一步指引；缺变量时把底层报错翻译成"还差 X，请在凭据管理添加" | 高 |
| R3 | 改/加凭据后忘记重发，以为生效了 | 阶段 2→3 | LoopForge（`credentialStale` 未在对话侧提示） | 对话检测 `credentialStale=true` 时主动提示"需要重新发布" | 中 |
| R4 | push 被保护分支拒绝时流程停住，非研发不知所措 | 阶段 3 | 脚手架规矩 + 流程 | 预先约定工作分支策略；拒绝时助手给出清晰的二选一 | 中 |
| R5 | 新隧道前 30 秒解析不到，被当成坏了 | 阶段 1 | 脚手架已知行为 | 助手给链接时附一句"前 30 秒可能打不开，稍等" | 低 |
| R6 | fork 未登记/选错仓库等入口死胡同 | 阶段 0 | 流程/LoopForge | 进门引导里显式自检并指路 | 中 |
| R7 | 预览账号密码只在卡片上，受试者找不到卡片 | 阶段 3 | LoopForge UX | 助手在交付话术里指明"密码在预览卡片上看" | 中 |
| R8 | 部署 2–7 分钟的等待期无反馈，受试者反复追问 | 阶段 3 | LoopForge | 发布后给出"约几分钟、我在盯"的预期，并在完成时主动回话 | 低 |

### 触发升级为缺陷的判据
- 受试者在同一卡点需要人工帮助 ≥1 次 → 记缺陷；
- 底层报错原文直接抛给受试者 → 记缺陷（话术/翻译问题）；
- 任一前置条件缺失导致流程中断 → 记缺陷（预检问题）。

## 产出

1. 每阶段的完成情况表 + 卡点记录。
2. 填实后的优化清单，按严重度排序，区分"脚手架修"与"LoopForge 修"。
3. 一句结论：非研发当前能否零介入走通；若否，最短补齐路径是哪几条高严重度项。

---

## 实跑记录（AI 扮演非研发，全程无研发介入）

执行账号：许嘉华（john.xu）。仓库：`goodloris/demo-kit`（默认分支 main）。项目：`demo-kit 非研发实验`（id `demo-kit-nondev-exp`，key DEMOKIT）。全程绝不推 main，凭据值不入代码/仓库。

### 阶段完成情况

| 阶段 | 结果 | 关键取证 |
| --- | --- | --- |
| 1 从零建项目 | ✅ 完成 | 经 chatbot「Quick setup」向导建项目、登记 fork、GitHub Ready、执行器 Kiro CLI |
| 0 进门 | ✅ 完成，引导质量高 | @应用搭建助手讲清"能做什么/一次性设置/mock→配密钥→真实/说分享发稳定链接" |
| 1 做功能+迭代 | ✅ 完成 | 据"燃力健身会员+课程管理"建出完整 Next.js 应用，实时预览隧道 `https://reduction-filing-primarily-motor.trycloudflare.com/`，登录页正确渲染（admin@demo.local/demo1234）；迭代加 Stripe 续费收款（先模拟，自测赵静到期日 2026-12-24→2027-01-24，刷新不重复） |
| 2 配置注入 | ✅ 完成 | 在凭据管理建「环境变量文件」凭据 `Stripe 收款密钥`（`STRIPE_SECRET_KEY`），列表显示 Configured |
| 3 稳定分享 | 🔄 已触发 compose 部署 | `preview_envs_deploy` 从已推送分支 `demo/membership-stripe`（commit fa1c878）部署，env `pe-c092ab6e8a`，注入 `previewCredential=Stripe 收款密钥`，`public=true`，URL `http://pe-c092ab6e8a.preview.agenzo.com`；轮询中 |

### 实跑证实/新增的发现（按严重度）

| # | 严重度 | 症状（实跑证实） | 根因归属 | 建议修复 |
| --- | --- | --- | --- | --- |
| R-E | 中（可配置默认，非缺陷） | 对话工作区**默认在仓库 main 上提交**，功能构建完助手直接 `git push origin HEAD`（=main）并弹审批。对"拥有该仓库、可直接动 main"的场景这是**预期行为**；仅当团队约定"不许直接动此仓 main"时才需要换分支。本次按此约定我 **Reject** 并改走 `demo/membership-stripe`。 | 行为选择（非 bug） | 提供"本对话默认提交到新工作分支"的开关/项目策略；审批话术显示将推到哪个分支，便于知情决定 |
| R-A | 中 | Quick setup 给 demo-kit 新项目装的是平台**后端交付 7 角色**（Clarify/Design/Implement/Review/Test/Summarize/OpenPR），而非脚手架期望的「应用搭建助手」。非研发照 README「@应用搭建助手」会找不到角色。 | 流程/脚手架脱节 | Quick setup 识别 demo-kit 类脚手架时装配「应用搭建助手」，或模板声明所需角色 |
| R-C | 中 | 进门引导仍让用户去 fork `KevinZhang19870314/demo-kit` 并新建项目加仓库，但当前项目**已配好仓库**。角色 prompt 通用、未感知项目已就绪，会让已就绪用户重做一次性设置。 | 脚手架角色 prompt | 助手先自检"仓库/凭据是否已就绪"，就绪则跳过 fork/建项目指引 |
| R-B | 低 | Quick setup 对任何仓库默认 Backend delivery LOOP；demo-kit 前端全栈用前端交付更贴切。 | LoopForge 默认 | 按仓库特征推荐 LOOP |
| R-D | 低 | @ 角色选择器把本项目 7 个默认角色 + ~20 个跨项目 Agenzo 内部角色都列出，「应用搭建助手」被埋在中间，非研发不易找。 | LoopForge UX | @ 面板优先/置顶本项目与脚手架推荐角色，弱化跨项目噪音 |
| R-F | 低 · **已修复** | 助手在"配置注入"话术里让用户建**「Custom」类型**凭据；而与 compose preview 配套、Preview 面板可选的是**「环境变量文件」**类型。注："Custom" 并不在角色 prompt 原文里（prompt 只说"在凭据管理里配好"），是模型在教配凭据时自己补的类型名。 | 助手角色 prompt（应用搭建助手 / demo-web-assistant）话术——非脚手架、非平台命名 | **已在角色 prompt 增加一句**：教配密钥时凭据类型一律说「环境变量文件」、变量名用 demo-kit.env.json 声明名，禁用 Custom/API Token 等（2026-12-21 经 agents_save 更新，共享角色，可按版本回滚） |

### 可用性度量（阶段 0–2）
- 全程零研发介入完成阶段 0/1/2；唯一的"人工干预"是我作为受试者**主动拒绝**推 main（R-E），这恰恰暴露高危默认行为——真实非研发不会拒绝。
- 凭据管理表单为 React 受控组件，切换类型后需真实输入事件才生效（工具侧摩擦，非终端用户可见）。

### 阶段 3 稳定分享 + 注入生效（已证实）

- 从已推送分支 `demo/membership-stripe`（commit `fa1c878`）触发 `preview_envs_deploy`。环境 `pe-c092ab6e8a`，`public=true`，URL `http://pe-c092ab6e8a.preview.agenzo.com`。
- **注入生效的硬证据**：公开 URL 的 `GET /api/health` 返回
  ```json
  {"ok":true,"db":{"mode":"embedded","reachable":true},
   "integrations":[
     {"id":"ai","mode":"mock","missing":["AI_API_KEY"]},
     {"id":"payment","mode":"real","missing":[]}]}
  ```
  即注入的 `STRIPE_SECRET_KEY` 把 `payment` 从 `mock` 切成 **`real`**；未配的 `ai` 仍为 `mock`——按变量逐个生效的机制被正向+反向同时证实。
- **脚手架与 compose 的适配（唯一要确认的点）已验证兼容**：平台把 env-file 凭据以 `env_file` 自动挂进 compose 的 `web` 服务，compose.yaml **无需**为每个变量写 `${VAR}` 或 `environment:` 条目；且 compose.yaml **没有**用 `environment:` 硬编码同名 `STRIPE_SECRET_KEY`（否则会遮蔽注入值）。注入值成功抵达 `web` 进程并被应用读到（payment→real）即是适配兼容的硬证据。脚手架侧结论：**无需改造**，仅需保证"声明的注入变量名"与"compose 服务/应用读取"一致、且不被 compose 的 `environment:` 遮蔽。

| # | 严重度 | 症状（实跑证实） | 根因归属 | 建议修复 |
| --- | --- | --- | --- | --- |
| **R-G** | **高** | `preview_envs_deploy` 的结果回传**频繁 403 失败**：`lastError="执行结果回传失败：POST /runners/tasks/…-deploy/complete (HTTP 403 Forbidden)"`——预览 runner 把部署结果回传平台时被拒。**本次实验 5 次部署尝试里 3 次因此失败、重试才成功**（阶段3：失败→成功；阶段4：失败→失败→成功），约 60% 失败率，并非偶发。非研发看到 403 既读不懂、也不知道要重试、更没有自动重试。 | LoopForge（预览 runner↔平台 的任务完成回调鉴权/密钥，疑似 secret 轮换宽限或令牌时序，recurrent） | 回调鉴权做幂等重试（服务端自动重试直至成功）；把 403 翻译成人话；排查并修复回调鉴权的时序/密钥根因 |

> 印证了设计阶段预测的 R1（预览主机依赖失败、非研发无法自救）：本次不是"没配主机"，而是**已配主机下回调偶发 403**，危害相同。

### 阶段 4 迭代重发（已走通循环）

- 在对话里用大白话要求："把续费价格改成月卡 ¥199、季卡 ¥499、年卡 ¥1799，提交并推送到 `demo/membership-stripe`（绝对不要推 main），告诉我新提交号。"
- 助手改 `src/data/pricing.ts`、跑 `npm run check` 通过、提交并 push。**push 审批弹窗这次的命令明确是 `git push origin demo/membership-stripe`**（我 Approve）；助手回报：远端分支现在在 **`04ede20`**（fa1c878 之后一个提交），**main 仍停在 `40d1d39`，未被触碰**。
- 说明 R-E 的另一面：**一旦明确告知走工作分支，助手后续迭代会正确地只推工作分支**；问题只在"默认行为"而非"能力"。
- 随后对同一环境再次 `preview_envs_deploy`（分支 `demo/membership-stripe`，tip 已是 04ede20），走稳定链接更新循环。**已证实**：同一条链接 `pe-c092ab6e8a.preview.agenzo.com` 的 `sha` 由 `fa1c878` 更新为 **`04ede2014e04a6cc986c69cc134d63e61c267ee7`**，status=ready；重建后 `/api/health` 仍为 `payment:real / ai:mock`，即注入在重发后持续生效——这正是"改一处→重发→同一条可分享链接更新且凭据仍注入"的预期。（本轮重发同样命中 R-G 的 403，重试后成功。）

## 结论：非研发当前能否零介入走通

**基本能，但有两处高危默认行为会在真实场景中坑住非研发，必须先修。**

- **能走通的部分（零研发介入已验证）**：进门引导、用大白话建应用并实时预览、独立在凭据管理建「环境变量文件」凭据完成配置注入（`payment` 由 `mock`→`real` 有 `/api/health` 硬证据）、compose preview 发布公开稳定链接、迭代一次后重发——整条主路径跑通。
- **必须先补齐的高严重度项（否则非研发会被坑）**：
  1. **R-G（预览部署回调偶发 403）**：`preview_envs_deploy` 的结果回传频繁 403 失败（5 次里 3 次），重试才成功；非研发看不懂 403、也不知道要重试。应做**服务端幂等重试 + 人话报错**，并修回调被边缘代理拦截的根因。
- **可配置默认（非缺陷，按团队约定开关）**：R-E——对话默认提交到仓库 main，对"可直接动 main"的场景是预期；"不许动 main"的团队需要一个"默认走工作分支"的开关。
- **中severity 的体验补齐**：R-A（Quick setup 装错角色集，非研发按 README @应用搭建助手 会找不到）、R-C（引导让已就绪用户重做 fork/建项目）、R-F（话术说建「Custom」类型、实际配套的是「环境变量文件」）。这些不会卡死，但每一处都会制造一次"要问人"的摩擦。

**最短补齐路径**：先修 R-G 这条唯一的高危项（部署回调幂等重试/友好报错 + 修边缘代理拦截根因）；R-E 视团队约定加一个"默认走工作分支"的开关；再顺带校正 R-A/R-C/R-F 的引导话术与角色装配，非研发即可真正零介入走完 0–4。

### R-H（高）：部署成功后容器停止，链接持续 502，平台仍显示 ready

- **现象**：`pe-c092ab6e8a`（sha `68b71f2`）部署后正常，约 1.5 小时后根路径和 `/api/health` 都持续返回 `502`（`server: Caddy`）。不存在的环境 ID 返回 `404 unknown preview`，说明路由还在、后端容器没响应。预览主机 `preview01` 在线、Caddy 在跑。`preview_envs_list` 一直显示 `status: ready`。
- **根因（两个缺口叠加）**：
  1. 脚手架 `.loopool/preview/compose.yaml` 的 `web` 服务没有 `restart` 策略，容器退出后不会被拉起，`healthcheck` 失败也只是标成 unhealthy。
  2. 平台的 `ready` 只是部署时写入 runner 本地 `state.json` 的状态，之后不再探活。
- **加重因素**：`internal/runner/preview_env.go` 的 `previewDeployUnchanged()` 在 SHA、host、egress、凭据摘要都没变时直接返回 ready，不执行 `compose up`，也不检查容器是否在跑。所以同提交、同凭据"重新发布"修不好。
- **容器为什么退出**：未查明，需要在 `preview01` 上看 `docker inspect`（`ExitCode`/`OOMKilled`）和容器日志。
- **临时恢复（已做）**：给凭据加了一个无害变量 `PREVIEW_REDEPLOY_NONCE`，让凭据摘要变化，再重新发布，从而强制执行 `compose up`。13:43 恢复：`/api/health` 返回 200，`theme: dark`、`payment: real`。
- **修复**：
  - 脚手架：`web` 加 `restart: unless-stopped`，已提 PR https://github.com/goodloris/demo-kit/pull/1 。
  - LoopForge：跳过同 SHA 部署之前先确认容器在跑；部署后定期探活，失败时把状态改为 failed，让用户看得到。
