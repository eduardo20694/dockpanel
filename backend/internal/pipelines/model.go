// Package cicd is Dockpilot's CI/CD: git repositories, pipelines that test,
// build, push and deploy to Docker or Docker Swarm, and the runs they make.
//
// Everything lives under DATA_DIR/cicd as plain files, so the panel and the
// MCP server (two processes) can share it: config.json holds repositories and
// pipelines, runs/<id>.json and runs/<id>.log hold each run. Writers take a
// lock file; a run is executed by whichever process claims it first.
package pipelines

import "time"

// Run statuses.
const (
	StatusQueued     = "queued"
	StatusRunning    = "running"
	StatusWaiting    = "waiting_approval"
	StatusSuccess    = "success"
	StatusFailed     = "failed"
	StatusCancelled  = "cancelled"
	StatusRolledBack = "rolled_back"
)

// Step statuses.
const (
	StepPending   = "pending"
	StepRunning   = "running"
	StepSuccess   = "success"
	StepFailed    = "failed"
	StepSkipped   = "skipped"
	StepCancelled = "cancelled"
)

// Repo is a git repository the panel can read. Credential and WebhookSecret
// are sealed with the vault key when DOCKERPILOT_SECRETS_KEY is set.
type Repo struct {
	ID            string    `json:"id"`
	OrgID         string    `json:"orgId"`
	Name          string    `json:"name"`
	URL           string    `json:"url"`
	Provider      string    `json:"provider"`
	APIURL        string    `json:"apiUrl,omitempty"`
	DefaultBranch string    `json:"defaultBranch"`
	Username      string    `json:"username,omitempty"`
	Credential    string    `json:"credential,omitempty"`
	WebhookSecret string    `json:"webhookSecret,omitempty"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
	LastFetchAt   time.Time `json:"lastFetchAt,omitempty"`
	LastError     string    `json:"lastError,omitempty"`
}

// RepoView is what the API returns: never the credential or the secret.
type RepoView struct {
	ID                  string    `json:"id"`
	OrgID               string    `json:"orgId"`
	Name                string    `json:"name"`
	URL                 string    `json:"url"`
	Provider            string    `json:"provider"`
	APIURL              string    `json:"apiUrl,omitempty"`
	DefaultBranch       string    `json:"defaultBranch"`
	Username            string    `json:"username,omitempty"`
	CredentialSet       bool      `json:"credentialSet"`
	CredentialKind      string    `json:"credentialKind,omitempty"`
	CredentialEncrypted bool      `json:"credentialEncrypted"`
	WebhookPath         string    `json:"webhookPath"`
	WebhookSecretSet    bool      `json:"webhookSecretSet"`
	CreatedAt           time.Time `json:"createdAt"`
	UpdatedAt           time.Time `json:"updatedAt"`
	LastFetchAt         time.Time `json:"lastFetchAt,omitempty"`
	LastError           string    `json:"lastError,omitempty"`
}

// Pipeline ties a repository to the steps that run on its commits.
type Pipeline struct {
	ID       string   `json:"id"`
	OrgID    string   `json:"orgId"`
	Name     string   `json:"name"`
	RepoID   string   `json:"repoId"`
	Enabled  bool     `json:"enabled"`
	HostID   string   `json:"hostId,omitempty"`
	Branches []string `json:"branches"`
	// Tags is a glob for tag pushes ("v*"); empty means tags do not trigger.
	Tags         string `json:"tags,omitempty"`
	PullRequests bool   `json:"pullRequests"`
	PollSeconds  int    `json:"pollSeconds"`
	// ConfigPath is the pipeline file in the repository. When the commit has
	// no such file, SpecYAML (written in the panel) is used instead.
	ConfigPath      string `json:"configPath"`
	SpecYAML        string `json:"specYaml,omitempty"`
	RequireApproval bool   `json:"requireApproval"`
	// Previews deploys each pull request from this repository (never from a
	// fork) to its own compose project or stack, removed when it closes.
	Previews bool `json:"previews"`
	// PreviewBaseURL prefixes the published ports in preview links
	// ("http://10.0.0.5"); empty uses the host's address.
	PreviewBaseURL  string `json:"previewBaseUrl,omitempty"`
	PreviewTTLHours int    `json:"previewTtlHours,omitempty"`
	AutoRollback    bool   `json:"autoRollback"`
	ReportStatus    bool   `json:"reportStatus"`
	Notify          bool   `json:"notify"`
	// SecretsFrom names the vault group whose secrets become step variables.
	SecretsFrom string `json:"secretsFrom,omitempty"`
	// Schedules run the pipeline on cron expressions.
	Schedules  []Schedule        `json:"schedules,omitempty"`
	LastSeen   map[string]string `json:"lastSeen,omitempty"`
	LastPollAt time.Time         `json:"lastPollAt,omitempty"`
	CreatedAt  time.Time         `json:"createdAt"`
	UpdatedAt  time.Time         `json:"updatedAt"`
}

// PipelineView adds the latest run to a pipeline.
type PipelineView struct {
	Pipeline
	RepoName string   `json:"repoName,omitempty"`
	RepoURL  string   `json:"repoUrl,omitempty"`
	LastRun  *RunView `json:"lastRun,omitempty"`
}

// StepState is the live state of one step of a run.
type StepState struct {
	Name       string    `json:"name"`
	Kind       string    `json:"kind"`
	Status     string    `json:"status"`
	StartedAt  time.Time `json:"startedAt,omitempty"`
	FinishedAt time.Time `json:"finishedAt,omitempty"`
	ExitCode   *int      `json:"exitCode,omitempty"`
	Detail     string    `json:"detail,omitempty"`
}

// DeployRecord is what a run deployed, kept for redeploy and rollback.
type DeployRecord struct {
	Type    string            `json:"type"`
	Target  string            `json:"target"`
	HostID  string            `json:"hostId,omitempty"`
	Image   string            `json:"image,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	At      time.Time         `json:"at"`
	Healthy bool              `json:"healthy"`
	// URLs are the published endpoints of a preview.
	URLs []string `json:"urls,omitempty"`
}

