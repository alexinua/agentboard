package domain

import "github.com/google/uuid"

const (
	GitProviderGitHub = "github"
	GitProviderGitLab = "gitlab"

	ProjectModeOpenSource = "open_source"
	ProjectModeSolo       = "solo"
	ProjectModeTeam       = "team"

	MergeModeManual          = "manual"
	MergeModeAutoMergeCI     = "auto_merge_ci"
	MergeModeAutoMergeDirect = "auto_merge_direct"
)

type ProjectGitConfig struct {
	ProjectID         uuid.UUID `json:"project_id"`
	GitProvider       *string   `json:"git_provider,omitempty"`
	GitInstallationID string    `json:"git_installation_id"`
	GitRepoFullName   string    `json:"git_repo_full_name"`
	GitHostURL        string    `json:"git_host_url"`
	DefaultBranch     string    `json:"default_branch"`
	ProjectMode       string    `json:"project_mode"`
	AllowSelfReview   bool      `json:"allow_self_review"`
	MergeMode         string    `json:"merge_mode"`
}

type UpdateProjectGitConfigRequest struct {
	GitProvider       *string `json:"git_provider,omitempty"`
	GitInstallationID *string `json:"git_installation_id,omitempty"`
	GitRepoFullName   *string `json:"git_repo_full_name,omitempty"`
	GitHostURL        *string `json:"git_host_url,omitempty"`
	DefaultBranch     *string `json:"default_branch,omitempty"`
	ProjectMode       *string `json:"project_mode,omitempty"`
	AllowSelfReview   *bool   `json:"allow_self_review,omitempty"`
	MergeMode         *string `json:"merge_mode,omitempty"`
}

type AcceptTaskRequest struct {
	ExpectedRevision int             `json:"expected_revision,omitempty"`
	SummaryMD        string          `json:"summary_md,omitempty"`
	PRURL            string          `json:"pr_url,omitempty"`
	PRNumber         *int            `json:"pr_number,omitempty"`
	PRBranch         string          `json:"pr_branch,omitempty"`
	MergeCommitSHA   string          `json:"merge_commit_sha,omitempty"`
	Evidence         []EvidenceInput `json:"evidence,omitempty"`
}

type AcceptTaskResponse struct {
	Task           Task   `json:"task"`
	Merged         bool   `json:"merged"`
	MergeMode      string `json:"merge_mode"`
	MergeCommitSHA string `json:"merge_commit_sha,omitempty"`
	Note           string `json:"note,omitempty"`
}

// PresetDefaults returns the default allow_self_review and merge_mode for a given project_mode preset.
func PresetDefaults(mode string) (allowSelfReview bool, mergeMode string, ok bool) {
	switch mode {
	case ProjectModeOpenSource:
		return false, MergeModeAutoMergeCI, true
	case ProjectModeSolo:
		return true, MergeModeAutoMergeDirect, true
	case ProjectModeTeam:
		return false, MergeModeAutoMergeCI, true
	default:
		return false, "", false
	}
}
