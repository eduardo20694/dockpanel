import { request } from './client'

export type BuildType = 'auto' | 'dockerfile' | 'compose' | 'image'
export type RunStatus = 'pending' | 'queued' | 'running' | 'success' | 'failed' | 'cancelled' | 'skipped'

export type Provider = '' | 'github' | 'gitlab' | 'gitea' | 'bitbucket'

export interface Repo {
  url?: string
  branch?: string
  path?: string
  /** Empty: guessed from the host name, or learned from the first webhook. */
  provider?: Provider
  /** Publish each deploy as a commit status and comment previews on the PR. */
  reportStatus?: boolean
  /** Monorepos: a push deploys only when it changed a file these patterns cover. */
  watchPaths?: string[]
}

export interface BuildSpec {
  type: BuildType
  dockerfile?: string
  composeFile?: string
  image?: string
  target?: string
  args?: Record<string, string>
  installCmd?: string
  buildCmd?: string
  startCmd?: string
  testCmd?: string
  scan?: '' | 'report' | 'high' | 'critical'
}

export interface Volume {
  name: string
  path: string
}

export interface DeploySpec {
  port?: number
  domains?: string[]
  publishPort?: number
  healthPath?: string
  healthTimeout?: number
  strategy?: '' | 'rolling' | 'recreate'
  memory?: string
  cpus?: string
  volumes?: Volume[]
  keepImages?: number
  service?: string
  /** Post-deploy guard window in seconds: 0 = default (120), -1 = off. */
  watchSeconds?: number
  /** Runs in a throwaway container of the new image before traffic moves (migrations). */
  preDeployCmd?: string
  /** The panel stops probing the app's address. */
  uptimeOff?: boolean
}

/** Checked by the proxy before a request reaches the app. */
export interface AccessSpec {
  /** A user and a password the panel generates: off, previews only, or the app too. */
  password?: '' | 'previews' | 'all'
  user?: string
  /** Addresses or CIDR ranges let through; empty lets everyone. */
  allowIps?: string[]
}

export interface PreviewSpec {
  enabled: boolean
  domain?: string
  allowForks?: boolean
}

export interface Release {
  runId: string
  number: number
  commit?: string
  image?: string
  container?: string
  url?: string
  branch?: string
  title?: string
  at: string
}

export interface Step {
  name: string
  status: RunStatus
  startedAt?: string
  endedAt?: string
  detail?: string
}

export interface Run {
  id: string
  appId: string
  app: string
  orgId: string
  hostId?: string
  number: number
  trigger: string
  actor?: string
  branch?: string
  commit?: string
  pinCommit?: boolean
  message?: string
  author?: string
  image?: string
  preview?: number
  previewRef?: string
  title?: string
  rollbackOf?: string
  /** A release of another app published here without a build. */
  promotedFrom?: { appId: string; app: string; runId: string; number: number }
  status: RunStatus
  steps: Step[]
  error?: string
  url?: string
  scan?: { critical: number; high: number; total: number }
  /** The post-deploy guard took this release down, and why. */
  guard?: string
  createdAt: string
  startedAt?: string
  endedAt?: string
}

export interface App {
  id: string
  orgId: string
  name: string
  description?: string
  hostId?: string
  repo: Repo
  build: BuildSpec
  deploy: DeploySpec
  preview: PreviewSpec
  access?: AccessSpec
  env?: Record<string, string>
  autoDeploy: boolean
  stopped?: boolean
  createdAt: string
  updatedAt: string
  createdBy?: string
  nextRun: number
  current?: Release
  previews?: Record<string, Release>
  hasCredential: boolean
  hasWebhookSecret: boolean
  hasDeployToken: boolean
  hasAccessPassword?: boolean
  /** The variables are sealed with a vault key this panel does not have. */
  envLocked?: boolean
  lastRun?: Run
  jobs?: Job[]
  /** When what the containers take from the app last changed; later than the release: not applied yet. */
  configAt?: string
  uptime?: UptimeSummary
}

export type UptimeState = 'pending' | 'up' | 'down'

export interface UptimeSummary {
  state: UptimeState
  since?: string
  /** Last 24 hours; -1 without probes. */
  percent: number
  latencyMs?: number
  certDays?: number
}

