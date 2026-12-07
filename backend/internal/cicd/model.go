// Package cicd turns a Git repository (or an image) into a running app:
// checkout, build, test, CVE scan, deploy with a health gate, automatic
// rollback of a failed release, domains with HTTPS through Traefik, webhooks,
// deploy hooks for external CI and per-pull-request previews.
package cicd

import (
	"time"
)

// BuildType says how a release is produced.
type BuildType string

const (
	BuildAuto       BuildType = "auto"       // Dockerfile when present, otherwise one generated from the stack
	BuildDockerfile BuildType = "dockerfile" // the repository's Dockerfile
	BuildCompose    BuildType = "compose"    // docker compose from the repository
	BuildImage      BuildType = "image"      // a ready image from a registry
)

// Repo is where the source comes from.
type Repo struct {
	URL    string `json:"url,omitempty"`
	Branch string `json:"branch,omitempty"`
	// Path is the folder used as build context (monorepos).
	Path string `json:"path,omitempty"`
	// Credential is a token, user:token or an SSH deploy key. It is sealed
	// with the vault key at rest and never returned by the API.
	Credential string `json:"credential,omitempty"`
	// Provider is github, gitlab, gitea or bitbucket. Empty: guessed from the
	// host name, or learned from the first verified webhook.
	Provider string `json:"provider,omitempty"`
	// ReportStatus publishes each deploy as a commit status and comments the
	// preview address on the pull request, with the credential (a token).
	ReportStatus bool `json:"reportStatus,omitempty"`
	// WatchPaths (monorepos): a push deploys only when it changed a file
	// these .gitignore-like patterns cover. Empty: every push deploys.
	WatchPaths []string `json:"watchPaths,omitempty"`
}

// BuildSpec says how the image is built and checked.
type BuildSpec struct {
	Type        BuildType         `json:"type"`
	Dockerfile  string            `json:"dockerfile,omitempty"`
	ComposeFile string            `json:"composeFile,omitempty"`
	Image       string            `json:"image,omitempty"`
	Target      string            `json:"target,omitempty"`
	Args        map[string]string `json:"args,omitempty"`
	InstallCmd  string            `json:"installCmd,omitempty"`
	BuildCmd    string            `json:"buildCmd,omitempty"`
	StartCmd    string            `json:"startCmd,omitempty"`
	TestCmd     string            `json:"testCmd,omitempty"`
	// Scan is "", "report" (scan and show), "high" or "critical" (block the
	// release when the image has CVEs of that severity or worse).
	Scan string `json:"scan,omitempty"`
}

// Volume is a named volume mounted in the app container.
type Volume struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// DeploySpec says how the release runs.
type DeploySpec struct {
	Port          int      `json:"port,omitempty"`
	Domains       []string `json:"domains,omitempty"`
	PublishPort   int      `json:"publishPort,omitempty"`
	HealthPath    string   `json:"healthPath,omitempty"`
	HealthTimeout int      `json:"healthTimeout,omitempty"`
	// Strategy is "rolling" (new container first, old one removed once the
	// new one is healthy) or "recreate" (old one stopped first). Apps with
	// volumes or a published port default to recreate.
	Strategy   string   `json:"strategy,omitempty"`
	Memory     string   `json:"memory,omitempty"`
	CPUs       string   `json:"cpus,omitempty"`
	Volumes    []Volume `json:"volumes,omitempty"`
	KeepImages int      `json:"keepImages,omitempty"`
	// Service is the compose service that receives the domains.
	Service string `json:"service,omitempty"`
	// WatchSeconds is how long the post-deploy guard watches a new release
	// and puts the previous one back if it crashes: 0 = default (120), -1 = off.
	WatchSeconds int `json:"watchSeconds,omitempty"`
	// UptimeOff stops the panel from probing the app's address.
	UptimeOff bool `json:"uptimeOff,omitempty"`
	// PreDeployCmd runs in a throwaway container of the new image, with the
	// app's variables, secrets, network and volumes, before any traffic moves
	// (database migrations, say). If it fails, the running version stays.
	PreDeployCmd string `json:"preDeployCmd,omitempty"`
}

// PreviewSpec turns pull requests into temporary environments.
type PreviewSpec struct {
	Enabled bool `json:"enabled"`
	// Domain is the base: PR 12 answers at pr-12.<domain>.
	Domain string `json:"domain,omitempty"`
	// AllowForks deploys pull requests opened from forks. Off by default:
	// anyone can open one, and a preview runs their code on this server.
	AllowForks bool `json:"allowForks,omitempty"`
}

