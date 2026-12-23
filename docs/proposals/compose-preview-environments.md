# Compose 预览环境（Preview Environment）

状态：实施中。基于 2026-11 在一台内网预览主机 + merchant-hub 上的 PoC（全部链路已实测通过）。
与 `frontend-preview-delivery-lifecycle.md` 的关系：该文档的静态预览不变；本方案替代其中 Phase 2/3「服务型 / 全栈预览」的单机实现路线：不做 runner 隧道、不推 registry，由一台专用预览主机直接对外服务。

## 1. 目标与非目标

目标：LOOP 在人工验收前，把「需求 × 仓库」的工作分支部署成一套隔离的 `docker compose` 项目，审批人在浏览器里打开真实运行的应用；需求的 MR 合并/关闭或需求结束时自动销毁。

非目标（本期不做）：闲置自动停机（只记录最后访问时间）、HTTPS/正式域名、多台预览主机调度、registry 镜像归档、预览截图。

## 2. 总体结构

```text
浏览器 ──> Caddy (预览主机, :8088) ──forward_auth──> runner 内置 verify 监听
                │
                └─ reverse_proxy lf-<envId>:<port>   (每个预览一个 internal 网络 lf-edge-<envId>，只有 Caddy 同时接入)

控制面 ── runner task: preview_deploy / preview_teardown ──> 预览主机上的 runner
       └─ POST /api/preview-envs/:id/ticket  签发一次性票据 → 跳转 URL
```

- 预览主机 = 一台注册到控制面的普通 runner，控制面用 `AGENTFLOW_COMPOSE_PREVIEW_RUNNER_ID` 指定它。
- 鉴权不回调控制面：控制面与 runner 共享 HMAC 密钥，runner 本地校验票据与 cookie（避免每个静态资源请求都跨网回调）。

## 3. 标识与 URL

- `envId = "pe-" + hex(sha256(issueID + "\x00" + repositoryID))[:10]`：同一需求同一仓库重跑 URL 不变。无 issue 的 run 用 runID 代替 issueID。
- URL：`AGENTFLOW_COMPOSE_PREVIEW_BASE_URL` 模板中的 `{id}` 替换为 envId，例如 `http://{id}.192-0-2-10.sslip.io:8088`（sslip 必须用短横线 IP，点分写法会被误解析）。
- compose 项目名 `lf-<envId>`；Caddy 路由文件 `<root>/caddy/routes/<envId>.caddy`。

## 4. 仓库约定（`.loopool/preview/compose.yaml`）

改名兼容：仓库里只有改名前的 `.loopforge/preview/compose.yaml` 时照常部署它（两者都有时用 `.loopool` 的）；LOOP 里显式保存的旧默认路径按同样规则查找。控制面检查推送的提交里有哪个文件，并把找到的路径下发给 runner。

参考 merchant-hub MR !18。

- 顶层 `x-loopool-preview: {service: <入口服务>, port: <容器端口>}`，必填；没有时读改名前的 `x-loopforge-preview`。
- 平台只注入 `LF_PREVIEW_ID`（compose 插值）。应用的账号、密码等由项目凭据提供（§10、§11）；最初的 `PREVIEW_ADMIN_PASSWORD` 已在 §11 删除。
- 校验拒绝（`docker compose config --format json` 的结果上检查）：`ports`、`privileged`、`cap_add`、`devices`、`container_name`、`userns_mode`、`cgroup_parent`、`network_mode`/`pid`/`ipc`/`uts` 为 host 或 `container:`、非 `volume` 类型挂载、`external` 网络、`external` 或带 `driver_opts` 的卷。任何一项违规都不启动。
- 平台生成覆盖文件（每个服务）：`mem_limit: 2g`、`cpus: 2`、`pids_limit: 512`、`security_opt: [no-new-privileges:true]`；`default` 网络 `internal: true`；只有入口服务额外接入 `lf-edge-<envId>`（external）并带别名 `lf-<envId>`。
- 出站开关（`compose_preview_hosts.egress`，默认关闭；环境变量配置时为 `AGENTFLOW_COMPOSE_PREVIEW_EGRESS`，`true`/`1`/`yes`/`on` 开启）：关闭时 `default` 网络与仓库声明的网络都 `internal: true`，预览运行期无出站；开启时覆盖文件把它们写成 `internal: false`，之后部署的环境可访问外网（及宿主机网关），edge 网络不受影响（入站路径不变）。开关值由控制面 stamp 到每个 `preview_deploy` 的 `spec.AllowEgress`，所以改开关只在下一次部署生效，已运行的环境需重新部署。出站会削弱隔离，仅建议可信团队按需开启。`PUT /api/runners/{id}/preview-host/egress`（平台管理员，`{"egress": bool}`）。迁移 `migrations/070_compose_preview_egress.sql` 与 PostgreSQL 版，AutoMigrate 也会加。

## 5. 鉴权

共享密钥：控制面 `AGENTFLOW_COMPOSE_PREVIEW_SECRET`，runner `LOOPFORGE_PREVIEW_SECRET`，同值，≥32 字节。

- 票据 ticket：`b64url(envId "|" expUnix "|" nonce16B) "." b64url(HMAC-SHA256(secret, "ticket|" + payload))`，有效期 120 秒，一次性（verifier 记 nonce 至过期）。
- Cookie `lf_pv`：`b64url(envId "|" expUnix) "." b64url(HMAC-SHA256(secret, "cookie|" + payload))`，8 小时，`Path=/; HttpOnly; SameSite=Lax`，host-only（不同预览子域互不通用）。
- verify（runner 监听 `LOOPFORGE_PREVIEW_AUTH_ADDR`，空则不启动；Caddy 调用 `GET /verify?env=<envId>`，带 `X-Forwarded-Uri`）：
  1. cookie 有效且 envId 匹配 → 200，记录最后访问时间；
  2. 否则 `X-Forwarded-Uri` 里有 `__lf=<ticket>` 且票据有效、envId 匹配、未用过 → 302 到去掉 `__lf` 的 URI + Set-Cookie；
  3. 其余 → 401。
