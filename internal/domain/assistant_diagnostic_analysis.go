package domain

import (
	"agentflow/internal/locale"
	"fmt"
	"strings"
)

// Platform timeline kinds the analysis reads. The session MCP gateway records
// DiagnosticToolsListed for every tools/list it answers, and additionally
// DiagnosticPlatformToolsMissing when that answer had no agentflow__* tool.
const (
	DiagnosticToolsListed          = "mcp.tools_listed"
	DiagnosticPlatformToolsMissing = "mcp.platform_tools_missing"
)

// scheduledPlatformToolsWarning explains why a completed scheduled turn may
// not have done its job: it ran without any platform tool. Empty when the
// gateway listed platform tools at least once, or the evidence was dropped.
func scheduledPlatformToolsWarning(d *AssistantDiagnostics, lang locale.Language) string {
	if d.Source != AssistantSourceScheduled {
		return ""
	}
	listed, missing := 0, 0
	for _, e := range d.Timeline {
		if e.Source != "platform" {
			continue
		}
		switch e.Kind {
		case DiagnosticToolsListed:
			listed++
		case DiagnosticPlatformToolsMissing:
			missing++
		}
	}
	if listed > missing {
		return ""
	}
	if d.Dropped["timeline"] > 0 {
		// The gateway events may be among the dropped ones.
		return ""
	}
	if listed == 0 {
		return lang.Text("定时任务本轮已结束，但平台网关的 tools/list 一次都没有成功返回，模型没有拿到任何 agentflow__* 平台工具；回复里的「无需动作」等结论可能不可信", "The scheduled turn finished, but the platform gateway never answered tools/list, so the model had no agentflow__* platform tools. Conclusions such as \"no action needed\" may be unreliable.")
	}
	return lang.Text("定时任务本轮已结束，但平台网关返回的工具列表里没有 agentflow__* 平台工具，模型可用的平台工具数为 0；回复里的「无需动作」等结论可能不可信", "The scheduled turn finished, but the gateway's tool list had no agentflow__* platform tools, so the model had none. Conclusions such as \"no action needed\" may be unreliable.")
}

