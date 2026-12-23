# LoopForge 预览环境

SOP 在人工验收前，由预览主机上的 runner 用本目录的 `compose.yaml` 把 PR 的工作分支构建并部署成一套独立实例，审批人在浏览器里打开它，点一遍界面、调一调 API，再决定是否通过。约定见 compose 预览规格 §4。

## 组成

| 服务 | 作用 |
| --- | --- |
| `postgres` | `postgres:17`（Debian），数据在 named volume `postgres-data` |
| `init` | 一次性，复用 `platform` 镜像：建管理员账号，然后执行 `migrations/postgres/` 的基线扩展与 seed（公共目录 + 体验项目），与 `scripts/dev.sh`、`scripts/install-schema-extensions.sh` 的手动步骤相同，可重复执行；同时生成会话密钥（volume `secrets`，platform 只读挂载）。SQL 清单须与 `scripts/install-schema-extensions.sh` 的 PostgreSQL 分支保持同步 |
| `platform` | 本分支源码构建的平台（入口服务，容器端口 8080）。镜像含 `agentflow` 服务端、`loopforge-account`、psql 客户端与 `/migrations`（`migrations/postgres/`），`init` 与 `platform` 共用该镜像；不含 agent CLI 与 Docker CLI |

`postgres` 与 `platform` 都是 `restart: unless-stopped`，预览主机重启后自动恢复。

镜像由 `Dockerfile` 从仓库根构建，`init` 与 `platform` 共用一个镜像（Debian/glibc 基础镜像，不声明 `VOLUME`，不会产生 `down -v` 删不掉的匿名卷，BuildKit 缓存 npm、Go 模块与编译缓存）。平台代码里没有启动 seed，账号与 seed 全部在 `init` 里显式完成。

## 账号

- 用户名 `admin`，平台管理员；密码来自演示环境凭据里的 `DEMO_ADMIN_PASSWORD`。平台只注入 `LF_PREVIEW_ID`，不替应用生成账号。
- 准备一次：在项目「凭据管理」新建一份凭据，加变量 `DEMO_ADMIN_PASSWORD`（至少 6 位），勾选「成员可见」，访问说明写 `用 admin / {{DEMO_ADMIN_PASSWORD}} 登录`；然后在仓库设置里把它选为「演示环境凭据」。项目成员会在演示环境卡片上看到这段说明，密码以掩码显示，可复制。
- 没有这份凭据时 `init` 直接失败并说明缺少 `DEMO_ADMIN_PASSWORD`。
- 关闭了自助注册（`AGENTFLOW_ALLOW_SIGNUP=false`）；需要别的账号时，管理员可在平台管理里给同事开账号。
- 演示数据：seed 带来「体验项目」（`welcome`，归 `admin`，绑定 `welcome-workflow`）和内置 SOP 模板、角色等公共目录。

## 限制

预览实例只用于界面与 API 验收，不能执行任何 agent 或 SOP 节点：

- 没有 Docker socket、没有沙箱：`AGENTFLOW_EXECUTE_RUNS=false`。SOP run 可以创建，状态显示运行中，但节点停在待执行、不会推进（脚本节点、人工门、预览构建都一样），可以取消。
- 预览网络是 `internal`，运行期没有出站：Main Bot 对话、需求澄清、模型调用、GitHub 连接、TAPD/工蜂同步、通知 Bot 都不可用。
- 定时任务与助手定时 prompt 关闭（`AGENTFLOW_SCHEDULER_ENABLED=false`、`AGENTFLOW_ASSISTANT_TASKS=0`）。
- 镜像只构建 `agentflow` 与 `loopforge-account`，「执行机器」页的 runner 安装包下载不可用。
- 数据库密码固定写在 compose 里，只在预览的内部网络可达；会话密钥每个环境随机生成。
- HTTP、无 HTTPS（`AGENTFLOW_SECURE_COOKIES=false`）。

## 演示环境凭据

仓库设置里的「演示环境凭据」是默认值；LOOP「部署演示环境」步骤或对话「演示」面板另选了凭据时以它们为准。部署时注入：变量写成 env 文件加到每个服务（或 `x-loopool-preview.credentials: [服务名…]` 列出的服务），也可在本文件里用 `${VAR}` 插值。约定：

- 必需的变量写 `${VAR:?缺少 VAR}`，缺了部署直接失败并说明。
- `environment:` 里写死的值优先于 env 文件；想让凭据覆盖默认值，写 `FOO: ${FOO:-默认值}`，只靠凭据提供的变量不要写进 `environment:`。
- 仓库自己的 `env_file` 在前，凭据在后，同名变量以凭据为准。
- 变量会进入所有服务，遇到和镜像自身配置冲突的名字（`PORT`、`PGDATA` 等）时用 `credentials:` 缩小范围。
- `LF_PREVIEW_ID` 总是平台提供的值；凭据里的 `PATH`、`HOME` 不注入，确需修改时在 `environment:` 里写。
- 公开访问开启时，拿到链接的人都能打开演示环境；在登录页显示或预填测试账号，意味着他们也能登录。演示环境只放测试数据和测试凭据。

本目录的 compose 需要凭据里的 `DEMO_ADMIN_PASSWORD`（见「账号」）。

## 本地试跑

不映射端口，在容器内检查：

```bash
export DEMO_ADMIN_PASSWORD=preview-pw-1234   # 至少 6 位，部署时来自演示环境凭据
docker compose -f .loopool/preview/compose.yaml up -d --build --wait

docker compose -f .loopool/preview/compose.yaml exec -T platform \
  curl -fsS http://127.0.0.1:8080/api/health

# 登录要求同源 Origin
docker compose -f .loopool/preview/compose.yaml exec -T platform sh -c '
  curl -fsS -o /dev/null -w "login=%{http_code}\n" \
    -H "Origin: http://127.0.0.1:8080" -H "Content-Type: application/json" \
    -d "{\"login\":\"admin\",\"password\":\"$0\"}" \
    http://127.0.0.1:8080/api/auth/password' "$DEMO_ADMIN_PASSWORD"

docker compose -f .loopool/preview/compose.yaml down -v
# 构建的镜像带自定义 tag，--rmi local 不删它，单独删（预览主机的 teardown 按标签删）
docker image rm lf-preview/loopforge:local
```

想在浏览器里看，临时加一个只用于本机的覆盖文件映射 `8080`（不要提交，预览主机会拒绝 `ports`）。
