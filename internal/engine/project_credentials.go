package engine

import (
	"context"
	"errors"
	"fmt"

	"agentflow/internal/domain"
)

func (e *Engine) ResolveRunProjectCredentialEnv(ctx context.Context, run domain.Run) (map[string]string, error) {
	wf := run.WorkflowSnapshot
	if len(wf.ProjectCredentialIDs) == 0 {
		return nil, nil
	}
	projectID := run.ExecutionContext.ProjectID
	if wf.Generic || projectID == "" || projectID != wf.ProjectID {
		return nil, fmt.Errorf("请将 LOOP 复制到当前项目后重新绑定凭据")
	}
	project, found := e.repo.Project(projectID)
	user, signedIn := e.repo.User(run.ExecutionContext.ResponsibleUserID)
	if !found || project.ID != projectID || !signedIn {
		return nil, fmt.Errorf("运行责任人无权使用项目凭据")
	}
	use, _ := domain.ProjectCredentialAccess(project, user.ID, e.repo.IsPlatformAdmin(user.LoginName))
	if !use {
		return nil, fmt.Errorf("运行责任人无权使用项目凭据")
	}
	return e.repo.ResolveProjectCredentialEnv(ctx, projectID, wf.ProjectCredentialIDs)
}

func (e *Engine) requireProjectCredentialRunner(workflow domain.WorkflowDefinition, runnerID string) error {
	if len(workflow.ProjectCredentialIDs) == 0 || runnerID == "" {
		return nil
	}
	runner, ok := e.repo.Runner(runnerID)
	if !ok || !runner.SupportsProjectCredentials() {
		return fmt.Errorf("执行机器需升级至 %s 才能使用项目凭据", domain.RunnerVersionProjectCredentials)
	}
	return nil
}

// ResolvePreviewCredentialEnv decrypts the credential a claimed
// preview_deploy task injects, re-checking at claim time that the task still
// matches its environment's deploy claim on this runner and that the user
// who started the deploy may still use the project's credentials. The kind
// selects the runner's redaction rule.
func (e *Engine) ResolvePreviewCredentialEnv(ctx context.Context, task domain.RunnerTask, runner domain.Runner) (map[string]string, string, error) {
	if len(task.ProjectCredentialIDs) == 0 {
		return nil, "", nil
	}
	if task.Preview == nil || len(task.ProjectCredentialIDs) != 1 {
		return nil, "", fmt.Errorf("演示环境任务的凭据绑定无效")
	}
	env, ok := e.repo.PreviewEnvironment(task.Preview.EnvID)
	if !ok || env.Status != domain.PreviewEnvDeploying || env.RunnerID != runner.ID || task.RunnerID != runner.ID ||
		env.CredentialID == "" || env.CredentialID != task.ProjectCredentialIDs[0] {
		return nil, "", fmt.Errorf("演示环境的凭据选择已变化，请重新部署")
	}
	if reason := runner.PreviewCredentialsUnsupportedReason(); reason != "" {
		return nil, "", errors.New(reason)
	}
	meta, found, err := e.repo.ProjectCredential(ctx, env.ProjectID, env.CredentialID)
	if err != nil {
		return nil, "", err
	}
	if !found {
		return nil, "", fmt.Errorf("本次部署选定的演示环境凭据已删除，请在「演示」面板重新选择后部署")
	}
	if meta.Disabled {
		return nil, "", fmt.Errorf("演示环境凭据「%s」已停用", meta.Name)
	}
	project, found := e.repo.Project(env.ProjectID)
	user, signedIn := e.repo.User(env.DeployedBy)
	if !found || !signedIn {
		return nil, "", fmt.Errorf("演示环境的部署人已无权使用项目凭据")
	}
	if use, _ := domain.ProjectCredentialAccess(project, user.ID, e.repo.IsPlatformAdmin(user.LoginName)); !use {
		return nil, "", fmt.Errorf("部署人 %s 已无权使用项目凭据「%s」", user.LoginName, meta.Name)
	}
	values, meta, err := e.repo.ResolvePreviewCredentialEnv(ctx, env.ProjectID, env.CredentialID)
	if err != nil {
		return nil, "", err
	}
	return values, meta.Kind, nil
}
