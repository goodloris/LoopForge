package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"agentflow/internal/domain"
)

func resetKiroModelCache(t *testing.T) {
	t.Helper()
	platform, runner := listPlatformKiroModels, listRunnerKiroModels
	clear := func() {
		kiroModelCache.Lock()
		kiroModelCache.entries = map[string]*kiroModelEntry{}
		kiroModelCache.Unlock()
	}
	clear()
	t.Cleanup(func() { listPlatformKiroModels, listRunnerKiroModels = platform, runner; clear() })
}

func TestKiroModelsPerMachine(t *testing.T) {
	resetKiroModelCache(t)
	listPlatformKiroModels = func(context.Context) ([]executorModelInfo, error) { return nil, errors.New("no login") }
	listRunnerKiroModels = func(_ context.Context, _ *runnerControlHub, runner domain.Runner) ([]executorModelInfo, error) {
		if runner.ID == "offline" {
			return nil, errors.New("offline")
		}
		return []executorModelInfo{{ID: "auto", Name: "Auto"}, {ID: runner.ID + "-model", Name: "Only on " + runner.ID}}, nil
	}
	if got := kiroCatalogModels(); len(got) != len(kiroFallbackModels) {
		t.Fatalf("platform without login = %+v", got)
	}
	if got := kiroRunnerModels(nil, domain.Runner{ID: "a"}); len(got) != 2 || got[1].ID != "a-model" {
		t.Fatalf("machine a = %+v", got)
	}
	if got := kiroRunnerModels(nil, domain.Runner{ID: "b"}); len(got) != 2 || got[1].ID != "b-model" {
		t.Fatalf("machine b = %+v", got)
	}
	if got := kiroRunnerModels(nil, domain.Runner{ID: "offline"}); len(got) != len(kiroFallbackModels) {
		t.Fatalf("offline machine falls back to the platform list = %+v", got)
	}
}

func TestKiroModelsFollowRunnerOverHTTP(t *testing.T) {
	resetKiroModelCache(t)
	listPlatformKiroModels = func(context.Context) ([]executorModelInfo, error) { return nil, errors.New("no login") }
	listRunnerKiroModels = func(_ context.Context, _ *runnerControlHub, runner domain.Runner) ([]executorModelInfo, error) {
		return []executorModelInfo{{ID: "claude-sonnet-5.6", Name: "Claude Sonnet 5.6"}}, nil
	}
	f := cvBNewHTTPFixture(t)
	project := domain.Project{ID: "kiro-models", Name: "Kiro models", OwnerID: f.user.ID}
	if err := f.s.PutProject(project); err != nil {
		t.Fatal(err)
	}
	runner := domain.Runner{ID: "kiro-box", OwnerUserID: f.user.ID, Status: domain.RunnerStatusOnline, RunnerVersion: domain.RunnerVersionConversationCLI,
		Runtimes: []domain.RunnerRuntime{{Provider: "kiro", Status: domain.RuntimeStatusOnline}}}
	if err := f.s.PutRunner(runner); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetRunnerSharedProjects(runner.ID, f.user.ID, []string{project.ID}); err != nil {
		t.Fatal(err)
	}
	rec := cvBRequest(t, f, http.MethodGet, "/api/executor-models?projectId="+project.ID+"&runnerId="+runner.ID, nil, true)
	var catalogs map[string]executorModelCatalog
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &catalogs) != nil {
		t.Fatalf("executor models = %d: %s", rec.Code, rec.Body)
	}
	if models := catalogs["kiro"].Models; len(models) != 1 || models[0].ID != "claude-sonnet-5.6" || models[0].Family == "" || len(models[0].Efforts) == 0 {
		t.Fatalf("kiro on its machine = %+v", catalogs["kiro"])
	}
	rec = cvBRequest(t, f, http.MethodGet, "/api/assistant/models?executor=kiro&runnerId="+runner.ID, nil, true)
	var chat assistantModelCatalog
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &chat) != nil {
		t.Fatalf("chat models = %d: %s", rec.Code, rec.Body)
	}
	if len(chat.Models) != 1 || chat.Models[0].ID != "claude-sonnet-5.6" || chat.Default != "claude-sonnet-5.6" {
		t.Fatalf("chat kiro on its machine = %+v", chat)
	}
	other := domain.Runner{ID: "someone-else", OwnerUserID: f.user.ID + 1000, Status: domain.RunnerStatusOnline,
		Runtimes: []domain.RunnerRuntime{{Provider: "kiro", Status: domain.RuntimeStatusOnline}}}
	if err := f.s.PutRunner(other); err != nil {
		t.Fatal(err)
	}
	rec = cvBRequest(t, f, http.MethodGet, "/api/assistant/models?executor=kiro&runnerId="+other.ID, nil, true)
	if json.Unmarshal(rec.Body.Bytes(), &chat) != nil || len(chat.Models) != len(kiroFallbackModels) {
		t.Fatalf("another user's machine must not answer: %+v", chat)
	}
}
