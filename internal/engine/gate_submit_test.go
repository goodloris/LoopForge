package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentflow/internal/domain"
	"agentflow/internal/locale"
)

func TestApplyGateResultDistinguishesTerminalDecisions(t *testing.T) {
	t.Parallel()
	tests := []struct {
		decision     string
		rejectTarget string
		action       string
		rework       bool
		hasError     bool
	}{
		{decision: "pass"},
		{decision: "rework", rejectTarget: "implement", action: "reject", rework: true, hasError: true},
		{decision: "fail", action: "fail", hasError: true},
		{decision: "human", action: "human", hasError: true},
	}
	for _, tt := range tests {
		t.Run(tt.decision, func(t *testing.T) {
			err, action, rework := applyGateResult(&domain.GateResult{Decision: tt.decision, Reason: "reason"}, tt.rejectTarget)
			if (err != nil) != tt.hasError || action != tt.action || rework != tt.rework {
				t.Fatalf("err=%v action=%q rework=%v", err, action, rework)
			}
		})
	}
}

func TestApplyGateResultDegradesReworkWithoutTarget(t *testing.T) {
	t.Parallel()
	err, action, rework := applyGateResult(&domain.GateResult{Decision: "rework", Reason: "upstream must fix inputs"}, "")
	if err == nil || action != "fail" || rework {
		t.Fatalf("rework without rejectTo must degrade to fail: err=%v action=%q rework=%v", err, action, rework)
	}
	if !strings.Contains(err.Error(), "no rework target") || !strings.Contains(err.Error(), "upstream must fix inputs") {
		t.Fatalf("degraded error should explain the missing target and keep the agent reason: %v", err)
	}
}

func TestSubmitGateInstructionExplainsReworkAvailability(t *testing.T) {
	t.Parallel()
	withTarget := appendSubmitGateInstruction(locale.Chinese, "task", "implement", false)
	for _, want := range []string{"pass", "rework", "fail", "human", "implement"} {
		if !strings.Contains(withTarget, want) {
			t.Fatalf("instruction missing %q:\n%s", want, withTarget)
		}
	}
	withoutTarget := appendSubmitGateInstruction(locale.Chinese, "task", "", false)
	if !strings.Contains(withoutTarget, "rework：本节点没有配置返工目标，不可选择") {
		t.Fatalf("missing no-target warning:\n%s", withoutTarget)
	}
}

func TestSubmitGateRetryInstructionCoversCursor(t *testing.T) {
	t.Parallel()
	retry := appendSubmitGateInstruction(locale.Chinese, "请从刚才中断的位置继续执行。", "", true)
	for _, want := range []string{"agentflow-gate-submit_gate_result", "不要根据进程命令行有没有 --mcp-config 判断工具是否存在"} {
		if !strings.Contains(retry, want) {
			t.Fatalf("retry instruction missing %q:\n%s", want, retry)
		}
	}
	if first := appendSubmitGateInstruction(locale.Chinese, "task", "", false); !strings.Contains(first, "agentflow-gate-submit_gate_result") {
		t.Fatalf("instruction missing the Cursor tool name:\n%s", first)
	}
}

// A session cut off mid-task (for example by a CLI's per-prompt request
// budget) is resumed to submit its result; the retry must keep the resume
// prompt and operator feedback and let the agent finish unfinished work.
func TestSubmitGateRetryKeepsResumePromptAndAllowsFinishingWork(t *testing.T) {
	t.Parallel()
	zh := appendSubmitGateInstruction(locale.Chinese, sessionResumePrompt(locale.Chinese, "先补完单元测试"), "implement", true)
	for _, want := range []string{"请从刚才中断的位置继续执行。", "操作员补充了以下信息", "先补完单元测试", "如果任务已经完成，不要重做任何工作，立刻提交结果", "继续完成剩余未完成的工作", "mcp__agentflow-gate__submit_gate_result", "actionRequired", "route"} {
		if !strings.Contains(zh, want) {
			t.Fatalf("zh retry prompt missing %q:\n%s", want, zh)
		}
	}
	if strings.Contains(zh, "不要重复执行任务") {
		t.Fatalf("zh retry prompt still forbids finishing the task:\n%s", zh)
	}
	if !strings.HasPrefix(zh, "请从刚才中断的位置继续执行。") {
		t.Fatalf("zh retry prompt must start with the resume prompt:\n%s", zh)
	}
	en := appendSubmitGateInstruction(locale.English, sessionResumePrompt(locale.English, "add the missing tests"), "implement", true)
	for _, want := range []string{"Resume from where you stopped.", "add the missing tests", "If the task is already complete, do not redo any work", "continue the remaining unfinished work", "mcp__agentflow-gate__submit_gate_result"} {
		if !strings.Contains(en, want) {
			t.Fatalf("en retry prompt missing %q:\n%s", want, en)
		}
	}
	if strings.Contains(en, "Resume only to submit") {
		t.Fatalf("en retry prompt still forbids finishing the task:\n%s", en)
	}
	if got := appendSubmitGateInstruction(locale.Chinese, "", "", true); !strings.HasPrefix(got, "# 提交节点结果") {
		t.Fatalf("empty prompt retry:\n%s", got)
	}
}

func TestEnglishGateInstructionSupportsRetryAndRework(t *testing.T) {
	t.Parallel()
	for _, retry := range []bool{false, true} {
		prompt := appendSubmitGateInstruction(locale.English, "Check this work item", "implement", retry)
		for _, want := range []string{"submit_gate_result", "actionRequired", "route", "English"} {
			if locale.ContainsHan(prompt) || !strings.Contains(prompt, want) {
				t.Fatalf("gate prompt with retry=%v is missing %q: %s", retry, want, prompt)
			}
		}
	}
}

func TestReadGateResultRequiresHumanAction(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	path := ".agentflow/gate-results/human/attempt-1.json"
	target := filepath.Join(workspace, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(`{"decision":"human","reason":"evidence is ambiguous"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readGateResult(workspace, path); err == nil || !strings.Contains(err.Error(), "actionRequired") {
		t.Fatalf("human result without requested action must fail validation: %v", err)
	}
	if err := os.WriteFile(target, []byte(`{"decision":"human","reason":"evidence is ambiguous","actionRequired":"confirm whether the exception is acceptable"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := readGateResult(workspace, path)
	if err != nil || result.ActionRequired == "" {
		t.Fatalf("valid human result=%+v err=%v", result, err)
	}
	if err := os.WriteFile(target, []byte(`{"decision":"rework","reason":"send it back","route":"small"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readGateResult(workspace, path); err == nil || !strings.Contains(err.Error(), "route is only valid") {
		t.Fatalf("rework route must fail validation: %v", err)
	}
}
