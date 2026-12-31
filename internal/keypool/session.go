package keypool

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

// ErrUseLegacy signals callers should fall back to OAuth login copy when
// explicitly allowed (LOOPOOL_KEYPOOL_FALLBACK=legacy).
var ErrUseLegacy = errors.New("use legacy kiro login")

var keepaliveTick = time.Second // overridable in package tests

// Session manages one leased API key for a single kiro-cli invocation: local
// deadline (never using pool-side grace on the client), background renewal and
// idempotent release with usage reporting.
type Session struct {
	Client   *Client
	Req      AcquireRequest
	WaitSecs int

	mu           sync.Mutex
	leaseID      string
	key          string
	model        string
	resumeOK     bool
	renewSecs    int
	deadlineMono time.Time
	deadlineWall time.Time
	lost         string
	runCtx       context.Context
	runCancel    context.CancelFunc
	finishOnce   sync.Once
}

func NewSession(client *Client, req AcquireRequest, waitSecs int) *Session {
	if waitSecs < 0 {
		waitSecs = 0
	}
	return &Session{Client: client, Req: req, WaitSecs: waitSecs}
}

// LeaseID returns the active lease ID ("" before Start).
func (s *Session) APIKey() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.key
}

func (s *Session) LeaseID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.leaseID
}

// Model returns the model chosen by the pool for this lease ("" when the pool
// did not return one, e.g. model preferences are not configured).
func (s *Session) Model() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.model
}

// maxStartDelay caps the pool-provided jitter so a bad response cannot stall a run.
const maxStartDelay = 300 * time.Second

// waitStartDelay sleeps for the pool-provided start jitter, aborting early if
// ctx is canceled. Returns ctx.Err() on cancellation.
func waitStartDelay(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (s *Session) markDeadline(expiresIn int) {
	now := time.Now()
	if expiresIn <= 0 {
		expiresIn = 1
	}
	s.deadlineMono = now.Add(time.Duration(expiresIn) * time.Second)
	s.deadlineWall = time.Unix(now.Unix()+int64(expiresIn), 0)
}

func (s *Session) remaining() time.Duration {
	mono := time.Until(s.deadlineMono)
	wall := time.Until(s.deadlineWall)
	if wall < mono {
		return wall
	}
	return mono
}

func (s *Session) triggerLost(reason string) {
	s.mu.Lock()
	if s.lost != "" {
		s.mu.Unlock()
		return
	}
	s.lost = reason
	cancel := s.runCancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *Session) LostReason() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lost
}

func (s *Session) renewOnce(ctx context.Context) error {
	rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	resp, err := s.Client.Renew(rctx, s.leaseIDSnapshot())
	cancel()
	if err != nil {
		return err
	}
	return s.applyRenew(resp)
}

func (s *Session) leaseIDSnapshot() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.leaseID
}

func (s *Session) applyRenew(resp *RenewResponse) error {
	if resp.State == "ok" || resp.State == "switch_next" {
		s.mu.Lock()
		s.markDeadline(resp.ExpiresInSecs)
		if resp.RenewSecs > 0 {
			s.renewSecs = resp.RenewSecs
		}
		s.mu.Unlock()
		return nil
	}
	return errors.New("server stop")
}

func isFatalRenewError(err error) bool {
	var ae *APIError
	if !errors.As(err, &ae) {
		return false
	}
	if ae.Status == 409 && (ae.Code == "lease_expired" || ae.Code == "lease_mismatch") {
		return true
	}
	return ae.Status == 503 && ae.Code == "keypool_disabled"
}

