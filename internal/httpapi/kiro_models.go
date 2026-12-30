package httpapi

import (
	"context"
	"errors"
	"log"
	"slices"
	"sync"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/runtime"
)

// kiroFallbackModels is shown until a kiro-cli answers, and when none can.
var kiroFallbackModels = []executorModelInfo{
	{ID: "auto", Name: "Auto"},
	{ID: "claude-opus-5.5", Name: "Claude Opus 5.5"},
	{ID: "claude-sonnet-5.5", Name: "Claude Sonnet 5.5"},
	{ID: "claude-haiku-5.5", Name: "Claude Haiku 5.5"},
	{ID: "gpt-5.6-terra", Name: "GPT 5.6 Terra"},
}

const (
	kiroModelsTTL      = 10 * time.Minute
	kiroModelsRetry    = time.Minute
	kiroModelsWait     = 3 * time.Second
	kiroModelsDeadline = 2 * time.Minute
)

type kiroModelEntry struct {
	models     []executorModelInfo
	until      time.Time
	refreshing chan struct{}
}

// kiroModelCache is keyed by "" for the platform's kiro-cli and by runner ID
// for an execution machine's: each Kiro login has its own plan and models.
var kiroModelCache = struct {
	sync.Mutex
	entries map[string]*kiroModelEntry
}{entries: map[string]*kiroModelEntry{}}

// listPlatformKiroModels is replaceable in tests.
var listPlatformKiroModels = func(ctx context.Context) ([]executorModelInfo, error) {
	bin, err := resolveAssistantEngineBin(runtime.AgentCLIKiro)
	if err != nil {
		return nil, err
	}
	if !runtime.KiroLoginAvailable() {
		return nil, errors.New("kiro-cli has no login")
	}
	listed, err := runtime.KiroModels(ctx, bin)
	if err != nil {
		return nil, err
	}
	models := make([]executorModelInfo, 0, len(listed))
	for _, model := range listed {
		models = append(models, executorModelInfo{ID: model.ID, Name: model.Name})
	}
	return models, nil
}

// listRunnerKiroModels asks an execution machine's kiro-cli (login_models);
// replaceable in tests.
var listRunnerKiroModels = func(ctx context.Context, controls *runnerControlHub, runner domain.Runner) ([]executorModelInfo, error) {
	_, result := runnerLoginModelCatalog(ctx, controls, runner, runtime.AgentCLIKiro, nil)
	if result.Error != "" {
		return nil, errors.New(result.Error)
	}
	models := make([]executorModelInfo, 0, len(result.Models))
	for _, model := range result.Models {
		models = append(models, executorModelInfo{ID: model.ID, Name: firstNonEmpty(model.Name, model.ID)})
	}
	return models, nil
}

// kiroCatalogModels lists the models of the platform's kiro-cli login.
func kiroCatalogModels() []executorModelInfo {
	if models := cachedKiroModels("", listPlatformKiroModels); len(models) > 0 {
		return models
	}
	return slices.Clone(kiroFallbackModels)
}

// kiroRunnerModels lists the models of the kiro-cli login on runner, falling
// back to the platform's list while the machine cannot answer (offline, an
// older Runner, no login).
func kiroRunnerModels(controls *runnerControlHub, runner domain.Runner) []executorModelInfo {
	list := func(ctx context.Context) ([]executorModelInfo, error) {
		return listRunnerKiroModels(ctx, controls, runner)
	}
	if models := cachedKiroModels("runner:"+runner.ID, list); len(models) > 0 {
		return models
	}
	return kiroCatalogModels()
}

// cachedKiroModels returns the last list under key, refreshed in the
// background every kiroModelsTTL. A request waits at most kiroModelsWait for
// a refresh, then gets the last list (nil before the first success).
func cachedKiroModels(key string, list func(context.Context) ([]executorModelInfo, error)) []executorModelInfo {
	c := &kiroModelCache
	c.Lock()
	entry := c.entries[key]
	if entry == nil {
		entry = &kiroModelEntry{}
		c.entries[key] = entry
	}
	if time.Now().Before(entry.until) {
		defer c.Unlock()
		return slices.Clone(entry.models)
	}
	if entry.refreshing == nil {
		done := make(chan struct{})
		entry.refreshing = done
		go refreshKiroModels(entry, done, list)
	}
	done := entry.refreshing
	c.Unlock()
	select {
	case <-done:
	case <-time.After(kiroModelsWait):
	}
	c.Lock()
	defer c.Unlock()
	return slices.Clone(entry.models)
}

func refreshKiroModels(entry *kiroModelEntry, done chan struct{}, list func(context.Context) ([]executorModelInfo, error)) {
	ctx, cancel := context.WithTimeout(context.Background(), kiroModelsDeadline)
	defer cancel()
	models, err := list(ctx)
	c := &kiroModelCache
	c.Lock()
	defer c.Unlock()
	defer close(done)
	entry.refreshing = nil
	if err != nil || len(models) == 0 {
		log.Printf("kiro models: %v", err)
		entry.until = time.Now().Add(kiroModelsRetry)
		return
	}
	entry.models, entry.until = models, time.Now().Add(kiroModelsTTL)
}

// withKiroModels replaces a Kiro catalog's models, deriving family and
// efforts as executorModelCatalogs does.
func withKiroModels(catalog executorModelCatalog, models []executorModelInfo) executorModelCatalog {
	catalog.Models = models
	for i := range catalog.Models {
		id := catalog.Models[i].ID
		catalog.Models[i].Family = assistantModelFamily(id, runtime.AgentCLIKiro)
		catalog.Models[i].Efforts = effortOptions(assistantModelEffortsForBaseURL(runtime.AgentCLIKiro+":"+id, nil, ""))
	}
	return catalog
}

// kiroConversationModels lists Kiro models for a conversation on runnerID:
// the caller's own machine, or one the project shares for conversations.
func (h *assistantHandlers) kiroConversationModels(user domain.User, engine, runnerID, projectID string) ([]assistantModel, bool) {
	if engine != runtime.AgentCLIKiro || runnerID == "" || user.ID <= 0 || h.repo == nil {
		return nil, false
	}
	runner, found := h.repo.Runner(runnerID)
	if !found || !runner.SupportsProvider(runtime.AgentCLIKiro) ||
		(runner.OwnerUserID != user.ID && !h.repo.CanUseConversationRunner(runner, projectID, user.ID)) {
		return nil, false
	}
	listed := kiroRunnerModels(h.runnerControls, runner)
	models := make([]assistantModel, 0, len(listed))
	for _, item := range withKiroModels(executorModelCatalog{}, listed).Models {
		efforts := make([]string, 0, len(item.Efforts))
		for _, effort := range item.Efforts {
			efforts = append(efforts, effort.Value)
		}
		models = append(models, assistantModel{ID: item.ID, Name: item.Name, Family: item.Family, Engine: engine, Efforts: efforts})
	}
	return models, true
}
