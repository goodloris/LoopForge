package engine

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"strings"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/gitwork"
)

// Compose previews published from a conversation workspace. They reuse the
// SOP node's claim/deploy steps (claimComposePreview, completeComposePreview);
// what differs is where the pushed heads come from and that the deploy
// finishes in the background.

// composePreviewConversationTTL is the default for how long an environment of
// a conversation without a requirement lives after its last deploy;
// AGENTFLOW_COMPOSE_PREVIEW_CONVERSATION_TTL overrides it.
const composePreviewConversationTTL = 72 * time.Hour

// LoadComposePreviewConversationTTL reads
// AGENTFLOW_COMPOSE_PREVIEW_CONVERSATION_TTL, a Go duration such as 72h or
// 720h. 0 keeps conversation environments for as long as their conversation
// exists and is not archived. Unset or invalid values give the 72h default;
// ok is false for an invalid value so the caller can log it.
func LoadComposePreviewConversationTTL() (ttl time.Duration, ok bool) {
	raw := strings.TrimSpace(os.Getenv("AGENTFLOW_COMPOSE_PREVIEW_CONVERSATION_TTL"))
	if raw == "" {
		return composePreviewConversationTTL, true
	}
	if raw == "0" {
		return 0, true
	}
	ttl, err := time.ParseDuration(raw)
	if err != nil || ttl < 0 {
		return composePreviewConversationTTL, false
	}
	return ttl, true
}

// SetComposePreviewConversationTTL sets how long a conversation environment
// lives after its last deploy; 0 keeps it for the conversation's lifetime.
func (e *Engine) SetComposePreviewConversationTTL(ttl time.Duration) {
	if ttl < 0 {
		ttl = composePreviewConversationTTL
	}
	e.composePreviewConversationTTL.Store(int64(ttl))
	e.composePreviewConversationTTLSet.Store(true)
}

// ComposePreviewConversationTTL is the effective conversation environment
// TTL; 0 means the environment lives as long as its conversation.
func (e *Engine) ComposePreviewConversationTTL() time.Duration {
	if !e.composePreviewConversationTTLSet.Load() {
		return composePreviewConversationTTL
	}
	return time.Duration(e.composePreviewConversationTTL.Load())
}

// ConversationPreviewRequest asks to publish the previews of one conversation.
type ConversationPreviewRequest struct {
	ConversationID string
	ProjectID      string
	IssueID        string // the conversation's requirement; empty when unbound
	WorkspaceRunID string // the conversation's bound workspace run
	RequesterID    int64  // whose Git credentials push and fetch
	// CredentialID is the conversation's preview credential, already checked
	// by the caller for the requester. Without one, RepositoryDefaults
	// injects each repository's default credential; otherwise none.
	CredentialID       string
	RepositoryDefaults bool
	// Repositories are the project's registered repositories; agent clones
	// in the workspace are matched against them by remote.
	Repositories []domain.RepositoryContext
	// Branch, when set, deploys that pushed branch instead of guessing it,
	// in every repository without an entry in Branches.
	Branch string
	// Branches picks the pushed branch per repository id, for several
	// repositories that are each ambiguous.
	Branches map[string]string
	// Checkouts lists the workspace's git checkouts (on the machine that
	// holds it); only needed when the workspace has no bound repositories.
	Checkouts func(context.Context, domain.Run) ([]gitwork.Checkout, error)
}

// ConversationPreviewResult lists the environments claimed for deploying
// (they finish in the background), skipped repositories and failures.
type ConversationPreviewResult struct {
	Items   []domain.PreviewEnvironment `json:"items"`
	Skipped []string                    `json:"skipped,omitempty"`
	Errors  []string                    `json:"errors,omitempty"`
}

