package engine

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/gitwork"
	"agentflow/internal/locale"
	"agentflow/internal/repo"
	"agentflow/internal/runtime"

	"github.com/go-sql-driver/mysql"
)

func (e *Engine) waitApproval(runID string, node domain.WorkflowNode, msg string) {
	e.updateRun(runID, func(r *domain.Run) {
		nr := r.Nodes[node.ID]
		nr.Status = "waiting_approval"
		nr.RecoveryState = domain.RunRecoveryNone
		nr.FinishedAt = time.Now().UTC()
		e.event(r, node.ID, "gate.waiting", msg)
	})
}

func (e *Engine) nodeFailed(runID string, node domain.WorkflowNode, err error, allowReject bool) {
	r, ok := e.repo.RunState(runID)
	if !ok || r.Nodes[node.ID] == nil {
		return
	}
	e.nodeFailedAt(runID, node, r.Nodes[node.ID].Attempt, r.Generation, err, allowReject)
}

// shouldCommitNodeOutcome is the exclusive-execute write fence for one node.
// Generation mismatch means another instance took the lease. Either outcome
// needs the node still in flight: with parallel branches a rework or retry can
// reset a running sibling to pending, and its late result must neither
// overwrite the reset nor let it be scheduled twice. A successful outcome may
// still land after retries bumped Attempt, so a live agent that passed gates
// is not dropped for an attempt mismatch. Failures stay attempt-scoped.
func shouldCommitNodeOutcome(r domain.Run, nr *domain.NodeRun, generation, attempt int, success bool) bool {
	if r.Generation != generation || nr == nil {
		return false
	}
	if nr.Status != "running" && nr.Status != "pending_input" {
		return false
	}
	if success {
		return true
	}
	return nr.Attempt == attempt
}

func (e *Engine) nodeFailedAt(runID string, node domain.WorkflowNode, attempt, generation int, err error, allowReject bool) {
	var rejectFrom NodeExpectation
	configurationFailure := errors.Is(err, ErrWorkspaceControlConfiguration)
	storeFailure := func(r *domain.Run) {
		nr := r.Nodes[node.ID]
		if !shouldCommitNodeOutcome(*r, nr, generation, attempt, false) {
			return
		}
		previousStatus := nr.Status
		nr.Error = failureFeedback(err)
		if detail, ok := commandFailureDetail(err); ok && isScriptNode(node) {
			// A failed script has no other output; show what the command printed.
			nr.Output = detail
		}
		nr.RecoveryState = domain.RunRecoveryForError(err)
		nr.FinishedAt = time.Now().UTC()
		reworkBudget := node.RejectTo != "" && r.Nodes[node.RejectTo] != nil && r.Nodes[node.RejectTo].ReworkCount >= max(1, node.MaxReworks)
		if shouldRetryFailedAttempt(node, nr.Attempt, err) && !gateReworkReject(allowReject, nr) {
			// The retry gets a clean workspace, so carry the concrete failure into
			// {{feedback}} instead of making the next attempt rediscover it. The
			// human or upstream instruction the node was fixing stays in front.
			nr.Feedback = feedbackWithFailure(nr.Feedback, failureFeedback(err))
			nr.Status = "pending"
			nr.ChildRunID = ""
			e.event(r, node.ID, "node.retry", "执行失败，准备重试："+err.Error())
		} else if !configurationFailure && gateReworkReject(allowReject, nr) && reworkBudget {
			// The agent keeps asking for upstream rework but the RejectTo node
			// has burned its MaxReworks budget. Terminating as failed would hide
			// a routing-capable verdict behind an infrastructure cap, so park
			// the node on a human gate instead: approve accepts the current
			// upstream output and continues; anything else stays a human call.
			nr.Status = "waiting_approval"
			nr.RecoveryState = domain.RunRecoveryNone
			nr.Activity = "返工预算耗尽，等待人工决策"
			nr.Error = fmt.Sprintf("上游节点 %s 返工次数已用尽（MaxReworks=%d），无法再次打回，等待人工决策（批准=接受当前结果继续下游）。Agent 理由：%s", node.RejectTo, max(1, node.MaxReworks), failureFeedback(err))
			e.event(r, node.ID, "gate.waiting", "返工预算耗尽，等待人工决策："+err.Error())
		} else {
			nr.Status = "failed"
			e.event(r, node.ID, "node.failed", err.Error())
		}
		if !configurationFailure && allowReject && nr.Status == "failed" && node.RejectTo != "" &&
			r.Nodes[node.RejectTo] != nil && !reworkBudget {
			rejectFrom = NodeExpectation{NodeID: node.ID, Status: previousStatus, Attempt: nr.Attempt, ReworkCount: nr.ReworkCount}
		}
	}
	// Every attempt reloads the run and checks the lease, generation and attempt.
	writeFailure := func() error {
		rejectFrom = NodeExpectation{}
		return e.updateRunErr(runID, storeFailure)
	}
	writeErr := repo.RetryDeadlock(writeFailure)
	if runWriteLockErrorCode(writeErr) == mysqlLockWaitTimeout {
		// PutRun rolls back the transaction on a lock wait timeout.
		writeErr = repo.RetryDeadlock(writeFailure)
	}
	if errors.Is(writeErr, repo.ErrRunLeaseLost) || errors.Is(writeErr, repo.ErrRunLeaseHeld) {
		// Another worker owns the run now; it decides what happens next.
		return
	}
	// Any other write failure keeps the auto-reject: Reject reloads the run
	// and resets this node with its upstream, so the run still moves on
	// instead of leaving a running node that nobody executes.
	if rejectFrom.NodeID != "" {
		if writeErr == nil {
			rejectFrom.Status = "failed"
		}
		req := domain.RejectRequest{NodeID: node.ID, TargetID: node.RejectTo, Reason: "节点失败自动打回：" + failureFeedback(err)}
		if rejectErr := e.Reject(runID, req, rejectFrom); rejectErr != nil {
			log.Printf("automatically reject run %s node %s: %v", runID, node.ID, rejectErr)
		}
	}
}