// Start acquires a lease (bounded backoff up to WaitSecs for transient
// unavailable states) and starts keepalive using ctx for parent cancellation.
// Returns (apiKey, resumeOK, error). ErrUseLegacy only occurs when fallback is
// enabled and the pool explicitly reports keypool_disabled.
func (s *Session) Start(ctx context.Context, fallbackLegacy bool) (string, bool, error) {
	s.mu.Lock()
	keepCtx, runCancel := context.WithCancel(ctx)
	s.runCtx = keepCtx
	s.runCancel = runCancel
	s.mu.Unlock()

	deadline := time.Now().Add(time.Duration(s.WaitSecs) * time.Second)
	backoff := time.Second
	for {
		if s.remainingParentCanceled(ctx) {
			return "", false, ctx.Err()
		}
		actx, cancel := context.WithTimeout(ctx, 8*time.Second)
		resp, err := s.Client.Acquire(actx, s.Req)
		cancel()
		if err == nil {
			delay := time.Duration(resp.StartDelaySecs * float64(time.Second))
			if delay < 0 {
				delay = 0
			}
			if delay > maxStartDelay {
				delay = maxStartDelay
			}
			s.mu.Lock()
			s.leaseID = resp.LeaseID
			s.key = resp.Key
			s.model = strings.TrimSpace(resp.Model)
			s.resumeOK = resp.ResumeOK
			s.renewSecs = resp.RenewSecs
			if s.renewSecs <= 0 {
				s.renewSecs = 60
			}
			s.markDeadline(resp.ExpiresInSecs)
			key, resumeOK := s.key, s.resumeOK
			s.mu.Unlock()
			if werr := waitStartDelay(ctx, delay); werr != nil {
				// Canceled while waiting for the jitter: release the lease so it
				// does not sit idle until expiry, and report the cancellation.
				s.Finish("failed", 0, false, nil)
				return "", false, werr
			}
			go s.keepAlive(keepCtx, keepaliveTick)
			return key, resumeOK, nil
		}
		var ae *APIError
		if errors.As(err, &ae) {
			if ae.Status == 503 && ae.Code == "keypool_disabled" {
				if fallbackLegacy {
					return "", false, ErrUseLegacy
				}
				return "", false, errors.New("key pool is disabled")
			}
		}
		now := time.Now()
		if now.Add(backoff).After(deadline) || s.WaitSecs == 0 {
			return "", false, errors.New("key pool: no lease available before acquire timeout")
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", false, ctx.Err()
		case <-timer.C:
		}
		if backoff < 10*time.Second {
			backoff *= 2
		}
	}
}

func (s *Session) remainingParentCanceled(ctx context.Context) bool {
	return ctx.Err() != nil
}

func (s *Session) keepAlive(ctx context.Context, tick time.Duration) {
	lastRenew := time.Now()
	if tick <= 0 {
		tick = time.Second
	}
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.mu.Lock()
			if s.lost != "" {
				s.mu.Unlock()
				return
			}
			rem := s.remaining()
			renewSecs := time.Duration(s.renewSecs) * time.Second
			s.mu.Unlock()
			if rem <= 0 {
				s.triggerLost("lease_expired_local")
				return
			}
			if now.Sub(lastRenew) >= renewSecs {
				lastRenew = now
				err := s.renewOnce(ctx)
				if err != nil {
					if isFatalRenewError(err) || strings.Contains(err.Error(), "server stop") {
						s.triggerLost("renew_stop")
						return
					}
					// Transient network errors are tolerated until local deadline.
				}
			}
		}
	}
}

// RunContext returns the child context canceled when the lease is lost or its
// local deadline expires (falls back to a fresh child of parent before Start).
func (s *Session) RunContext(parent context.Context) context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runCtx != nil {
		return s.runCtx
	}
	ctx, cancel := context.WithCancel(parent)
	s.runCtx = ctx
	s.runCancel = cancel
	return ctx
}

// Finish releases the lease once (best-effort, independent of process ctx).
func (s *Session) Finish(reason string, turnCredits float64, trusted bool, models []string) {
	s.finishOnce.Do(func() {
		lid := s.leaseIDSnapshot()
		if lid == "" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		_ = s.Client.Release(ctx, lid, ReleaseRequest{
			TurnCredits: turnCredits, Trusted: trusted, Reason: reason, Models: models,
		})
	})
}

// Outcome maps invocation result facts to pool release reasons.
func Outcome(lostReason string, runOK bool, errText string) string {
	if lostReason != "" {
		return "lease_lost"
	}
	if runOK {
		return "done"
	}
	low := strings.ToLower(errText)
	for _, marker := range []string{"quota", "credit", "usage limit", "额度", "配额"} {
		if strings.Contains(low, marker) {
			return "quota_error"
		}
	}
	return "failed"
}
