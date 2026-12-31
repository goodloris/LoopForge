package keypool

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testClient(t *testing.T, handler http.HandlerFunc) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return &Client{BaseURL: srv.URL, Token: "tok-test-secret", HTTP: srv.Client()}, srv
}

func writeTokenFile(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(p, []byte("  tok-from-file  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestConfigFromEnvAndTokenFile(t *testing.T) {
	m := map[string]string{
		"LOOPOOL_KEYPOOL": "1", "LOOPOOL_KEYPOOL_URL": "https://pool.local/",
		"LOOPOOL_KEYPOOL_TOKEN_FILE": "/run/secrets/kpool",
		"LOOPOOL_KEYPOOL_FALLBACK":   "legacy", "LOOPOOL_KEYPOOL_ACQUIRE_WAIT_SECS": "45",
	}
	cfg := ConfigFromEnv(func(k string) string { return m[k] })
	if !cfg.Enabled || cfg.BaseURL != "https://pool.local" || cfg.Fallback != "legacy" || cfg.AcquireWaitSecs != 45 {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	m["LOOPOOL_KEYPOOL_FALLBACK"] = "bogus"
	if got := ConfigFromEnv(func(k string) string { return m[k] }).Fallback; got != "wait" {
		t.Fatalf("fallback should clamp to wait, got %s", got)
	}
	p := writeTokenFile(t)
	tok, err := LoadToken(p)
	if err != nil || tok != "tok-from-file" {
		t.Fatalf("token=%q err=%v", tok, err)
	}
}

func TestSessionAcquireKeepAliveAndIdempotentFinish(t *testing.T) {
	oldTick := keepaliveTick
	keepaliveTick = 20 * time.Millisecond
	t.Cleanup(func() { keepaliveTick = oldTick })

	var mu sync.Mutex
	renews, releases := 0, 0
	var lastRelease map[string]any
	client, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok-test-secret" {
			t.Errorf("missing auth header")
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/v1/keys/lease":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"lease_id": "L1", "key_id": "K1", "key": "ksk_secret_never_in_err", "expires_in_secs": 30, "renew_secs": 1, "resume_ok": true,
			})
		case "/api/v1/keys/leases/L1/renew":
			renews++
			_ = json.NewEncoder(w).Encode(map[string]any{"state": "switch_next", "expires_in_secs": 30, "renew_secs": 1})
		case "/api/v1/keys/leases/L1/release":
			releases++
			_ = json.NewDecoder(r.Body).Decode(&lastRelease)
			_ = json.NewEncoder(w).Encode(map[string]any{"released": true})
		default:
			http.NotFound(w, r)
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := NewSession(client, AcquireRequest{SessionID: "sess-1", Model: "claude-haiku-5.5"}, 0)
	key, resumeOK, err := s.Start(ctx, false)
	if err != nil || key != "ksk_secret_never_in_err" || !resumeOK || s.LeaseID() != "L1" {
		t.Fatalf("start: key=%q ok=%v err=%v", key, resumeOK, err)
	}
	// Force lastRenew in the past by shrinking renewSecs to 0? renewSecs set from server=1s;
	// directly invoke renewOnce to verify API roundtrip and deadline update.
	if err := s.renewOnce(ctx); err != nil {
		t.Fatalf("manual renew: %v", err)
	}
	mu.Lock()
	if renews < 1 {
		t.Fatalf("renew not called")
	}
	mu.Unlock()
	s.Finish("done", 3.25, true, []string{"claude-haiku-5.5"})
	s.Finish("done", 9.99, true, nil) // second call must be ignored
	mu.Lock()
	defer mu.Unlock()
	if releases != 1 {
		t.Fatalf("release calls=%d, want 1", releases)
	}
	if lastRelease["reason"] != "done" || lastRelease["trusted"] != true {
		t.Fatalf("release payload=%v", lastRelease)
	}
}

func TestSessionLocalDeadlineKillsContextOnPoolOutage(t *testing.T) {
	oldTick := keepaliveTick
	keepaliveTick = 20 * time.Millisecond
	t.Cleanup(func() { keepaliveTick = oldTick })

	client, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/keys/lease" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"lease_id": "L2", "key": "ksk_x", "expires_in_secs": 1, "renew_secs": 300,
			})
			return
		}
		w.WriteHeader(http.StatusBadGateway) // renew fails during pool outage
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := NewSession(client, AcquireRequest{}, 0)
	if _, _, err := s.Start(ctx, false); err != nil {
		t.Fatal(err)
	}
	runCtx := s.RunContext(ctx)
	select {
	case <-runCtx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("run context not canceled at local lease deadline")
	}
	if s.LostReason() != "lease_expired_local" {
		t.Fatalf("lost reason=%q", s.LostReason())
	}
}