- 签发：`POST /api/preview-envs/:id/ticket`，要求调用者对该环境所属项目有读权限，返回 `{url}`（`<baseUrl>/?__lf=<ticket>`）。
- 公开访问开关（`compose_preview_hosts.public_access`，默认开启；环境变量配置时为 `AGENTFLOW_COMPOSE_PREVIEW_PUBLIC`，`false`/`0`/`no`/`off` 关闭）：开启时 verify 对已拿到密钥的预览主机上的所有请求返回 200（仍记录最后访问时间），持票据的请求照常换 cookie。Caddy 路由不变，切换无需重新部署。runner 从心跳响应的 `previewPublic` 得知开关（只发给当前预览主机），变化后立即补发心跳并上报 `previewHost.publicAccess`；控制面只有在主机上报已生效后，列表才返回 `public: true`、`POST .../ticket` 才返回不带票据的 `{url, public: true}`，旧 runner 不上报因而继续走票据。切换不改 `version` 与密钥。`PUT /api/runners/{id}/preview-host/public`（平台管理员，`{"public": bool}`）。迁移 `migrations/069_compose_preview_public_access.sql` 与 PostgreSQL 版，AutoMigrate 也会加。
- 应用自身登录（如 merchant-hub）在网关之后，互不影响。平台不了解应用的登录体系：登录账号放在项目凭据里，项目把需要告诉验收人的变量设为成员可见（§11）。

## 6. Runner 动作

域常量：`RunnerTaskActionPreviewDeploy = "preview_deploy"`、`RunnerTaskActionPreviewTeardown = "preview_teardown"`，新增 `RunnerVersionComposePreview`（下一个 runner 版本），旧 runner 被调度时给出可读的升级提示。

`RunnerTask.Preview *RunnerPreviewSpec`：`EnvID`、`ComposeFile`（相对仓库根，控制面下发提交里实际存在的文件；为空或为默认值时 runner 依次找 `.loopool/preview/compose.yaml`、`.loopforge/preview/compose.yaml`）、`Host`（URL 的 host，不含端口）、`Env map[string]string`（注入的插值变量）、`Ref`（分支）、`SHA`。仓库与 git 凭据复用 `Invocation.Repositories` / `GitHTTPUserID` / `GitSSHUserID`，与 `align_baseline` 相同。

runner 配置：`LOOPFORGE_PREVIEW_ROOT`（默认 `/srv/lfpreview`）、`LOOPFORGE_PREVIEW_CADDY`（Caddy 容器名，默认 `lf-caddy`）、`LOOPFORGE_PREVIEW_AUTH_ADDR`、`LOOPFORGE_PREVIEW_SECRET`、`LOOPFORGE_PREVIEW_AUTH_UPSTREAM`（写进 Caddy 路由的 verify 地址，默认 `host.docker.internal:9001`）。

preview_deploy：
1. 同一 envId 已是 ready 且 SHA 相同 → 直接成功（no-op）。
2. 用下发的凭据把仓库检出到 `<root>/previews/<envId>/src` 的指定 SHA（浅克隆或 fetch 该 SHA）。
3. 校验（§4）→ 写覆盖文件 → 确保 `lf-edge-<envId>`（`--internal`，标签 `lf.preview=<envId>`）存在且 Caddy 已接入。
4. `docker compose -p lf-<envId> -f <compose> -f <override> up -d --build --remove-orphans --wait --wait-timeout 600`，`DOCKER_BUILDKIT=1`。
5. 写 Caddy 路由并 `caddy reload`；路由内容：`http://<host> { forward_auth <authUpstream> { uri /verify?env=<envId> } reverse_proxy lf-<envId>:<port> }`。
6. 结果 JSON 写入 `Result`：`{status, sha, seconds, logsTail}`；失败时 `Error` 带校验错误或 compose 输出末尾，并附 `docker compose logs --tail 80`。

preview_teardown：`down -v --remove-orphans --rmi local`、删路由并 reload、断开并删除 edge 网络、删目录；结果报告按标签统计的残留容器/卷/网络数（应为 0）。幂等：环境不存在也算成功。

预览主机一次性安装的 Caddy 边缘栈放在 `deploy/preview-edge/`（compose + Caddyfile + README），Caddy 需 `extra_hosts: host.docker.internal:host-gateway`，`admin localhost:2019`，`auto_https off`，未知 Host 返回 404。

## 7. 控制面

