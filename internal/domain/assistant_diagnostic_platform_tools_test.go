package domain

import (
	"strings"
	"testing"
)

func TestAnalyzeScheduledTurnWithoutPlatformToolsWarns(t *testing.T) {
	listed := AssistantDiagnosticEvent{Source: "platform", Kind: DiagnosticToolsListed, Message: "平台网关返回 2 个工具（耗时 5ms）"}
	missing := AssistantDiagnosticEvent{Source: "platform", Kind: DiagnosticPlatformToolsMissing, Message: "平台网关返回的工具中没有平台工具"}
	for _, tc := range []struct {
		name     string
		source   string
		timeline []AssistantDiagnosticEvent
		warn     string
	}{
		{name: "gateway never listed", source: AssistantSourceScheduled, warn: "tools/list"},
		{name: "listed without platform tools", source: AssistantSourceScheduled, timeline: []AssistantDiagnosticEvent{listed, missing}, warn: "agentflow__"},
		{name: "a later list had platform tools", source: AssistantSourceScheduled, timeline: []AssistantDiagnosticEvent{listed, missing, listed}},
		{name: "platform tools available", source: AssistantSourceScheduled, timeline: []AssistantDiagnosticEvent{listed}},
		{name: "ordinary chat", timeline: nil},
	} {
		report := AssistantDiagnostics{Version: 2, Status: "completed", Source: tc.source, Timeline: tc.timeline}
		AnalyzeAssistantDiagnostics(&report)
		a := report.Assessment
		if tc.warn == "" {
			if a.Outcome != "completed" {
				t.Errorf("%s: outcome=%s summary=%s, want completed", tc.name, a.Outcome, a.Summary)
			}
			continue
		}
		if a.Outcome != "completed_with_warning" || !strings.Contains(a.Summary, tc.warn) {
			t.Errorf("%s: outcome=%s summary=%q, want a warning naming %s", tc.name, a.Outcome, a.Summary, tc.warn)
		}
	}
}
