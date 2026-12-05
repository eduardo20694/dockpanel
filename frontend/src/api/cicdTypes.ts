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
  prNumber?: number
  preview?: boolean
  baseRef?: string
  trigger: string
  actor?: string
  status: RunStatus
  deployOnly?: boolean
  sourceRunId?: string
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