export interface UptimeBucket {
  at: string
  up: number
  down: number
  sumMs: number
}

export interface Incident {
  start: string
  end?: string
  reason: string
}

export interface Uptime {
  appId: string
  url: string
  state: UptimeState
  since?: string
  checkedAt?: string
  code?: number
  latencyMs?: number
  error?: string
  note?: string
  failures?: number
  cert?: { notAfter: string; issuer?: string; daysLeft: number }
  buckets: UptimeBucket[]
  incidents: Incident[]
}

export interface UptimeInfo {
  uptime: Uptime | null
  enabled: boolean
  monitored: boolean
  everySeconds: number
}

/** A command that runs on a schedule in a throwaway container of the release in production. */
export interface Job {
  id?: string
  name: string
  /** cron, five fields (minute hour day month weekday), or @hourly, @daily… */
  schedule: string
  command: string
  /** IANA time zone; empty is UTC. */
  tz?: string
  /** Seconds; 0 = 10 minutes. */
  timeout?: number
  enabled: boolean
}

export interface JobInfo extends Job {
  id: string
  next?: string
  /** The execution under way, if any. */
  running?: string
}

export interface JobRun {
  id: string
  appId: string
  jobId: string
  job: string
  trigger: 'schedule' | 'manual' | string
  actor?: string
  status: RunStatus
  exitCode?: number
  error?: string
  release?: number
  image?: string
  /** Schedule ticks that found it still running, or, when skipped, the skips in a row. */
  skipped?: number
  startedAt: string
  endedAt?: string
}

export interface ProxySettings {
  installed: boolean
  email?: string
  https: boolean
  image?: string
  at?: string
}

export interface ProxyStatus {
  hostId: string
  settings: ProxySettings
  state: string
  image?: string
  error?: string
}

export interface Plan {
  kind: string
  buildType: BuildType
  dockerfile?: string
  composeFile?: string
  port?: number
  services?: string[]
  notes?: string[]
}

/** One call to the app's webhook or deploy hook, newest first. */
export interface Delivery {
  at: string
  source: string
  event?: string
  ref?: string
  commit?: string
  action: 'deploy' | 'preview' | 'preview-removed' | 'ignored' | 'pong' | 'rejected' | 'error' | string
  reason?: string
  runId?: string
  number?: number
}

export interface AppContainer {
  name: string
  state: string
  status: string
  image: string
  slot: string
  release?: number
  service?: string
  created?: string
}

/** Fields the API accepts on create and update; absent fields stay as they are. */
export interface AppInput {
  name?: string
  description?: string
  hostId?: string
  repo?: { url?: string; branch?: string; path?: string; credential?: string; provider?: Provider; reportStatus?: boolean; watchPaths?: string[] }
  build?: BuildSpec
  deploy?: DeploySpec
  preview?: PreviewSpec
  access?: AccessSpec
  env?: Record<string, string>
  autoDeploy?: boolean
  jobs?: Job[]
}

const json = (body: unknown): RequestInit => ({ method: 'POST', body: JSON.stringify(body) })
const id = encodeURIComponent