// AnalyzeAssistantDiagnostics is deterministic and works on an exported file
// without database access. It separates terminal facts from unknown causes.
func AnalyzeAssistantDiagnostics(d *AssistantDiagnostics, languages ...locale.Language) {
	lang := locale.Chinese
	if len(languages) > 0 {
		lang = languages[0]
	}
	if d == nil || d.Version < 2 {
		return
	}
	a := &AssistantDiagnosticAssessment{Outcome: "undetermined", Summary: lang.Text("现有证据不足以确认失败原因", "The available evidence does not establish the cause.")}
	d.Assessment = a
	d.Coverage = []string{
		lang.Text("采集平台生命周期、CLI 进程状态、原生错误元数据及工具调用状态；内容为脱敏后的有限片段。", "Evidence includes platform lifecycle, CLI process state, native error metadata, and tool status. Excerpts are limited and sanitized."),
		lang.Text("未采集提示词、思考正文、工具参数、成功工具输出、完整 stdout、环境变量或凭证。", "The report omits prompts, reasoning, tool arguments, successful tool output, full stdout, environment variables, and credentials."),
		lang.Text("CLI 未暴露的内部网络等待、死锁或上游账号状态无法从本文件确认。", "The report cannot establish internal network waits, deadlocks, or provider account status withheld by the CLI."),
	}
	requestIDs := map[string]bool{}
	traceIDs := map[string]bool{}
	pending := analyzeDiagnosticTools(d, a, requestIDs, traceIDs, lang)
	hasEarlyError := false
	for i := range d.Attempts {
		attempt := &d.Attempts[i]
		if attempt.CLIVersion == "" {
			a.Unknowns = appendUniqueDiagnostic(a.Unknowns, lang.Text("未采集到 CLI 版本。", "The CLI version was not recorded."))
		}
		if attempt.ExitCode != nil {
			a.Evidence = append(a.Evidence, fmt.Sprintf(lang.Text("调用 %s 的进程退出码为 %d，协议结果为 %s", "Attempt %s exited with code %d. Protocol result: %s."), attempt.ID, *attempt.ExitCode, attempt.Status))
		}
		if attempt.FirstError != nil {
			hasEarlyError = true
			desc := attempt.FirstError.Kind
			if attempt.FirstError.StatusCode > 0 {
				desc = fmt.Sprintf("%s (HTTP %d)", desc, attempt.FirstError.StatusCode)
			}
			if attempt.FirstError.RequestID != "" {
				requestIDs[attempt.FirstError.RequestID] = true
			}
			if attempt.FirstError.TraceID != "" {
				traceIDs[attempt.FirstError.TraceID] = true
			}
			a.Evidence = append(a.Evidence, fmt.Sprintf(lang.Text("调用 %s 首次捕获异常事件：%s", "First captured error event in attempt %s: %s"), attempt.ID, desc))
		}
		if p := attempt.Process; p != nil {
			if p.State == "start_failed" {
				a.Evidence = append(a.Evidence, fmt.Sprintf(lang.Text("调用 %s 的 CLI 进程启动失败", "The CLI process failed to start for attempt %s."), attempt.ID))
			}
			if p.Signal != "" {
				a.Evidence = append(a.Evidence, lang.Text("调用 ", "Attempt ")+attempt.ID+lang.Text(" 收到进程信号 ", " received process signal ")+p.Signal)
				a.Unknowns = appendUniqueDiagnostic(a.Unknowns, lang.Text("进程信号不能单独证明 OOM、管理员操作或宿主机故障。", "A process signal alone does not establish an out-of-memory condition, administrator action, or host failure."))
			}
			if (p.State == "running" || p.State == "unknown_after_interruption") && d.Status != "running" {
				p.State = "unknown_after_interruption"
				a.Evidence = append(a.Evidence, fmt.Sprintf(lang.Text("调用 %s 在平台记录结束前仍处于运行态，未收到进程退出事件", "Attempt %s was still running when platform records stopped. There was no exit event."), attempt.ID))
			}
			if (d.Status == "running" || d.Status == "cancelled" || d.Status == "interrupted") && p.State != "start_failed" && p.StdoutLines == 0 && p.StderrLines == 0 {
				a.Evidence = append(a.Evidence, fmt.Sprintf(lang.Text("调用 %s 的 CLI 进程已启动（PID %d），但尚未产生任何 stdout/stderr 输出", "The CLI started for attempt %s (PID %d) with no stdout or stderr yet."), attempt.ID, p.PID))
			}
		}
		for _, e := range attempt.Events {
			if e.RequestID != "" {
				requestIDs[e.RequestID] = true
			}
			if e.TraceID != "" {
				traceIDs[e.TraceID] = true
			}
		}
	}
	if d.Termination != nil {
		switch d.Termination.Code {
		case "USER_CANCELLED":
			a.Outcome = "cancelled_by_user"
			if hasEarlyError {
				a.Evidence = append(a.Evidence, lang.Text("用户停止前已捕获到 CLI 或上游错误（详见 firstError），可能是导致等待过久的原因", "A CLI or provider error was recorded before the user stopped the turn. See firstError for a possible cause of the delay."))
			}
		case "USER_STEER":
			a.Outcome = "redirected_by_user"
		default:
			a.Outcome = "termination_recorded"
		}
		a.Summary = d.Termination.Message
		a.Evidence = append(a.Evidence, lang.Text("平台记录的结束原因：", "Termination code: ")+d.Termination.Code)
		if d.Termination.Code == "CHECKPOINT_LOST" {
			if d.LastCheckpointAt != nil {
				a.Evidence = append(a.Evidence, lang.Text("最后一次运行实例心跳时间：", "Last instance heartbeat: ")+d.LastCheckpointAt.UTC().Format("2006-01-02T15:04:05Z"))
			}
			a.Unknowns = appendUniqueDiagnostic(a.Unknowns, lang.Text("只确认平台未继续保存执行状态；无法仅凭此记录区分进程崩溃、服务重启、OOM 或数据库写入中断。", "The platform stopped saving execution state. This report cannot distinguish a crash, restart, out-of-memory condition, or interrupted database write."))
			a.NextSteps = appendUniqueDiagnostic(a.NextSteps, lang.Text("按 environment.instanceId、generationId 和 lastCheckpointAt 查询平台与宿主机日志。", "Search platform and host logs using environment.instanceId, generationId, and lastCheckpointAt."))
		}
	} else {
		switch d.Status {
		case "completed":
			a.Outcome, a.Summary = "completed", lang.Text("本轮已完成；CLI 警告和已恢复的工具错误仍保留供排查", "The turn completed. CLI warnings and recovered tool errors are available for investigation.")
			if warning := scheduledPlatformToolsWarning(d, lang); warning != "" {
				a.Outcome, a.Summary = "completed_with_warning", warning
				a.Evidence = append(a.Evidence, warning)
				a.NextSteps = appendUniqueDiagnostic(a.NextSteps, lang.Text("查看 timeline 中的 mcp.gateway_initialized、mcp.tools_listed、mcp.upstream_catalog_* 事件，确认 CLI 是否连上平台会话 MCP 网关、上游 MCP 是否拖慢了工具列表。", "Check mcp.gateway_initialized, mcp.tools_listed and mcp.upstream_catalog_* in the timeline to see whether the CLI reached the session MCP gateway and whether an upstream MCP delayed the tool list."))
			}
		case "running":
			a.Outcome, a.Summary = "pending", lang.Text("本轮尚未结束，当前文件是执行现场快照", "The turn is still in progress. This report is a snapshot.")
			if pending == 0 {
				a.Unknowns = appendUniqueDiagnostic(a.Unknowns, lang.Text("未观察到正在执行的工具；无法仅凭没有输出区分模型推理等待、网络等待或 CLI 内部阻塞。", "No tools were observed running. Lack of output cannot distinguish model inference, network waits, or a stalled CLI."))
			}
		case "failed":
			if d.Failure != nil {
				a.Summary = d.Failure.Message
				a.Evidence = append(a.Evidence, lang.Text("失败阶段：", "Failure phase: ")+d.Failure.Phase+lang.Text("；分类：", "; code: ")+d.Failure.Code)
				if d.Failure.Code != "GENERATION_FAILED" && d.Failure.Code != "CLI_EXIT_NONZERO" && d.Failure.Code != "MISSING_RESULT" {
					a.Outcome = "failure_observed"
				}
				switch d.Failure.Code {
				case "AUTHENTICATION_FAILED", "PERMISSION_DENIED", "RATE_LIMITED", "QUOTA_EXCEEDED", "UPSTREAM_UNAVAILABLE":
					a.Unknowns = appendUniqueDiagnostic(a.Unknowns, lang.Text("上游拒绝或服务异常已被观察到；账号配置、限流规则及服务内部原因需要上游记录确认。", "A provider rejection or error was observed. Check provider logs for account settings, rate limits, or service details."))
				case "EXECUTOR_LOGIN_EXPIRED":
					a.NextSteps = appendUniqueDiagnostic(a.NextSteps, lang.Text("执行器订阅登录在运行中失效且换用最新登录续跑后仍失败：在平台主机上运行 kiro-cli whoami 确认登录，必要时重新 kiro-cli login。", "The executor's subscription login expired mid-run and a retry on the current login also failed. Run kiro-cli whoami on the platform host and sign in again with kiro-cli login if needed."))
				case "NETWORK_ERROR":
					a.Unknowns = appendUniqueDiagnostic(a.Unknowns, lang.Text("连接失败的具体网络节点或代理原因未被 CLI 暴露。", "The CLI did not identify the network component or proxy that caused the connection failure."))
				case "CLI_EXIT_NONZERO", "MISSING_RESULT", "GENERATION_FAILED":
					a.Unknowns = appendUniqueDiagnostic(a.Unknowns, lang.Text("当前错误能确认执行失败，但不足以单独判定 CLI 内部根因。", "The error confirms the execution failed but does not establish the cause inside the CLI."))
				}
			}
		case "interrupted", "cancelled":
			a.Unknowns = appendUniqueDiagnostic(a.Unknowns, lang.Text("未记录明确的终止发起方；不能认定为用户主动停止。", "The record does not identify what stopped the execution."))
		}
	}
	if len(requestIDs) > 0 {
		a.NextSteps = appendUniqueDiagnostic(a.NextSteps, lang.Text("记录中包含真实 requestId，可据此关联上游模型服务或网关日志。", "Use requestId to correlate provider or gateway logs."))
	}
	if len(traceIDs) > 0 {
		a.NextSteps = appendUniqueDiagnostic(a.NextSteps, lang.Text("记录中包含真实 traceId，可据此关联分布式链路日志。", "Use traceId to correlate distributed tracing logs."))
	}
	if d.Status != "completed" && d.Environment != nil && d.Environment.InstanceID != "" {
		a.NextSteps = appendUniqueDiagnostic(a.NextSteps, fmt.Sprintf(lang.Text("可在平台服务端日志检索 diagnostic=%s 与 instance=%s 查看完整后台记录。", "Search platform logs for diagnostic=%s and instance=%s to find the full server record."), d.GenerationID, d.Environment.InstanceID))
	}
	if d.Truncated {
		a.Unknowns = appendUniqueDiagnostic(a.Unknowns, lang.Text("部分证据已按上限截断；首次错误、起始片段及最近记录已分别保留，截断计数见 dropped。", "Some evidence was truncated. Initial excerpts, recent events, and the first error are retained. See dropped for counts."))
	}
	if len(a.Unknowns) > 0 && d.Status != "completed" {
		a.NextSteps = appendUniqueDiagnostic(a.NextSteps, lang.Text("优先检查 firstError、失败/未完成工具（tools）、termination 和 timeline；无法确认的部分以 unknowns 为准。", "Start with firstError, failed or unfinished tools, termination, and timeline. See unknowns for unresolved details."))
	}
}

