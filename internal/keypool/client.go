// Package keypool provides a thin client for leasing Kiro API keys (ksk_) from
// a ShiftKey key pool. It never handles OAuth login databases or refresh tokens.
package keypool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Enabled         bool
	BaseURL         string
	TokenFile       string
	Fallback        string // "wait" (default) or "legacy"
	AcquireWaitSecs int
}

// ConfigFromEnv reads runner/engine environment variables. Token itself is
// never read from the environment (so it never leaks via /proc/<pid>/environ).
func ConfigFromEnv(lookup func(string) string) Config {
	if lookup == nil {
		lookup = os.Getenv
	}
	enabled := false
	switch strings.ToLower(strings.TrimSpace(lookup("LOOPOOL_KEYPOOL"))) {
	case "1", "true", "on", "yes":
		enabled = true
	}
	wait := 120
	if raw := strings.TrimSpace(lookup("LOOPOOL_KEYPOOL_ACQUIRE_WAIT_SECS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 && n <= 3600 {
			wait = n
		}
	}
	fallback := strings.ToLower(strings.TrimSpace(lookup("LOOPOOL_KEYPOOL_FALLBACK")))
	if fallback != "legacy" {
		fallback = "wait"
	}
	return Config{
		Enabled:         enabled,
		BaseURL:         strings.TrimRight(strings.TrimSpace(lookup("LOOPOOL_KEYPOOL_URL")), "/"),
		TokenFile:       strings.TrimSpace(lookup("LOOPOOL_KEYPOOL_TOKEN_FILE")),
		Fallback:        fallback,
		AcquireWaitSecs: wait,
	}
}

// LoadToken reads the bearer token from a file (recommended mode 0600). It is
// kept in daemon memory only and never placed in the environment.
func LoadToken(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	tok := strings.TrimSpace(string(raw))
	if tok == "" {
		return "", errors.New("key pool token file is empty")
	}
	return tok, nil
}

type APIError struct {
	Status int
	Code   string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("key pool API error status=%d code=%s", e.Status, e.Code)
}

type AcquireRequest struct {
	Holder    string   `json:"holder,omitempty"`
	SessionID string   `json:"session_id,omitempty"`
	RunID     string   `json:"run_id,omitempty"`
	NodeID    string   `json:"node_id,omitempty"`
	Model     string   `json:"model,omitempty"`
	Models    []string `json:"models,omitempty"`
}

type AcquireResponse struct {
	LeaseID        string  `json:"lease_id"`
	KeyID          string  `json:"key_id"`
	Key            string  `json:"key"`
	ExpiresInSecs  int     `json:"expires_in_secs"`
	RenewSecs      int     `json:"renew_secs"`
	ResumeOK       bool    `json:"resume_ok"`
	Model          string  `json:"model,omitempty"`            // 服务端按模型偏好实际选中的模型
	StartDelaySecs float64 `json:"start_delay_secs,omitempty"` // 启动错峰随机延迟（秒）
}

type RenewResponse struct {
	State         string `json:"state"` // ok | switch_next | stop
	Reason        string `json:"reason"`
	ExpiresInSecs int    `json:"expires_in_secs"`
	RenewSecs     int    `json:"renew_secs"`
}

type ReleaseRequest struct {
	TurnCredits float64  `json:"turn_credits"`
	Trusted     bool     `json:"trusted"`
	Reason      string   `json:"reason"` // done | failed | quota_error | lease_lost
	Models      []string `json:"models,omitempty"`
}

type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

func NewClient(cfg Config) (*Client, error) {
	if cfg.BaseURL == "" {
		return nil, errors.New("LOOPOOL_KEYPOOL_URL is empty")
	}
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("LOOPOOL_KEYPOOL_URL must be an http(s) URL")
	}
	if cfg.TokenFile == "" {
		return nil, errors.New("LOOPOOL_KEYPOOL_TOKEN_FILE is empty")
	}
	tok, err := LoadToken(cfg.TokenFile)
	if err != nil {
		return nil, fmt.Errorf("read key pool token file: %w", err)
	}
	return &Client{BaseURL: cfg.BaseURL, Token: tok, HTTP: &http.Client{Timeout: 30 * time.Second}}, nil
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func (c *Client) post(ctx context.Context, path string, payload, out any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.Token)
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		code := ""
		var parsed struct {
			Code string `json:"code"`
		}
		if json.Unmarshal(body, &parsed) == nil {
			code = parsed.Code
		}
		return &APIError{Status: resp.StatusCode, Code: code}
	}
	if out != nil {
		return json.Unmarshal(body, out)
	}
	return nil
}

func (c *Client) Acquire(ctx context.Context, req AcquireRequest) (*AcquireResponse, error) {
	var out AcquireResponse
	if err := c.post(ctx, "/api/v1/keys/lease", req, &out); err != nil {
		return nil, err
	}
	if out.LeaseID == "" || out.Key == "" {
		return nil, errors.New("key pool returned an incomplete lease response")
	}
	return &out, nil
}

func (c *Client) Renew(ctx context.Context, leaseID string) (*RenewResponse, error) {
	var out RenewResponse
	if err := c.post(ctx, "/api/v1/keys/leases/"+url.PathEscape(leaseID)+"/renew", map[string]any{}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) Release(ctx context.Context, leaseID string, body ReleaseRequest) error {
	return c.post(ctx, "/api/v1/keys/leases/"+url.PathEscape(leaseID)+"/release", body, nil)
}