- 配置：「执行机器」页设为预览主机（§9），或 `AGENTFLOW_COMPOSE_PREVIEW_RUNNER_ID`、`AGENTFLOW_COMPOSE_PREVIEW_BASE_URL`、`AGENTFLOW_COMPOSE_PREVIEW_SECRET`（任一设置时以环境变量为准）。缺任一项则功能关闭，compose 预览节点直接失败并说明缺什么。
- 数据：`PreviewsRepo` 新增 `preview_environments` 表：`id`(envId)、`project_id`、`issue_id`、`repository_id`、`runner_id`、`last_run_id`、`branch`、`sha`、`status`(deploying/ready/failed/destroying/destroyed)、`url`、`admin_password`、`last_error`、`deployed_at`、`destroyed_at`、`created_at`、`updated_at`。按仓库约定补 `migrations/NNN_*.sql`。
- LOOP 接入：`PreviewContract.Kind` 新增 `compose`（可选 `composeFile`）。启用后，复用现有合成预览节点的插入位置，节点执行改为：对 run 绑定的每个含 compose 文件的仓库，确保工作分支当前提交已推到远端，然后派发 `preview_deploy` 并等待；全部成功 → 节点成功并把 URL 写入节点输出；任一失败 → 节点失败（可重试）。仓库里没有 compose 文件 → 跳过该仓库并在日志说明。
- 销毁触发：需求 MR 合并或关闭（`tracker/mr_delivery_sync.go` 观察到状态变化时）、需求转为 done/cancelled/closed、手动 `DELETE /api/preview-envs/:id`。销毁走 `preview_teardown`，成功后标记 destroyed。
- API（写进 OpenAPI，handler 新建 `previewEnvHandlers`）：`GET /api/runs/:id/preview-envs`、`GET /api/issues/:id/preview-envs`、`POST /api/preview-envs/:id/ticket`、`DELETE /api/preview-envs/:id`。
- Studio：run 详情与需求详情里显示预览环境卡片（状态、SHA、访问说明（§11）、「打开预览」按钮 → ticket → 新标签页打开）。

## 8. 实测数据（PoC）

merchant-hub：冷构建约 7 分钟，改前端后约 3.5 分钟，无改动重部署约 30 秒，同 SHA no-op 即时；空闲内存约 9 MB/容器。老内核（3.10）上 alpine + pnpm 11 的 SQLite 写入被默认 seccomp 拒绝，仓库 Dockerfile 需用 glibc 基础镜像。

## 9. 预览主机接入（--preview-host）

目标：接入一台预览主机只需三步——「执行机器」页勾选「作为预览主机」复制接入命令、在主机上执行、在列表里点「设为预览主机」。§6 的手工方式（自己起 Caddy、手配 AUTH_ADDR 与密钥）保留为附录（`deploy/preview-edge/README.md`）。

runner（`--preview-host` 或 `LOOPFORGE_PREVIEW_HOST=1`；安装脚本 `--preview-host` 把 `-preview-host` 写进服务启动参数，`LOOPFORGE_PREVIEW_*` 写进服务环境）：

1. 默认值：`ROOT=/srv/lfpreview`；`AUTH_ADDR=<docker bridge 网关>:<AUTH_UPSTREAM 的端口，默认 9001>`，网关取 `docker network inspect bridge` 的 IPv4 Gateway，读不到则报错退出；`AUTH_UPSTREAM=host.docker.internal:9001`；`LOOPFORGE_PREVIEW_EDGE_PORT` 默认 8088。显式设置的变量都优先。
2. 边缘栈：`deploy/preview-edge/{compose.yaml,Caddyfile}` 经 `go:embed` 编进 runner，启动时原地写到 `<root>/edge/`，执行 `docker compose -p lf-preview-edge -f <root>/edge/compose.yaml up -d`（带 `LOOPFORGE_PREVIEW_ROOT`、`LF_PREVIEW_EDGE_PORT`）。compose 对未变化的配置不重建；Caddyfile 变化时 `caddy reload`；已有一个不是由它启动（compose working_dir 不同）的 `lf-caddy` 在运行时直接沿用。之后 `lf-caddy` 仍未运行则带 `docker logs` 报错退出。
3. 密钥：未设置 `LOOPFORGE_PREVIEW_SECRET` 时 verify 照常绑定（端口冲突仍在启动时失败），在拿到密钥前对所有请求返回 503；心跳响应的 `previewConfigVersion` 变化时调用 `GET /runners/self/preview-config`（runner 会话鉴权）取密钥并原子替换，版本为 0 时丢弃密钥。被调度到 `preview_deploy` 而尚未拿到密钥时先强制拉取一次，仍没有则任务失败并说明。显式设置的密钥不拉取、不轮换。
4. 心跳 `previewHost`：`hostIp`（主出口 IPv4）、`edgePort`、`caddyRunning`、`verify`（listening/waiting）、`configVersion`、`error`；控制面存入 `runners.preview_host`（JSON），runner 不再上报时清空。

控制面：