export const cicd = {
  apps: () => request<{ apps: App[] }>('/apps'),
  app: (appId: string) => request<{ app: App; proxy: ProxySettings }>(`/apps/${id(appId)}`),
  create: (body: AppInput) => request<{ app: App; webhookSecret: string }>('/apps', json(body)),
  update: (appId: string, body: AppInput) =>
    request<{ app: App }>(`/apps/${id(appId)}`, { method: 'PUT', body: JSON.stringify(body) }),
  remove: (appId: string, volumes: boolean) =>
    request<{ ok: boolean; warning?: string }>(`/apps/${id(appId)}${volumes ? '?volumes=1' : ''}`, { method: 'DELETE' }),
  detect: (body: { url: string; branch?: string; path?: string; credential?: string; appId?: string; build?: Partial<BuildSpec> }) =>
    request<{ plan: Plan }>('/apps/detect', json({ ...body, build: { type: 'auto', ...(body.build || {}) } })),
  deploy: (appId: string, body: { commit?: string; image?: string } = {}) =>
    request<{ run: Run }>(`/apps/${id(appId)}/deploy`, json(body)),
  rollback: (appId: string, runId: string) => request<{ run: Run }>(`/apps/${id(appId)}/rollback`, json({ runId })),
  /** Brings a release of another app (staging) here: the same image, no build. */
  promote: (appId: string, runId: string) => request<{ run: Run }>(`/apps/${id(appId)}/promote`, json({ runId })),
  /** New containers of the releases in the air, with the configuration as it is now. */
  apply: (appId: string) => request<{ runs: Run[] }>(`/apps/${id(appId)}/apply`, json({})),
  uptime: (appId: string) => request<UptimeInfo>(`/apps/${id(appId)}/uptime`),
  checkUptime: (appId: string) => request<{ uptime: Uptime }>(`/apps/${id(appId)}/uptime/check`, json({})),
  revealAccess: (appId: string) => request<{ user: string; password: string }>(`/apps/${id(appId)}/access/reveal`, json({})),
  rotateAccess: (appId: string) => request<{ user: string; password: string }>(`/apps/${id(appId)}/access/rotate`, json({})),
  control: (appId: string, action: 'start' | 'stop' | 'restart') =>
    request<{ ok: boolean }>(`/apps/${id(appId)}/${action}`, { method: 'POST', body: '{}' }),
  runs: (appId: string, limit = 50) => request<{ runs: Run[] }>(`/apps/${id(appId)}/runs?limit=${limit}`),
  logs: (appId: string, tail = 300) => request<{ logs: string }>(`/apps/${id(appId)}/logs?tail=${tail}`),
  containers: (appId: string) => request<{ containers: AppContainer[] }>(`/apps/${id(appId)}/containers`),
  deliveries: (appId: string) => request<{ deliveries: Delivery[] }>(`/apps/${id(appId)}/deliveries`),
  jobs: (appId: string) => request<{ jobs: JobInfo[]; runs: JobRun[] }>(`/apps/${id(appId)}/jobs`),
  runJob: (appId: string, jobId: string) => request<{ run: JobRun }>(`/apps/${id(appId)}/jobs/${id(jobId)}/run`, json({})),
  jobLog: (appId: string, runId: string) => request<{ run: JobRun; log: string }>(`/apps/${id(appId)}/jobs/runs/${id(runId)}/log`),
  cancelJob: (appId: string, runId: string) =>
    request<{ ok: boolean }>(`/apps/${id(appId)}/jobs/runs/${id(runId)}/cancel`, json({})),
  rotateWebhook: (appId: string) =>
    request<{ webhookSecret: string; path: string }>(`/apps/${id(appId)}/webhook-secret`, { method: 'POST', body: '{}' }),
  rotateToken: (appId: string) =>
    request<{ token: string; path: string }>(`/apps/${id(appId)}/deploy-token`, { method: 'POST', body: '{}' }),
  revokeToken: (appId: string) => request<{ ok: boolean }>(`/apps/${id(appId)}/deploy-token`, { method: 'DELETE' }),
  removePreview: (appId: string, pr: number) =>
    request<{ ok: boolean }>(`/apps/${id(appId)}/previews/${pr}`, { method: 'DELETE' }),
  allRuns: (limit = 100) => request<{ runs: Run[] }>(`/runs?limit=${limit}`),
  run: (runId: string) => request<{ run: Run; active: boolean }>(`/runs/${id(runId)}`),
  runLog: (runId: string) => request<{ log: string; status: RunStatus }>(`/runs/${id(runId)}/log`),
  streamUrl: (runId: string) => `/api/runs/${id(runId)}/stream`,
  cancel: (runId: string) => request<{ ok: boolean }>(`/runs/${id(runId)}/cancel`, { method: 'POST', body: '{}' }),
  edge: () => request<{ proxies: ProxyStatus[] }>('/edge'),
  installEdge: (hostId: string, email: string) =>
    request<{ settings: ProxySettings; log: string }>('/edge/install', json({ hostId, email })),
  removeEdge: (hostId: string) => request<{ ok: boolean }>('/edge/remove', json({ hostId })),
}
