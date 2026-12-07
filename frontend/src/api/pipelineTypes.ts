export type RunStatus = 'queued' | 'running' | 'waiting_approval' | 'success' | 'failed' | 'cancelled' | 'rolled_back'
export type StepStatus = 'pending' | 'running' | 'success' | 'failed' | 'skipped' | 'cancelled'

export interface GitRepo {
  id: string
  orgId: string
  name: string
  url: string
  provider: string
  apiUrl?: string
  defaultBranch: string
  username?: string
  credentialSet: boolean
  credentialKind?: string
  credentialEncrypted: boolean
  webhookPath: string
  webhookSecretSet: boolean
  createdAt: string
  updatedAt: string
  lastFetchAt?: string
  lastError?: string
}

export interface RepoInput {
  name?: string
  url?: string
  provider?: string
  apiUrl?: string
  defaultBranch?: string
  username?: string
  credential?: string
}

export interface StepState {
  name: string
  kind: string
  status: StepStatus
  startedAt?: string
  finishedAt?: string
  exitCode?: number
  detail?: string
}

export interface DeployRecord {
  type: string
  target: string
  hostId?: string
  image?: string
  at: string
  healthy: boolean
  urls?: string[]
}

export interface CIRun {
  id: string
  number: number
  pipelineId: string
  pipelineName: string
  repoId: string
  ref: string
  refType: string
  commit?: string
  commitMessage?: string
  author?: string
  commitAt?: string
  prNumber?: number
  preview?: boolean
  baseRef?: string
  trigger: string
  actor?: string
  status: RunStatus
  deployOnly?: boolean
  sourceRunId?: string
  vars?: Record<string, string>
  specSource?: string
  steps: StepState[] | null
  images?: string[]
  deploys?: DeployRecord[]
  error?: string
  approvedBy?: string
  cancelledBy?: string
  createdAt: string
  startedAt?: string
  finishedAt?: string
  executor?: string
  hostId?: string
  durationSeconds?: number
}

export interface Pipeline {
  id: string
  orgId: string
  name: string
  repoId: string
  enabled: boolean
  hostId?: string
  branches: string[] | null
  tags?: string
  pullRequests: boolean
  previews?: boolean
  previewBaseUrl?: string
  previewTtlHours?: number
  pollSeconds: number
  configPath: string
  specYaml?: string
  requireApproval: boolean
  autoRollback: boolean
  reportStatus: boolean
  notify: boolean
  secretsFrom?: string
  schedules?: Schedule[]
  lastPollAt?: string
  createdAt: string
  updatedAt: string
  repoName?: string
  repoUrl?: string
  lastRun?: CIRun
}

export interface PipelineInput {
  name?: string
  repoId?: string
  enabled?: boolean
  hostId?: string
  branches?: string[]
  tags?: string
  pullRequests?: boolean
  previews?: boolean
  previewBaseUrl?: string
  previewTtlHours?: number
  pollSeconds?: number
  configPath?: string
  specYaml?: string
  requireApproval?: boolean
  autoRollback?: boolean
  reportStatus?: boolean
  notify?: boolean
  secretsFrom?: string
}

export interface CIOverview {
  repos: number
  pipelines: number
  running: number
  queued: number
  waitingApproval: number
  runs24h: number
  success24h: number
  failed24h: number
  successRate: number
  avgDurationSeconds: number
  deploys24h: number
  recent: CIRun[] | null
}

export interface LogChunk {
  text: string
  offset: number
  next: number
  size: number
  done: boolean
  status: RunStatus
}

export interface RemoteRef {
  name: string
  type: 'branch' | 'tag' | string
  commit: string
}

export interface GitCommit {
  sha: string
  short: string
  author: string
  email?: string
  date: string
  subject: string
  parents?: string[]
}

export interface TreeEntry {
  name: string
  path: string
  type: 'file' | 'dir' | 'submodule' | string
  size?: number
}

export interface SpecIssue {
  line?: number
  message: string
}

export interface ValidateResult {
  valid: boolean
  errors: string[]
  issues?: SpecIssue[]
}

/** A pipeline written from what the repository contains. */
export interface PipelineSuggestion {
  commit: string
  name: string
  branches: string[] | null
  yaml: string
  detected: string[]
  notes: string[]
  existing?: string
}

export interface SpecPreview {
  source: string
  path?: string
  commit?: string
  yaml: string
  errors: string[] | null
}