- 存储：`PreviewsRepo` 的 `compose_preview_hosts` 单行表（id `default`）：`runner_id`、`base_url`、`secret`、`version`（只增不减）、`updated_by`。迁移 `migrations/047_compose_preview_host.sql` 与 PostgreSQL 版，AutoMigrate 也会建。
- 读取：`Engine.ComposePreview()` 是唯一入口。任一 `AGENTFLOW_COMPOSE_PREVIEW_*` 设置时以环境变量为准（版本取密钥的 HMAC 摘要，跨实例一致且不泄露密钥），否则读库。都没有时节点失败，提示「在执行机器页把一台以 --preview-host 接入的执行机器设为预览主机」。
- API（平台管理员写，登录用户读）：`GET /api/preview-host`（不含密钥，只返回 `secretSet`）、`PUT /api/runners/{id}/preview-host`（`baseUrl` 可选，默认同一台机器的现值，否则由上报的 hostIp/edgePort 生成 `http://{id}.<短横线 IP>.sslip.io:<port>`；换一台机器时用 crypto/rand 生成新的 32 字节密钥）、`DELETE /api/runners/{id}/preview-host`、`POST /api/runners/{id}/preview-host/rotate-secret`。runner 版本低于 0.14.2 拒绝；环境变量生效时写接口返回 409。每次变更版本加一。密钥只出现在 `/runners/self/preview-config` 对当前预览主机的响应里。
- Studio：接入命令区「作为预览主机」勾选追加 `--preview-host`；以 `--preview-host` 接入或当前为预览主机的机器卡片显示边缘状态与访问地址模板，平台管理员可「设为预览主机」「取消预览主机」「轮换密钥」并就地修改模板。
- 换主机：部署 claim（`ClaimPreviewEnvironmentDeploy`）拒绝 `runner_id` 不同且未 destroyed 的记录（`ErrPreviewEnvOnOtherRunner`）；引擎的共用 claim 先向记录里的旧 runner 同步派发 `preview_teardown`，成功后再在新主机 claim。旧 runner 离线、未注册或销毁失败时部署失败，提示「旧预览主机 X 上的环境尚未清理」，不改写 `runner_id`。
- 清理任务不再要求已设置预览主机：teardown 一律派发到记录里的 `runner_id`，取消预览主机后已结束需求的环境照常回收。
- 显式密钥：心跳 `secretSource=explicit` 的 runner 不能设为预览主机（409）。卡片在上报的 `configVersion` 落后时显示「密钥未同步」。
- 轮换宽限（`previewenv.RotationGrace` = 2 分钟）：轮换时旧密钥存入 `compose_preview_hosts.previous_secret`/`previous_until`，宽限期后由清理循环清空。签票据时若主机上报的 `configVersion` 落后，宽限期内用旧密钥签，否则返回 503「预览主机正在同步新密钥，请约 1 分钟后再试」（首次设置时）。runner 换上新密钥后立即补发一次心跳，并在宽限期内同时接受旧密钥签的 cookie；票据只认新密钥。宽限模式下旧密钥最长约「一次心跳 + 2 分钟」仍可用。
- 立即轮换（`POST .../rotate-secret?immediate=1` 或 body `{"immediate":true}`，页面「密钥疑似泄露，立即失效」）：不保留旧密钥；`/runners/self/preview-config` 返回 `grace:false`，runner 换钥时不给旧 cookie 宽限。runner 同步前（最长约一次心跳）签票据返回 503。
- runner 沿用非自管 `lf-caddy` 时校验其 `/etc/caddy/routes` 挂载源等于 `<root>/caddy/routes`，不一致报错退出。
- 平台管理员在执行机器页也能看到并管理他人绑定的预览主机（其余控件只读）；非管理员看不到边缘错误文本。

## 10. 项目凭据注入（一期、二期已实施）

目标：配置不进仓库。用户在发布预览时选一份项目凭据，runner 把它写成 env 文件注入预览的容器，同时作为 compose 插值变量。本期只覆盖对话发布（面板与 Main Bot），LOOP「部署预览环境」节点放二期（§10.11）。

### 10.1 原则

- **单选。** 一个预览最多注入一份凭据，用户只管理一份。
- **用哪份由用户决定。** 选择保存在对话上，只有对话发起人能改；Main Bot 只能使用已选的那份，不能更换，也没有写入选择的工具。这与对话绑定沙箱凭据（`PUT /api/assistant/sessions/:id/project-credentials` 不在 MCP 清单里）一致。
- **明文不入库、不进任务。** 任务只带凭据 ID，runner 领取时由控制面解析，值不写入 runner task。
- **边界说明。** 预览运行的是工作分支的代码，能改分支的人（包括 agent）都能间接读到注入的值；能在预览主机上 `docker inspect` 的人能看到所有容器的环境。选择器上固定提示「只选择给预览准备的测试凭据」。

### 10.2 凭据类型 `env-file`

新增 `ProjectCredentialEnvFile = "env-file"`，表示一整份 dotenv。类型描述的是形状，沙箱同样可以使用。

- 变量数不设上限，只受 `ProjectCredentialEnvLimit`（64 KiB，变量名加值合计）限制。
- 创建时粘贴 dotenv 文本，后端解析成变量；之后编辑页列出变量名，值只写不回显：可逐个修改、新增、删除，也可整份重新粘贴覆盖。不提供下载或部分回显，保持凭据只写的约定。
- dotenv 解析规则（与 Compose 的 dotenv 写法兼容的子集，不做变量替换）：
  - 每行一条 `KEY=VALUE`；空行和以 `#` 开头的行忽略；允许 `export ` 前缀；`KEY` 两侧空白去掉；值取第一个 `=` 之后的全部内容。
  - 无引号的值：去掉两端空白，` #`（空白后跟 `#`）及之后视为行内注释。
  - 单引号值：去掉引号，内容原样。双引号值：去掉引号，只处理 `\"` 与 `\\` 两种转义。
  - `${X}`、`$X` 一律按字面保存，不展开。
  - 同名变量重复、行无法解析时整份拒绝，并指出行号。
- 变量名只校验语法（`^[A-Za-z_][A-Za-z0-9_]{0,127}$`），不套用沙箱保留名单；`LF_PREVIEW_ID` 由平台占用，拒绝（§11 起 `PREVIEW_ADMIN_PASSWORD` 不再保留）。
- 值为单行，不能含换行或 NUL；多行内容（PEM 等）先 base64。
- 沙箱保留名改在**绑定沙箱时**检查：`env-file` 凭据被选为对话或 LOOP 的沙箱凭据时，含保留名（`ValidateProjectCredentialVariable`）则拒绝绑定并指出变量。解析侧同理：沙箱路径的 `projectCredentialEnvironment` 保持现有校验，预览路径用只校验语法与平台占用名的版本（§10.7）。
- 存储沿用 `project_credentials`：值加密后存 map，`Variables` 存变量名列表。