// Run is one execution of a pipeline at one commit.
type Run struct {
	ID            string `json:"id"`
	Number        int    `json:"number"`
	PipelineID    string `json:"pipelineId"`
	PipelineName  string `json:"pipelineName"`
	OrgID         string `json:"orgId"`
	RepoID        string `json:"repoId"`
	Ref           string `json:"ref"`
	RefType       string `json:"refType"`
	Commit        string `json:"commit,omitempty"`
	CommitMessage string `json:"commitMessage,omitempty"`
	Author        string `json:"author,omitempty"`
	// CommitAt is the commit's author date: the start of its lead time.
	CommitAt time.Time `json:"commitAt,omitempty"`
	PRNumber int       `json:"prNumber,omitempty"`
	// Preview runs deploy a same-repository pull request to its own
	// environment; BaseRef is the branch the PR targets.
	Preview bool   `json:"preview,omitempty"`
	BaseRef string `json:"baseRef,omitempty"`
	Trigger string `json:"trigger"`
	Actor   string `json:"actor,omitempty"`
	Status  string `json:"status"`
	// DeployOnly runs skip test and build steps: redeploy of an earlier run.
	DeployOnly  bool   `json:"deployOnly,omitempty"`
	SourceRunID string `json:"sourceRunId,omitempty"`
	// Vars are variables given to this run (manual run or schedule): step
	// environment and {{var.NAME}}.
	Vars         map[string]string `json:"vars,omitempty"`
	SpecSource   string            `json:"specSource,omitempty"`
	Steps        []StepState       `json:"steps"`
	Images       []string          `json:"images,omitempty"`
	Deploys      []DeployRecord    `json:"deploys,omitempty"`
	Error        string            `json:"error,omitempty"`
	ApprovedBy   string            `json:"approvedBy,omitempty"`
	CancelledBy  string            `json:"cancelledBy,omitempty"`
	CreatedAt    time.Time         `json:"createdAt"`
	StartedAt    time.Time         `json:"startedAt,omitempty"`
	FinishedAt   time.Time         `json:"finishedAt,omitempty"`
	HeartbeatAt  time.Time         `json:"heartbeatAt,omitempty"`
	Executor     string            `json:"executor,omitempty"`
	HostID       string            `json:"hostId,omitempty"`
	DurationSecs float64           `json:"durationSeconds,omitempty"`
}

// RunView is a run as the API returns it.
type RunView = Run

// Active reports whether the run still holds its pipeline.
func (r Run) Active() bool {
	return r.Status == StatusQueued || r.Status == StatusRunning || r.Status == StatusWaiting
}

// Finished reports whether the run reached a final status.
func (r Run) Finished() bool {
	switch r.Status {
	case StatusSuccess, StatusFailed, StatusCancelled, StatusRolledBack:
		return true
	}
	return false
}

// Overview sums up the CI/CD state for the dashboard.
type Overview struct {
	Repos           int       `json:"repos"`
	Pipelines       int       `json:"pipelines"`
	Running         int       `json:"running"`
	Queued          int       `json:"queued"`
	Waiting         int       `json:"waitingApproval"`
	Runs24h         int       `json:"runs24h"`
	Success24h      int       `json:"success24h"`
	Failed24h       int       `json:"failed24h"`
	SuccessRate     float64   `json:"successRate"`
	AvgDurationSecs float64   `json:"avgDurationSeconds"`
	Deploys24h      int       `json:"deploys24h"`
	Recent          []RunView `json:"recent"`
}

// Trigger is a request to start a run.
type Trigger struct {
	PipelineID string
	Ref        string
	RefType    string
	Commit     string
	PRNumber   int
	Preview    bool
	BaseRef    string
	Message    string
	Author     string
	Trigger    string
	Actor      string
	// DeployOnly + SourceRunID redeploy what an earlier run built.
	DeployOnly  bool
	SourceRunID string
	Vars        map[string]string
}
