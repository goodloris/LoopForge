package runner

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/runtime"
)

// Project credential injection into compose previews
// (docs/proposals/compose-preview-environments.md §10.8). The control plane
// resolves one credential per deploy; the runner writes it to an env file
// outside the checkout, adds it to the chosen services with env_file
// format: raw, exposes it to compose interpolation and deletes the file when
// the deploy ends.

// previewCredential is the credential a deploy injects; empty env injects none.
type previewCredential struct {
	env  map[string]string
	kind string
}

// previewEnvFileRedactMin is the shortest env-file value redacted from
// reports; shorter ones (1, dev, true) are treated as plain configuration.
const previewEnvFileRedactMin = 6

// previewInterpolationSkipped reports a credential variable that goes into
// the containers but not into the compose process environment, where it
// would steer the docker CLI or compose itself (DOCKER_HOST, COMPOSE_FILE…).
func previewInterpolationSkipped(name string) bool {
	key := strings.ToUpper(name)
	switch key {
	case "PATH", "HOME", "USER", "TMPDIR", "XDG_RUNTIME_DIR":
		return true
	}
	for _, prefix := range []string{"DOCKER_", "COMPOSE_", "BUILDKIT_", "BUILDX_"} {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

// previewInterpolationEnv merges a credential under the platform's own
// variables: platform values always win, and variables that would steer
// docker or compose are left out.
func previewInterpolationEnv(credential, platform map[string]string) map[string]string {
	out := make(map[string]string, len(credential)+len(platform))
	for name, value := range credential {
		if !previewInterpolationSkipped(name) {
			out[name] = value
		}
	}
	for name, value := range platform {
		out[name] = value
	}
	return out
}

// previewNotInjected are credential variables the runner never injects
// into preview containers: overriding them replaces the image's own value
// (a credential PATH leaves the container without sh). A repository that
// really needs one sets it under environment: in its compose file.
var previewNotInjected = []string{"PATH", "HOME"}

// previewInjectable drops what a preview never takes from a credential: the
// platform's own preview variables (the control plane refuses them already;
// a spoofed LF_PREVIEW_ID must not reach the containers) and
// previewNotInjected. The credential may still store them.
func previewInjectable(env map[string]string) map[string]string {
	if len(env) == 0 {
		return env
	}
	out := make(map[string]string, len(env))
	for name, value := range env {
		key := strings.ToUpper(name)
		if !slices.Contains(domain.PreviewPlatformVariables, key) && !slices.Contains(previewNotInjected, key) {
			out[name] = value
		}
	}
	return out
}

// previewEnvFileContent renders the credential as KEY=VALUE lines sorted by
// name, for env_file format: raw (values are taken literally).
func previewEnvFileContent(env map[string]string) ([]byte, error) {
	names := make([]string, 0, len(env))
	for name, value := range env {
		if strings.ContainsAny(value, "\r\n\x00") {
			return nil, fmt.Errorf("preview credential %s has a multi-line value", name)
		}
		names = append(names, name)
	}
	slices.Sort(names)
	var b strings.Builder
	for _, name := range names {
		b.WriteString(name)
		b.WriteByte('=')
		b.WriteString(env[name])
		b.WriteByte('\n')
	}
	return []byte(b.String()), nil
}

// writePreviewEnvFile writes the credential to <base>/secrets/preview.env
// (directory 0700, file 0600) and returns its path and a cleanup that
// removes the directory.
func writePreviewEnvFile(base string, env map[string]string) (string, func(), error) {
	dir := filepath.Join(base, "secrets")
	cleanup := func() {
		if err := os.RemoveAll(dir); err != nil {
			fmt.Fprintf(os.Stderr, "preview: remove %s: %v\n", dir, err)
		}
	}
	content, err := previewEnvFileContent(env)
	if err != nil {
		return "", func() {}, err
	}
	if err := os.RemoveAll(dir); err != nil {
		return "", func() {}, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", func() {}, err
	}
	path := filepath.Join(dir, "preview.env")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		cleanup()
		return "", func() {}, err
	}
	return path, cleanup, nil
}

// previewCredentialRedactor masks credential values in what the runner
// reports. env-file credentials skip values shorter than
// previewEnvFileRedactMin; other kinds mask every value.
func previewCredentialRedactor(cred previewCredential) func(string) string {
	env := cred.env
	if cred.kind == domain.ProjectCredentialEnvFile {
		env = make(map[string]string, len(cred.env))
		for name, value := range cred.env {
			if len(value) >= previewEnvFileRedactMin {
				env[name] = value
			}
		}
	}
	mask := runtime.ProjectCredentialRedactor(env)
	if mask == nil {
		return func(s string) string { return s }
	}
	return func(s string) string {
		lines := strings.Split(s, "\n")
		for i, line := range lines {
			lines[i] = mask(line)
		}
		return strings.Join(lines, "\n")
	}
}

// previewEnvDigest identifies the injected credential in state.json without
// storing it: an HMAC of the sorted KEY=VALUE lines under a key kept on the
// preview host. Empty when nothing is injected, as in state files written
// before credentials existed.
func (d *Daemon) previewEnvDigest(env map[string]string) (string, error) {
	if len(env) == 0 {
		return "", nil
	}
	key, err := d.previewDigestKey()
	if err != nil {
		return "", err
	}
	content, err := previewEnvFileContent(env)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	mac.Write(content)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// previewDigestKey reads (or creates) the preview host's digest key.
func (d *Daemon) previewDigestKey() ([]byte, error) {
	path := filepath.Join(d.cfg.PreviewRoot, "env-digest.key")
	if raw, err := os.ReadFile(path); err == nil && len(raw) >= 32 {
		return raw, nil
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(d.cfg.PreviewRoot, 0o755); err != nil {
		return nil, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, key, 0o600); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

// composeEnvFileRaw reports whether the host's Docker Compose accepts
// env_file format: raw and keeps a value literally. The answer is cached
// once known; a docker failure is retried on the next call.
func (d *Daemon) composeEnvFileRaw(ctx context.Context) bool {
	switch d.previewEnvFileRaw.Load() {
	case 1:
		return true
	case 2:
		return false
	}
	ok, err := probeComposeEnvFileRaw(ctx)
	if err != nil {
		return false
	}
	if ok {
		d.previewEnvFileRaw.Store(1)
	} else {
		d.previewEnvFileRaw.Store(2)
	}
	return ok
}

// errPreviewProbe marks a probe that could not run (docker unavailable),
// as opposed to a Compose without format: raw.
var errPreviewProbe = errors.New("compose probe failed")

func probeComposeEnvFileRaw(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "lf-preview-probe-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(dir)
	const want = `a$b"c`
	if err := os.WriteFile(filepath.Join(dir, "probe.env"), []byte("LF_PROBE="+want+"\n"), 0o600); err != nil {
		return false, err
	}
	compose := "services:\n  probe:\n    image: busybox\n    env_file:\n      - path: ./probe.env\n        format: raw\n"
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o600); err != nil {
		return false, err
	}
	if _, err := previewDockerStdout(ctx, previewComposeEnv("pe-probe", nil, os.Environ()), "compose", "version"); err != nil {
		return false, errPreviewProbe
	}
	out, err := previewDockerStdout(ctx, previewComposeEnv("pe-probe", nil, os.Environ()), "compose", "-p", "lf-preview-probe", "-f", filepath.Join(dir, "compose.yaml"), "config", "--format", "json")
	if err != nil {
		return false, nil
	}
	var cfg struct {
		Services map[string]struct {
			Environment map[string]*string `json:"environment"`
		} `json:"services"`
	}
	if json.Unmarshal([]byte(out), &cfg) != nil {
		return false, nil
	}
	got := cfg.Services["probe"].Environment["LF_PROBE"]
	return got != nil && strings.ReplaceAll(*got, "$$", "$") == want, nil
}