### 10.3 选择与授权

- 选择保存在对话上：`assistant_sessions.preview_credential_id`，空表示不注入。新对话默认不注入。
- 只有对话发起人能修改（`AssistantSession(user.ID, id)` 已按发起人取会话）。条件：`sessionSupportsProjectCredentials(session)`、会话属于某个项目、`use, _ := domain.ProjectCredentialAccess(project, 发起人, ...)` 为真、凭据属于该项目且未停用。
- 写入只走专用 setter（与 `SetAssistantSessionProjectCredentials` 同样经 `updateAssistantWorkspaceSettings`）。通用会话保存（`AssistantRepo` 保存会话的路径，现有代码在那里保留 `ProjectCredentialIDs = old.ProjectCredentialIDs`）同样保留 `PreviewCredentialID = old.PreviewCredentialID`，客户端保存会话不能改它。
- 会话的 `ProjectID` 变化时清空 `preview_credential_id`。发布时也再校验一次凭据属于会话当前的项目。
- 发布时（`deployConversation`）读取会话上的选择。请求人可以不是发起人（项目写权限即可发布），此时沿用发起人的选择，但按**请求人**的使用权校验；无权时整次发布返回 403「你无权使用本对话选定的预览凭据『X』」。环境记录 `deployed_by` 写请求人，卡片上可见。
- Main Bot 调用 `preview_envs_deploy` 与面板发布走同一路径，没有凭据参数。

### 10.4 数据与迁移

| 位置 | 新增 | 说明 |
| --- | --- | --- |
| `assistant_sessions` | `preview_credential_id` VARCHAR(64) 默认 `''` | 对话的预览凭据选择 |
| `preview_environments` | `credential_id` VARCHAR(64) 默认 `''`、`deployed_by` BIGINT 默认 0 | 本次部署注入的凭据与发起人。`ClaimPreviewEnvironmentDeploy` 现有的 UPDATE 已写 `claim_nonce`、`branch` 等列，两列加进同一条语句，与 nonce 原子写入；对话与 LOOP 两条路径都经 `claimComposePreview` 调用它 |
| `runners.preview_host`（JSON） | `RunnerPreviewHost.EnvFileRaw bool` | 能力探测结果（§10.8），存在现有 JSON 列里，不需要迁移 |
| `domain` | `RunnerVersionPreviewCredentials = "0.17.1"` | 当前最高为 `RunnerVersionUpstreamV045Sync = "0.17.0"`；实施时若已有更高版本则顺延 |

`project_credentials.kind` 接受新值 `env-file`，不改表结构。迁移 `migrations/071_preview_credentials.sql` 与 `migrations/postgres/071_preview_credentials.sql`，AutoMigrate 也会补列。

### 10.5 HTTP API

| 接口 | 变更 |
| --- | --- |
| `PUT /api/assistant/sessions/:id/preview-credential` | 新增，挂在 `assistantHandlers`。`{"credentialId": "..."}`，空串清除。仅对话发起人；校验见 §10.3。不进 MCP 清单 |
| `POST /api/assistant/sessions/:id/preview-envs` | 请求体不变；按 §10.3 读取并校验会话选择 |
| `GET /api/assistant/sessions/:id/preview-envs` | 顶层增加 `previewCredential: {id, name, kind, variables} \| null`；每个环境增加 `credential: {id, name, variables} \| null`（凭据已删除时 `name` 为「已删除的凭据」）、`deployedBy: {id, name}`、`credentialStale: bool` |
| `GET /api/runs/:id/preview-envs`、`GET /api/issues/:id/preview-envs` | 每个环境增加 `credential`、`deployedBy`、`credentialStale` |
| `POST/PUT /api/projects/:id/credentials` | 接受 `kind: "env-file"`；`fields` 不限个数，另可传 `dotenv` 文本整份覆盖 |

`credentialStale` 为真的情况：会话选择与环境的 `credential_id` 不同，或凭据 `UpdatedAt` 晚于环境 `deployed_at`。所有接口都不返回凭据值。OpenAPI 同步更新。

### 10.6 对话能力（Main Bot）

- `preview_envs_deploy` 描述补充：发布时注入对话选定的预览凭据（可能没有）；凭据变量会进入容器的环境，并可在 compose 中用 `${VAR}` 插值，必需变量写 `${VAR:?缺少 VAR}`；不要把值写进仓库、日志或页面；用户要换凭据时，请他在「预览」面板切换。
- `preview_envs_list` 返回 `previewCredential` 与每个环境的 `credential` 元数据，agent 据此写对变量名、判断是否需要 `x-loopool-preview.credentials`。
- 系统提示：现有 `sessionProjectCredentialContext` 只描述沙箱凭据（`ProjectCredentialIDs`）。在它旁边新增一行独立的「预览凭据：X，变量 A、B、…（共 N 个，只注入预览容器，不在工作区进程环境里）」，按同样的 observation 方式在选择或凭据变化时提示 agent。变量多时只列前 50 个。

### 10.7 下发与领取

控制面：

