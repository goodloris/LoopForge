package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"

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

// LoopPreviewCredential checks the credential a LOOP's 部署演示环境 step
// injects (run.WorkflowSnapshot.Preview.CredentialID) before anything is
// claimed: the LOOP must belong to the run's project, the credential must
// still exist and be enabled, the run's responsible user must be allowed to
// use the project's credentials, and the preview host must be able to inject
// it. A deleted or disabled credential fails the step rather than deploying
// without it. Empty without a credential.
func (e *Engine) LoopPreviewCredential(ctx context.Context, run domain.Run, runner domain.Runner) (string, error) {
	wf := run.WorkflowSnapshot
	id := wf.Preview.PreviewCredentialID()
	if id == "" {
		return "", nil
	}
	projectID := run.ExecutionContext.ProjectID
	if wf.Generic || projectID == "" || projectID != wf.ProjectID {
		return "", fmt.Errorf("请将 LOOP 复制到当前项目后重新选择演示环境凭据")
	}
	meta, found, err := e.repo.ProjectCredential(ctx, projectID, id)
	switch {
	case err != nil:
		return "", fmt.Errorf("读取演示环境凭据失败：%w", err)
	case !found:
		return "", fmt.Errorf("「部署演示环境」选定的演示环境凭据已删除，请在 LOOP 设计器里重新选择")
	case meta.Disabled:
		return "", fmt.Errorf("「部署演示环境」选定的演示环境凭据「%s」已停用", meta.Name)
	}
	project, found := e.repo.Project(projectID)
	user, signedIn := e.repo.User(run.ExecutionContext.ResponsibleUserID)
	if !found || !signedIn {
		return "", fmt.Errorf("运行责任人无权使用演示环境凭据「%s」", meta.Name)
	}
	if use, _ := domain.ProjectCredentialAccess(project, user.ID, e.repo.IsPlatformAdmin(user.LoginName)); !use {
		return "", fmt.Errorf("运行责任人 %s 无权使用演示环境凭据「%s」", user.LoginName, meta.Name)
	}
	if reason := runner.PreviewCredentialsUnsupportedReason(); reason != "" {
		return "", errors.New(reason)
	}
	return id, nil
}

// composePreviewCredential is the credential one repository's deploy
// injects: the deploy's own choice (already checked by the caller), else,
// with RepositoryDefaults, the repository's PreviewCredentialID, else none.
// A repository default is checked like a choice: it must be enabled and
// the deployer allowed to use the project's credentials, or the deploy of
// that repository fails with the reason instead of running without it.
func (e *Engine) composePreviewCredential(ctx context.Context, owner composePreviewOwner, runner domain.Runner, rc domain.RepositoryContext) (string, error) {
	if owner.CredentialID != "" || !owner.RepositoryDefaults {
		return owner.CredentialID, nil
	}
	repository, ok := e.repo.Repository(rc.RepositoryID)
	id := strings.TrimSpace(repository.PreviewCredentialID)
	if !ok || id == "" || owner.ProjectID == "" || repository.ProjectID != owner.ProjectID {
		return "", nil
	}
	meta, found, err := e.repo.ProjectCredential(ctx, owner.ProjectID, id)
	switch {
	case err != nil:
		return "", fmt.Errorf("读取演示环境凭据失败：%w", err)
	case !found:
		return "", fmt.Errorf("仓库设置的演示环境凭据已删除，请在仓库设置里重新选择")
	case meta.Disabled:
		return "", fmt.Errorf("仓库设置的演示环境凭据「%s」已停用", meta.Name)
	}
	project, found := e.repo.Project(owner.ProjectID)
	user, signedIn := e.repo.User(owner.UserID)
	if !found || !signedIn {
		return "", fmt.Errorf("部署人无权使用仓库设置的演示环境凭据「%s」", meta.Name)
	}
	if use, _ := domain.ProjectCredentialAccess(project, user.ID, e.repo.IsPlatformAdmin(user.LoginName)); !use {
		return "", fmt.Errorf("部署人 %s 无权使用仓库设置的演示环境凭据「%s」", user.LoginName, meta.Name)
	}
	if reason := runner.PreviewCredentialsUnsupportedReason(); reason != "" {
		return "", errors.New(reason)
	}
	return id, nil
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
