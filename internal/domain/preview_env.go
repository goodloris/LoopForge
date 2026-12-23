package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
)

// Compose preview environments: one isolated `docker compose` project per
// requirement × repository on a dedicated preview runner. Design:
// docs/proposals/compose-preview-environments.md.

const (
	PreviewKindCompose = "compose"

	// PreviewDefaultComposeFile is relative to the repository root.
	PreviewDefaultComposeFile = ".loopool/preview/compose.yaml"
	// PreviewLegacyComposeFile is the default before the .loopool rename;
	// repositories that still carry it keep deploying.
	PreviewLegacyComposeFile = ".loopforge/preview/compose.yaml"

	PreviewEnvDeploying  = "deploying"
	PreviewEnvReady      = "ready"
	PreviewEnvFailed     = "failed"
	PreviewEnvDestroying = "destroying"
	PreviewEnvDestroyed  = "destroyed"
)

// PreviewEnvID is the stable environment id for an issue and repository, so
// a rerun keeps the same URL. Callers without an issue pass the
// conversation ID (conversation deploys) or the run ID (SOP runs).
func PreviewEnvID(issueID, repositoryID string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(issueID) + "\x00" + strings.TrimSpace(repositoryID)))
	return "pe-" + hex.EncodeToString(sum[:])[:10]
}

// PreviewCredentialNone is a conversation's explicit choice to inject no
// credential into its demo environments, not even the repository default.
const PreviewCredentialNone = "none"

// PreviewEnvironment is the control-plane record of one compose preview.
type PreviewEnvironment struct {
	ID        string `json:"id"` // PreviewEnvID
	ProjectID string `json:"projectId"`
	IssueID   string `json:"issueId,omitempty"`
	// ConversationID is the conversation that last deployed it; for an
	// environment without a requirement it is also the id owner (envId).
	ConversationID string `json:"conversationId,omitempty"`
	RepositoryID   string `json:"repositoryId"`
	RunnerID       string `json:"runnerId"`
	LastRunID      string `json:"lastRunId,omitempty"`
	Branch         string `json:"branch,omitempty"`
	SHA            string `json:"sha,omitempty"`
	Status         string `json:"status"`
	URL            string `json:"url,omitempty"`
	LastError      string `json:"lastError,omitempty"`
	// CredentialID is the project credential the last deploy injected
	// (empty: none); DeployedBy is the user who started that deploy. Both
	// are written with the deploy claim.
	CredentialID string `json:"credentialId,omitempty"`
	DeployedBy   int64  `json:"deployedById,omitempty"`
	// View fields filled by the HTTP layer; never stored.
	Credential      *PreviewCredentialRef `json:"credential,omitempty"`
	DeployedByName  string                `json:"deployedByName,omitempty"`
	CredentialStale bool                  `json:"credentialStale,omitempty"`
	// Access is what the injected credential lets project readers see: its
	// access notes and member-visible variables, with current values. Nil
	// for other callers and when nothing is visible. CanOpen says the caller
	// may open the environment (it is ready and they read its project).
	Access  *PreviewAccess `json:"access,omitempty"`
	CanOpen bool           `json:"canOpen"`
	// ClaimNonce identifies the last deploy or teardown claim. Every claim
	// writes a new one, so it tells whether the row changed since it was read.
	ClaimNonce  string    `json:"-"`
	DeployedAt  time.Time `json:"deployedAt,omitempty"`
	DestroyedAt time.Time `json:"destroyedAt,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// PreviewCredentialRef is credential metadata shown with a preview; never
// a value.
type PreviewCredentialRef struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Kind      string   `json:"kind,omitempty"`
	Variables []string `json:"variables"`
	Disabled  bool     `json:"disabled,omitempty"`
	Deleted   bool     `json:"deleted,omitempty"`
}

// PreviewAccess is the access block of a demo environment card. Notes is
// the credential's access notes split into text and variable references
// (Value filled); Variables lists every member-visible variable.
type PreviewAccess struct {
	Notes     []PreviewAccessSegment  `json:"notes,omitempty"`
	Variables []PreviewAccessVariable `json:"variables"`
}

type PreviewAccessSegment struct {
	Text     string `json:"text,omitempty"`
	Variable string `json:"variable,omitempty"`
	Value    string `json:"value,omitempty"`
}

type PreviewAccessVariable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// RunnerPreviewSpec is the payload of preview_deploy / preview_teardown.
// Teardown only needs EnvID.
type RunnerPreviewSpec struct {
	EnvID       string            `json:"envId"`
	ComposeFile string            `json:"composeFile,omitempty"` // relative to the repository root; default PreviewDefaultComposeFile
	Host        string            `json:"host,omitempty"`        // URL host without port, used for the Caddy route
	Env         map[string]string `json:"env,omitempty"`         // compose interpolation variables set by the platform (LF_PREVIEW_ID)
	Ref         string            `json:"ref,omitempty"`         // branch
	SHA         string            `json:"sha,omitempty"`
	// AllowEgress is the platform egress switch stamped by the control
	// plane: when true the runner's override leaves the default and
	// repository networks non-internal, so the preview can reach the
	// internet. Off by default (the preview has no outbound route).
	AllowEgress bool `json:"allowEgress,omitempty"`
}

// ComposeFileOrDefault returns the compose file path relative to the repository root.
func (s RunnerPreviewSpec) ComposeFileOrDefault() string {
	if file := strings.TrimSpace(s.ComposeFile); file != "" {
		return file
	}
	return PreviewDefaultComposeFile
}

// PreviewComposeFileCandidates lists the paths to look for, in order. The
// default and the legacy default (which LOOPs saved before the rename carry
// explicitly) are the same choice: the .loopool file first, then the
// .loopforge one. Any other path is used as given.
func PreviewComposeFileCandidates(file string) []string {
	file = strings.TrimSpace(file)
	if file == "" || file == PreviewDefaultComposeFile || file == PreviewLegacyComposeFile {
		return []string{PreviewDefaultComposeFile, PreviewLegacyComposeFile}
	}
	return []string{file}
}

// RunnerPreviewResult is the JSON Result of a preview task. The URL is not
// reported: the control plane derives it from the env id.
type RunnerPreviewResult struct {
	Status   string `json:"status"` // PreviewEnvReady after deploy, PreviewEnvDestroyed after teardown
	SHA      string `json:"sha,omitempty"`
	Seconds  int    `json:"seconds,omitempty"`
	LogsTail string `json:"logsTail,omitempty"`
	// Leftover is set by teardown: resources still labelled lf.preview=<envId>.
	Leftover *RunnerPreviewLeftover `json:"leftover,omitempty"`
}

type RunnerPreviewLeftover struct {
	Containers int `json:"containers"`
	Volumes    int `json:"volumes"`
	Networks   int `json:"networks"`
	// Images built by the preview (labelled by the runner's override).
	Images int `json:"images"`
}