const (
	mysqlLockWaitTimeout = 1205
	mysqlDeadlock        = 1213
)

func runWriteLockErrorCode(err error) uint16 {
	var sqlErr *mysql.MySQLError
	if errors.As(err, &sqlErr) {
		return sqlErr.Number
	}
	return 0
}

var errNodeArtifactCommit = errors.New("保存节点终态和产物失败")

func shouldRetryFailedAttempt(node domain.WorkflowNode, attempt int, err error) bool {
	// A failed artifact write follows a completed execution, which may have side effects.
	if errors.Is(err, errRunnerExitUnconfirmed) || errors.Is(err, ErrWorkspaceControlConfiguration) ||
		errors.Is(err, errSOPArtifactWrite) || errors.Is(err, errNodeArtifactCommit) || isArtifactHandoffFailure(err) {
		return false
	}
	if err != nil && (isMaxTurnsErr(err) || strings.Contains(err.Error(), "verification ") || runtime.IsCwdMountFailure(err)) {
		return false
	}
	return attempt < max(1, node.MaxAttempts)
}

func isArtifactHandoffFailure(err error) bool {
	return errors.Is(err, errArtifactTransfer) || errors.Is(err, errOutputTooLarge) || errors.Is(err, errLegacyOutputTooLarge)
}

// gateReworkReject reports whether this failure is the node's explicit
// submit_gate_result "rework" verdict and the engine can actually route it
// upstream. The agent already concluded the fix belongs to the RejectTo node,
// so retrying this node would burn local attempts on a terminal decision
// instead of sending the work back.
func gateReworkReject(allowReject bool, nr *domain.NodeRun) bool {
	return allowReject && nr != nil && nr.GateResult != nil && strings.EqualFold(strings.TrimSpace(nr.GateResult.Decision), "rework")
}

func resolveGateOnFailure(gateOnFailure, fallback string) string {
	for _, candidate := range []string{gateOnFailure, fallback} {
		switch strings.ToLower(strings.TrimSpace(candidate)) {
		case "loop", "reject", "fail", "human":
			return strings.ToLower(strings.TrimSpace(candidate))
		}
	}
	return "fail"
}

func isMaxTurnsErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, runtime.ErrMaxTurns) || domain.RunRecoveryForError(err) == domain.RunRecoveryRetryDecision {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "max turns") || strings.Contains(msg, "executor reached max turns")
}

var errGongfengIssueClosed = fmt.Errorf("工蜂 Issue 已关闭，不能触发 LOOP")

func forbidClosedGongfengIssue(st *repo.Store, r domain.Run) error {
	id := strings.TrimSpace(r.ExecutionContext.IssueID)
	if id == "" {
		return nil
	}
	issue, ok := st.Issue(id)
	if ok && issue.GongfengClosed() {
		return errGongfengIssueClosed
	}
	return nil
}

