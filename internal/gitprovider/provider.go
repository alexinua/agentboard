package gitprovider

import (
	"context"
	"errors"
	"time"
)

// ErrNotConfigured is returned when a provider (GitHub App / GitLab) is not configured via env credentials.
var ErrNotConfigured = errors.New("git provider is not configured on this server")

type TokenPermission string

const (
	PermissionReadOnly  TokenPermission = "read_only"
	PermissionWriteTask TokenPermission = "write_task"
)

type EphemeralToken struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
	Branch    string    `json:"branch"`
	CloneURL  string    `json:"clone_url"`
}

type PRStatus struct {
	Number    int    `json:"number"`
	URL       string `json:"url"`
	Branch    string `json:"branch"`
	State     string `json:"state"` // open | merged | closed
	Mergeable bool   `json:"mergeable"`
	ChecksOK  bool   `json:"checks_ok"`
	ChecksMsg string `json:"checks_msg,omitempty"`
}

type MergeResult struct {
	Merged    bool   `json:"merged"`
	CommitSHA string `json:"commit_sha,omitempty"`
	Message   string `json:"message,omitempty"`
}

// GitProvider abstracts GitHub App and GitLab ephemeral token minting, PR/MR inspection, and squash-merge.
type GitProvider interface {
	Name() string
	MintTaskToken(ctx context.Context, installationID, repoFullName, hostURL, branch string, perm TokenPermission, ttl time.Duration) (EphemeralToken, error)
	GetPRStatus(ctx context.Context, installationID, repoFullName, hostURL string, prNumber int) (PRStatus, error)
	MergePR(ctx context.Context, installationID, repoFullName, hostURL string, prNumber int, commitTitle string) (MergeResult, error)
}

// Registry maps provider names ("github", "gitlab") to configured implementations.
type Registry struct {
	providers map[string]GitProvider
}

func NewRegistry(providers ...GitProvider) *Registry {
	m := make(map[string]GitProvider, len(providers))
	for _, p := range providers {
		if p != nil {
			m[p.Name()] = p
		}
	}
	return &Registry{providers: m}
}

func (r *Registry) Get(name string) (GitProvider, bool) {
	if r == nil {
		return nil, false
	}
	p, ok := r.providers[name]
	return p, ok
}