- `completeComposePreview`（`internal/engine/compose_preview.go`，构造 `preview_deploy` 任务处）把环境的 `credential_id` 放进 `task.ProjectCredentialIDs`（单元素）。`Preview.Env` 只放 `LF_PREVIEW_ID`（§11 前还有 `PREVIEW_ADMIN_PASSWORD`）。
- 领取循环（`internal/httpapi/runners.go`，`ClaimRunnerTask` 之后）现在在 `task.Sandbox == nil` 时直接返回，预览任务都走这条。新分支放在这个提前返回**之前**：`task.Action == preview_deploy && len(task.ProjectCredentialIDs) > 0` 时调用新增的 `Engine.ResolvePreviewCredentialEnv(ctx, task, runner)`（与现有 `Engine.ResolveRunProjectCredentialEnv` 同层），结果填入不入库的 `task.ProjectCredentialEnv`，同时填入不入库的 `task.ProjectCredentialKind`（供 runner 选择脱敏规则）。失败时与现有分支一样 `CompleteRunnerTask(..., RunnerTaskFailed, ...)` 后 `continue`。校验：
  1. 按 `task.Preview.EnvID` 取环境，状态为 `deploying`，`runner_id == runner.ID`，`credential_id` 与任务一致；
  2. 用 `deployed_by` 复核 `use, _ := domain.ProjectCredentialAccess(...)`；
  3. 凭据存在、属于环境的项目、未停用；
  4. runner 版本不低于 `RunnerVersionPreviewCredentials`，且心跳 `previewHost.envFileRaw` 为真（§10.8）；
  5. 只校验变量名语法与平台占用名。
  错误信息要能直接看懂，例如「凭据『北包包』已停用」「本次发布选定的凭据已删除，请在预览面板重新选择」「发布人 X 已无权使用项目凭据」「执行机器需升级至 0.17.1」。

### 10.8 runner 注入

`previewDeploy` 中的顺序：

1. **插值变量先就位。** 计算 `env := previewComposeEnv(...)` 时（在 `docker compose config` 之前）就把凭据合并进 `extra`，顺序为凭据、`spec.Env`、`LF_PREVIEW_ID`，平台变量最后写入。这样 `config` 校验和 `up` 看到的插值结果一致。插值不会二次展开值里的 `$`（本机 Compose v5.5.1 实测：`A='pa$$wo$rd${HOME}'` 经 `${A}` 插值后原样保留）。
2. **元数据。** `validatePreviewCompose` 读取 `x-loopool-preview.credentials`（可选，服务名列表）。不写时注入所有服务；写了不存在的服务名按校验失败处理，和其他校验错误一起报告。用途是避开变量与镜像自身配置冲突（如 `PORT`、`PGDATA` 进了不该进的容器）。
3. **写文件。** 校验通过后写 `<root>/previews/<envId>/secrets/preview.env`，目录 0700、文件 0600，位于 `src/` 之外（不受 `git clean -ffdx` 影响，仓库无法引用）。每行 `KEY=VALUE`，按变量名排序。compose 由 runner 在预览主机上直接执行，绝对路径可以解析。
4. **override。** `previewComposeOverride` 给目标服务追加 `env_file: [{path: <绝对路径>, required: true, format: raw}]`。`raw` 让值原样进入容器，不解析 `$` 与引号（本机 Compose v5.5.1 实测：`A=x$y"q` 原样保留）。compose 合并多个文件时 `env_file` 是追加的：仓库已声明的 `env_file` 在前，凭据文件在后，同名变量以凭据为准。
5. **优先级约定。** compose 中 `environment:` 优先于任何 `env_file`。想让凭据覆盖默认值写 `FOO: ${FOO:-bar}`；只靠凭据提供的变量不要写进 `environment:`。写进 `.loopool/preview/README.md`。
6. **删除文件。** 创建 `secrets/` 后立即 `defer` 删除，任何返回路径（包括提前失败）都会执行，晚于 `previewContainerReport`。容器重启用 Docker 保存的配置，teardown 只用 `-p`（`preview_env.go` 的 `down`），都不需要该文件。
7. **变更检测。** `previewState` 增加 `EnvDigest`：未选凭据时为空串；选了凭据时为 `HMAC-SHA256(预览密钥, 排序后的 KEY=VALUE + 目标服务列表)`，只存摘要。`previewDeployUnchanged` 一并比较：旧 `state.json` 没有该字段，读作空串，与未选凭据的部署一致，不会引发多余重建。换凭据、改值或改服务列表都会执行 `up`，compose 按配置哈希重建对应容器。轮换预览密钥会让下一次同 SHA 的发布不再 no-op，多一次 `up`，可以接受。
8. **脱敏。** runner 上报的所有文本（`Error`、`LogsTail`，包括 `docker compose config` 失败、校验失败、`up` 输出末尾）都先用凭据值替换为 `[redacted]`，复用 `projectCredentialRedactor`；`state.json` 不含错误文本。`task.ProjectCredentialKind == env-file` 时只脱敏长度至少 6 的值（短值如 `1`、`dev` 视为普通配置，避免日志无法阅读），实现为传给 redactor 前先过滤 map；其他类型保持现状。控制面 `redactPreviewPassword` 保留。
9. **能力探测。** runner 以 `--preview-host` 启动时，对一个临时 compose 文件执行 `docker compose config` 验证 `env_file.format: raw` 可用，结果经心跳 `previewHost.envFileRaw` 上报。不可用时，选了凭据的部署在领取时失败，提示升级 Docker Compose；不退回默认格式。未选凭据的部署不受影响。

### 10.9 Studio（`PreviewEnvsPanel.jsx`、凭据管理页）