// AccessSpec guards an app at the proxy, before a request reaches it.
type AccessSpec struct {
	// Password asks for a user and a password the panel generates: ""
	// (off), "previews" (pull request previews only) or "all" (the app too).
	Password string `json:"password,omitempty"`
	// User is the name to type (default dockpilot).
	User string `json:"user,omitempty"`
	// AllowIPs lets only these addresses or ranges (CIDR) through.
	AllowIPs []string `json:"allowIps,omitempty"`
}

// Release is what runs in a slot (the main app or a preview).
type Release struct {
	RunID     string    `json:"runId"`
	Number    int       `json:"number"`
	Commit    string    `json:"commit,omitempty"`
	Image     string    `json:"image,omitempty"`
	Container string    `json:"container,omitempty"`
	Source    string    `json:"source,omitempty"` // compose apps: checkout folder
	URL       string    `json:"url,omitempty"`
	Branch    string    `json:"branch,omitempty"`
	Title     string    `json:"title,omitempty"`
	At        time.Time `json:"at"`
}

// App is a deployable application.
type App struct {
	ID          string              `json:"id"`
	OrgID       string              `json:"orgId"`
	Name        string              `json:"name"`
	Description string              `json:"description,omitempty"`
	HostID      string              `json:"hostId,omitempty"`
	Repo        Repo                `json:"repo"`
	Build       BuildSpec           `json:"build"`
	Deploy      DeploySpec          `json:"deploy"`
	Preview     PreviewSpec         `json:"preview"`
	Access      AccessSpec          `json:"access"`
	Env         map[string]string   `json:"env,omitempty"`
	AutoDeploy  bool                `json:"autoDeploy"`
	Stopped     bool                `json:"stopped,omitempty"`
	CreatedAt   time.Time           `json:"createdAt"`
	UpdatedAt   time.Time           `json:"updatedAt"`
	CreatedBy   string              `json:"createdBy,omitempty"`
	NextRun     int                 `json:"nextRun"`
	Current     *Release            `json:"current,omitempty"`
	Previews    map[string]*Release `json:"previews,omitempty"`
	// PRComments maps a pull request number to the comment Dockpilot keeps
	// up to date on it (the provider's comment id).
	PRComments map[string]string `json:"prComments,omitempty"`
	// Jobs run on a schedule in throwaway containers of the release in production.
	Jobs []Job `json:"jobs,omitempty"`
	// ConfigAt is when what a running container takes from the app (variables,
	// domains, limits, access) last changed. Later than the release in the
	// air: the change is not applied yet.
	ConfigAt *time.Time `json:"configAt,omitempty"`

	// Stored sealed; never returned.
	WebhookSecret   string `json:"webhookSecret,omitempty"`
	DeployTokenHash string `json:"deployTokenHash,omitempty"`
	// EnvSealed holds Env on disk when the vault key is set. In memory it is
	// non-empty only when the current key could not open it.
	EnvSealed string `json:"envSealed,omitempty"`
	// AccessSecret is the generated access password; AccessHash is its
	// bcrypt hash, the only form the proxy sees.
	AccessSecret string `json:"accessSecret,omitempty"`
	AccessHash   string `json:"accessHash,omitempty"`
}

// Status of a run or step.
type Status string

const (
	StatusPending   Status = "pending"
	StatusQueued    Status = "queued"
	StatusRunning   Status = "running"
	StatusSuccess   Status = "success"
	StatusFailed    Status = "failed"
	StatusCancelled Status = "cancelled"
	StatusSkipped   Status = "skipped"
)

// Done reports whether the status is final.
func (s Status) Done() bool {
	switch s {
	case StatusSuccess, StatusFailed, StatusCancelled, StatusSkipped:
		return true
	}
	return false
}

// Step is one stage of a run.
type Step struct {
	Name      string     `json:"name"`
	Status    Status     `json:"status"`
	StartedAt *time.Time `json:"startedAt,omitempty"`
	EndedAt   *time.Time `json:"endedAt,omitempty"`
	Detail    string     `json:"detail,omitempty"`
}

// ScanSummary counts the CVEs found in a release image.
type ScanSummary struct {
	Critical int `json:"critical"`
	High     int `json:"high"`
	Total    int `json:"total"`
}

