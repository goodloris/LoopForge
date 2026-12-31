# Loopool Kiro CLI API Key 池接入（`ksk_` 租约模式）

默认关闭。关闭时 Kiro 节点完全沿用原有行为（复制执行机器/平台的订阅登录数据库，见 `runner-login-refresh.md` 与 `kiro_login_sync.go`）。

开启后，每一轮 `kiro-cli` 调用从外部 Key 池服务（ShiftKey 号池的 Key 池模块）租一把 Kiro 官方 API Key（`ksk_`），只通过子进程环境变量 `KIRO_API_KEY` 传给 `kiro-cli --no-interactive`，不在运行 HOME 里放 `data.sqlite3`（避免已登录会话抢占 `KIRO_API_KEY`）。

## 运行位置

| 运行位置 | 谁向号池领/续/放 | 开关 |
|---|---|---|
| 远程执行机器（runner 守护进程） | runner 守护进程（`executeInvocation`） | runner 进程环境变量 |
| 平台本机节点（cloud mode 的 kiro 节点） | 平台 engine（`runLocalWithOptionalKiroPool`） | 平台服务进程环境变量 |

对话沙箱与终端沙箱仍走原有路径，本模式不介入。由 runner 调度到执行机器上的任务只由 runner 领租约，平台不会重复领。

## 环境变量

| 变量 | 默认 | 说明 |
|---|---|---|
| `LOOPOOL_KEYPOOL` | 关 | `1` / `true` / `on` 开启（runner 与平台进程各自设置） |
| `LOOPOOL_KEYPOOL_URL` | 空 | 号池服务地址，例如 `https://pool.example.internal`（生产必须 HTTPS） |
| `LOOPOOL_KEYPOOL_TOKEN_FILE` | 空 | Key 专用设备令牌的文件路径（权限 `0600`）；只从文件读进进程内存，**绝不放环境变量**，避免子进程和 `ps` 看到 |
| `LOOPOOL_KEYPOOL_FALLBACK` | `wait` | `wait`：领不到 Key 时有限退避等待后让节点失败；`legacy`：当号池明确返回 `keypool_disabled` 或客户端未配齐时退回旧 OAuth 登录复制（前提是该机器仍有可用登录） |
| `LOOPOOL_KEYPOOL_ACQUIRE_WAIT_SECS` | `120` | 单次领取的最大退避等待秒数（0 = 只试一次，主要用于测试） |

## 行为与边界

- **独占**：号池保证一把 Key 同一时刻只租给一个执行者（数据库部分唯一索引 + 客户端在本地到期时刻强停）。
- **会话粘性**：`session_id = runID:nodeID` 传给号池；同一节点未换 Key 时返回 `resume_ok=true` 正常 `--resume-id`；换 Key 且号池未开启跨 Key 续跑时返回 `resume_ok=false`，Loopool 在 `PrepareRemote` 之前清空 `ResumeSessionID` 新开会话（避免拿旧会话 ID 到新 Key 下续跑失败）。
- **模型偏好**：租约响应里的 `model` 是号池按模型偏好实际选中的模型（例如请求 `claude-sonnet-5.5`，号池配置了回退列表且当前 Key 只支持 `claude-haiku-5.5`）。Loopool 会用返回的 `model` 覆盖本次任务下发的模型（runner 的 `Agent`/`Executor` 模型与平台本机的 `ex.Model`），未返回时保持原模型不变；同会话粘性沿用同一 Key 与模型。
- **启动错峰**：租约响应可带 `start_delay_secs`（号池下发的 0~上限随机秒数，上限 300 秒）。`Session.Start` 在领到租约后按它可取消地等待再返回，随后才启动 `kiro-cli`；等待期间被取消会立即释放租约并返回 `context.Canceled`。未配置时该字段为 0，不等待。
- **用量**：流解析把 `turn_credits` 放进 `usage.final` 的 `Attributes["turnCredits"]`；runner 与平台各自汇总本次调用增量并在释放租约时上报（只报 `turn_credits` 不上报会话累计值，防止重复计量）。
- **异常与回退**：
  - 领不到 Key（超时/池子不可达）：按退避等待到 `ACQUIRE_WAIT_SECS`，仍失败则以明确普通错误结束节点（Loopool 对普通节点失败默认标记 `failed`，可在界面重跑该节点）。
  - 运行中租约到期、号池返回 `stop` 或 409：取消子进程 `runCtx`（走既有进程组 SIGTERM→SIGKILL），并把结果改写为 `RunnerTaskFailed`（runner）或普通 error（平台本机），避免被上游当成“人为取消”挂起流水线，也不伪造中断字符串触发无界重跑。
  - 号池短时不可用：已运行的进程继续跑到本地租约到期时刻（默认 1800 秒，需持续续租失败才强停）。

## 灰度建议

1. 先跑号池侧 `scripts/keypool_b00.py` 实测（必须 `required_passed=true`），并在号池「Key 账号」页开启 `keypool_enabled`、录入 Key（勾选关闭超额确认）并创建专用设备令牌（`max_leases` 与 runner `MaxConcurrency` 匹配，灰度期默认 1）。
2. 只在一台 runner 上配置 `LOOPOOL_KEYPOOL=1` 等环境变量并重启 runner，观察 1 周后逐步推广。
3. Key 模式不依赖宿主机登录时，各节点不再共享宿主机单一账号；回退只需把 `LOOPOOL_KEYPOOL` 改回 `0`。