// analyzeDiagnosticTools records tool failure and unfinished-tool evidence,
// collects tool request/trace IDs and returns the number of pending tools.
// Tools still running after the generation stopped are marked unfinished.
func analyzeDiagnosticTools(d *AssistantDiagnostics, a *AssistantDiagnosticAssessment, requestIDs, traceIDs map[string]bool, languages ...locale.Language) int {
	lang := locale.Chinese
	if len(languages) > 0 {
		lang = languages[0]
	}
	toolFailures, pending := 0, 0
	firstFailedTool := ""
	for i := range d.Tools {
		t := &d.Tools[i]
		if t.Status == "failed" {
			toolFailures++
			if firstFailedTool == "" {
				firstFailedTool = fmt.Sprintf(lang.Text("%s（来源：%s）", "%s (source: %s)"), t.Name, t.Source)
			}
		}
		if t.Status == "running" || t.Status == "unfinished" {
			if d.Status != "running" {
				t.Status = "unfinished"
			}
			pending++
			a.Evidence = append(a.Evidence, fmt.Sprintf(lang.Text("工具 %s（%s，来源：%s）有开始记录，未收到结束记录", "Tool %s (%s, source: %s) started with no completion record."), t.Name, t.ID, t.Source))
		}
		if t.RequestID != "" {
			requestIDs[t.RequestID] = true
		}
		if t.TraceID != "" {
			traceIDs[t.TraceID] = true
		}
	}
	if toolFailures > 0 {
		a.Evidence = append(a.Evidence, fmt.Sprintf(lang.Text("记录到 %d 次工具失败（首个：%s）；工具错误本身不直接等同于整轮生成失败", "Recorded %d failed tool calls (first: %s). A tool failure may be recovered before the turn ends."), toolFailures, firstFailedTool))
	}
	return pending
}

func appendUniqueDiagnostic(items []string, value string) []string {
	for _, item := range items {
		if strings.EqualFold(item, value) {
			return items
		}
	}
	return append(items, value)
}
