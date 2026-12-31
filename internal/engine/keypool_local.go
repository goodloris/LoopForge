package engine

import (
	"context"
	"errors"
	"strings"
	"sync"

	"agentflow/internal/domain"
	"agentflow/internal/keypool"
	"agentflow/internal/runtime"
)

var (
	localPoolMu      sync.Mutex
	localPoolClients = map[string]*keypool.Client{}
)

func sharedLocalPoolClient(cfg keypool.Config) (*keypool.Client, error) {
	key := cfg.BaseURL + "|" + cfg.TokenFile
	localPoolMu.Lock()
	defer localPoolMu.Unlock()
	if c := localPoolClients[key]; c != nil {
		return c, nil
	}
	c, err := keypool.NewClient(cfg)
	if err != nil {
		return nil, err
	}
	localPoolClients[key] = c
	return c, nil
}

// runLocalWithOptionalKiroPool wraps a cloud-mode kiro-cli invocation with a
// per-invocation lease when LOOPOOL_KEYPOOL is enabled. Remote runner dispatches
// are handled on the runner daemon itself and never pass through here.
func runLocalWithOptionalKiroPool(ctx context.Context, kind, model, runID, nodeID string,
	clearResume func(), setModel func(string), run func(context.Context, runtime.EventSink) (string, error), sink runtime.EventSink) (string, error) {
	if kind != "kiro" {
		return run(ctx, sink)
	}
	cfg := keypool.ConfigFromEnv(nil)
	if !cfg.Enabled {
		return run(ctx, sink)
	}
	client, err := sharedLocalPoolClient(cfg)
	if err != nil {
		if cfg.Fallback == "legacy" {
			return run(ctx, sink)
		}
		return "", errors.New("key pool client unavailable on platform")
	}
	sess := keypool.NewSession(client, keypool.AcquireRequest{
		Holder: "platform:" + runID, SessionID: runID + ":" + nodeID,
		RunID: runID, NodeID: nodeID, Model: strings.TrimSpace(model),
	}, cfg.AcquireWaitSecs)
	_, resumeOK, err := sess.Start(ctx, cfg.Fallback == "legacy")
	if err == keypool.ErrUseLegacy {
		return run(ctx, sink)
	}
	if err != nil {
		return "", errors.New("key pool lease unavailable on platform")
	}
	if !resumeOK {
		clearResume()
	}
	if chosen := strings.TrimSpace(sess.Model()); chosen != "" && chosen != model && setModel != nil {
		setModel(chosen)
	}
	runCtx := runtime.WithKiroKey(sess.RunContext(ctx), sess.APIKey())

	turnSum := 0.0
	turnKnown := false
	wrappedSink := func(ev domain.TelemetryEvent) {
		if ev.Name == "usage.final" && ev.Attributes != nil {
			if reported, ok := ev.Attributes["turnCreditsReported"].(bool); ok && reported {
				if v, ok := ev.Attributes["turnCredits"].(float64); ok {
					turnSum += v
					turnKnown = true
				}
			}
		}
		sink(ev)
	}

	out, runErr := run(runCtx, wrappedSink)
	lost := sess.LostReason()
	relReason := keypool.Outcome(lost, runErr == nil, errString(runErr))
	relTrusted := turnKnown
	if lost != "" {
		// Ordinary error (not wrapping context.Canceled) so engine failNode marks
		// the node failed with a clear reason rather than user-canceling it.
		runErr = errors.New("key pool lease lost (" + lost + "): please retry this node")
		relTrusted = false
	}
	sess.Finish(relReason, turnSum, relTrusted, nil)
	return out, runErr
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