// StartConversationPreview finds the conversation workspace's pushed heads,
// claims their environments and deploys them in the background. A workspace
// with bound repositories (an SOP workspace the conversation borrowed) is
// committed and pushed first, as the SOP node does; agent-managed clones are
// deployed from the branch the agent already pushed. Nothing claimed is an
// error: PreviewEnvBusyError when every claim was refused, otherwise a
// readable reason.
func (e *Engine) StartConversationPreview(ctx context.Context, req ConversationPreviewRequest) (ConversationPreviewResult, error) {
	cfg := e.ComposePreview()
	runner, err := e.composePreviewRunner(cfg)
	if err != nil {
		return ConversationPreviewResult{}, err
	}
	if req.CredentialID != "" {
		if reason := runner.PreviewCredentialsUnsupportedReason(); reason != "" {
			return ConversationPreviewResult{}, errors.New(reason)
		}
	}
	run, ok := e.repo.RunState(req.WorkspaceRunID)
	if !ok || domain.TerminalRunStatus(run.Status) {
		return ConversationPreviewResult{}, errors.New("对话还没有可用的工作区，请先让助手打开工作区并提交、推送代码")
	}
	issueID := strings.TrimSpace(req.IssueID)
	if issueID == "" {
		issueID = strings.TrimSpace(run.ExecutionContext.IssueID)
	}
	projectID := req.ProjectID
	if projectID == "" {
		projectID = run.ExecutionContext.ProjectID
	}
	owner := composePreviewOwner{ProjectID: projectID, IssueID: issueID, ConversationID: req.ConversationID, RunID: run.ID, UserID: req.RequesterID, CredentialID: req.CredentialID, RepositoryDefaults: req.CredentialID == "" && req.RepositoryDefaults}
	var superseded map[string][]domain.PreviewEnvironment
	if run.IsWorkspace() {
		// The conversation's own workspace: its environments belong to the
		// conversation, whether or not a requirement was linked (Main Bot
		// links one when it registers a PR), so the URL never moves and the
		// conversation's lifetime decides when they go.
		owner.IssueID = ""
		owner.EnvIDs, superseded = e.conversationEnvPins(req.ConversationID)
	}
	var targets []composePreviewTarget
	var out ConversationPreviewResult
	if bound := composePreviewRepositories(run); len(bound) > 0 {
		if !run.IsWorkspace() && (run.Status == "running" || run.Status == "queued") {
			return ConversationPreviewResult{}, errors.New("对话借用的 LOOP 正在执行，请等它的「部署演示环境」节点，或先暂停 LOOP")
		}
		identity := resolveGitIdentity(e.repo, req.RequesterID)
		// An empty message uses the push's default commit message rule.
		heads, err := e.PushConversationWorkspace(ctx, run.ID, req.RequesterID, identity.name, identity.email, "", "")
		if err != nil {
			return ConversationPreviewResult{}, fmt.Errorf("推送工作分支失败：%w", err)
		}
		for _, rc := range bound {
			head := ""
			for _, h := range heads {
				if h.RepositoryID == rc.RepositoryID {
					head = h.Head
				}
			}
			if strings.TrimSpace(head) == "" {
				out.Skipped = append(out.Skipped, e.skipComposePreview(owner, rc, "工作分支没有改动"))
				continue
			}
			targets = append(targets, composePreviewTarget{Repo: rc, Branch: writableWorkBranch(rc), SHA: head})
		}
	} else {
		targets, out.Skipped, err = e.conversationPushedTargets(ctx, owner, run, req)
		if err != nil {
			return ConversationPreviewResult{}, err
		}
	}
	composeFile := run.WorkflowSnapshot.Preview.ComposeFileOrDefault()
	var claims []composePreviewClaim
	busy := 0
	for _, t := range targets {
		claim, skip, err := e.claimComposePreview(ctx, owner, cfg, runner, t, composeFile)
		switch {
		case err != nil:
			if errors.As(err, new(PreviewEnvBusyError)) {
				busy++
			}
			out.Errors = append(out.Errors, fmt.Sprintf("%s：%v", t.Repo.Name, err))
		case skip != "":
			out.Skipped = append(out.Skipped, e.skipComposePreview(owner, t.Repo, skip))
		default:
			claims = append(claims, claim)
			out.Items = append(out.Items, claim.Env)
		}
	}
	if len(claims) == 0 {
		reasons := append(append([]string{}, out.Errors...), out.Skipped...)
		if len(reasons) == 0 {
			reasons = []string{"没有可部署的代码仓库"}
		}
		msg := "没有可部署的演示环境：" + strings.Join(reasons, "；")
		if busy > 0 && busy == len(out.Errors) {
			return out, PreviewEnvBusyError{Message: msg}
		}
		return out, errors.New(msg)
	}
	// The HTTP request or tool call returns now; a deploy takes minutes.
	// ponytail: repositories deploy in parallel on the one preview runner;
	// queue them if a runner cannot take several deploys at once.
	for _, claim := range claims {
		go func(claim composePreviewClaim) {
			if _, err := e.completeComposePreview(context.Background(), owner, cfg, runner, claim); err != nil {
				log.Printf("conversation %s preview %s: %v", req.ConversationID, claim.Env.ID, err)
				return
			}
			// Other environments the conversation workspace deployed for
			// this repository are left over from an earlier key. They go
			// once the pinned one is ready, so a failed deploy still leaves
			// the conversation a working preview. The deploy took minutes:
			// each leftover is claimed only while its row is exactly as read
			// before the publish, so one an SOP run of the requirement (or
			// anyone) redeployed or tore down meanwhile is left alone, and
			// nothing goes if the conversation pins another environment now.
			// A restart before this point leaves them for the next publish
			// or the conversation's own retention rules.
			if pins, _ := e.conversationEnvPins(req.ConversationID); pins[claim.Env.RepositoryID] != claim.Env.ID {
				return
			}
			for _, env := range superseded[claim.Env.RepositoryID] {
				if _, err := e.startUnchangedPreviewTeardown(env); err != nil {
					log.Printf("conversation %s superseded preview %s: %v", req.ConversationID, env.ID, err)
				}
			}
		}(claim)
	}
	return out, nil
}