func nodeRejects(node domain.WorkflowNode) bool {
	return node.RejectTo != "" && (node.OnFailure == "" || node.OnFailure == "reject")
}

func allowRejectOnFailure(node domain.WorkflowNode, err error, gateRejected bool) bool {
	if gateRejected {
		return true
	}
	if !nodeRejects(node) || err == nil {
		return false
	}
	if node.Type == "script" || node.Type == "command" {
		return true
	}
	msg := err.Error()
	if strings.Contains(msg, "without a terminal result") {
		return false
	}
	if isMaxTurnsErr(err) {
		return false
	}
	return strings.Contains(msg, "verification ")
}

func mergeArtifactContracts(agentContracts, nodeContracts []domain.ArtifactContract) []domain.ArtifactContract {
	merged := make([]domain.ArtifactContract, 0, len(agentContracts)+len(nodeContracts))
	index := map[string]int{}
	for _, contract := range append(append([]domain.ArtifactContract{}, agentContracts...), nodeContracts...) {
		key := strings.TrimSpace(contract.Name)
		if key == "" {
			key = strings.TrimSpace(contract.Path)
		}
		if i, exists := index[key]; exists {
			merged[i] = contract // the LOOP node may refine an Agent-owned contract
			continue
		}
		index[key] = len(merged)
		merged = append(merged, contract)
	}
	return merged
}

func (e *Engine) nodeCancelled(runID string, node domain.WorkflowNode) {
	e.updateRun(runID, func(r *domain.Run) {
		nr := r.Nodes[node.ID]
		if r.PauseRequested {
			nr.Status = "waiting_approval"
			nr.RecoveryState = domain.RunRecoveryNone
			nr.Error = ""
			nr.Activity = "已由用户暂停，等待补充信息"
			if isScriptNode(node) {
				nr.Activity = "已由用户暂停，继续后脚本将从头执行"
			}
		} else {
			nr.Status = "cancelled"
			nr.Error = ""
			nr.Activity = "已由用户取消"
		}
		nr.FinishedAt = time.Now().UTC()
		if r.PauseRequested {
			e.event(r, node.ID, "node.paused", node.Name+" 已暂停")
		} else {
			e.event(r, node.ID, "node.cancelled", node.Name+" 已取消")
		}
	})
}

func (e *Engine) finishInterruptedAt(runID string, generation int) {
	current, ok := e.repo.RunState(runID)
	if ok && current.PauseRequested {
		e.pauseAt(runID, generation, "运行已由用户暂停")
		return
	}
	if ok && current.CancelRequested {
		e.finishAt(runID, generation, "cancelled", "流水线已取消")
		return
	}
	if ok {
		status, msg, reason, done := settleStatusForCompletedGraph(workflowForRun(e.repo, current), current)
		if done && !(status == "succeeded" && scheduledIntegratePending(current)) {
			e.finishAtReason(runID, generation, status, msg, reason)
			return
		}
	}
	e.parkForResumeAt(runID, generation, "执行实例正在退出，已挂起等待接管")
}

func (e *Engine) parkForResumeAt(runID string, generation int, message string) {
	e.stopRunScheduler(runID)
	parked := false
	e.updateRun(runID, func(r *domain.Run) {
		if r.Generation != generation || ((r.OwnerInstanceID != "" || r.Generation > 0) && !e.ownsRun(*r)) {
			return
		}
		if domain.TerminalRunStatus(r.Status) {
			return
		}
		resetInFlightNodesForResume(r, "执行实例退出，等待恢复")
		r.Status = "running"
		e.event(r, "", "run.parked", message)
		parked = true
	})
	if parked {
		e.detachRunEnvironment(runID)
		e.observe(runID, "", domain.TelemetryEvent{Category: "orchestration", Name: "run.parked", Phase: "finish", Message: message})
	}
}

// maxConsecutiveNodeInterrupts caps how often one attempt of a node may be
// requeued after a sandbox interrupt. An interrupt does not consume an
// attempt, so without the cap an interrupt that recurs on every resume would
// restart the node forever.
const maxConsecutiveNodeInterrupts = 5

// interruptRequeueMaxBackoff bounds the wait before a repeated interrupt is
// requeued.
const interruptRequeueMaxBackoff = 30 * time.Second