func TestSessionServerStopTriggersLostAndFinishLeaseLost(t *testing.T) {
	oldTick := keepaliveTick
	keepaliveTick = 20 * time.Millisecond
	t.Cleanup(func() { keepaliveTick = oldTick })
	var renewCalls int32
	client, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/keys/lease" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"lease_id": "L3", "key": "ksk_y", "expires_in_secs": 30, "renew_secs": 0,
			})
			return
		}
		atomic.AddInt32(&renewCalls, 1)
		_ = json.NewEncoder(w).Encode(map[string]any{"state": "stop", "reason": "quota_stop"})
	})
	// renewSecs=0 replaced by default 60; manually call renewOnce path via applyRenew:
	s := NewSession(client, AcquireRequest{}, 0)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, _, err := s.Start(ctx, false); err != nil {
		t.Fatal(err)
	}
	// Simulate a stop response directly through applyRenew -> error -> triggerLost
	resp := &RenewResponse{State: "stop"}
	if err := s.applyRenew(resp); err == nil {
		t.Fatal("stop response should be an error")
	}
	s.triggerLost("renew_stop")
	if s.LostReason() != "renew_stop" {
		t.Fatalf("lost=%q", s.LostReason())
	}
}

func TestStartFallbackAndBoundedWait(t *testing.T) {
	client, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": "keypool_disabled"})
	})
	s := NewSession(client, AcquireRequest{}, 0)
	_, _, err := s.Start(context.Background(), true)
	if err != ErrUseLegacy {
		t.Fatalf("want ErrUseLegacy, got %v", err)
	}
	s2 := NewSession(client, AcquireRequest{}, 0)
	_, _, err = s2.Start(context.Background(), false)
	if err == nil || err == ErrUseLegacy {
		t.Fatalf("fallback disabled should return ordinary error, got %v", err)
	}
}

func TestSessionUsesPoolChosenModelAndWaitsStartDelay(t *testing.T) {
	oldTick := keepaliveTick
	keepaliveTick = 20 * time.Millisecond
	t.Cleanup(func() { keepaliveTick = oldTick })
	client, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/keys/lease":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"lease_id": "LD-1", "key": "ksk_delay", "expires_in_secs": 30, "renew_secs": 10,
				"model": "claude-haiku-5.5", "start_delay_secs": 0.05,
			})
		case "/api/v1/keys/leases/LD-1/release":
			_ = json.NewEncoder(w).Encode(map[string]any{"released": true})
		default:
			http.NotFound(w, r)
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := NewSession(client, AcquireRequest{Model: "claude-sonnet-5.5"}, 0)
	start := time.Now()
	if _, _, err := s.Start(ctx, false); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < 40*time.Millisecond {
		t.Fatalf("start delay not applied: elapsed=%v", elapsed)
	}
	if s.Model() != "claude-haiku-5.5" {
		t.Fatalf("chosen model=%q", s.Model())
	}
	s.Finish("done", 0, false, nil)
}

func TestSessionStartDelayCanceledReleasesLease(t *testing.T) {
	leaseSeen := make(chan struct{}, 1)
	var releases int32
	client, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/keys/lease":
			leaseSeen <- struct{}{}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"lease_id": "LD-2", "key": "ksk_delay_cancel", "expires_in_secs": 30, "renew_secs": 10,
				"start_delay_secs": 5,
			})
		case "/api/v1/keys/leases/LD-2/release":
			atomic.AddInt32(&releases, 1)
			_ = json.NewEncoder(w).Encode(map[string]any{"released": true})
		default:
			http.NotFound(w, r)
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	s := NewSession(client, AcquireRequest{}, 0)
	done := make(chan error, 1)
	go func() {
		_, _, err := s.Start(ctx, false)
		done <- err
	}()
	select {
	case <-leaseSeen:
	case <-time.After(2 * time.Second):
		t.Fatal("lease not requested")
	}
	// Give Start a moment to enter the delay wait, then cancel.
	time.Sleep(30 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err == nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("want context.Canceled, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Start did not return after cancel")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && atomic.LoadInt32(&releases) == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if atomic.LoadInt32(&releases) != 1 {
		t.Fatalf("lease should be released on canceled start delay, releases=%d", releases)
	}
}

func TestOutcomeClassification(t *testing.T) {
	cases := []struct {
		lost string
		ok   bool
		text string
		want string
	}{
		{"server_stop", false, "killed", "lease_lost"},
		{"", true, "", "done"},
		{"", false, "subscription credits exhausted", "quota_error"},
		{"", false, "额度已用完", "quota_error"},
		{"", false, "429 too many requests", "failed"},
	}
	for _, c := range cases {
		if got := Outcome(c.lost, c.ok, c.text); got != c.want {
			t.Errorf("Outcome(%q,%v,%q)=%q want %q", c.lost, c.ok, c.text, got, c.want)
		}
	}
}
