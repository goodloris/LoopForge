package runner

import (
	"context"
	"strings"
	"sync"

	"agentflow/internal/domain"
	"agentflow/internal/keypool"
)

var (
	runnerPoolClientMu sync.Mutex
	runnerPoolClients  = map[string]*keypool.Client{}
)

func sharedRunnerPoolClient(cfg keypool.Config) (*keypool.Client, error) {
	key := cfg.BaseURL + "|" + cfg.TokenFile
	runnerPoolClientMu.Lock()
	defer runnerPoolClientMu.Unlock()
	if c := runnerPoolClients[key]; c != nil {
		return c, nil
	}
	c, err := keypool.NewClient(cfg)
	if err != nil {
		return nil, err
	}
	runnerPoolClients[key] = c
	return c, nil
}

// runnerKiroLease binds one runner invocation to a leased ksk_ API key.
// Zero value (useKey=false) leaves legacy OAuth login copy completely untouched.
type runnerKiroLease struct {
	session       *keypool.Session
	useKey        bool
	resumeCleared bool
	model         string
	errMsg        string
	runCtxVal     context.Context

	relReason   string
	turnCredits float64
	turnTrusted bool
}

func startRunnerKiroLease(ctx context.Context, provider, agentModel, runID, nodeID string) *runnerKiroLease {
	cfg := keypool.ConfigFromEnv(nil)
	if !cfg.Enabled || provider != "kiro" {
		return &runnerKiroLease{}
	}
	client, err := sharedRunnerPoolClient(cfg)
	if err != nil {
		if cfg.Fallback == "legacy" {
			return &runnerKiroLease{}
		}
		return &runnerKiroLease{errMsg: "key pool client unavailable: check runner LOOPOOL_KEYPOOL configuration"}
	}
	sess := keypool.NewSession(client, keypool.AcquireRequest{
		Holder: "runner:" + runID, SessionID: runID + ":" + nodeID,
		RunID: runID, NodeID: nodeID, Model: strings.TrimSpace(agentModel),
	}, cfg.AcquireWaitSecs)
	_, resumeOK, err := sess.Start(ctx, cfg.Fallback == "legacy")
	if err == keypool.ErrUseLegacy {
		return &runnerKiroLease{}
	}
	if err != nil {
		return &runnerKiroLease{errMsg: "key pool lease unavailable (pool unreachable or no lendable keys)"}
	}
	res := &runnerKiroLease{
		session: sess, useKey: true, resumeCleared: !resumeOK,
		model: strings.TrimSpace(sess.Model()),
		runCtxVal: sess.RunContext(ctx), relReason: "failed",
	}
	return res
}

// chosenModel returns the model selected by the pool ("" when none returned).
func (l *runnerKiroLease) chosenModel() string {
	if l == nil || !l.useKey {
		return ""
	}
	return l.model
}

// applyKiroLeaseModel overrides the invocation model with the pool-chosen one
// (model preferences fallback). No-op when the pool returned none or it matches.
func applyKiroLeaseModel(inv *domain.RunnerInvocation, executor *domain.ExecutorDefinition, lease *runnerKiroLease) {
	if inv == nil || lease == nil || !lease.useKey {
		return
	}
	m := lease.chosenModel()
	if m == "" || m == inv.Agent.Model {
		return
	}
	inv.Agent.Model = m
	inv.Executor.Model = m
	if executor != nil {
		executor.Model = m
	}
}

func (l *runnerKiroLease) apiKey() string {
	if l == nil || l.session == nil {
		return ""
	}
	return l.session.APIKey()
}

func (l *runnerKiroLease) cleanup() {
	if l == nil || !l.useKey || l.session == nil {
		return
	}
	l.session.Finish(l.relReason, l.turnCredits, l.turnTrusted, nil)
}

func (l *runnerKiroLease) processResult(r execResult) execResult {
	if l == nil || !l.useKey || l.session == nil {
		return r
	}
	l.turnCredits = r.turnCredits
	l.turnTrusted = r.hasTurnCredits
	l.relReason = keypool.Outcome(l.session.LostReason(), r.status == domain.RunnerTaskSuccess, r.errMsg)
	if lost := l.session.LostReason(); lost != "" {
		// Kill via runCtx was reported by exec.go as RunnerTaskCanceled; report a
		// normal failure so the control plane does not treat it as a user cancel.
		l.turnTrusted = false
		r.status = domain.RunnerTaskFailed
		r.errMsg = "key pool lease lost (" + lost + "): please retry this node"
		r.recoveryState = ""
	}
	return r
}