// interruptRequeueBaseBackoff is the wait before the second consecutive
// interrupt is requeued; it doubles afterwards. A variable so tests can
// shorten it.
var interruptRequeueBaseBackoff = time.Second

// interruptRequeueBackoff returns the wait before requeueing the n-th
// consecutive interrupt of one attempt. The first resumes at once, as a
// deploy restart should.
func interruptRequeueBackoff(n int) time.Duration {
	if n <= 1 {
		return 0
	}
	d := interruptRequeueBaseBackoff
	for i := 2; i < n && d < interruptRequeueMaxBackoff; i++ {
		d *= 2
	}
	return min(d, interruptRequeueMaxBackoff)
}

type nodeInterruptKey struct {
	runID, nodeID       string
	generation, attempt int
}

// noteNodeInterrupt counts one more interrupt of this attempt and returns the
// consecutive total. The count lives in this process: a restart is itself a
// legitimate interrupt and starts over.
func (e *Engine) noteNodeInterrupt(key nodeInterruptKey) int {
	e.interruptMu.Lock()
	defer e.interruptMu.Unlock()
	if e.nodeInterrupts == nil {
		e.nodeInterrupts = map[nodeInterruptKey]int{}
	}
	e.nodeInterrupts[key]++
	return e.nodeInterrupts[key]
}

// forgetNodeInterrupts drops the interrupt counts of a run whose scheduler
// exited.
func (e *Engine) forgetNodeInterrupts(runID string) {
	e.interruptMu.Lock()
	defer e.interruptMu.Unlock()
	for key := range e.nodeInterrupts {
		if key.runID == runID {
			delete(e.nodeInterrupts, key)
		}
	}
}

// interruptErrorSummaryRunes bounds the cause recorded with an interrupt.
const interruptErrorSummaryRunes = 300

var interruptSecretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(bearer|basic|token)\s+[A-Za-z0-9._~+/=-]{8,}`),
	regexp.MustCompile(`\b(gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})`),
	regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{16,}`),
	regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`\b(AKIA|ASIA)[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`),
}

// interruptErrorSummary is the one-line, redacted and truncated cause of an
// interrupt, for the run event and the worker log.
func interruptErrorSummary(err error) string {
	if err == nil {
		return ""
	}
	text := gitwork.Redact(err.Error())
	for _, pattern := range interruptSecretPatterns {
		text = pattern.ReplaceAllString(text, "[redacted]")
	}
	text = strings.Join(strings.Fields(text), " ")
	if runes := []rune(text); len(runes) > interruptErrorSummaryRunes {
		text = string(runes[:interruptErrorSummaryRunes]) + "…"
	}
	return text
}

func (e *Engine) requeueInterruptedNode(ctx context.Context, runID, nodeID string, attempt, generation int, cause error) {
	count := e.noteNodeInterrupt(nodeInterruptKey{runID: runID, nodeID: nodeID, generation: generation, attempt: attempt})
	summary := interruptErrorSummary(cause)
	log.Printf("run %s node %s attempt %d interrupted (%d/%d consecutive): %s", runID, nodeID, attempt, count, maxConsecutiveNodeInterrupts, summary)
	if count <= maxConsecutiveNodeInterrupts {
		// Wait while the node is still running, so the scheduler does not pick
		// it again and a pause or cancel ends the wait.
		if wait := interruptRequeueBackoff(count); wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}
	e.updateRun(runID, func(r *domain.Run) {
		nr := r.Nodes[nodeID]
		if !shouldCommitNodeOutcome(*r, nr, generation, attempt, false) {
			return
		}
		if nr.Status != "running" && nr.Status != "pending_input" {
			return
		}
		if count > maxConsecutiveNodeInterrupts {
			nr.Status = "failed"
			nr.Activity = ""
			nr.RecoveryState = domain.RunRecoveryNone
			nr.Error = fmt.Sprintf("节点连续中断 %d 次（上限 %d），已停止自动恢复；请排查沙箱或工作区后重跑本节点。最近一次中断原因：%s", count, maxConsecutiveNodeInterrupts, summary)
			nr.FinishedAt = time.Now().UTC()
			e.event(r, nodeID, "node.failed", nr.Error)
			return
		}
		resetNodeForResume(r, nr, "沙箱执行中断，等待恢复")
		r.Status = "running"
		msg := "执行中断，节点已挂起等待恢复"
		if summary != "" {
			msg += "：" + summary
		}
		e.event(r, nodeID, "node.interrupted", msg)
	})
}