// PreviewBranchChoice lists the pushed branches a repository could be
// published from when the workspace does not settle it.
type PreviewBranchChoice struct {
	RepositoryID string   `json:"repositoryId"`
	Name         string   `json:"name"`
	Branches     []string `json:"branches"`
}

// PreviewBranchChoiceError asks the caller to pick a branch per repository
// (body.branches, or body.branch when there is one repository).
type PreviewBranchChoiceError struct{ Choices []PreviewBranchChoice }

func (e PreviewBranchChoiceError) Error() string {
	parts := make([]string, 0, len(e.Choices))
	for _, c := range e.Choices {
		parts = append(parts, fmt.Sprintf("%s：工作区对应多个已推送分支（%s）", c.Name, strings.Join(c.Branches, "、")))
	}
	return strings.Join(parts, "；") + "。请为每个仓库选择要部署的分支后重新部署（preview_envs_deploy 传 body.branches：{仓库 ID: 分支}；只有一个仓库时也可传 body.branch）"
}

// conversationPushedTargets maps the agent's clones in the workspace to the
// project's repositories by remote and picks the branch to publish for each:
// req.Branch (or req.Branches) when given; else the branch each clone has
// checked out, whichever it is (the default branch included), once the
// remote tip equals the checked-out commit; only for a detached HEAD, a
// remote branch whose tip is that commit, else one whose tip is a local
// branch head. Several candidates return PreviewBranchChoiceError. The code
// always comes from the remote: an unpushed checkout is skipped with a reason.
// The caller holds the lease.
func (e *Engine) conversationPushedTargets(ctx context.Context, owner composePreviewOwner, run domain.Run, req ConversationPreviewRequest) ([]composePreviewTarget, []string, error) {
	if req.Checkouts == nil {
		return nil, nil, errors.New("无法读取工作区里的代码仓库")
	}
	checkouts, err := req.Checkouts(ctx, run)
	if err != nil {
		return nil, nil, fmt.Errorf("读取工作区里的代码仓库失败：%w", err)
	}
	var targets []composePreviewTarget
	var skipped []string
	var choices []PreviewBranchChoice
	for _, rc := range req.Repositories {
		clones := checkoutsFor(checkouts, rc.CloneURL)
		if len(clones) == 0 {
			continue
		}
		branches, _, err := e.remoteBranchTips(ctx, owner.UserID, rc)
		if err != nil {
			return nil, nil, fmt.Errorf("%s：读取远端分支失败：%w", rc.Name, err)
		}
		branch := strings.TrimSpace(req.Branches[rc.RepositoryID])
		if branch == "" {
			branch = strings.TrimSpace(req.Branch)
		}
		if branch != "" {
			if branches[branch] == "" {
				skipped = append(skipped, e.skipComposePreview(owner, rc, "远端没有分支 "+branch))
			} else {
				targets = append(targets, composePreviewTarget{Repo: rc, Branch: branch, SHA: branches[branch]})
			}
			continue
		}
		picked, unpushed := pickCheckedOutBranches(clones, branches)
		if len(picked) == 0 && len(unpushed) > 0 {
			skipped = append(skipped, e.skipComposePreview(owner, rc, "当前分支 "+strings.Join(unpushed, "、")+" 的最新提交还没推送到远端，请先推送"))
			continue
		}
		if len(picked) == 0 {
			picked = pickDetachedBranches(clones, branches)
		}
		switch len(picked) {
		case 0:
			skipped = append(skipped, e.skipComposePreview(owner, rc, "没有已推送的工作分支：请先提交并推送到远端（本地最新提交需与远端分支一致）"))
		case 1:
			targets = append(targets, composePreviewTarget{Repo: rc, Branch: picked[0], SHA: branches[picked[0]]})
		default:
			choices = append(choices, PreviewBranchChoice{RepositoryID: rc.RepositoryID, Name: rc.Name, Branches: picked})
		}
	}
	if len(choices) > 0 {
		return nil, nil, PreviewBranchChoiceError{Choices: choices}
	}
	if len(targets) == 0 && len(skipped) == 0 {
		return nil, nil, errors.New("工作区里没有本项目登记的代码仓库：请先克隆项目仓库，提交并推送工作分支")
	}
	return targets, skipped, nil
}

