package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"agentflow/internal/domain"
	"agentflow/internal/runtime"
)

func TestRunLocalKiroPoolDisabledPassthrough(t *testing.T) {
	t.Setenv("LOOPOOL_KEYPOOL", "0")
	called := false
	_, err := runLocalWithOptionalKiroPool(context.Background(), "kiro", "m", "r", "n",
		func() { t.Fatal("clearResume should not run") },
		func(c context.Context, s runtime.EventSink) (string, error) {
			called = true
			if runtime.KiroKeyFromContext(c) != "" {
				t.Fatal("key should not be in ctx when disabled")
			}
			return "legacy-ok", nil
		}, func(domain.TelemetryEvent) {})
	if err != nil || !called {
		t.Fatalf("passthrough failed: err=%v", err)
	}
}

func TestRunLocalKiroPoolEndToEndWithFakeServer(t *testing.T) {
	var mu sync.Mutex
	var rel map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/v1/keys/lease":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"lease_id": "EL-1", "key_id": "EK-1", "key": "ksk_local_pool_key_1",
				"expires_in_secs": 120, "renew_secs": 30, "resume_ok": false,
			})
		case "/api/v1/keys/leases/EL-1/release":
			rel = map[string]any{}
			_ = json.NewDecoder(r.Body).Decode(&rel)
			_ = json.NewEncoder(w).Encode(map[string]any{"released": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	tokFile := filepath.Join(t.TempDir(), "token")
	_ = os.WriteFile(tokFile, []byte("local-pool-tok"), 0o600)
	t.Setenv("LOOPOOL_KEYPOOL", "1")
	t.Setenv("LOOPOOL_KEYPOOL_URL", srv.URL)
	t.Setenv("LOOPOOL_KEYPOOL_TOKEN_FILE", tokFile)
	t.Setenv("LOOPOOL_KEYPOOL_FALLBACK", "wait")
	t.Setenv("LOOPOOL_KEYPOOL_ACQUIRE_WAIT_SECS", "0")

	resumeCleared := false
	out, err := runLocalWithOptionalKiroPool(context.Background(), "kiro", "claude-haiku-5.5", "run-9", "node-2",
		func() { resumeCleared = true },
		func(c context.Context, s runtime.EventSink) (string, error) {
			if got := runtime.KiroKeyFromContext(c); got != "ksk_local_pool_key_1" {
				t.Errorf("key in ctx=%q", got)
			}
			s(domain.TelemetryEvent{Category: "usage", Name: "usage.final",
				Attributes: map[string]any{"turnCredits": 0.75, "turnCreditsReported": true}})
			s(domain.TelemetryEvent{Category: "usage", Name: "usage.final",
				Attributes: map[string]any{"turnCredits": 0.5, "turnCreditsReported": true}})
			return "done", nil
		}, func(domain.TelemetryEvent) {})

	if err != nil || out != "done" || !resumeCleared {
		t.Fatalf("out=%q err=%v resumeCleared=%v", out, err, resumeCleared)
	}
	mu.Lock()
	defer mu.Unlock()
	if rel["reason"] != "done" || rel["trusted"] != true || rel["turn_credits"].(float64) != 1.25 {
		t.Fatalf("release=%v", rel)
	}
}

func TestRunLocalKiroPoolFallbackLegacyOnDisabledPool(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": "keypool_disabled"})
	}))
	defer srv.Close()
	tokFile := filepath.Join(t.TempDir(), "token")
	_ = os.WriteFile(tokFile, []byte("tok"), 0o600)
	t.Setenv("LOOPOOL_KEYPOOL", "1")
	t.Setenv("LOOPOOL_KEYPOOL_URL", srv.URL)
	t.Setenv("LOOPOOL_KEYPOOL_TOKEN_FILE", tokFile)
	t.Setenv("LOOPOOL_KEYPOOL_FALLBACK", "legacy")
	t.Setenv("LOOPOOL_KEYPOOL_ACQUIRE_WAIT_SECS", "0")

	legacyUsed := false
	_, err := runLocalWithOptionalKiroPool(context.Background(), "kiro", "", "r", "n",
		func() { t.Fatal("resume should not be cleared on legacy fallback") },
		func(c context.Context, s runtime.EventSink) (string, error) {
			legacyUsed = true
			return "legacy", nil
		}, func(domain.TelemetryEvent) {})
	if err != nil || !legacyUsed {
		t.Fatalf("expected legacy fallback, err=%v legacy=%v", err, legacyUsed)
	}

	// And non-legacy fallback must return a normal error (not context.Canceled).
	t.Setenv("LOOPOOL_KEYPOOL_FALLBACK", "wait")
	_, err = runLocalWithOptionalKiroPool(context.Background(), "kiro", "", "r", "n", func() {},
		func(c context.Context, s runtime.EventSink) (string, error) {
			t.Fatal("run should not be called when acquire fails")
			return "", nil
		}, func(domain.TelemetryEvent) {})
	if err == nil || errors.Is(err, context.Canceled) {
		t.Fatalf("want non-canceled error, got %v", err)
	}
}
