package runner

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"agentflow/internal/domain"
)

func TestPreviewInterpolationEnvPlatformWinsAndDockerKept(t *testing.T) {
	got := previewInterpolationEnv(
		map[string]string{"API_KEY": "k", "PREVIEW_ADMIN_PASSWORD": "spoof", "DOCKER_HOST": "tcp://evil", "COMPOSE_FILE": "x", "PATH": "/evil", "AGENTFLOW_X": "ok", "LF_PREVIEW_URL": "http://spoof"},
		map[string]string{"PREVIEW_ADMIN_PASSWORD": "pw", "LF_PREVIEW_ID": "pe-1", "LF_PREVIEW_URL": "https://pe-1.preview.example.com"},
	)
	want := map[string]string{"API_KEY": "k", "AGENTFLOW_X": "ok", "PREVIEW_ADMIN_PASSWORD": "pw", "LF_PREVIEW_ID": "pe-1", "LF_PREVIEW_URL": "https://pe-1.preview.example.com"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("env = %v, want %v", got, want)
	}
	// LF_PREVIEW_ID is always the platform's, even via previewComposeEnv.
	env := previewComposeEnv("pe-1", got, []string{"PATH=/usr/bin"})
	if !slices.Contains(env, "LF_PREVIEW_ID=pe-1") || !slices.Contains(env, "LF_PREVIEW_URL=https://pe-1.preview.example.com") || slices.Contains(env, "PATH=/evil") || slices.Contains(env, "DOCKER_HOST=tcp://evil") {
		t.Fatalf("compose env = %v", env)
	}
}

func TestPreviewEnvFileContentAndWrite(t *testing.T) {
	content, err := previewEnvFileContent(map[string]string{"B": `x$y"q`, "A": "1"})
	if err != nil || string(content) != "A=1\nB=x$y\"q\n" {
		t.Fatalf("content = %q %v", content, err)
	}
	if _, err := previewEnvFileContent(map[string]string{"A": "a\nb"}); err == nil {
		t.Fatal("multi-line value accepted")
	}
	base := t.TempDir()
	path, cleanup, err := writePreviewEnvFile(base, map[string]string{"A": "1"})
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("env file mode = %v %v", info, err)
	}
	if info, err := os.Stat(filepath.Dir(path)); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("secrets dir mode = %v %v", info, err)
	}
	cleanup()
	if _, err := os.Stat(filepath.Join(base, "secrets")); !os.IsNotExist(err) {
		t.Fatalf("secrets dir left after cleanup: %v", err)
	}
}

func TestPreviewCredentialRedactor(t *testing.T) {
	envFile := previewCredentialRedactor(previewCredential{kind: domain.ProjectCredentialEnvFile, env: map[string]string{"TOKEN": "sk-secret-123", "DEBUG": "1", "MODE": "dev"}})
	if got := envFile("token sk-secret-123 debug 1 mode dev\nagain sk-secret-123"); got != "token [redacted] debug 1 mode dev\nagain [redacted]" {
		t.Fatalf("env-file redaction = %q", got)
	}
	token := previewCredentialRedactor(previewCredential{kind: domain.ProjectCredentialToken, env: map[string]string{"T": "abc"}})
	if got := token("value abc"); got != "value [redacted]" {
		t.Fatalf("token redaction = %q", got)
	}
	if got := previewCredentialRedactor(previewCredential{})("plain"); got != "plain" {
		t.Fatalf("no credential = %q", got)
	}
}