// Run is one pipeline execution.
type Run struct {
	ID         string `json:"id"`
	AppID      string `json:"appId"`
	App        string `json:"app"`
	OrgID      string `json:"orgId"`
	HostID     string `json:"hostId,omitempty"`
	Number     int    `json:"number"`
	Trigger    string `json:"trigger"`
	Actor      string `json:"actor,omitempty"`
	Branch     string `json:"branch,omitempty"`
	Commit     string `json:"commit,omitempty"`
	PinCommit  bool   `json:"pinCommit,omitempty"`
	Message    string `json:"message,omitempty"`
	Author     string `json:"author,omitempty"`
	Image      string `json:"image,omitempty"`
	Preview    int    `json:"preview,omitempty"`
	PreviewRef string `json:"previewRef,omitempty"`
	Title      string `json:"title,omitempty"`
	RollbackOf string `json:"rollbackOf,omitempty"`
	// Promoted: the run brought over a release of another app (staging, say).
	Promoted *Promotion   `json:"promotedFrom,omitempty"`
	Status   Status       `json:"status"`
	Steps    []Step       `json:"steps"`
	Error    string       `json:"error,omitempty"`
	URL      string       `json:"url,omitempty"`
	Scan     *ScanSummary `json:"scan,omitempty"`
	// Guard says the post-deploy guard took this release down, and why.
	Guard     string     `json:"guard,omitempty"`
	CreatedAt time.Time  `json:"createdAt"`
	StartedAt *time.Time `json:"startedAt,omitempty"`
	EndedAt   *time.Time `json:"endedAt,omitempty"`
}

// Promotion names the release of another app a run brought over.
type Promotion struct {
	AppID  string `json:"appId"`
	App    string `json:"app"`
	RunID  string `json:"runId"`
	Number int    `json:"number"`
}

// Slot is "main" or "pr-<n>".
func (r *Run) Slot() string {
	if r.Preview > 0 {
		return slotFor(r.Preview)
	}
	return "main"
}

// Trigger asks for a run.
type Trigger struct {
	// manual, webhook, hook, rollback, mcp; config brings the release in the
	// slot back up with the app's current configuration; promote brings over
	// the release PromoteOf of another app.
	Kind       string
	Actor      string
	Commit     string // deploy exactly this commit (must be on the branch)
	Message    string
	Author     string
	Image      string // image apps: another tag of the same repository
	Preview    int
	PreviewRef string
	Branch     string
	Title      string
	RollbackOf string
	PromoteOf  string // run id of the release to bring over (promote)

	promoted *Promotion // filled by Engine.Trigger
}

// Delivery is one call to an app's webhook or deploy hook, kept so people
// can see why a push did (or did not) deploy.
type Delivery struct {
	At     time.Time `json:"at"`
	Source string    `json:"source"`          // github, gitlab, gitea, bitbucket, hook
	Event  string    `json:"event,omitempty"` // push, pr, ping, other
	Ref    string    `json:"ref,omitempty"`   // branch, or PR #n
	Commit string    `json:"commit,omitempty"`
	Action string    `json:"action"` // deploy, preview, preview-removed, ignored, pong, rejected, error
	Reason string    `json:"reason,omitempty"`
	RunID  string    `json:"runId,omitempty"`
	Number int       `json:"number,omitempty"`
}

// Job is a command that runs on a schedule (cron), each time in a throwaway
// container of the release in production, with the app's variables, secrets,
// network and volumes: backups, reports, queue cleanups.
type Job struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Schedule string `json:"schedule"` // "*/15 * * * *", "@daily"
	Command  string `json:"command"`
	// TZ is the IANA time zone the schedule is read in; empty is UTC.
	TZ string `json:"tz,omitempty"`
	// Timeout in seconds: 0 = 10 minutes.
	Timeout int  `json:"timeout,omitempty"`
	Enabled bool `json:"enabled"`
}

// JobRun is one execution of a job.
type JobRun struct {
	ID       string `json:"id"`
	AppID    string `json:"appId"`
	JobID    string `json:"jobId"`
	Job      string `json:"job"`
	Trigger  string `json:"trigger"` // schedule, manual
	Actor    string `json:"actor,omitempty"`
	Status   Status `json:"status"`
	ExitCode *int   `json:"exitCode,omitempty"`
	Error    string `json:"error,omitempty"`
	Release  int    `json:"release,omitempty"`
	Image    string `json:"image,omitempty"`
	// Skipped counts the times the schedule came while this execution was
	// still running, or, on a skipped entry, the times it was skipped in a row.
	Skipped   int        `json:"skipped,omitempty"`
	StartedAt time.Time  `json:"startedAt"`
	EndedAt   *time.Time `json:"endedAt,omitempty"`
}

// AppView is an app as the API shows it: secrets removed.
type AppView struct {
	App
	HasCredential    bool `json:"hasCredential"`
	HasWebhookSecret bool `json:"hasWebhookSecret"`
	HasDeployToken   bool `json:"hasDeployToken"`
	// HasAccessPassword: a password was generated (shown on request only).
	HasAccessPassword bool `json:"hasAccessPassword"`
	// EnvLocked: the variables are sealed with a key the panel does not have.
	EnvLocked bool `json:"envLocked,omitempty"`
	LastRun   *Run `json:"lastRun,omitempty"`
	// Uptime is the monitor's summary, for apps it probes.
	Uptime *UptimeSummary `json:"uptime,omitempty"`
}