- 面板工具栏：「发布预览」旁加单选下拉「凭据：北包包 ▾」，选项为「不注入凭据」与项目内可用凭据（显示变量数，停用的置灰），切换即调用 `PUT .../preview-credential` 保存。仅对话发起人可改，其他人只读显示当前选择。会话不属于项目时不显示；项目没有凭据时下拉里只有「去凭据管理」。
- 下拉底部固定提示「只选择给预览准备的测试凭据」；预览主机关闭出站且已选凭据时，再提示「出站关闭时，容器无法访问外部服务」。
- 环境卡片增加「凭据：北包包 · 由 X 发布」一行；`credentialStale` 时显示「凭据已变更，重新发布后生效」。
- 凭据管理页：类型增加「环境变量文件」，编辑区为 dotenv 文本框（新建或整份覆盖，解析错误指出行号）加变量名列表（逐个修改、删除），右侧预览显示变量总数与前若干个变量名。说明区注明「短于 6 个字符的值不会在日志中脱敏」。

### 10.10 边界与失败

| 场景 | 行为 |
| --- | --- |
| 切换凭据、改为不注入、轮换凭据值 | 不自动重新部署，卡片提示重新发布 |
| 发布后、runner 领取前，发起人切换了选择 | 本次部署按 claim 时写入环境的 `credential_id` 执行，卡片随后显示「凭据已变更」 |
| 凭据被删除或停用 | 已运行的环境不受影响；下次部署在领取时失败并给出提示 |
| 发布人失去项目权限 | 已运行的环境保留到销毁；重新部署由有权限的人发起 |
| 会话改挂到别的项目 | 清空预览凭据选择 |
| 变量合计超过 64 KiB | 保存凭据时拒绝 |
| 更换预览主机 | 迁移流程不变，新主机部署时重新解析 |
| teardown | 不需要凭据 |
| LOOP 与对话部署到同一环境（同一需求 × 仓库） | 以最后一次部署为准，卡片显示实际注入的凭据 |
| 旧 runner、未升级的控制面 | 未选凭据时行为不变；选了凭据而 runner 过旧时领取失败并提示升级 |

### 10.11 二期

- LOOP「部署预览环境」节点：`PreviewContract.CredentialID`，设计器单选，按 run 责任人身份解析（参照 `ResolveRunProjectCredentialEnv`），与沙箱凭据 `WorkflowSnapshot.ProjectCredentialIDs` 相互独立。

### 10.12 实施顺序与测试

1. 凭据类型 `env-file`：domain 校验、dotenv 解析、沙箱绑定时的保留名检查。
2. 数据层：迁移 071；`AssistantRepo` 的专用 setter、通用保存保留字段、改项目时清空；`PreviewsRepo` 的 `ClaimPreviewEnvironmentDeploy` 写 `credential_id`/`deployed_by`。
3. 控制面：`PUT .../preview-credential`、发布校验、`ResolvePreviewCredentialEnv`、领取分支、版本与能力门槛、列表字段。
4. runner：插值合并、元数据 `credentials`、env 文件与 override、`defer` 删除、`EnvDigest`、脱敏、能力探测。
5. 对话：工具描述、系统提示。
6. Studio：面板下拉与卡片、凭据管理页。
7. 测试：
   - 非发起人不能改选择；客户端保存会话不能改 `preview_credential_id`；改项目后选择被清空；
   - 无使用权的请求人发布返回 403；发布后移出项目，领取失败；
   - runner task 入库内容不含凭据值（参照 `internal/repo/preview_envs_test.go` 的入库往返测试）；
   - 凭据不能覆盖 `LF_PREVIEW_ID`；
   - override 的 `env_file` 只加在目标服务上；`format: raw` 值原样进入容器；仓库已有 `env_file` 时同名变量以凭据为准（`preview_docker_test.go` 集成测试）；
   - 换凭据或改值后同一 SHA 会重新部署；旧 `state.json` 在未选凭据时仍是 no-op；部署结束（含失败）后 `secrets/` 不存在；
   - `config` 失败、校验失败、`up` 失败三条路径上报的文本都已脱敏；长度 ≥ 6 的值被脱敏，短值保留；
   - dotenv 解析：`export`、行内注释、单双引号、`$` 字面量、重复键与错误行号；
   - `env-file` 凭据含 `PATH` 时可用于预览、绑定沙箱时被拒绝。

### 10.13 实施记录（与上文的差异）

- **插值过滤。** 凭据变量进入 compose 进程环境前，去掉会改变 docker/compose 自身行为的名字：`PATH`、`HOME`、`USER`、`TMPDIR`、`XDG_RUNTIME_DIR` 与 `DOCKER_*`、`COMPOSE_*`、`BUILDKIT_*`、`BUILDX_*`。这些变量仍写进 env 文件、进入容器。
- **不注入 `PATH`、`HOME`。** 本地端到端验证时，凭据里的 `PATH=/opt/evil` 覆盖了镜像的 `PATH`，`web` 容器连 `sh` 都找不到（exit 127），报错看不出原因。runner 写 env 文件前去掉这两个变量（插值本来就不带），凭据里仍可保存；确需修改的服务在 compose 的 `environment:` 里写。
- **平台变量双重保护。** 控制面保存与解析时拒绝 `LF_PREVIEW_ID`；runner 另在写 env 文件前去掉它们，旧数据也不会把伪造值带进容器。
- **摘要密钥。** `EnvDigest` 用预览主机本地的 `<root>/env-digest.key`（首次部署时生成，0600）做 HMAC，不用预览密钥：轮换密钥不会让同 SHA 发布失去 no-op，手工配置、没有平台密钥的主机也能用。摘要只算 `KEY=VALUE`：注入服务列表来自该 SHA 的 compose 文件，SHA 不变它就不变。
- **能力门槛。** `--preview-host` 的主机由心跳 `previewHost.envFileRaw` 判断，控制面在发布和领取时拒绝；手工配置的主机不上报该字段，由 runner 在部署时自行探测并失败说明。
- **错误码。** 发布时凭据已删除或停用返回 409，请求人无使用权返回 403，两者都带 `code: preview_credential`。
- **系统提示。** 预览凭据说明每轮都附一行（名称与变量名），不走沙箱凭据的 observation 对比：它只能在面板里改，每轮重述最简单。
- **发布人字段。** §10.5 的 `deployedBy: {id, name}` 实现为平铺的 `deployedById`、`deployedByName`。
- **编辑 env-file 凭据。** 编辑时粘贴 dotenv 会替换全部变量与值；不粘贴则逐个修改、新增、删除变量。
- **测试。** `internal/domain/project_credential_envfile_test.go`（dotenv 解析、类型校验、版本门槛）、`internal/httpapi/preview_env_credentials_test.go`（选择权限、会话保存保留、改项目清空、发布校验、领取解析与失败分支、任务入库不含值、沙箱绑定拒绝保留名）、`internal/runner/preview_credentials_test.go`（插值合并、env 文件权限与清理、脱敏门槛、服务列表校验、override、摘要、本机 Compose 合并结果）、`preview_docker_test.go` 集成测试（真实容器里的值、同凭据 no-op、部署后无 env 文件）、`chatbot/tests/preview-envs-panel.test.jsx`（下拉选择、只读、卡片与过期提示）。