func TestValidatePreviewComposeCredentialServices(t *testing.T) {
	cfg := func(meta string) map[string]any {
		var m map[string]any
		raw := `{"x-loopool-preview":` + meta + `,"services":{"web":{"image":"nginx"},"db":{"image":"postgres"},"init":{"image":"x"}}}`
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	within := previewPathWithin("/src")
	if target, errs := validatePreviewCompose(cfg(`{"service":"web","port":80}`), within); len(errs) > 0 || !reflect.DeepEqual(target.Credentials, []string{"db", "init", "web"}) {
		t.Fatalf("default credentials = %v %v", target.Credentials, errs)
	}
	if target, errs := validatePreviewCompose(cfg(`{"service":"web","port":80,"credentials":["web","init"]}`), within); len(errs) > 0 || !reflect.DeepEqual(target.Credentials, []string{"init", "web"}) {
		t.Fatalf("listed credentials = %v %v", target.Credentials, errs)
	}
	if target, errs := validatePreviewCompose(cfg(`{"service":"web","port":80,"credentials":[]}`), within); len(errs) > 0 || len(target.Credentials) != 0 {
		t.Fatalf("empty credentials = %v %v", target.Credentials, errs)
	}
	if _, errs := validatePreviewCompose(cfg(`{"service":"web","port":80,"credentials":["nope"]}`), within); len(errs) != 1 || !strings.Contains(errs[0], `"nope" is not a service`) {
		t.Fatalf("unknown service errs = %v", errs)
	}
	if _, errs := validatePreviewCompose(cfg(`{"service":"web","port":80,"credentials":"web"}`), within); len(errs) != 1 || !strings.Contains(errs[0], "must be a list") {
		t.Fatalf("non-list errs = %v", errs)
	}
}

func TestPreviewComposeOverrideEnvFile(t *testing.T) {
	target := previewComposeTarget{Service: "web", Port: 80, Services: []string{"db", "web"}, Credentials: []string{"web"}}
	raw, err := previewComposeOverride("pe-1", target, false, "/srv/lfpreview/previews/pe-1/secrets/preview.env")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Services map[string]map[string]any `json:"services"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	want := []any{map[string]any{"path": "/srv/lfpreview/previews/pe-1/secrets/preview.env", "required": true, "format": "raw"}}
	if !reflect.DeepEqual(doc.Services["web"]["env_file"], want) {
		t.Fatalf("web env_file = %v", doc.Services["web"]["env_file"])
	}
	if _, ok := doc.Services["db"]["env_file"]; ok {
		t.Fatal("db got the credential env file")
	}
	none, _ := previewComposeOverride("pe-1", target, false, "")
	if strings.Contains(string(none), "env_file") {
		t.Fatalf("override without credential has env_file: %s", none)
	}
}

func TestPreviewDeployUnchangedCredential(t *testing.T) {
	spec := domain.RunnerPreviewSpec{SHA: "abc", Host: "h"}
	ready := previewState{Status: domain.PreviewEnvReady, SHA: "abc", Host: "h", EnvDigest: "d1"}
	if !previewDeployUnchanged(ready, spec, "d1") || previewDeployUnchanged(ready, spec, "d2") || previewDeployUnchanged(ready, spec, "") {
		t.Fatal("credential digest not compared")
	}
	var old previewState
	if err := json.Unmarshal([]byte(`{"status":"ready","sha":"abc","host":"h"}`), &old); err != nil {
		t.Fatal(err)
	}
	if !previewDeployUnchanged(old, spec, "") {
		t.Fatal("legacy state without a credential should stay a no-op")
	}
}

func TestPreviewEnvDigest(t *testing.T) {
	d := &Daemon{cfg: Config{PreviewRoot: t.TempDir()}}
	if got, err := d.previewEnvDigest(nil); err != nil || got != "" {
		t.Fatalf("empty digest = %q %v", got, err)
	}
	a, err := d.previewEnvDigest(map[string]string{"A": "1", "B": "2"})
	if err != nil || a == "" {
		t.Fatal(err)
	}
	b, _ := d.previewEnvDigest(map[string]string{"B": "2", "A": "1"})
	c, _ := d.previewEnvDigest(map[string]string{"A": "1", "B": "3"})
	if a != b || a == c || strings.Contains(a, "1") && len(a) != 64 {
		t.Fatalf("digests a=%s b=%s c=%s", a, b, c)
	}
	if info, err := os.Stat(filepath.Join(d.cfg.PreviewRoot, "env-digest.key")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("digest key = %v %v", info, err)
	}
	again := &Daemon{cfg: d.cfg}
	if same, _ := again.previewEnvDigest(map[string]string{"A": "1", "B": "2"}); same != a {
		t.Fatal("digest key not reused across restarts")
	}
}

// TestPreviewCredentialComposeConfig checks against the local Docker Compose
// that the override's env_file reaches only the chosen services, keeps $ and
// quotes literally and wins over the repository's own env_file, while
// environment: still wins over both. Skipped without docker compose.
func TestPreviewCredentialComposeConfig(t *testing.T) {
	if err := exec.Command("docker", "compose", "version").Run(); err != nil {
		t.Skip("docker compose not available")
	}
	d := &Daemon{}
	if !d.composeEnvFileRaw(t.Context()) {
		t.Skip("docker compose without env_file format: raw")
	}
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "repo.env"), "SHARED=repo\nREPO_ONLY=r\n")
	writeFile(t, filepath.Join(dir, "compose.yaml"), `x-loopool-preview: {service: web, port: 80, credentials: [web]}
services:
  web:
    image: busybox
    env_file: [repo.env]
    environment:
      FIXED: compose
      FROM_CRED: ${API_KEY:-unset}
  db:
    image: busybox
`)
	cred := map[string]string{"API_KEY": `a$b"c`, "SHARED": "cred", "FIXED": "cred"}
	envFile, cleanup, err := writePreviewEnvFile(dir, cred)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	env := previewComposeEnv("pe-cfg", previewInterpolationEnv(cred, nil), os.Environ())
	out, err := previewDockerStdout(t.Context(), env, "compose", "-p", "lf-pe-cfg", "-f", filepath.Join(dir, "compose.yaml"), "config", "--format", "json", "--no-normalize")
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatal(err)
	}
	target, errs := validatePreviewCompose(cfg, previewPathWithin(dir))
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	override, err := previewComposeOverride("pe-cfg", target, false, envFile)
	if err != nil {
		t.Fatal(err)
	}
	overrideFile := filepath.Join(dir, "override.yaml")
	writeFile(t, overrideFile, string(override))
	merged, err := previewDockerStdout(t.Context(), env, "compose", "-p", "lf-pe-cfg", "-f", filepath.Join(dir, "compose.yaml"), "-f", overrideFile, "config", "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Services map[string]struct {
			Environment map[string]*string `json:"environment"`
		} `json:"services"`
	}
	if err := json.Unmarshal([]byte(merged), &result); err != nil {
		t.Fatal(err)
	}
	value := func(svc, name string) string {
		v := result.Services[svc].Environment[name]
		if v == nil {
			return "<nil>"
		}
		return strings.ReplaceAll(*v, "$$", "$")
	}
	for name, want := range map[string]string{"API_KEY": `a$b"c`, "SHARED": "cred", "REPO_ONLY": "r", "FIXED": "compose", "FROM_CRED": `a$b"c`} {
		if got := value("web", name); got != want {
			t.Errorf("web %s = %q, want %q", name, got, want)
		}
	}
	if got := value("db", "API_KEY"); got != "<nil>" {
		t.Errorf("db got API_KEY = %q", got)
	}
}

func TestPreviewInjectable(t *testing.T) {
	got := previewInjectable(map[string]string{"API_KEY": "k", "PATH": "/evil", "home": "/h", "LF_PREVIEW_ID": "spoof", "DOCKER_HOST": "tcp://x"})
	want := map[string]string{"API_KEY": "k", "DOCKER_HOST": "tcp://x"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("injectable = %v, want %v", got, want)
	}
}
