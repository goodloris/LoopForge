package runtime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKiroAPIKeyModeUsesPrivateHomeAndSkipsWarmup(t *testing.T) {
	ws := t.TempDir()
	home := WorkspaceAgentCLIHome(ws, "kiro-key-test")
	if err := os.MkdirAll(home.Path(), 0o700); err != nil {
		t.Fatal(err)
	}
	argv, env, err := applyKiroLogin(AgentCLIOptions{Docker: false, Sandboxed: false}, home, home.Path(),
		[]string{"kiro-cli", "chat", "--v3", "--no-interactive", "hi"}, "ksk_pool_secret_key_1")
	if err != nil {
		t.Fatalf("applyKiroLogin key mode: %v", err)
	}
	if env["KIRO_API_KEY"] != "ksk_pool_secret_key_1" {
		t.Fatalf("KIRO_API_KEY missing in env: %+v", env)
	}
	keyHome := env["HOME"]
	if keyHome == home.Path() || !strings.Contains(keyHome, ".loopool-keypool-home") {
		t.Fatalf("expected dedicated private sub-home, got %s", keyHome)
	}
	for _, rel := range []string{
		"Library/Application Support/kiro-cli/data.sqlite3",
		".local/share/kiro-cli/data.sqlite3",
	} {
		if _, err := os.Stat(filepath.Join(keyHome, rel)); !os.IsNotExist(err) {
			t.Fatalf("data.sqlite3 should not exist at %s (err=%v)", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(keyHome, ".kiro", "settings", "cli.json")); err != nil {
		t.Fatalf("cli.json should be written under private key home: %v", err)
	}
	joined := strings.Join(argv, " ")
	if strings.Contains(joined, "chat --list-models") {
		t.Fatalf("Key mode must skip OAuth refresh --list-models warmup: %s", joined)
	}
	if !strings.Contains(joined, `exec "$@"`) {
		t.Fatalf("wrapper should exec real kiro command: %s", joined)
	}
	// Machine workspace parent must not receive a fake login database.
	if _, err := os.Stat(filepath.Join(home.Path(), "Library", "Application Support", "kiro-cli", "data.sqlite3")); !os.IsNotExist(err) {
		t.Fatalf("login db must not be written at parent home")
	}
}

func TestKiroOAuthModeKeepsWarmupAndNoKeyInEnv(t *testing.T) {
	ws := t.TempDir()
	home := WorkspaceAgentCLIHome(ws, "kiro-oauth-test")
	// Non-sandbox OAuth path returns without wrapper script; test sandboxed copy path fails without
	// login DB, so assert non-sandbox returns clean env without KIRO_API_KEY.
	_, env, err := applyKiroLogin(AgentCLIOptions{}, home, home.Path(), []string{"kiro-cli", "chat"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := env["KIRO_API_KEY"]; ok {
		t.Fatalf("OAuth mode must not inject KIRO_API_KEY")
	}
	// Direct wrapper check: OAuth wrapper includes warmup
	w := kiroWrapperArgv(AgentCLIOptions{}, true, "kiro-cli", "chat")
	if !strings.Contains(strings.Join(w, " "), "chat --list-models") {
		t.Fatalf("OAuth wrapper lost --list-models warmup: %v", w)
	}
}

func TestWithCredentialEnvKeysDedup(t *testing.T) {
	var c CommandSpec
	c = WithCredentialEnvKeys(c, "KIRO_API_KEY")
	c = WithCredentialEnvKeys(c, "KIRO_API_KEY")
	if len(c.credentialEnvKeys) != 1 || c.credentialEnvKeys[0] != "KIRO_API_KEY" {
		t.Fatalf("credentialEnvKeys=%v", c.credentialEnvKeys)
	}
}

func TestWithKiroKeyContextHelpers(t *testing.T) {
	if KiroKeyFromContext(context.Background()) != "" {
		t.Fatal("empty ctx should have no key")
	}
	ctx := WithKiroKey(context.Background(), "  ksk_ctx_key_123  ")
	if KiroKeyFromContext(ctx) != "ksk_ctx_key_123" {
		t.Fatalf("ctx key=%q", KiroKeyFromContext(ctx))
	}
}