func (e *Engine) pauseAt(runID string, generation int, message string) {
	e.stopRunScheduler(runID)
	_, _ = e.updateRunAfterCheck(runID, false, func(r domain.Run) (bool, bool, error) {
		if r.Generation != generation || ((r.OwnerInstanceID != "" || r.Generation > 0) && !e.ownsRun(r)) {
			return false, false, nil
		}
		if !r.PauseRequested || r.CancelRequested || !isLiveStatus(r.Status) {
			return true, false, nil
		}
		if !parkedAtOrdinaryGate(r) {
			if !r.HasActiveNode() {
				// A decision between the header and node reads can make a
				// gate disappear from this snapshot. Skip that obsolete pause.
				revision, ok := e.repo.RunRevision(runID)
				if !ok || revision != r.Revision {
					return true, false, nil
				}
			}
			return false, false, nil
		}
		// The ordinary gate already stops the run. Settle only this snapshot
		// so an approval or cancellation from another instance wins the race.
		settled, err := e.repo.SettleRunPauseAtGate(r)
		if err != nil {
			log.Printf("settle superseded pause for run %s: %v", runID, err)
		}
		return true, settled, err
	}, func(r *domain.Run) {
		if r.Generation != generation || ((r.OwnerInstanceID != "" || r.Generation > 0) && !e.ownsRun(*r)) {
			return
		}
		now := time.Now().UTC()
		for nodeID, nr := range r.Nodes {
			if nr == nil || (nr.Status != "running" && nr.Status != "pending_input") {
				continue
			}
			nr.Status = "waiting_approval"
			nr.RecoveryState = domain.RunRecoveryNone
			nr.Error = ""
			nr.Activity = "已由用户暂停，等待补充信息"
			for _, node := range r.WorkflowSnapshot.Nodes {
				if node.ID == nodeID && isScriptNode(node) {
					nr.Activity = "已由用户暂停，继续后脚本将从头执行"
					break
				}
			}
			nr.FinishedAt = now
			e.event(r, nodeID, "node.paused", "执行已暂停，等待人工补充信息")
		}
		r.Status = "waiting"
		r.CancelRequested = false
		r.PauseRequested = true
		e.event(r, "", "run.paused", message)
	})
}

func (e *Engine) finish(id, status, msg string) {
	r, ok := e.repo.RunState(id)
	if !ok {
		return
	}
	e.finishAt(id, r.Generation, status, msg)
}

// staleGraphFailure prevents an outdated graph outcome from stopping a
// scheduler after a concurrent retry or completion changed the graph.
func (e *Engine) staleGraphFailure(id string, reason graphFinishReason) bool {
	if reason != finishFailedNode && reason != finishAllSinksSkipped {
		return false
	}
	e.stateMu.Lock()
	defer e.stateMu.Unlock()
	current, ok := e.repo.RunState(id)
	if !ok {
		return false
	}
	wf := workflowForRun(e.repo, current)
	if reason == finishFailedNode {
		return !hasFailed(wf, current)
	}
	return !allRoutingFinished(wf, current) || allSucceeded(wf, current)
}

func (e *Engine) finishAt(id string, generation int, status, msg string) {
	e.finishAtReason(id, generation, status, msg, finishOther)
}

