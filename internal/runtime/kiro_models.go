package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// KiroModel is one model `kiro-cli chat --list-models` offers this login.
type KiroModel struct {
	ID, Name string
	// Rate is the credit multiplier (1 for auto).
	Rate float64
}

// KiroModels lists the models of this machine's kiro-cli login. With
// AGENTFLOW_KIRO_DATA_DIR (the platform container) kiro-cli runs on a
// temporary copy of just the login, as a conversation does; otherwise on the
// machine's own HOME.
func KiroModels(ctx context.Context, binary string) ([]KiroModel, error) {
	root, err := os.MkdirTemp("", "loopforge-kiro-models-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(root)
	env := append(os.Environ(), "NO_COLOR=1", "KIRO_NO_AUTO_UPDATE=1", "KIRO_HOME="+filepath.Join(root, ".kiro"))
	if strings.TrimSpace(os.Getenv(kiroDataDirEnv)) != "" {
		data, err := kiroLoginSnapshot(kiroLoginDatabase())
		if err != nil {
			return nil, err
		}
		path := filepath.Join(root, kiroHostDataRel())
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return nil, err
		}
		env = append(env, "HOME="+root, "XDG_DATA_HOME="+filepath.Join(root, ".local", "share"))
		if dir, err := ensureKiroHostRuntime(ctx); err == nil {
			env = append(env, "KIRO_RUNTIME_DIR="+dir)
		}
	}
	cmd := exec.CommandContext(ctx, binary, "chat", "--list-models", "--format", "json")
	cmd.Dir, cmd.Env, cmd.WaitDelay = root, env, time.Second
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("kiro-cli --list-models: %w", err)
	}
	return parseKiroModels(output)
}

func parseKiroModels(output []byte) ([]KiroModel, error) {
	var listing struct {
		Models []struct {
			ID   string  `json:"model_id"`
			Rate float64 `json:"rate_multiplier"`
		} `json:"models"`
	}
	if err := json.Unmarshal(output, &listing); err != nil {
		return nil, fmt.Errorf("kiro-cli --list-models: %w", err)
	}
	var models []KiroModel
	seen := map[string]bool{}
	for _, item := range listing.Models {
		id := strings.TrimSpace(item.ID)
		if id == "" || seen[id] || strings.ContainsAny(id, " \t\r\n") {
			continue
		}
		seen[id] = true
		models = append(models, KiroModel{ID: id, Name: kiroModelName(id), Rate: item.Rate})
	}
	if len(models) == 0 {
		return nil, errors.New("kiro-cli --list-models returned no models")
	}
	return models, nil
}

// kiroModelName turns a Kiro model ID into a display name:
// claude-opus-5.5 → Claude Opus 5.5, gpt-5.6-terra → GPT 5.6 Terra.
func kiroModelName(id string) string {
	words := strings.Split(id, "-")
	for i, word := range words {
		switch word {
		case "gpt", "glm":
			words[i] = strings.ToUpper(word)
		default:
			if word != "" {
				words[i] = strings.ToUpper(word[:1]) + word[1:]
			}
		}
	}
	return strings.Join(words, " ")
}