// pickCheckedOutBranches returns the branches the clones have checked out
// whose remote tip is the checked-out commit, and those whose remote tip
// differs (not pushed, or no remote branch yet). Any branch counts, the
// default branch too.
func pickCheckedOutBranches(clones []gitwork.Checkout, tips map[string]string) (picked, unpushed []string) {
	for _, clone := range clones {
		branch := strings.TrimSpace(clone.HeadBranch)
		if branch == "" || clone.HeadCommit == "" {
			continue
		}
		if tips[branch] == clone.HeadCommit {
			picked = append(picked, branch)
		} else {
			unpushed = append(unpushed, branch)
		}
	}
	slices.Sort(picked)
	slices.Sort(unpushed)
	return slices.Compact(picked), slices.Compact(unpushed)
}

// pickDetachedBranches is for clones without a checked-out branch (detached
// HEAD, or an older runner that does not report it): the remote branches
// whose tip is a checked-out commit, else those whose tip is a local branch
// head of one of the clones.
func pickDetachedBranches(clones []gitwork.Checkout, tips map[string]string) []string {
	current, heads := map[string]bool{}, map[string]bool{}
	for _, clone := range clones {
		if strings.TrimSpace(clone.HeadBranch) == "" && clone.HeadCommit != "" {
			current[clone.HeadCommit] = true
		}
		for _, head := range clone.Heads {
			heads[head] = true
		}
	}
	for _, want := range []map[string]bool{current, heads} {
		var picked []string
		for branch, sha := range tips {
			if want[sha] {
				picked = append(picked, branch)
			}
		}
		if len(picked) > 0 {
			slices.Sort(picked)
			return picked
		}
	}
	return nil
}

// checkoutsFor returns the checkouts with a remote that is cloneURL.
func checkoutsFor(checkouts []gitwork.Checkout, cloneURL string) []gitwork.Checkout {
	host, path, ok := gitwork.RemoteRepository(cloneURL)
	var out []gitwork.Checkout
	for _, checkout := range checkouts {
		for _, remote := range checkout.Remotes {
			h, p, rok := gitwork.RemoteRepository(remote)
			if ok && rok && h == host && strings.EqualFold(p, path) || strings.TrimSpace(remote) == strings.TrimSpace(cloneURL) {
				out = append(out, checkout)
				break
			}
		}
	}
	return out
}