func (e *Engine) finishAtReason(id string, generation int, status, msg string, reason graphFinishReason) {
	if e.staleGraphFailure(id, reason) {
		return
	}
	e.stopRunScheduler(id)
	var settledStatus string
	var delivered *domain.Run
	var deliveredAt time.Time
	if !e.updateRunSettling(id, func(r *domain.Run) {
		settledStatus, delivered = "", nil
		unowned := (r.OwnerInstanceID != "" || r.Generation > 0) && !e.ownsRun(*r)
		if (r.Generation != generation || unowned) && !canSettleUnowned(*r, status) {
			return
		}
		if domain.TerminalRunStatus(r.Status) {
			return
		}
		finalStatus, finalMessage := status, msg
		if r.CancelRequested && finalStatus != "cancelled" {
			finalStatus = "cancelled"
			finalMessage = locale.Language(r.ExecutionContext.Language).Text("流水线已取消", "Pipeline cancelled")
		}
		if finalStatus == "failed" {
			if reason == finishFailedNode && !hasFailed(workflowForRun(e.repo, *r), *r) {
				e.event(r, "", "run.finish_ignored", "失败节点已被打回，忽略过期的失败收尾")
				return
			}
			if reason == finishAllSinksSkipped && (!allRoutingFinished(workflowForRun(e.repo, *r), *r) || allSucceeded(workflowForRun(e.repo, *r), *r)) {
				return
			}
			if hasActiveNode(*r) {
				e.event(r, "", "run.finish_ignored", "仍有活动节点，忽略过期的失败收尾")
				return
			}
		}
		if finalStatus == "cancelled" || finalStatus == "failed" {
			e.cancelRunningNodes(r)
		}
		r.Status, settledStatus = finalStatus, finalStatus
		e.event(r, "", "run."+finalStatus, finalMessage)
		// A child LOOP shares the parent's issue; only the top-level run delivers it.
		// Evolution replays never deliver.
		if finalStatus == "succeeded" && r.ExecutionContext.IssueID != "" && r.ExecutionContext.ParentRunID == "" && !r.ExecutionContext.IsEvolutionReplay() {
			snapshot := *r
			delivered, deliveredAt = &snapshot, time.Now().UTC()
			// Hold the workspace before the run turns succeeded, so the cleanup
			// sweep cannot delete undelivered code until the MR lookup decides.
			if deliversCode(*r) {
				_ = e.repo.SetRunWorkspaceCleanupHold(r.ID, domain.UndeliveredWorkspaceHold)
			}
		}
	}) || settledStatus == "" {
		return
	}
	// Resolving MRs calls Gongfeng, so it runs outside the run state lock.
	if delivered != nil {
		mrs := e.deliveryMRsFromRun(*delivered)
		if len(mrs) == 0 && deliversCode(*delivered) {
			// A code SOP that pushed no MR has not delivered: the issue stays
			// undelivered and the workspace is kept like a failed run's.
			e.updateRun(id, func(r *domain.Run) {
				e.event(r, "", "run.delivery_missing", "LOOP 已成功但没有交付 MR，需求未标记交付，工作区已保留")
			})
			return
		}
		if deliversCode(*delivered) {
			_ = e.repo.ClearRunWorkspaceCleanupHold(id)
		}
		_ = e.repo.MarkIssueDeliveredFromSOPMRs(delivered.ExecutionContext.IssueID, mrs, deliveredAt)
	}
	// Failed runs can be retried in the same workspace. Successful and
	// cancelled runs release their workspace immediately to keep control-plane
	// and low-capacity Runner disks bounded.
	if settledStatus == "succeeded" || settledStatus == "cancelled" {
		e.observe(id, "", domain.TelemetryEvent{Category: "sandbox", Name: "sandbox.closed", Phase: "finish", Message: "run sandbox released"})
		if settledStatus == "succeeded" && e.preview != nil {
			if current, ok := e.repo.RunState(id); ok && e.preview.BeginFinalization(current) {
				return
			}
		}
		e.cleanupRunWorkspace(id)
	}
}

// deliversCode reports whether the run checked out a repository it may push.
func deliversCode(r domain.Run) bool {
	for _, rc := range r.RepositoryContexts() {
		if !rc.ReadOnly && !rc.AlignOnly {
			return true
		}
	}
	return false
}

// hasActiveNode reports whether any node is still executing or waiting on a
// person, which makes a late failure settlement stale.
func hasActiveNode(r domain.Run) bool {
	for _, nr := range r.Nodes {
		if nr != nil && (nr.Status == "running" || nr.Status == "waiting_approval" || nr.Status == "pending_input") {
			return true
		}
	}
	return false
}

// cancelRunningNodes 在运行被取消或失败时，把仍停留在"执行中"的节点收敛为已取消。
// 否则一旦执行协程卡死（如子进程无超时阻塞），节点会残留在 running，
// 使后续重试的 resumeNodeID 既选不到失败/取消节点、也选不到就绪节点，
// 最终报 "retry node not found"。
func (e *Engine) cancelRunningNodes(r *domain.Run) {
	for nodeID, nr := range r.Nodes {
		if nr == nil || nr.Status != "running" {
			continue
		}
		nr.Status = "cancelled"
		if nr.FinishedAt.IsZero() {
			nr.FinishedAt = time.Now().UTC()
		}
		if strings.TrimSpace(nr.Activity) == "" {
			nr.Activity = "运行终止时仍在执行，已收敛为已取消"
		}
		e.event(r, nodeID, "node.cancelled", "运行终止，节点由执行中收敛为已取消")
	}
}
