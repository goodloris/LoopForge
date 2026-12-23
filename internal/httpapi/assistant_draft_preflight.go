package httpapi

import (
	"encoding/json"
	"fmt"
	"strings"
)

// vetRunControlDrafts refuses a runs_pass or runs_approve draft whose run is
// not in a state the operation accepts, before the user is asked to confirm
// it (#124). The engine checks again when the confirmed draft runs, so this
// only spares the user a confirmation that is bound to fail; the error goes
// back to the model in the same turn so it can pick the right operation.
func (h *assistantHandlers) vetRunControlDrafts(reply *assistantReply) error {
	if h.deps == nil || h.engine == nil {
		return nil
	}
	for _, d := range reply.Drafts {
		check := map[string]func(runID, nodeID string) error{
			"runs_pass":    h.engine.CheckPass,
			"runs_approve": h.engine.CheckApprove,
		}[d.Tool]
		if check == nil {
			continue
		}
		runID, _ := d.Path["id"].(string)
		var body struct {
			NodeID string `json:"nodeId"`
		}
		_ = json.Unmarshal(d.Body, &body)
		if strings.TrimSpace(runID) == "" {
			continue
		}
		if err := check(strings.TrimSpace(runID), strings.TrimSpace(body.NodeID)); err != nil {
			hint := ""
			if d.Tool == "runs_pass" {
				hint = "；Agent 节点不能人工通过，失败的节点可以用 runs_retry 重试，并在 reason 里写明人工决定"
			}
			return fmt.Errorf("%s 不适用于运行 %s 的当前状态：%v%s", d.Tool, runID, err, hint)
		}
	}
	return nil
}