// remoteBranchTips lists rc's remote branches with their tips and the
// branch the remote HEAD points at (empty when the remote does not say),
// with userID's Git credentials.
func (e *Engine) remoteBranchTips(ctx context.Context, userID int64, rc domain.RepositoryContext) (map[string]string, string, error) {
	ctx = e.previewGitContext(ctx, userID, rc)
	dir, err := os.MkdirTemp("", "lf-preview-remote-")
	if err != nil {
		return nil, "", err
	}
	defer os.RemoveAll(dir)
	// Only HEAD and branches: hosts can carry many refs/pull/* or similar.
	raw, err := gitwork.C(ctx, dir, "ls-remote", "--symref", rc.CloneURL, "HEAD", "refs/heads/*")
	if err != nil {
		return nil, "", explainGitAuthFailure(err, true)
	}
	tips, defaultBranch := parseRemoteBranchTips(raw)
	return tips, defaultBranch, nil
}

// parseRemoteBranchTips reads `git ls-remote --symref` output.
func parseRemoteBranchTips(raw string) (map[string]string, string) {
	tips, defaultBranch := map[string]string{}, ""
	for _, line := range strings.Split(raw, "\n") {
		left, ref, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok {
			continue
		}
		if target, symref := strings.CutPrefix(left, "ref: "); symref {
			if ref == "HEAD" {
				defaultBranch, _ = strings.CutPrefix(target, "refs/heads/")
			}
			continue
		}
		if branch, isHead := strings.CutPrefix(ref, "refs/heads/"); isHead {
			tips[branch] = left
		}
	}
	return tips, defaultBranch
}

// conversationEnvPins picks, per repository, the environment a conversation
// keeps publishing its own workspace to: the most recently deployed live one
// it deployed from a conversation workspace. Without one the conversation key
// applies. Environments created before conversation workspaces stopped
// following their requirement can be keyed by the requirement, so the pick
// keeps their URL; the other candidates of the repository are returned as
// superseded. Environments an SOP run redeployed since (their last run is not
// a workspace) are the SOP's and never picked.
func (e *Engine) conversationEnvPins(conversationID string) (pins map[string]string, superseded map[string][]domain.PreviewEnvironment) {
	picked := map[string]domain.PreviewEnvironment{}
	superseded = map[string][]domain.PreviewEnvironment{}
	workspace := map[string]bool{}
	for _, env := range e.repo.PreviewEnvironmentsByConversation(conversationID, "") {
		if env.RepositoryID == "" || env.Status == domain.PreviewEnvDestroyed || env.Status == domain.PreviewEnvDestroying {
			continue
		}
		isWorkspace, seen := workspace[env.LastRunID]
		if !seen {
			run, err := e.repo.RunHeader(env.LastRunID)
			isWorkspace = err == nil && run.IsWorkspace()
			workspace[env.LastRunID] = isWorkspace
		}
		if !isWorkspace {
			continue
		}
		current, ok := picked[env.RepositoryID]
		if ok && !previewLastDeploy(env).After(previewLastDeploy(current)) {
			superseded[env.RepositoryID] = append(superseded[env.RepositoryID], env)
			continue
		}
		if ok {
			superseded[env.RepositoryID] = append(superseded[env.RepositoryID], current)
		}
		picked[env.RepositoryID] = env
	}
	pins = make(map[string]string, len(picked))
	for repositoryID, env := range picked {
		pins[repositoryID] = env.ID
	}
	return pins, superseded
}

// TeardownConversationPreviews starts tearing down the environments a
// conversation without a requirement deployed; requirement environments are
// shared with SOP runs and follow the requirement. It returns how many
// teardowns started.
func (e *Engine) TeardownConversationPreviews(conversationID string) int {
	started := 0
	for _, env := range e.repo.PreviewEnvironmentsByConversation(conversationID, "") {
		if env.IssueID != "" || env.Status == domain.PreviewEnvDestroyed {
			continue
		}
		if _, ok, err := e.StartPreviewTeardown(env.ID); err != nil {
			log.Printf("conversation %s preview teardown %s: %v", conversationID, env.ID, err)
		} else if ok {
			started++
		}
	}
	return started
}