export interface PreviewEnv {
  id: string
  orgId: string
  pipelineId: string
  pipelineName: string
  repoId: string
  pr: number
  title?: string
  author?: string
  baseRef?: string
  type: 'compose' | 'stack'
  target: string
  hostId?: string
  commit?: string
  runId?: string
  urls?: string[]
  images?: string[]
  status: 'active' | 'failed' | 'removed'
  error?: string
  createdAt: string
  updatedAt: string
  removedAt?: string
  removedReason?: string
}

// --- DevOps: agendamentos, métricas, ambientes, diagnóstico ---------------

export interface Schedule {
  id: string
  cron: string
  ref?: string
  timezone?: string
  enabled: boolean
  description?: string
  vars?: Record<string, string>
  lastRunAt?: string
  lastRunId?: string
  lastError?: string
  createdAt: string
}

export interface ScheduleInput {
  cron: string
  ref?: string
  timezone?: string
  enabled?: boolean
  description?: string
  vars?: Record<string, string>
}

export interface ScheduleView extends Schedule {
  pipelineId: string
  pipelineName: string
  human: string
  next: string[]
  lastStatus?: RunStatus
}

export type DoraLevel = 'elite' | 'high' | 'medium' | 'low' | ''

export interface Dora {
  deploys: number
  failedDeploys: number
  deploysPerDay: number
  deploysPerWeek: number
  leadTimeP50Seconds: number
  leadTimeP90Seconds: number
  leadTimeSamples: number
  changeFailureRate: number
  recoveryP50Seconds: number
  recoveries: number
  unrecovered: number
  frequencyLevel: DoraLevel
  leadTimeLevel: DoraLevel
  failureLevel: DoraLevel
  recoveryLevel: DoraLevel
  overall: DoraLevel
}

export interface DayStat {
  day: string
  runs: number
  failed: number
  deploys: number
  failedDeploys: number
}

export interface PipelineStats {
  pipelineId: string
  pipelineName: string
  runs: number
  success: number
  failed: number
  cancelled: number
  rolledBack: number
  successRate: number
  durationP50Seconds: number
  durationP95Seconds: number
  deploys: number
  leadTimeP50Seconds: number
  changeFailureRate: number
  lastStatus?: RunStatus
  lastRunId?: string
}

export interface StepStat {
  pipelineName: string
  step: string
  kind: string
  runs: number
  failures: number
  avgSeconds: number
  p95Seconds: number
}

export interface FlakyCommit {
  pipelineId: string
  pipelineName: string
  commit: string
  ref: string
  attempts: number
  failures: number
  failedSteps: string[]
  lastRunId: string
}

export interface CIMetrics {
  days: number
  since: string
  pipelineId?: string
  runs: number
  successRate: number
  durationP50Seconds: number
  durationP95Seconds: number
  queueP50Seconds: number
  queueP95Seconds: number
  dora: Dora
  previous: Dora
  series?: DayStat[]
  pipelines: PipelineStats[]
  slowSteps: StepStat[]
  failingSteps: StepStat[]
  flaky: FlakyCommit[]
  levels: Record<string, string>
}

export interface DeployEntry {
  runId: string
  number: number
  commit: string
  ref: string
  message?: string
  author?: string
  actor?: string
  trigger: string
  image?: string
  at: string
  healthy: boolean
  status: RunStatus
  redeploy?: boolean
}

export interface CIEnvironment {
  key: string
  pipelineId: string
  pipelineName: string
  hostId?: string
  type: string
  target: string
  status: 'healthy' | 'rolled_back' | 'failed'
  current?: DeployEntry
  previous?: DeployEntry
  lastAttempt?: DeployEntry
  history: DeployEntry[]
  deploys30d: number
}

export interface RollbackResult {
  run: CIRun
  from?: DeployEntry
  to: DeployEntry
  reason: string
}

export interface LogLine {
  n: number
  text: string
}

export interface RunRef {
  id: string
  number: number
  commit: string
  ref: string
  status: RunStatus
  finishedAt?: string
}

export interface Diagnosis {
  runId: string
  number: number
  pipelineId: string
  pipelineName: string
  status: RunStatus
  failed: boolean
  step?: StepState
  stepIndex: number
  category?: string
  summary: string
  hints: string[]
  errorLines: LogLine[]
  tail: LogLine[]
  flaky: boolean
  passedRun?: RunRef
  lastSuccess?: RunRef
  changes: GitCommit[]
  changesNote?: string
  rolledBack: boolean
  next: string[]
}