### 10.14 二期：LOOP「部署演示环境」节点（已实施）

- `PreviewContract.CredentialID`（`preview.credentialId`，仅 compose）：节点抽屉里单选一份项目凭据，作用于本次部署的所有仓库，与沙箱凭据 `projectCredentialIds` 是两个字段。
- 保存、恢复版本、发布时校验（`validateWorkflowPreviewCredential`）：仅项目 LOOP，保存人对项目凭据有使用权，凭据属于该项目且未停用；复制模板时清空。
- 运行时（`Engine.LoopPreviewCredential`）在推送前检查：凭据仍存在且未停用、run 责任人有使用权、演示主机支持注入。任一不满足节点失败，不退回「不注入」。之后与对话共用 claim（`credential_id`、`deployed_by` = 责任人）、领取时解析与 runner 注入。
- 已知边界：Main Bot 以用户身份调用 `workflows_save` 时同样能设置该字段，与沙箱凭据现状一致；需要限制时应给工具来源的请求加统一标记，另行处理。

## 11. 访问方式重构（#115，已实施）

平台对仓库只承诺三件事：compose 约定、网关准入、注入的环境变量（`LF_PREVIEW_ID` 与项目凭据）。应用怎么登录由仓库和项目决定，平台不推断，也不显示它不知道的账号。

- **删除 `PREVIEW_ADMIN_PASSWORD`。** 它和 compose 演示环境一起加入，按 merchant-hub 的管理员登录设计，只对专门读取它的仓库有意义；其他仓库的卡片上显示的是一个应用不认识的账号（固定用户名 `preview`）。平台不再生成、注入、保存它（`preview_environments.admin_password` 由迁移 076 删除），列表去掉 `adminPassword` 与 `adminUser`，也不再把它列为保留变量名，项目可以自己用这个名字。
- **凭据对所有部署生效。** 仓库多一项「演示环境凭据」（`Repository.previewCredentialId`，在仓库 payload 里，无 DDL）。注入顺序：部署自己的选择（对话「演示」面板选定的凭据、LOOP 步骤的 `preview.credentialId`）优先；没有时用每个仓库的默认；都没有则不注入。对话的选择分三种：`""` 仓库默认（新对话的默认值）、`none` 不注入、凭据 ID。仓库默认和其他选择一样在部署前按部署人校验（凭据存在、未停用、部署人有使用权、演示主机支持），不满足时这个仓库部署失败并说明，其余仓库照常部署。仓库换项目时清空默认值。
- **成员可见变量与访问说明。** 凭据的每个变量可设为成员可见（`visible_variables`），并可写一段访问说明（`access_notes`，不超过 2000 字），用 `{{NAME}}` 引用成员可见的变量；保存时拒绝引用不在凭据里或不是成员可见的变量。能编辑凭据的人决定哪些值公开，这与能用凭据部署是两种权限。
- **列表返回 `access` 与 `canOpen`。** 对项目读者，环境带上所注入凭据的 `access`（访问说明拆成文字与变量片段，值为凭据当前值；没有说明时列出全部成员可见变量），以及 `canOpen`（可访问且有读权限，取代原先用 `adminPassword` 判断）。值从凭据实时读取，部署后改过凭据时 `credentialStale` 提示重新部署。只解密成员可见的变量；非读者、平台工具结果（`ToolResultBody` 去掉 `access` 并把其中的值从 `lastError` 里替换为 `***`）、节点输出都不含这些值。节点输出在注入了凭据时写「访问方式见演示环境卡片」。
- **界面。** 卡片的访问区显示 URL 和访问说明，值以掩码显示并带复制按钮；凭据编辑页每个变量有「成员可见」勾选，另有访问说明输入框；仓库设置里选演示环境凭据；对话「演示」面板的凭据下拉多出「仓库默认（仓库：凭据）」和「不注入凭据」。
- **公开访问的提示。** 公开访问开启时网址是唯一的门槛，环境 ID 由需求与仓库算出、重新部署不变，链接只能算半公开。在登录页显示或预填测试账号，意味着拿到链接的人也能登录；演示环境只放测试数据和测试凭据。
- **本仓库。** `.loopool/preview/compose.yaml` 改读凭据里的 `DEMO_ADMIN_PASSWORD`，没有时 `init` 失败并说明。

