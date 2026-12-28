package httpapi

import "testing"

func TestBotDraftLabelNamesRunControlInChinese(t *testing.T) {
	for tool, want := range map[string]string{
		"runs_approve":  "审批通过运行",
		"runs_reject":   "退回运行",
		"issues_reopen": "重新打开需求",
	} {
		if got := botDraftLabel(tool); got != want {
			t.Errorf("botDraftLabel(%q) = %q, want %q", tool, got, want)
		}
	}
}