// conversationPreviewDue reports whether an environment of a conversation
// without a requirement should go: the conversation was deleted or archived,
// or, with a non-zero conversation TTL, its last deploy is older than the TTL.
// ponytail: the sweep looks each conversation up by primary key, once per
// environment per minute; batch these lookups with the issue lookups if
// conversation previews grow into the hundreds.
func (e *Engine) conversationPreviewDue(env domain.PreviewEnvironment, now time.Time) bool {
	exists, archived, err := e.repo.AssistantSessionPresence(env.ConversationID)
	if err != nil {
		log.Printf("compose preview sweep %s: conversation lookup: %v", env.ID, err)
		return false
	}
	if !exists || archived {
		return true
	}
	ttl := e.ComposePreviewConversationTTL()
	return ttl > 0 && env.Status != domain.PreviewEnvDeploying && now.Sub(previewLastDeploy(env)) > ttl
}

// conversationKeepsPreview reports whether a requirement environment is kept
// by the conversation that last deployed it: only with a zero conversation
// TTL (conversation environments live as long as their conversation), and
// only while that conversation exists and is not archived. A failed lookup
// keeps the environment this round.
func (e *Engine) conversationKeepsPreview(env domain.PreviewEnvironment) bool {
	if env.ConversationID == "" || e.ComposePreviewConversationTTL() != 0 {
		return false
	}
	exists, archived, err := e.repo.AssistantSessionPresence(env.ConversationID)
	if err != nil {
		log.Printf("compose preview sweep %s: conversation lookup: %v", env.ID, err)
		return true
	}
	return exists && !archived
}

func previewLastDeploy(env domain.PreviewEnvironment) time.Time {
	if env.DeployedAt.IsZero() {
		return env.UpdatedAt
	}
	return env.DeployedAt
}

// Retention rules of a compose preview environment, as listed for
// administrators: what ends it besides a manual teardown.
const (
	// PreviewRetentionConversation: the conversation is deleted or archived.
	PreviewRetentionConversation = "conversation"
	// PreviewRetentionConversationTTL: the conversation is deleted or
	// archived, or ExpiresAt passes without a new deploy.
	PreviewRetentionConversationTTL = "conversation_ttl"
	// PreviewRetentionRequirement: the requirement ends or its MRs are all
	// merged or closed.
	PreviewRetentionRequirement = "requirement"
	// PreviewRetentionManual: nothing; only a manual teardown.
	PreviewRetentionManual = "manual"
)

// PreviewRetention is the rule that will tear an environment down.
type PreviewRetention struct {
	Rule string `json:"rule"`
	// ExpiresAt is nil when nothing time-based removes the environment
	// (a pointer so the zero time is omitted instead of sent as year 1).
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
}

// PreviewRetentionOf mirrors previewTeardownDue for display. conversationLive
// says whether env.ConversationID exists and is not archived; a conversation
// environment whose conversation is gone keeps its rule (the next sweep
// removes it), and callers show conversationLive beside it. A deploying
// environment has no expiry yet: the sweep skips it and the deploy resets it.
func (e *Engine) PreviewRetentionOf(env domain.PreviewEnvironment, conversationLive bool) PreviewRetention {
	ttl := e.ComposePreviewConversationTTL()
	switch {
	case env.IssueID == "" && env.ConversationID != "":
		if ttl == 0 {
			return PreviewRetention{Rule: PreviewRetentionConversation}
		}
		if env.Status == domain.PreviewEnvDeploying {
			return PreviewRetention{Rule: PreviewRetentionConversationTTL}
		}
		expires := previewLastDeploy(env).Add(ttl)
		return PreviewRetention{Rule: PreviewRetentionConversationTTL, ExpiresAt: &expires}
	case env.IssueID != "":
		if ttl == 0 && env.ConversationID != "" && conversationLive {
			return PreviewRetention{Rule: PreviewRetentionConversation}
		}
		return PreviewRetention{Rule: PreviewRetentionRequirement}
	}
	return PreviewRetention{Rule: PreviewRetentionManual}
}
