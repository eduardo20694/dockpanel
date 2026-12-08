// Demo mode: the whole panel running in the browser on sample data, with no
// Go backend and no Docker. Only a build with VITE_DEMO=1 loads this file
// (the Vercel preview); the real product never does.

import type { CIEnvironment, CIMetrics, CIRun, DayStat, DeployEntry, Diagnosis, GitRepo, Pipeline, PreviewEnv, ScheduleView, StepState } from '../api/pipelineTypes'
import { logText, snapshot, type SimRun } from './sim'
import { readSteps } from '../lib/specLite'
import { appsErrorStatus, appsRoute, DemoEventSource } from './apps'

const AUTH_KEY = 'dockpilot-demo-session'
const USER = { id: 'admin', email: 'ana@org.dev', name: 'Ana Costa', role: 'admin', orgId: 'default' }

function sessionUser() {
  try {
    return JSON.parse(localStorage.getItem(AUTH_KEY) || 'null')
  } catch {
    return null
  }
}

const now = () => Date.now()
const ago = (min: number) => new Date(now() - min * 60_000).toISOString()
const unixAgo = (min: number) => Math.floor((now() - min * 60_000) / 1000)
const wave = (i: number, base: number, amp: number, period: number, noise = 4) =>
  Math.max(1, Math.min(98, base + amp * Math.sin(i / period) + (Math.random() - 0.5) * noise))

// ── Hosts ────────────────────────────────────────────────────────────────
const hosts = [
  { id: 'prod', label: 'Produção', dockerHost: '', kind: 'docker', detectedKind: 'docker', status: 'online', detail: 'Docker 26.1 · 8 CPUs · 16 GB. Sem Swarm ativo.', capabilities: ['containers', 'compose', 'imagens'] },
  { id: 'swarm', label: 'Cluster Swarm', dockerHost: 'tcp://10.0.1.10:2376', kind: 'swarm', detectedKind: 'swarm', role: 'manager', status: 'online', detail: 'Docker com Swarm ativo. Este nó é manager.', capabilities: ['containers', 'swarm'] },
  // Nodes the Swarm discovery found (each runs the Dockpilot agent).
  { id: 'node-manager-2', label: 'manager-2', dockerHost: 'tcp://10.0.9.3:9001 (agente)', kind: 'swarm', detectedKind: 'swarm', role: 'manager', status: 'online', detail: 'Docker com Swarm ativo. Este nó é manager. Descoberto pelo agente.', capabilities: ['containers', 'compose', 'imagens', 'swarm'], source: 'swarm' },
  { id: 'node-worker-1', label: 'worker-1', dockerHost: 'tcp://10.0.9.4:9001 (agente)', kind: 'swarm', detectedKind: 'swarm', role: 'worker', status: 'online', detail: 'Docker com Swarm ativo. Este nó é worker. Descoberto pelo agente.', capabilities: ['containers', 'compose', 'imagens'], source: 'swarm' },
  { id: 'node-worker-2', label: 'worker-2', dockerHost: 'tcp://10.0.9.5:9001 (agente)', kind: 'swarm', detectedKind: 'swarm', role: 'worker', status: 'online', detail: 'Docker com Swarm ativo. Este nó é worker. Descoberto pelo agente.', capabilities: ['containers', 'compose', 'imagens'], source: 'swarm' },
  { id: 'filial', label: 'Filial SP', dockerHost: 'ssh://deploy@10.0.2.4', kind: 'docker', detectedKind: 'docker', status: 'online', detail: 'Docker 25.0 via SSH.', capabilities: ['containers', 'compose'] },
  { id: 'old', label: 'Servidor antigo', dockerHost: 'ssh://deploy@10.0.0.9', kind: 'docker', detectedKind: 'docker', status: 'offline', detail: 'Falha de conexão: connection refused' },
]

// ── Containers ───────────────────────────────────────────────────────────
const port = (pub: number, priv: number) => ({ IP: '0.0.0.0', PrivatePort: priv, PublicPort: pub, Type: 'tcp' })
const compose = (project: string, service: string) => ({ 'com.docker.compose.project': project, 'com.docker.compose.service': service })
let containers = [
  { id: 'c01api', name: 'api', image: 'ghcr.io/acme/api:1.4.0', status: 'Restarting (1) 8 seconds ago', state: 'restarting', created: unixAgo(38), ports: [port(8080, 8080)], labels: compose('api', 'api') },
  { id: 'c02web', name: 'loja-web-1', image: 'ghcr.io/acme/loja:9f1c2ab', status: 'Up 2 hours (healthy)', state: 'running', created: unixAgo(130), ports: [port(3000, 3000)], labels: compose('loja-web', 'web') },
  { id: 'c03wrk', name: 'loja-worker-1', image: 'ghcr.io/acme/loja-worker:9f1c2ab', status: 'Up 2 hours', state: 'running', created: unixAgo(130), ports: [], labels: compose('loja-web', 'worker') },
  { id: 'c04pg', name: 'postgres', image: 'postgres:16-alpine', status: 'Up 12 days (healthy)', state: 'running', created: unixAgo(17280), ports: [{ PrivatePort: 5432, Type: 'tcp' }], labels: compose('dados', 'postgres') },
  { id: 'c05rd', name: 'redis', image: 'redis:7-alpine', status: 'Up 12 days', state: 'running', created: unixAgo(17280), ports: [{ PrivatePort: 6379, Type: 'tcp' }], labels: compose('dados', 'redis') },
  { id: 'c06px', name: 'traefik', image: 'traefik:v3.1', status: 'Up 30 days', state: 'running', created: unixAgo(43200), ports: [port(80, 80), port(443, 443)], labels: compose('borda', 'traefik') },
  { id: 'c07gf', name: 'grafana', image: 'grafana/grafana:11.2.0', status: 'Up 6 days', state: 'running', created: unixAgo(8640), ports: [port(3001, 3000)], labels: compose('observabilidade', 'grafana') },
  { id: 'c08pm', name: 'prometheus', image: 'prom/prometheus:v2.54.1', status: 'Up 6 days', state: 'running', created: unixAgo(8640), ports: [{ PrivatePort: 9090, Type: 'tcp' }], labels: compose('observabilidade', 'prometheus') },
  { id: 'c09n8', name: 'n8n', image: 'n8nio/n8n:1.62.1', status: 'Exited (0) 3 days ago', state: 'exited', created: unixAgo(9000), ports: [], labels: compose('automacao', 'n8n') },
]
const statBase: Record<string, [number, number, number]> = {
  // cpu %, mem MB, mem limit MB
  c01api: [86, 690, 1024],
  c02web: [18, 312, 1024],
  c03wrk: [34, 488, 1024],
  c04pg: [12, 1450, 4096],
  c05rd: [4, 96, 512],
  c06px: [3, 72, 256],
  c07gf: [6, 210, 512],
  c08pm: [9, 640, 2048],
}
function liveStats() {
  return containers
    .filter((c) => c.state === 'running' || c.state === 'restarting')
    .map((c) => {
      const [cpu, mem, limit] = statBase[c.id] || [5, 100, 512]
      const memNow = mem * (0.94 + Math.random() * 0.12)
      return {
        id: c.id,
        cpuPct: Math.max(0.2, cpu * (0.75 + Math.random() * 0.5)),
        memUsage: memNow * 1024 * 1024,
        memLimit: limit * 1024 * 1024,
        memPct: (memNow / limit) * 100,
        netRx: Math.random() * 2e6,
        netTx: Math.random() * 1e6,
        restartCount: c.id === 'c01api' ? 8 : 0,
        time: now(),
      }
    })
}

// ── Images, volumes, networks ───────────────────────────────────────────
const images = [
  ['sha256:a1f0', ['ghcr.io/acme/api:1.4.0'], 182e6, 60],
  ['sha256:a1e9', ['ghcr.io/acme/api:1.3.0'], 179e6, 4320],
  ['sha256:b2c3', ['ghcr.io/acme/loja:9f1c2ab'], 241e6, 140],
  ['sha256:b2c4', ['ghcr.io/acme/loja-worker:9f1c2ab'], 236e6, 140],
  ['sha256:c3d4', ['postgres:16-alpine'], 243e6, 30000],
  ['sha256:d4e5', ['redis:7-alpine'], 41e6, 30000],
  ['sha256:e5f6', ['traefik:v3.1'], 182e6, 50000],
  ['sha256:f6a7', ['grafana/grafana:11.2.0'], 476e6, 12000],
  ['sha256:a7b8', ['prom/prometheus:v2.54.1'], 291e6, 12000],
  ['sha256:b8c9', ['n8nio/n8n:1.62.1'], 920e6, 15000],
  ['sha256:c9d0', ['<none>:<none>'], 238e6, 9000],
].map(([Id, RepoTags, Size, min]) => ({ Id, RepoTags, Size, Created: unixAgo(min as number) }))
const volumes = ['dados_pg', 'dados_redis', 'observabilidade_grafana', 'observabilidade_prometheus', 'automacao_n8n', 'traefik_acme'].map((Name, i) => ({
  Name,
  Driver: 'local',
  Mountpoint: `/var/lib/docker/volumes/${Name}/_data`,
  CreatedAt: ago(20000 - i * 1000),
}))
const networks = [
  { Id: 'n1bridge', Name: 'bridge', Driver: 'bridge', Scope: 'local', subnet: '172.17.0.0/16', members: [] as string[] },
  { Id: 'n2host', Name: 'host', Driver: 'host', Scope: 'local', subnet: '', members: [] },
  { Id: 'n3borda', Name: 'borda', Driver: 'bridge', Scope: 'local', subnet: '172.20.0.0/16', members: ['traefik', 'loja-web-1', 'api', 'grafana'] },
  { Id: 'n4dados', Name: 'dados', Driver: 'bridge', Scope: 'local', subnet: '172.21.0.0/16', members: ['postgres', 'redis', 'api', 'loja-web-1', 'loja-worker-1'] },
  { Id: 'n5obs', Name: 'observabilidade', Driver: 'bridge', Scope: 'local', subnet: '172.22.0.0/16', members: ['grafana', 'prometheus'] },
]
function networkInspect(id: string) {
  const n = networks.find((x) => x.Id === id || x.Name === id) || networks[0]
  const base = n.subnet.replace(/0\.0\/16$/, '0.')
  return {
    Name: n.Name, Id: n.Id, Created: ago(40000), Scope: n.Scope, Driver: n.Driver, EnableIPv6: false, Internal: false, Attachable: false, Ingress: false,
    IPAM: n.subnet ? { Driver: 'default', Config: [{ Subnet: n.subnet, Gateway: base + '1' }] } : { Driver: 'default', Config: [] },
    Options: {}, Labels: n.Name.length > 6 ? { 'com.docker.compose.network': n.Name } : {},
    Containers: Object.fromEntries(
      n.members.map((name, i) => [`${name}-id`, { Name: name, EndpointID: `ep${i}`, MacAddress: `02:42:ac:14:00:0${i + 2}`, IPv4Address: `${base}${i + 2}/16`, IPv6Address: '' }]),
    ),
  }
}

// ── Diagnostics ──────────────────────────────────────────────────────────
const problems = [
  { containerId: 'c01api', name: 'api', severity: 'critical', state: 'restarting', exitCode: 1, restartCount: 8, reason: 'crash loop (5+ reinícios) depois do ship 1.4.0' },
  { containerId: 'c03wrk', name: 'loja-worker-1', severity: 'warning', state: 'running', exitCode: 0, restartCount: 0, reason: 'memória acima de 45% e subindo' },
  { containerId: 'c09n8', name: 'n8n', severity: 'warning', state: 'exited', exitCode: 0, restartCount: 0, reason: 'parado há 3 dias sem restart policy' },
]
const securityFindings = [
  { severity: 'critical', name: 'api', category: 'privileged', detail: 'container privilegiado', containerId: 'c01api' },
  { severity: 'warning', name: 'traefik', category: 'docker.sock', detail: 'monta /var/run/docker.sock', containerId: 'c06px' },
  { severity: 'warning', name: 'n8n', category: 'healthcheck', detail: 'sem healthcheck', containerId: 'c09n8' },
  { severity: 'warning', name: 'grafana', category: 'root', detail: 'roda como root', containerId: 'c07gf' },
  { severity: 'info', name: 'redis', category: 'latest', detail: 'tag sem versão fixa', containerId: 'c05rd' },
]
const stacks = [
  { hostId: 'prod', project: 'api', severity: 'critical', running: 0, total: 1, critical: 1, cascadeNotes: ['api reiniciando derruba o checkout da loja-web'], services: [{ containerId: 'c01api', name: 'api', state: 'restarting', severity: 'critical', reason: 'crash loop' }] },
  { hostId: 'prod', project: 'loja-web', severity: 'warning', running: 2, total: 2, critical: 0, cascadeNotes: [], services: [
    { containerId: 'c02web', name: 'web', state: 'running', severity: 'ok' },
    { containerId: 'c03wrk', name: 'worker', state: 'running', severity: 'warning', reason: 'memória subindo' },
  ] },
  { hostId: 'prod', project: 'dados', severity: 'ok', running: 2, total: 2, critical: 0, cascadeNotes: [], services: [
    { containerId: 'c04pg', name: 'postgres', state: 'running', severity: 'ok' },
    { containerId: 'c05rd', name: 'redis', state: 'running', severity: 'ok' },
  ] },
  { hostId: 'prod', project: 'observabilidade', severity: 'ok', running: 2, total: 2, critical: 0, cascadeNotes: [], services: [
    { containerId: 'c07gf', name: 'grafana', state: 'running', severity: 'ok' },
    { containerId: 'c08pm', name: 'prometheus', state: 'running', severity: 'ok' },
  ] },
]
const logLines = [
  ['api', 'critical', 'stderr', 'panic: runtime error: invalid memory address or nil pointer dereference'],
  ['api', 'critical', 'stderr', 'goroutine 1 [running]: main.(*Checkout).Confirm(0x0)'],
  ['api', 'warning', 'stderr', 'conexão com postgres:5432 recusada, tentando de novo em 2s'],
  ['loja-worker-1', 'warning', 'stdout', 'fila pix-confirmacao com 1.240 mensagens pendentes'],
  ['loja-web-1', 'info', 'stdout', 'GET /checkout 200 48ms'],
  ['loja-web-1', 'info', 'stdout', 'POST /api/pedidos 201 112ms'],
  ['traefik', 'warning', 'stdout', 'Error while connecting to backend api:8080: connection refused'],
  ['postgres', 'info', 'stdout', 'checkpoint complete: wrote 1832 buffers (11.2%)'],
  ['redis', 'info', 'stdout', 'Background saving terminated with success'],
]

// ── CI/CD ────────────────────────────────────────────────────────────────
const repos: GitRepo[] = [
  { id: 'repo_1', orgId: 'default', name: 'acme/loja', url: 'https://github.com/acme/loja.git', provider: 'github', defaultBranch: 'main', credentialSet: true, credentialKind: 'token', credentialEncrypted: true, webhookPath: '/api/cicd/webhook/repo_1', webhookSecretSet: true, createdAt: ago(90000), updatedAt: ago(60), lastFetchAt: ago(2) },
  { id: 'repo_2', orgId: 'default', name: 'acme/pagamentos', url: 'git@gitlab.com:acme/pagamentos.git', provider: 'gitlab', defaultBranch: 'main', credentialSet: true, credentialKind: 'ssh', credentialEncrypted: true, webhookPath: '/api/cicd/webhook/repo_2', webhookSecretSet: true, createdAt: ago(80000), updatedAt: ago(300), lastFetchAt: ago(15) },
  { id: 'repo_3', orgId: 'default', name: 'acme/site', url: 'https://git.acme.dev/web/site.git', provider: 'gitea', defaultBranch: 'main', credentialSet: false, credentialEncrypted: false, webhookPath: '/api/cicd/webhook/repo_3', webhookSecretSet: true, createdAt: ago(40000), updatedAt: ago(2000), lastFetchAt: ago(120) },
]
const pipelines: Pipeline[] = [
  { id: 'pipe_1', orgId: 'default', name: 'loja-web', repoId: 'repo_1', enabled: true, hostId: 'prod', branches: ['main', 'release/*'], tags: 'v*', pullRequests: true, previews: true, previewBaseUrl: 'https://preview.acme.dev', previewTtlHours: 168, pollSeconds: 0, configPath: '.dockpilot.yml', requireApproval: true, autoRollback: true, reportStatus: true, notify: true, secretsFrom: 'ci-loja-web', schedules: [{ id: 'sch_noturno', cron: '0 3 * * *', enabled: true, createdAt: ago(40000) }], createdAt: ago(90000), updatedAt: ago(60), repoName: 'acme/loja', repoUrl: 'https://github.com/acme/loja.git' },
  { id: 'pipe_2', orgId: 'default', name: 'pagamentos', repoId: 'repo_2', enabled: true, hostId: 'swarm', branches: ['main'], tags: '', pullRequests: true, pollSeconds: 0, configPath: '.dockpilot.yml', requireApproval: false, autoRollback: true, reportStatus: true, notify: true, secretsFrom: 'ci-pagamentos', createdAt: ago(80000), updatedAt: ago(300), repoName: 'acme/pagamentos', repoUrl: 'git@gitlab.com:acme/pagamentos.git' },
  { id: 'pipe_3', orgId: 'default', name: 'site', repoId: 'repo_3', enabled: true, hostId: 'filial', branches: ['main'], tags: '', pullRequests: false, pollSeconds: 300, configPath: '.dockpilot.yml', requireApproval: false, autoRollback: true, reportStatus: false, notify: false, createdAt: ago(40000), updatedAt: ago(2000), repoName: 'acme/site', repoUrl: 'https://git.acme.dev/web/site.git' },
]
const commits = [
  { sha: '9f1c2ab7d0e4c8b1a2f3e4d5c6b7a8f9e0d1c2b3', author: 'Ana Costa', subject: 'Checkout com Pix', min: 5 },
  { sha: 'a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0', author: 'Rui Lima', subject: 'Corrige cálculo de frete para o Norte', min: 90 },
  { sha: 'c0ffee12d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9', author: 'Bia Souza', subject: 'Carrinho guarda itens por 7 dias', min: 300 },
  { sha: 'd15ea5e0e4c8b1a2f3e4d5c6b7a8f9e0d1c2b3a4', author: 'Ana Costa', subject: 'Atualiza dependências', min: 1440 },
  { sha: 'b16b00b5d0e4c8b1a2f3e4d5c6b7a8f9e0d1c2b3', author: 'Rui Lima', subject: 'Página de pedido mostra o rastreio', min: 2900 },
  { sha: 'feedface0e4c8b1a2f3e4d5c6b7a8f9e0d1c2b3a', author: 'Bia Souza', subject: 'Cupom de primeira compra', min: 4400 },
]

const sims = new Map<string, SimRun>()
/** Run numbers count per pipeline, like the real server. */
function nextNumber(pipelineId: string) {
  // Only called after start-up, once `history` below exists.
  const numbers = [...sims.values()].map((x) => x.base).concat(history)
  return Math.max(0, ...numbers.filter((r) => r.pipelineId === pipelineId).map((r) => r.number)) + 1
}
function simBase(p: Pipeline, id: string, number: number, commit: (typeof commits)[number], trigger: string, extra: Partial<CIRun> = {}) {
  const short = commit.sha.slice(0, 7)
  return {
    id, number, pipelineId: p.id, pipelineName: p.name, repoId: p.repoId, ref: 'main', refType: 'branch',
    commit: commit.sha, commitMessage: commit.subject, author: commit.author, trigger, actor: trigger === 'manual' ? USER.email : undefined,
    images: [`ghcr.io/${p.repoName}:${short}`], createdAt: new Date(now()).toISOString(), startedAt: new Date(now()).toISOString(),
    hostId: p.hostId, executor: 'docker', specSource: 'repo', ...extra,
  }
}
function addSim(p: Pipeline, opts: { commit?: (typeof commits)[number]; trigger: string; startMs?: number; deployOnly?: boolean; sourceRunId?: string; ref?: string; id?: string; number?: number; vars?: Record<string, string> }) {
  const number = opts.number ?? nextNumber(p.id)
  const id = opts.id ?? `run_${p.id}_${number}`
  const commit = opts.commit || commits[0]
  const startMs = opts.startMs ?? now()
  const base = simBase(p, id, number, commit, opts.trigger, {
    createdAt: new Date(startMs).toISOString(),
    startedAt: new Date(startMs).toISOString(),
    deployOnly: opts.deployOnly,
    sourceRunId: opts.sourceRunId,
    ref: opts.ref || 'main',
    vars: opts.vars && Object.keys(opts.vars).length ? opts.vars : undefined,
  })
  const sim: SimRun = {
    base,
    image: base.images![0],
    startMs,
    needsApproval: p.requireApproval && !opts.deployOnly,
    deployTarget: p.hostId === 'swarm' ? 'swarm · pagamentos' : p.hostId === 'filial' ? 'filial-sp' : 'produção',
    deployOnly: opts.deployOnly,
  }
  sims.set(id, sim)
  return sim
}
// The run waiting for approval when the demo opens.
addSim(pipelines[0], { trigger: 'webhook', startMs: now() - 3 * 60_000, id: 'run_1', number: 12 })

function staticRun(p: Pipeline, id: string, number: number, commit: (typeof commits)[number], status: CIRun['status'], minAgo: number, secs: number, extra: Partial<CIRun> = {}): CIRun {
  const start = now() - minAgo * 60_000
  const at = (s: number) => new Date(start + s * 1000).toISOString()
  const short = commit.sha.slice(0, 7)
  const failedAt = status === 'failed' ? 1 : status === 'rolled_back' ? 3 : -1
  const names = [['checkout', 'checkout', 2], ['testes', 'run', Math.round(secs * 0.45)], ['imagem', 'build', Math.round(secs * 0.35)], ['deploy', 'deploy', Math.round(secs * 0.2)]] as const
  let t = 0
  const steps = names.map(([name, kind, d], i) => {
    const s: StepState = { name, kind, status: 'success', startedAt: at(t), finishedAt: at(t + d) }
    if (failedAt >= 0 && i === failedAt) s.status = 'failed'
    if (failedAt >= 0 && i > failedAt) { s.status = 'skipped'; s.startedAt = undefined; s.finishedAt = undefined }
    t += d
    return s
  })
  return {
    ...simBase(p, id, number, commit, extra.trigger || 'webhook'),
    images: [`ghcr.io/${p.repoName}:${short}`],
    status, steps, createdAt: at(0), startedAt: at(0), finishedAt: at(secs), durationSeconds: secs, ...extra,
  }
}
const history: CIRun[] = [
  staticRun(pipelines[1], 'run_p9', 9, { ...commits[1], subject: 'Pix: QR code expira em 30 min' }, 'success', 18, 64),
  staticRun(pipelines[0], 'run_0', 11, commits[1], 'success', 42, 94),
  staticRun(pipelines[0], 'run_pr58', 13, { ...commits[0], subject: 'Checkout em 1 clique' }, 'success', 26, 88, {
    ref: 'pr-58', refType: 'pr', prNumber: 58, preview: true, baseRef: 'main', images: ['ghcr.io/acme/loja:pr-58-9f1c2ab'],
    deploys: [{ type: 'compose', target: 'loja-web-pr-58', hostId: 'prod', image: 'ghcr.io/acme/loja:pr-58-9f1c2ab', at: ago(25), healthy: true, urls: ['api → https://preview.acme.dev:32791', 'web → https://preview.acme.dev:32790'] }],
  }),
  staticRun(pipelines[1], 'run_p8', 8, { ...commits[2], subject: 'Webhook do PSP com retry exponencial' }, 'success', 75, 71),
  staticRun(pipelines[1], 'run_p7', 7, { ...commits[3], subject: 'Testa estorno parcial' }, 'failed', 180, 38, { error: 'passo testes: exit 1 (2 testes falharam)', ref: 'pr-41', refType: 'pr', prNumber: 41 }),
  staticRun(pipelines[0], 'run_x', 10, commits[3], 'rolled_back', 300, 131, { error: 'health check: loja-web reiniciou 3 vezes; voltou para a imagem anterior' }),
  staticRun(pipelines[2], 'run_s4', 4, { ...commits[2], subject: 'Banner da Black Friday' }, 'success', 240, 48, { trigger: 'poll' }),
  staticRun(pipelines[2], 'run_s3', 3, { ...commits[4], subject: 'Nova home' }, 'success', 600, 52, { trigger: 'poll' }),
  staticRun(pipelines[0], 'run_9', 9, commits[4], 'success', 900, 102),
  staticRun(pipelines[1], 'run_p6', 6, { ...commits[5], subject: 'Limite de tentativas por cartão' }, 'success', 2100, 66),
  staticRun(pipelines[0], 'run_8', 8, commits[5], 'success', 3000, 99, { trigger: 'manual' }),
]

const previews: PreviewEnv[] = [
  {
    id: 'prv_58', orgId: 'default', pipelineId: 'pipe_1', pipelineName: 'loja-web', repoId: 'repo_1', pr: 58, title: 'Checkout em 1 clique', author: 'Ana Costa', baseRef: 'main',
    type: 'compose', target: 'loja-web-pr-58', hostId: 'prod', commit: commits[0].sha, runId: 'run_pr58', status: 'active',
    urls: ['api → https://preview.acme.dev:32791', 'web → https://preview.acme.dev:32790'], images: ['ghcr.io/acme/loja:pr-58-9f1c2ab'], createdAt: ago(190), updatedAt: ago(25),
  },
  {
    id: 'prv_61', orgId: 'default', pipelineId: 'pipe_1', pipelineName: 'loja-web', repoId: 'repo_1', pr: 61, title: 'Busca com filtros por tamanho', author: 'Bia Souza', baseRef: 'main',
    type: 'compose', target: 'loja-web-pr-61', hostId: 'prod', commit: commits[2].sha, status: 'failed',
    error: 'preview não ficou saudável: web reiniciou 3 vezes (exit 1)', createdAt: ago(70), updatedAt: ago(64),
  },
  {
    id: 'prv_52', orgId: 'default', pipelineId: 'pipe_1', pipelineName: 'loja-web', repoId: 'repo_1', pr: 52, title: 'Frete grátis acima de R$ 199', author: 'Rui Lima', baseRef: 'main',
    type: 'compose', target: 'loja-web-pr-52', hostId: 'prod', commit: commits[3].sha, status: 'removed', removedReason: 'PR mergeado',
    createdAt: ago(3000), updatedAt: ago(1500), removedAt: ago(1500),
  },
]

function allRuns(): CIRun[] {
  const live = [...sims.values()].map((s) => snapshot(s))
  return [...live, ...history].sort((a, b) => Date.parse(b.createdAt) - Date.parse(a.createdAt))
}
function runById(id: string): CIRun | undefined {
  const s = sims.get(id)
  return s ? snapshot(s) : history.find((r) => r.id === id)
}
function withLastRun(p: Pipeline): Pipeline {
  return { ...p, lastRun: allRuns().find((r) => r.pipelineId === p.id) }
}
function overview() {
  const runs = allRuns()
  const day = runs.filter((r) => now() - Date.parse(r.createdAt) < 86_400_000)
  const done = day.filter((r) => r.status === 'success' || r.status === 'failed' || r.status === 'rolled_back')
  const ok = done.filter((r) => r.status === 'success').length
  return {
    repos: repos.length,
    pipelines: pipelines.length,
    running: runs.filter((r) => r.status === 'running').length,
    queued: runs.filter((r) => r.status === 'queued').length,
    waitingApproval: runs.filter((r) => r.status === 'waiting_approval').length,
    runs24h: day.length,
    success24h: ok,
    failed24h: done.length - ok,
    successRate: done.length ? ok / done.length : 0,
    avgDurationSeconds: Math.round(done.reduce((a, r) => a + (r.durationSeconds || 0), 0) / Math.max(1, done.length)),
    deploys24h: ok,
    recent: runs.slice(0, 8),
  }
}

const SPEC = `# .dockpilot.yml · acme/loja
steps:
  - name: testes
    image: node:20-alpine
    run: |
      npm ci
      npm test

  - name: imagem
    build:
      context: .
      image: ghcr.io/acme/loja
      push: true

  - name: produção
    only: [main]
    deploy:
      type: compose
      file: docker-compose.yml
      project: loja-web
      healthTimeout: 60s
`
const files: Record<string, string> = {
  '.dockpilot.yml': SPEC,
  Dockerfile: `FROM node:20-alpine AS build
WORKDIR /app
COPY package*.json ./
RUN npm ci
COPY . .
RUN npm run build

FROM node:20-alpine
WORKDIR /app
COPY --from=build /app/dist ./dist
COPY --from=build /app/node_modules ./node_modules
EXPOSE 3000
CMD ["node", "dist/server.js"]
`,
  'docker-compose.yml': `services:
  web:
    image: \${DOCKPILOT_IMAGE:-ghcr.io/acme/loja:latest}
    ports: ["3000:3000"]
    environment:
      DATABASE_URL: postgres://loja@postgres/loja
    healthcheck:
      test: ["CMD", "wget", "-qO-", "http://localhost:3000/health"]
      interval: 10s
  worker:
    image: \${DOCKPILOT_IMAGE:-ghcr.io/acme/loja:latest}
    command: ["node", "dist/worker.js"]
`,
  'package.json': `{
  "name": "loja",
  "version": "2.3.0",
  "scripts": {
    "build": "tsc -p .",
    "test": "vitest run"
  }
}
`,
  'README.md': '# Loja\n\nLoja online da Acme: catálogo, carrinho e checkout com Pix.\n',
  'src/checkout.ts': `export async function confirmar(pedido: Pedido) {
  const cobranca = await pix.criar({ valor: pedido.total, txid: pedido.id })
  await fila.publicar('pix-confirmacao', { pedido: pedido.id, txid: cobranca.txid })
  return cobranca.qrCode
}
`,
  'src/carrinho.ts': `export const VALIDADE_DIAS = 7\n`,
  'src/frete.ts': `export function frete(cep: string, pesoKg: number) {\n  const regiao = regiaoDoCep(cep)\n  return TABELA[regiao] * Math.max(1, pesoKg)\n}\n`,
}
function tree(path: string) {
  const prefix = path ? path.replace(/\/$/, '') + '/' : ''
  const seen = new Map<string, { name: string; path: string; type: string; size?: number }>()
  for (const [f, content] of Object.entries(files)) {
    if (!f.startsWith(prefix)) continue
    const rest = f.slice(prefix.length)
    const [head, ...more] = rest.split('/')
    if (more.length) seen.set(head, { name: head, path: prefix + head, type: 'dir' })
    else seen.set(head, { name: head, path: f, type: 'file', size: content.length })
  }
  return [...seen.values()].sort((a, b) => (a.type === b.type ? a.name.localeCompare(b.name) : a.type === 'dir' ? -1 : 1))
}

// ── Metrics ──────────────────────────────────────────────────────────────
function hostSeries(hours: number) {
  const points = Math.min(288, Math.max(48, hours * 6))
  const stepMs = (hours * 3_600_000) / points
  return Array.from({ length: points }, (_, i) => ({
    t: new Date(now() - (points - i) * stepMs).toISOString(),
    cpu: Math.round(wave(i, 38, 18, 14, 9) * 10) / 10,
    mem: Math.round(wave(i, 61, 6, 40, 3) * 10) / 10,
  }))
}

// ── Request router ───────────────────────────────────────────────────────
type Body = Record<string, any>
type Handler = (p: string, method: string, url: URL, body: Body) => unknown

const route: Handler = (p, method, url, body) => {
  // auth
  if (p === '/auth/config') return { enabled: true }
  if (p === '/auth/sso') return { enabled: false }
  if (p === '/auth/me') return { user: sessionUser() }
  if (p === '/auth/login') {
    const email = String(body.email || '').trim() || USER.email
    const local = email.split('@')[0].replace(/[._-]+/g, ' ')
    const name = email === USER.email ? USER.name : local.replace(/\b\w/g, (ch) => ch.toUpperCase())
    const user = { ...USER, email, name }
    localStorage.setItem(AUTH_KEY, JSON.stringify(user))
    return { user }
  }
  if (p === '/auth/logout') {
    localStorage.removeItem(AUTH_KEY)
    return { ok: true }
  }
  if (p === '/auth/identity') return { providers: [{ id: 'google', name: 'Google' }, { id: 'entra', name: 'Microsoft Entra' }, { id: 'keycloak', name: 'Keycloak' }, { id: 'ldap', name: 'LDAP / Active Directory' }], ldap: true, mfa: ['totp', 'passkey'] }

  if (p === '/hosts') return { defaultHost: 'prod', hosts }
  if (p === '/executive') {
    return {
      totalCritical: 1, totalWarning: 2, stacksCritical: 1, securityCritical: 1,
      hosts: [
        { id: 'prod', label: 'Produção', online: true, critical: 1, warning: 2, stacksCritical: 1, diskReclaimGB: 1.6 },
        { id: 'swarm', label: 'Cluster Swarm', online: true, critical: 0, warning: 0, stacksCritical: 0, diskReclaimGB: 0.4 },
        { id: 'filial', label: 'Filial SP', online: true, critical: 0, warning: 1, stacksCritical: 0, diskReclaimGB: 0.2 },
        { id: 'old', label: 'Servidor antigo', online: false, critical: 0, warning: 0, stacksCritical: 0, diskReclaimGB: 0 },
      ],
      topProblems: problems.map((x) => ({ containerId: x.containerId, name: x.name, reason: x.reason })),
      recentAlerts: [{ title: 'api reiniciando', containerName: 'api' }, { title: 'loja-worker-1 com memória alta', containerName: 'loja-worker-1' }],
    }
  }

  // system
  if (p === '/system/info') return { info: { NCPU: 8, MemTotal: 16e9, Containers: containers.length, Images: images.length, ServerVersion: '26.1.4' } }
  if (p === '/system/security' || p === '/system/security/all') {
    return { securityScore: 72, criticalCount: 1, warningCount: 3, latestTagCount: 1, findings: securityFindings }
  }
  if (p === '/system/problems') return problems
  if (p === '/system/problems/resolve') return { ok: true, resolved: [] }
  if (p === '/system/problems/resolved') return { resolved: [] }
  if (p === '/system/readonly') return { readOnly: false }
  if (p === '/system/safe-prune') {
    return {
      danglingImages: [{ id: 'sha256:c9d0', size: 238e6 }],
      unusedVolumes: [{ name: 'automacao_n8n' }],
      stoppedOldContainers: [{ id: 'c09n8', name: 'n8n' }],
      estimatedReclaimBytes: 1.6e9,
    }
  }
  if (p === '/system/df') return {}
  if (p.startsWith('/system/drift')) return { drift: [], ok: true, services: [] }
  if (p === '/triage') {
    return {
      suggestion: 'rollback', previousTag: '1.3.0', runningTag: '1.4.0',
      suggestionReason: 'O ship 1.4.0 entrou há 38 minutos e desde então a api reinicia em loop. Volte para 1.3.0.',
      story: 'Último ship 1.4.0 (antes: 1.3.0), projeto api. Sinais agora: 1 crítico, 2 avisos, 8 restarts. O que fazer: rollback para 1.3.0.',
      health: 'unhealthy', restartCount: 8, oomKilled: false, criticalCount: 1, warningCount: 2,
      lastShip: { at: ago(38), tag: '1.4.0' },
      problems: problems.slice(0, 2).map((x) => ({ containerId: x.containerId, name: x.name, reason: x.reason })),
      incidents: [{ startMs: now() - 30 * 60_000, endMs: now(), containers: ['api', 'traefik'], entryCount: 412, sampleLines: ['api: panic: nil pointer dereference', 'traefik: connection refused api:8080'] }],
    }
  }
  if (p === '/stacks' || p === '/stacks/all') return stacks

  // containers
  if (p === '/containers/') return containers
  if (p === '/containers/stats/live') return liveStats()
  let m = p.match(/^\/containers\/([^/]+)\/(start|stop|restart)$/)
  if (m) {
    const [, id, action] = m
    containers = containers.map((c) =>
      c.id !== id ? c : action === 'stop' ? { ...c, state: 'exited', status: 'Exited (0) agora' } : { ...c, state: 'running', status: 'Up agora' },
    )
    return { ok: true }
  }
  m = p.match(/^\/containers\/([^/]+)\/(investigate|diagnose)$/)
  if (m) {
    const c = containers.find((x) => x.id === m![1]) || containers[0]
    const prob = problems.find((x) => x.containerId === c.id)
    const sev = prob?.severity || 'ok'
    return {
      hostLabel: 'Produção',
      diagnosis: {
        name: c.name, state: c.state, exitCode: prob?.exitCode ?? 0, restartCount: prob?.restartCount ?? 0, severity: sev,
        findings: prob ? [prob.reason] : [],
        errorLines: c.id === 'c01api' ? logLines.slice(0, 3).map((l) => l[3]) : [],
        recommendation: c.id === 'c01api' ? 'Rollback para 1.3.0: o crash começou no ship 1.4.0.' : prob ? 'Acompanhe: o consumo sobe desde o último deploy.' : 'Container saudável.',
      },
      metricHistory: Array.from({ length: 48 }, (_, i) => ({ cpuPct: wave(i, (statBase[c.id]?.[0] || 10) * 0.8, 10, 6), memPct: wave(i, 45, 8, 12) })),
      security: securityFindings.filter((f) => f.containerId === c.id),
      inspect: { State: { Status: c.state } },
    }
  }
  if (p.match(/^\/containers\/[^/]+\/history$/)) return { events: [] }
  if (p.match(/^\/containers\/[^/]+$/) && method === 'DELETE') {
    containers = containers.filter((c) => !p.endsWith(c.id))
    return { ok: true }
  }

  // images, volumes, networks
  if (p === '/images/') return images
  if (p.match(/^\/images\/.+\/scan$/)) return { vulnCount: 14, criticalCount: 1, highCount: 4, rawNote: 'Trivy 0.56 · base atualizada há 2 h' }
  if (p.startsWith('/images/') && method === 'DELETE') return { ok: true }
  if (p === '/volumes/') return volumes
  if (p.match(/^\/volumes\/.+\/backup$/)) return { ok: true, path: '/var/backups/dockpilot/volume.tar.gz' }
  if (p.startsWith('/volumes/') && method === 'DELETE') return { ok: true }
  if (p === '/networks/') return networks.map(({ Id, Name, Driver, Scope }) => ({ Id, Name, Driver, Scope }))
  if (p.startsWith('/networks/') && method === 'GET') return networkInspect(decodeURIComponent(p.slice('/networks/'.length)))
  if (p.startsWith('/networks/')) return { ok: true }

  // swarm
  if (p === '/swarm/nodes') {
    return { nodes: [
      { id: 'n1', hostname: 'manager-1', role: 'manager', state: 'ready', leader: true },
      { id: 'n2', hostname: 'worker-1', role: 'worker', state: 'ready', leader: false },
      { id: 'n3', hostname: 'worker-2', role: 'worker', state: 'ready', leader: false },
    ] }
  }
  if (p === '/swarm/discovery' || p === '/swarm/discovery/scan') return swarmCluster()
  if (p === '/swarm/services') {
    return { services: [
      { id: 's1', name: 'pagamentos_api', image: 'registry.gitlab.com/acme/pagamentos:4e1d9a0', stack: 'pagamentos', mode: 'replicated', replicas: 3, running: 3 },
      { id: 's2', name: 'pagamentos_worker', image: 'registry.gitlab.com/acme/pagamentos:4e1d9a0', stack: 'pagamentos', mode: 'replicated', replicas: 2, running: 2 },
      { id: 's3', name: 'borda_traefik', image: 'traefik:v3.1', stack: 'borda', mode: 'global', replicas: 3, running: 3 },
      { id: 's4', name: 'monitor_node-exporter', image: 'prom/node-exporter:v1.8.2', stack: 'monitor', mode: 'global', replicas: 3, running: 2 },
    ] }
  }
  if (p === '/swarm/stacks' && method === 'POST') return demoStackDeploy(body.name, body.compose || '', !!body.force, 'deploy')
  {
    const m = p.match(/^\/swarm\/stacks\/([^/]+)\/(compose|revisions|rollback)$/)
    if (m) {
      const stack = decodeURIComponent(m[1])
      if (m[2] === 'compose') return demoStackCompose(stack)
      if (m[2] === 'revisions') return { revisions: demoStackRevs.filter((r) => r.project === stack) }
      const rev = demoStackRevs.find((r) => r.id === body.revisionId && r.project === stack)
      if (!rev) throw new DemoError(400, 'essa versão não é desta stack neste Swarm')
      return demoStackDeploy(stack, rev.compose, !!body.force, 'rollback')
    }
  }
  if (p === '/swarm/stacks') return { stacks: [{ name: 'pagamentos', services: ['pagamentos_api', 'pagamentos_worker'] }, { name: 'borda', services: ['borda_traefik'] }, { name: 'monitor', services: ['monitor_node-exporter'] }] }
  if (p === '/swarm/secrets') return { secrets: [{ id: 'x1', name: 'pagamentos_psp_token' }, { id: 'x2', name: 'pagamentos_db_url' }] }
  if (p === '/swarm/configs') return { configs: [{ id: 'y1', name: 'borda_traefik_yml' }] }
  if (p.match(/^\/swarm\/services\/.+\/tasks$/)) return { tasks: [{ id: 't1', state: 'running', slot: 1 }, { id: 't2', state: 'running', slot: 2 }, { id: 't3', state: 'running', slot: 3 }] }
  if (p.match(/^\/swarm\/services\/.+\/logs$/)) return { logs: 'pagamentos_api.1 | servidor ouvindo em :8080\npagamentos_api.2 | servidor ouvindo em :8080\n' }
  if (p.startsWith('/swarm/')) return { ok: true }

  // logs, alerts, metrics
  if (p === '/logs/search') {
    const q = (url.searchParams.get('q') || '').toLowerCase()
    const container = (url.searchParams.get('container') || '').toLowerCase()
    const severity = url.searchParams.get('severity') || ''
    const entries = Array.from({ length: 36 }, (_, i) => {
      const [name, sev, stream, message] = logLines[i % logLines.length]
      return { id: i + 1, containerName: name, message, severity: sev, timestampMs: now() - i * 97_000, stream }
    }).filter((e) => (!q || e.message.toLowerCase().includes(q)) && (!container || e.containerName.includes(container)) && (!severity || e.severity === severity))
    return { entries }
  }
  if (p === '/logs/incidents/retention' || p === '/logs/retention') return { days: Number(body.days) || 60, maxDays: 60 }
  if (p === '/logs/incidents') {
    return { incidents: [
      { id: 'i1', startMs: now() - 38 * 60_000, endMs: now(), containers: ['api', 'traefik'], entryCount: 412, severity: 'critical', sampleLines: ['api: panic: nil pointer dereference'] },
      { id: 'i2', startMs: now() - 26 * 3_600_000, endMs: now() - 25.5 * 3_600_000, containers: ['postgres'], entryCount: 18, severity: 'warning', sampleLines: ['postgres: too many connections for role "loja"'] },
    ] }
  }
  if (p === '/history/alerts') {
    return [
      { title: 'api reiniciando', containerName: 'api', severity: 'critical', at: ago(30) },
      { title: 'loja-worker-1 com memória alta', containerName: 'loja-worker-1', severity: 'warning', at: ago(55) },
      { title: 'n8n parado', containerName: 'n8n', severity: 'warning', at: ago(4300) },
      { title: 'postgres com conexões no limite', containerName: 'postgres', severity: 'warning', at: ago(1560) },
    ]
  }
  if (p === '/metrics/host') return hostSeries(Number(url.searchParams.get('hours')) || 24)
  if (p === '/metrics/series') return hostSeries(Number(url.searchParams.get('hours')) || 24)

  // org, access, audit
  if (p === '/orgs') return { orgs: [{ id: 'default', name: 'Acme Comércio', slug: 'acme' }] }
  if (p === '/users' && method === 'GET') {
    return { users: [
      { id: 'admin', email: 'ana@org.dev', name: 'Ana Costa', role: 'admin', source: 'env' },
      { id: 'u2', email: 'rui@org.dev', name: 'Rui Lima', role: 'operator', source: 'sso' },
      { id: 'u3', email: 'bia@org.dev', name: 'Bia Souza', role: 'operator', source: 'sso' },
      { id: 'u4', email: 'ops@org.dev', name: 'Equipe Ops', role: 'viewer', source: 'directory' },
    ] }
  }
  if (p === '/users') return { user: { id: 'u9', email: body.email, name: body.name, role: body.role, source: 'local' } }
  if (p === '/teams') return { teams: [{ id: 't1', name: 'Plataforma', orgId: 'default' }, { id: 't2', name: 'Loja', orgId: 'default' }], memberships: [] }
  if (p === '/audit') {
    return { events: [
      { at: ago(2), actor: 'ana@org.dev', action: 'POST /api/cicd/pipelines/pipe_1/run', status: 200 },
      { at: ago(31), actor: 'rui@org.dev', action: 'POST /api/stacks/rollback', status: 200 },
      { at: ago(64), actor: 'bia@org.dev', action: 'PUT /api/secrets', status: 200 },
      { at: ago(130), actor: 'ana@org.dev', action: 'POST /api/containers/c02web/restart', status: 200 },
    ] }
  }
  if (p === '/insights/cost') {
    return { usdPerDay: 4.8, note: 'estimativa por CPU e memória reservadas', items: [
      { name: 'postgres', usdPerDay: 1.6, cpuCores: 2, memGB: 4 },
      { name: 'loja-web', usdPerDay: 1.2, cpuCores: 1, memGB: 2 },
      { name: 'api', usdPerDay: 1.0, cpuCores: 1, memGB: 1 },
      { name: 'observabilidade', usdPerDay: 1.0, cpuCores: 1, memGB: 2.5 },
    ] }
  }
  if (p === '/api-keys' && method === 'GET') {
    return { keys: [
      { id: 'k1', name: 'Claude', prefix: 'dp_live_ab12', role: 'admin', userId: 'admin', lastUsedAt: ago(12) },
      { id: 'k2', name: 'Cursor · Rui', prefix: 'dp_live_9c0d', role: 'operator', userId: 'u2', lastUsedAt: ago(400) },
      { id: 'k3', name: 'GitHub Actions', prefix: 'dp_live_77e1', role: 'operator', userId: 'admin', expiresAt: ago(-43200) },
    ] }
  }
  if (p === '/api-keys') return { token: 'dp_live_demo_mostrado_uma_vez', key: { id: 'k9', prefix: 'dp_live_demo' } }
  if (p.startsWith('/api-keys/')) return { ok: true }
  if (p === '/sessions' && method === 'POST') return { token: 'dp_guest_demo', session: { id: 'g1', name: body.name || 'Convidado', role: 'operator', stacks: body.stacks || [], hosts: body.hosts || [], expiresAt: ago(-120) } }
  if (p === '/sessions') return { sessions: [{ id: 'g0', name: 'Suporte · Lia', role: 'operator', stacks: ['api'], hosts: ['prod'], expiresAt: ago(-90) }] }
  if (p.match(/^\/sessions\/.+\/timeline$/)) return { events: [{ at: ago(20), action: 'guest invite Suporte · Lia', detail: 'key:g0' }, { at: ago(8), action: 'GET /api/containers', detail: 'prod' }] }

  // delivery
  if (p === '/deploy/presets') return { dockerHost: '', presets: [{ name: 'loja-web', path: '/srv/loja-web' }, { name: 'api', path: '/srv/api' }] }
  if (p.startsWith('/deploy/compose/status')) {
    return {
      services: [
        { name: 'loja-web-web-1', service: 'web', state: 'running', status: 'Up 2 hours (healthy)', ports: '0.0.0.0:3000->3000/tcp', image: 'ghcr.io/acme/loja:9f1c2ab', health: 'healthy' },
        { name: 'loja-web-worker-1', service: 'worker', state: 'running', status: 'Up 2 hours', ports: '', image: 'ghcr.io/acme/loja-worker:9f1c2ab' },
      ],
      result: { ok: true, action: 'status', path: url.searchParams.get('path') || '/srv/loja-web', composeFile: 'docker-compose.yml', output: '', duration: '0.4s' },
    }
  }
  if (p === '/deploy/compose') {
    return { ok: true, action: body.action || 'up', path: body.projectPath, composeFile: 'docker-compose.yml', output: ' Container loja-web-web-1  Running\n Container loja-web-worker-1  Running\n', duration: '1.8s' }
  }
  if (p === '/gitops' || p.startsWith('/gitops/')) {
    return {
      enabled: method === 'PUT' ? !!body.enabled : true, pollSeconds: 300, webhookConfigured: true,
      stacks: [
        { stack: 'loja-web', repoUrl: 'https://github.com/acme/loja.git', branch: 'main', mode: 'approval', enabled: true, pending: true, pendingDiff: '--- aplicado\n+++ repositório\n-    image: ghcr.io/acme/loja:a1b2c3d\n+    image: ghcr.io/acme/loja:9f1c2ab\n', credentialSet: true },
        { stack: 'site', repoUrl: 'https://git.acme.dev/web/site.git', branch: 'main', mode: 'auto', enabled: true, pending: false, credentialSet: false },
      ],
      history: [
        { at: ago(4), stack: 'loja-web', status: 'pending', trigger: 'webhook' },
        { at: ago(600), stack: 'site', status: 'applied', trigger: 'poll' },
      ],
    }
  }
  if (p === '/secrets/scan') return { findings: [{ line: 6, key: 'POSTGRES_PASSWORD', suggestion: 'Grave no cofre e troque por ${POSTGRES_PASSWORD}.' }] }
  if (p === '/secrets' && method === 'PUT') return { secret: { id: 's9', stack: body.stack, name: body.name, kind: body.kind || 'env', target: body.target } }
  if (p === '/secrets') {
    return { secrets: [
      { id: 's1', stack: 'loja-web', name: 'db', kind: 'env', target: 'DATABASE_URL' },
      { id: 's2', stack: 'loja-web', name: 'pix', kind: 'file', target: '/run/secrets/pix.pem' },
      { id: 's3', stack: 'ci-loja-web', name: 'registry', kind: 'env', target: 'REGISTRY_PASSWORD' },
      { id: 's4', stack: 'api', name: 'jwt', kind: 'env', target: 'JWT_SECRET' },
    ] }
  }
  if (p.startsWith('/secrets/')) return { ok: true }
  const updates = [
    { container: 'grafana', image: 'grafana/grafana:11.2.0', current: 'sha256:4b1c…', latest: 'sha256:9e3f…', outdated: true },
    { container: 'traefik', image: 'traefik:v3.1', current: 'sha256:77aa…', latest: 'sha256:12cd…', outdated: true },
    { container: 'redis', image: 'redis:7-alpine', current: 'sha256:0f0f…', latest: 'sha256:0f0f…', outdated: false },
  ]
  if (p === '/updates/check') return { items: updates }
  if (p === '/updates/apply') return { result: { status: 'updated', detail: `${body.container} atualizado e saudável` } }
  if (p === '/updates/policy') return { mode: body.mode || 'approval', intervalSeconds: body.intervalSeconds || 3600, notify: true }
  if (p === '/updates') return { policy: { mode: 'approval', intervalSeconds: 3600 }, history: [{ container: 'postgres', status: 'updated', detail: '16.3 → 16.4' }], items: updates }
  if (p === '/templates') {
    return { templates: [
      { id: 'postgres', name: 'Postgres', summary: 'PostgreSQL 16 com volume e healthcheck.', vars: [{ key: 'POSTGRES_USER', label: 'Usuário', default: 'app' }, { key: 'POSTGRES_PASSWORD', label: 'Senha', secret: true }] },
      { id: 'redis', name: 'Redis', summary: 'Redis 7 com senha e persistência.', vars: [{ key: 'REDIS_PASSWORD', label: 'Senha', secret: true }] },
      { id: 'nginx-ssl', name: 'Nginx + SSL', summary: "Nginx com certificado Let's Encrypt.", vars: [{ key: 'DOMAIN', label: 'Domínio', default: 'app.exemplo.com' }] },
      { id: 'n8n', name: 'n8n', summary: 'Automação de fluxos.', vars: [] },
      { id: 'mysql', name: 'MySQL', summary: 'MySQL 8 com volume.', vars: [] },
      { id: 'mongodb', name: 'MongoDB', summary: 'MongoDB 7 com autenticação.', vars: [] },
      { id: 'traefik', name: 'Traefik', summary: 'Proxy reverso com ACME.', vars: [] },
      { id: 'grafana-prometheus', name: 'Grafana + Prometheus', summary: 'Métricas e painéis prontos.', vars: [] },
    ] }
  }
  if (p.match(/^\/templates\/.+\/deploy$/)) return { dir: '/srv/templates/demo', result: { ok: true } }
  if (p === '/observability') return { metricsPath: '/metrics', otel: true, grafana: 'docs/grafana/dockpilot.json', sample: '# HELP dockpilot_hosts Hosts conhecidos\n# TYPE dockpilot_hosts gauge\ndockpilot_hosts 4\n# TYPE dockpilot_containers gauge\ndockpilot_containers{host="prod",state="running"} 8\ndockpilot_ci_runs_total{status="success"} 7\n' }
  if (p === '/agents' && method === 'POST') return { token: 'enroll_demo_once', agent: { id: 'ag_9', name: body.name || 'novo' } }
  if (p === '/agents/revoke') return { ok: true }
  if (p === '/agents') return { agents: [{ id: 'ag_1', name: 'filial-sp', online: true, revoked: false }, { id: 'ag_2', name: 'loja-centro', online: false, revoked: false }] }
  if (p === '/notify/rules' && method === 'PUT') return { rules: body.rules || [] }
  if (p === '/notify/preview') return { channels: ['slack', 'pagerduty'], limited: true }
  if (p === '/notify/rules') return { rules: [{ event: 'deploy', minSeverity: 'warning', channels: ['slack'] }, { event: 'crash', minSeverity: 'critical', channels: ['slack', 'pagerduty'] }], channels: ['slack', 'teams', 'telegram', 'discord', 'email', 'webhook', 'pagerduty'] }
  if (p === '/compose/preview') return { services: [{ name: 'api', image: 'ghcr.io/acme/api:1.4.0', ports: ['8080:8080'], env: ['DATABASE_URL'] }], yaml: String(body.yaml || '') }
  if (p === '/compose/render') {
    const svcs = (body.services || []) as { name: string; image: string; ports: string[] }[]
    return { yaml: 'services:\n' + svcs.map((s) => `  ${s.name}:\n    image: ${s.image}\n${s.ports?.length ? `    ports:\n${s.ports.map((x) => `      - "${x}"`).join('\n')}\n` : ''}`).join('') }
  }
  if (p === '/files') {
    const path = url.searchParams.get('path') || '/'
    return { entries: [
      { name: 'docker-compose.yml', path: `${path.replace(/\/$/, '')}/docker-compose.yml`, dir: false, size: 812 },
      { name: '.env', path: `${path.replace(/\/$/, '')}/.env`, dir: false, size: 164 },
      { name: 'config', path: `${path.replace(/\/$/, '')}/config`, dir: true, size: 4096 },
      { name: 'dados', path: `${path.replace(/\/$/, '')}/dados`, dir: true, size: 4096 },
    ] }
  }
  if (p === '/reports') return { id: 'r1', markdown: `# ${body.title || 'Relatório de atendimento'}\n\n**Incidente:** ${body.incident || 'api em crash loop após o ship 1.4.0'}\n\n**Estado final:** ${body.finalState || 'rollback para 1.3.0, saudável'}\n` }

  // Organização → Entrega: which CI/CD is on. The demo has data in both.
  if (p === '/delivery') {
    if (method === 'PUT') {
      if (!['apps', 'pipelines', 'both'].includes(body.mode)) throw new DemoError(400, 'modo inválido: use apps, pipelines ou both')
      delivery = { mode: body.mode, source: 'saved', locked: false, updatedAt: new Date().toISOString(), updatedBy: 'demo@dockpilot.dev' }
      try {
        sessionStorage.setItem('dockpilot-demo-delivery', JSON.stringify(delivery))
      } catch {
        // private mode: the choice lasts until the reload
      }
    }
    const listed = appsRoute('/apps', 'GET', url, {}) as { apps?: unknown[] } | undefined
    return { ...delivery, apps: listed?.apps?.length || 0, pipelines: pipelines.length }
  }

  // CI/CD: pipelines
  if (p.startsWith('/cicd/')) return cicd(p.slice('/cicd'.length), method, url, body)
  // CI/CD: apps (repo → build → deploy), their runs and the HTTPS proxy
  if (/^\/(apps|runs|edge)(\/|$)/.test(p)) {
    const res = appsRoute(p, method, url, body)
    if (res !== undefined) return res
  }

  return {}
}

type DemoDelivery = { mode: string; source: string; locked: boolean; updatedAt?: string; updatedBy?: string }
// Kept for the tab, so a reload shows the mode the visitor picked.
let delivery: DemoDelivery = (() => {
  try {
    const saved = JSON.parse(sessionStorage.getItem('dockpilot-demo-delivery') || 'null')
    if (saved && ['apps', 'pipelines', 'both'].includes(saved.mode)) return saved as DemoDelivery
  } catch {
    // no storage: start from the default
  }
  return { mode: 'both', source: 'auto', locked: false }
})()

function cicd(p: string, method: string, url: URL, body: Body): unknown {
  if (p === '/overview') return overview()
  if (p === '/example') return { yaml: SPEC }
  if (p === '/validate') {
    const issues = demoLint(String(body.yaml || ''))
    return { valid: issues.length === 0, errors: issues.map((i) => i.message), issues }
  }
  if (p === '/repos' && method === 'POST') {
    const url = String(body.url || '')
    const name = body.name || url.replace(/\.git$/, '').split(/[/:]/).slice(-2).join('/')
    const repo: GitRepo = {
      id: `repo_${repos.length + 1}`, orgId: 'default', name, url, provider: body.provider && body.provider !== 'auto' ? body.provider : url.includes('gitlab') ? 'gitlab' : url.includes('github') ? 'github' : 'generic',
      defaultBranch: body.defaultBranch || 'main', credentialSet: !!body.credential, credentialKind: url.startsWith('git@') ? 'ssh' : 'token', credentialEncrypted: !!body.credential,
      webhookPath: `/api/cicd/webhook/repo_${repos.length + 1}`, webhookSecretSet: true, createdAt: new Date().toISOString(), updatedAt: new Date().toISOString(), lastFetchAt: new Date().toISOString(),
    }
    repos.push(repo)
    return { repo, webhookSecret: 'whsec_demo_9b2f6c1e' }
  }
  if (p === '/repos') return repos
  let m = p.match(/^\/repos\/([^/]+)(?:\/(.+))?$/)
  if (m) {
    const repo = repos.find((r) => r.id === m![1]) || repos[0]
    const sub = m[2] || ''
    if (!sub && method === 'DELETE') {
      repos.splice(repos.indexOf(repo), 1)
      return { ok: true }
    }
    if (!sub && method === 'PUT') return Object.assign(repo, body, { updatedAt: new Date().toISOString() })
    if (!sub) return repo
    if (sub === 'test') return { ok: true, refs: refs() }
    if (sub === 'webhook-secret') return { webhookSecret: 'whsec_demo_' + Math.random().toString(16).slice(2, 10) }
    if (sub === 'refs') return refs()
    if (sub === 'suggest') return suggestFor(repo)
    if (sub === 'commits') {
      const skip = Number(url.searchParams.get('skip')) || 0
      const limit = Number(url.searchParams.get('limit')) || 30
      return commits.slice(skip, skip + limit).map((c, i) => ({ sha: c.sha, short: c.sha.slice(0, 7), author: c.author, email: `${c.author.split(' ')[0].toLowerCase()}@org.dev`, date: ago(c.min), subject: c.subject, parents: i === 1 ? ['x', 'y'] : ['x'] }))
    }
    if (sub === 'tree') {
      const path = url.searchParams.get('path') || ''
      return { commit: commits[0].sha, path, entries: tree(path) }
    }
    if (sub === 'file') {
      const path = url.searchParams.get('path') || ''
      const content = files[path] ?? ''
      return { commit: commits[0].sha, path, content, binary: false, truncated: false, size: content.length }
    }
    if (sub === 'compare') {
      return { commits: commits.slice(0, 2).map((c) => ({ sha: c.sha, short: c.sha.slice(0, 7), author: c.author, date: ago(c.min), subject: c.subject })), stat: ' src/checkout.ts | 24 ++++++++++++++++++------\n src/pix.ts      | 61 +++++++++++++++++++++++++++++++++++++++++++++++\n 2 files changed, 79 insertions(+), 6 deletions(-)' }
    }
    return {}
  }

  if (p === '/pipelines' && method === 'POST') {
    const repo = repos.find((r) => r.id === body.repoId) || repos[0]
    const pipe: Pipeline = {
      id: `pipe_${pipelines.length + 1}`, orgId: 'default', name: body.name || 'novo', repoId: repo.id, enabled: body.enabled ?? true, hostId: body.hostId || 'prod',
      branches: body.branches || ['main'], tags: body.tags || '', pullRequests: !!body.pullRequests, pollSeconds: body.pollSeconds || 0, configPath: body.configPath || '.dockpilot.yml',
      specYaml: body.specYaml, requireApproval: !!body.requireApproval, autoRollback: body.autoRollback ?? true, reportStatus: !!body.reportStatus, notify: !!body.notify,
      secretsFrom: body.secretsFrom, createdAt: new Date().toISOString(), updatedAt: new Date().toISOString(), repoName: repo.name, repoUrl: repo.url,
    }
    pipelines.push(pipe)
    return pipe
  }
  if (p === '/pipelines') return pipelines.map(withLastRun)
  m = p.match(/^\/pipelines\/([^/]+)(?:\/(.+))?$/)
  if (m) {
    const pipe = pipelines.find((x) => x.id === m![1]) || pipelines[0]
    const sub = m[2] || ''
    if (!sub && method === 'DELETE') {
      pipelines.splice(pipelines.indexOf(pipe), 1)
      return { ok: true }
    }
    if (!sub && method === 'PUT') return withLastRun(Object.assign(pipe, body, { updatedAt: new Date().toISOString() }))
    if (!sub) return withLastRun(pipe)
    if (sub === 'spec') return { source: pipe.specYaml ? 'painel' : 'repo', path: pipe.configPath, commit: commits[0].sha, yaml: pipe.specYaml || SPEC, errors: [] }
    if (sub === 'run') {
      const commit = commits.find((c) => body.commit && c.sha.startsWith(body.commit)) || commits[0]
      return snapshot(addSim(pipe, { trigger: 'manual', commit, ref: body.ref || 'main', vars: body.vars }))
    }
    if (sub === 'rollback') return demoRollback(pipe)
    const sm = sub.match(/^schedules(?:\/([^/]+))?$/)
    if (sm) return demoSaveSchedule(pipe, method, sm[1] || '', body)
    return {}
  }

  if (p === '/previews') return previews
  if (p === '/metrics') return demoMetrics(Number(url.searchParams.get('days')) || 30, url.searchParams.get('pipeline') || '')
  if (p === '/environments') {
    const pipeline = url.searchParams.get('pipeline')
    return demoEnvironments().filter((e) => !pipeline || e.pipelineId === pipeline)
  }
  if (p === '/schedules') return demoSchedules()
  m = p.match(/^\/previews\/([^/]+)$/)
  if (m && method === 'DELETE') {
    const prv = previews.find((x) => x.id === m![1])
    if (!prv) throw new DemoError(404, 'preview não encontrado')
    Object.assign(prv, { status: 'removed', removedReason: 'removido manualmente', removedAt: new Date().toISOString(), updatedAt: new Date().toISOString(), urls: undefined, error: undefined })
    previews.sort((a, b) => Number(a.status === 'removed') - Number(b.status === 'removed'))
    return prv
  }

  if (p === '/runs') {
    const pipeline = url.searchParams.get('pipeline')
    const status = url.searchParams.get('status')
    const limit = Number(url.searchParams.get('limit')) || 50
    return allRuns().filter((r) => (!pipeline || r.pipelineId === pipeline) && (!status || r.status === status)).slice(0, limit)
  }
  m = p.match(/^\/runs\/([^/]+)(?:\/(.+))?$/)
  if (m) {
    const id = m[1]
    const sub = m[2] || ''
    const sim = sims.get(id)
    const run = runById(id)
    if (!run) throw new DemoError(404, 'execução não encontrada')
    if (!sub) return run
    if (sub === 'log') {
      const text = sim ? logText(sim) : staticLog(run)
      const offset = Number(url.searchParams.get('offset')) || 0
      return { text: text.slice(offset), offset, next: text.length, size: text.length, done: !sim || ['success', 'failed', 'cancelled', 'rolled_back'].includes(run.status), status: run.status }
    }
    if (sub === 'approve' && sim) {
      sim.approvedAt = now()
      sim.approvedBy = USER.email
      return snapshot(sim)
    }
    if (sub === 'cancel' && sim) {
      sim.cancelledAt = now()
      return snapshot(sim)
    }
    const pipe = pipelines.find((x) => x.id === run.pipelineId) || pipelines[0]
    const commit = commits.find((c) => c.sha === run.commit) || commits[0]
    if (sub === 'diagnosis') return demoDiagnosis(run)
    if (sub === 'retry') return snapshot(addSim(pipe, { trigger: 'retry', commit, sourceRunId: id, vars: run.vars }))
    if (sub === 'redeploy') return snapshot(addSim(pipe, { trigger: 'redeploy', commit, sourceRunId: id, deployOnly: true }))
    return run
  }
  return {}
}

// ── DevOps: métricas DORA, ambientes, agendamentos, diagnóstico ─────────────
/** Deterministic noise so the demo charts look the same on every visit. */
function noise(i: number) {
  const x = Math.sin(i * 12.9898) * 43758.5453
  return x - Math.floor(x)
}

function demoMetrics(days: number, pipeline: string): CIMetrics {
  const share = pipeline === 'pipe_1' ? 0.5 : pipeline === 'pipe_2' ? 0.35 : pipeline === 'pipe_3' ? 0.15 : 1
  const series: DayStat[] = []
  let deploys = 0
  let failed = 0
  let runs = 0
  for (let d = days; d >= 0; d--) {
    const date = new Date(now() - d * 86_400_000)
    const weekend = date.getDay() === 0 || date.getDay() === 6
    const base = weekend ? 0.3 : 2.2
    const ok = Math.round(base * share * (0.5 + noise(d + days) * 1.3))
    const bad = !weekend && noise(d * 7 + 3) > (share < 1 ? 0.95 : 0.88) ? 1 : 0
    const r = ok + bad + Math.round((weekend ? 1 : 4) * share * noise(d * 3 + 1))
    series.push({ day: date.toISOString().slice(0, 10), runs: r, failed: bad + (noise(d * 5) > 0.85 ? 1 : 0), deploys: ok, failedDeploys: bad })
    deploys += ok
    failed += bad
    runs += r
  }
  const cfr = deploys + failed ? failed / (deploys + failed) : 0
  const dora = {
    deploys, failedDeploys: failed, deploysPerDay: deploys / days, deploysPerWeek: (deploys / days) * 7,
    leadTimeP50Seconds: 3.2 * 3600 * (pipeline === 'pipe_3' ? 4 : 1), leadTimeP90Seconds: 19 * 3600, leadTimeSamples: deploys,
    changeFailureRate: cfr, recoveryP50Seconds: 4 * 60, recoveries: failed, unrecovered: 0,
    frequencyLevel: deploys / days >= 1 ? 'elite' : deploys / days >= 1 / 7 ? 'high' : 'medium',
    leadTimeLevel: pipeline === 'pipe_3' ? 'high' : 'elite', failureLevel: cfr <= 0.05 ? 'elite' : cfr <= 0.1 ? 'high' : cfr <= 0.15 ? 'medium' : 'low',
    recoveryLevel: 'elite', overall: '',
  } as CIMetrics['dora']
  const rank: Record<string, number> = { elite: 4, high: 3, medium: 2, low: 1 }
  dora.overall = [dora.frequencyLevel, dora.leadTimeLevel, dora.failureLevel, dora.recoveryLevel].sort((a, b) => rank[a] - rank[b])[0]
  const previous = { ...dora, deploys: Math.round(deploys * 0.78), deploysPerDay: (deploys * 0.78) / days, deploysPerWeek: ((deploys * 0.78) / days) * 7, leadTimeP50Seconds: dora.leadTimeP50Seconds * 1.6, changeFailureRate: Math.min(1, cfr * 1.5 + 0.02), recoveryP50Seconds: 11 * 60 }
  const pipeStats = [
    { pipelineId: 'pipe_1', pipelineName: 'loja-web', share: 0.5, dur: 96, lead: 3.2, lastStatus: 'waiting_approval', lastRunId: 'run_1' },
    { pipelineId: 'pipe_2', pipelineName: 'pagamentos', share: 0.35, dur: 66, lead: 2.1, lastStatus: 'success', lastRunId: 'run_p9' },
    { pipelineId: 'pipe_3', pipelineName: 'site', share: 0.15, dur: 50, lead: 12.8, lastStatus: 'success', lastRunId: 'run_s4' },
  ]
    .filter((x) => !pipeline || x.pipelineId === pipeline)
    .map((x) => {
      const r = Math.round((runs * x.share) / share)
      const f = Math.round(r * (x.pipelineId === 'pipe_2' ? 0.09 : 0.05))
      return {
        pipelineId: x.pipelineId, pipelineName: x.pipelineName, runs: r, success: r - f, failed: f, cancelled: 0, rolledBack: x.pipelineId === 'pipe_1' ? 1 : 0,
        successRate: (r - f) / Math.max(1, r), durationP50Seconds: x.dur, durationP95Seconds: x.dur * 1.8, deploys: Math.round((deploys * x.share) / share),
        leadTimeP50Seconds: x.lead * 3600, changeFailureRate: x.pipelineId === 'pipe_1' ? 0.04 : x.pipelineId === 'pipe_2' ? 0.08 : 0, lastStatus: x.lastStatus as CIRun['status'], lastRunId: x.lastRunId,
      }
    })
  const allSteps = [
    { pipelineName: 'loja-web', step: 'testes', kind: 'run', runs: 84, failures: 3, avgSeconds: 43, p95Seconds: 71 },
    { pipelineName: 'loja-web', step: 'imagem', kind: 'build', runs: 81, failures: 0, avgSeconds: 34, p95Seconds: 58 },
    { pipelineName: 'pagamentos', step: 'testes', kind: 'run', runs: 61, failures: 6, avgSeconds: 29, p95Seconds: 52 },
    { pipelineName: 'pagamentos', step: 'deploy', kind: 'deploy', runs: 55, failures: 2, avgSeconds: 18, p95Seconds: 40 },
    { pipelineName: 'loja-web', step: 'deploy', kind: 'deploy', runs: 40, failures: 1, avgSeconds: 21, p95Seconds: 47 },
    { pipelineName: 'site', step: 'build', kind: 'build', runs: 22, failures: 0, avgSeconds: 26, p95Seconds: 31 },
  ].filter((x) => !pipeline || pipeStats.some((p) => p.pipelineName === x.pipelineName))
  return {
    days, since: new Date(now() - days * 86_400_000).toISOString(), pipelineId: pipeline || undefined, runs,
    successRate: 0.93, durationP50Seconds: 78, durationP95Seconds: 141, queueP50Seconds: 3, queueP95Seconds: 19,
    dora, previous, series, pipelines: pipeStats,
    slowSteps: [...allSteps].sort((a, b) => b.avgSeconds - a.avgSeconds).slice(0, 5),
    failingSteps: allSteps.filter((x) => x.failures > 0).sort((a, b) => b.failures - a.failures),
    flaky: pipeline && pipeline !== 'pipe_2' ? [] : [{ pipelineId: 'pipe_2', pipelineName: 'pagamentos', commit: commits[3].sha, ref: 'main', attempts: 3, failures: 2, failedSteps: ['testes'], lastRunId: 'run_p8' }],
    levels: {
      elite: 'deploy várias vezes ao dia, lead time < 1 dia, falha ≤ 5%, recupera < 1 h',
      high: 'deploy pelo menos 1×/semana, lead time < 1 semana, falha ≤ 10%, recupera < 1 dia',
      medium: 'deploy pelo menos 1×/mês, lead time < 1 mês, falha ≤ 15%, recupera < 1 semana',
      low: 'abaixo disso',
    },
  }
}

function entryOf(r: CIRun, healthy = true): DeployEntry {
  return {
    runId: r.id, number: r.number, commit: r.commit || '', ref: r.ref, message: r.commitMessage, author: r.author, actor: r.actor, trigger: r.trigger,
    image: r.images?.[0], at: r.finishedAt || r.createdAt, healthy, status: r.status,
  }
}
const rollbacks: Record<string, DeployEntry> = {}
function demoEnvironments(): CIEnvironment[] {
  const find = (id: string) => history.find((r) => r.id === id)!
  const env = (pipe: Pipeline, type: string, target: string, ids: string[], deploys30d: number): CIEnvironment => {
    const hist = ids.map(find).map((r) => entryOf(r, r.status === 'success'))
    const live = rollbacks[pipe.id] ? [rollbacks[pipe.id], ...hist] : hist
    const good = live.filter((h) => h.healthy)
    const prev = good.find((h) => h.commit !== good[0]?.commit)
    return {
      key: `${pipe.id}/${pipe.hostId}/${type}/${target}`, pipelineId: pipe.id, pipelineName: pipe.name, hostId: pipe.hostId, type, target,
      status: live[0]?.healthy ? 'healthy' : live[0]?.status === 'rolled_back' ? 'rolled_back' : 'failed',
      current: good[0], previous: prev, lastAttempt: live[0], history: live, deploys30d,
    }
  }
  return [
    env(pipelines[0], 'compose', 'loja-web', ['run_0', 'run_x', 'run_9', 'run_8'], 23),
    env(pipelines[1], 'stack', 'pagamentos', ['run_p9', 'run_p8', 'run_p6'], 16),
    env(pipelines[2], 'compose', 'site', ['run_s4', 'run_s3'], 7),
  ]
}
function demoRollback(pipe: Pipeline) {
  const e = demoEnvironments().find((x) => x.pipelineId === pipe.id)
  if (!e?.previous) throw new DemoError(400, 'não há versão anterior boa para voltar; escolha uma execução com to_run_id')
  const to = e.previous
  const commit = commits.find((c) => c.sha === to.commit) || commits[1]
  const sim = addSim(pipe, { trigger: 'rollback', commit, sourceRunId: to.runId, deployOnly: true })
  sim.base.commitMessage = to.message
  const run = snapshot(sim)
  rollbacks[pipe.id] = { ...entryOf(run), healthy: true, status: 'success', at: new Date().toISOString() }
  return { run, from: e.current, to, reason: `troca a versão no ar (#${e.current?.number}) pela anterior (#${to.number})` }
}

function nextRuns(cron: string, n = 3): string[] {
  const [mi, h, , , dow] = cron.split(' ')
  const out: string[] = []
  const days = dow === '*' ? null : dow === '1-5' ? [1, 2, 3, 4, 5] : dow.split(',').map(Number)
  const t = new Date()
  for (let i = 0; i < 400 && out.length < n; i++) {
    const c = new Date(t.getFullYear(), t.getMonth(), t.getDate() + Math.floor(i / 24), h === '*' ? i % 24 : Number(h), mi.startsWith('*/') ? 0 : Number(mi))
    if (h !== '*' && i % 24 !== 0) continue
    if (c.getTime() <= Date.now()) continue
    if (days && !days.includes(c.getDay())) continue
    out.push(c.toISOString())
  }
  return out
}
const humanOf: Record<string, string> = {
  '0 3 * * *': 'todo dia às 03:00', '0 9 * * 1-5': 'dias úteis às 09:00', '0 6 * * 1': 'toda seg às 06:00', '0 * * * *': 'a cada hora, no minuto 0',
  '*/30 * * * *': 'a cada 30 min', '0 4 1 * *': 'todo dia 1 do mês às 04:00',
}
const schedules: ScheduleView[] = [
  { id: 'sch_noturno', pipelineId: 'pipe_1', pipelineName: 'loja-web', cron: '0 3 * * *', timezone: 'America/Sao_Paulo', ref: 'main', enabled: true, description: 'build noturno com testes e2e', vars: { SUITE: 'e2e' }, human: 'todo dia às 03:00 (America/Sao_Paulo)', next: [], lastRunId: 'run_9', lastStatus: 'success', lastRunAt: ago(900), createdAt: ago(40000) },
  { id: 'sch_smoke', pipelineId: 'pipe_2', pipelineName: 'pagamentos', cron: '0 9 * * 1-5', timezone: 'America/Sao_Paulo', ref: 'main', enabled: true, description: 'teste de fumaça do PSP', vars: { TARGET: 'sandbox' }, human: 'dias úteis às 09:00 (America/Sao_Paulo)', next: [], lastRunId: 'run_p6', lastStatus: 'success', lastRunAt: ago(2100), createdAt: ago(30000) },
  { id: 'sch_base', pipelineId: 'pipe_3', pipelineName: 'site', cron: '0 6 * * 1', timezone: 'America/Sao_Paulo', ref: 'main', enabled: false, description: 'atualiza a imagem base', human: 'toda seg às 06:00 (America/Sao_Paulo)', next: [], createdAt: ago(20000) },
]
function demoSchedules(): ScheduleView[] {
  return schedules.map((s) => ({ ...s, next: s.enabled ? nextRuns(s.cron) : [] }))
}
function demoSaveSchedule(pipe: Pipeline, method: string, id: string, body: Body) {
  if (method === 'DELETE') {
    const i = schedules.findIndex((s) => s.id === id)
    if (i < 0) throw new DemoError(404, 'agendamento não encontrado')
    schedules.splice(i, 1)
    return { ok: true }
  }
  const cron = String(body.cron || '').trim().split(/\s+/).join(' ')
  if (cron.split(' ').length !== 5 && !cron.startsWith('@')) throw new DemoError(400, 'cron precisa de 5 campos: minuto hora dia mês dia-da-semana (ex.: 0 3 * * *)')
  if (cron.startsWith('* ') || /^\*\/[1-4] /.test(cron)) throw new DemoError(400, 'cron dispara a cada 1m0s; o mínimo é 5m0s')
  const tz = String(body.timezone || '')
  const data = {
    cron, timezone: tz, ref: body.ref || '', description: body.description || '', vars: body.vars && Object.keys(body.vars).length ? body.vars : undefined,
    enabled: body.enabled ?? true, human: (humanOf[cron] || cron) + (tz && tz !== 'UTC' ? ` (${tz})` : ''),
  }
  const existing = schedules.find((s) => s.id === id)
  if (existing) {
    Object.assign(existing, data)
    return existing
  }
  const sc: ScheduleView = { id: `sch_${Math.random().toString(16).slice(2, 10)}`, pipelineId: pipe.id, pipelineName: pipe.name, next: [], createdAt: new Date().toISOString(), ...data }
  schedules.push(sc)
  return sc
}

function demoDiagnosis(run: CIRun): Diagnosis {
  const base = {
    runId: run.id, number: run.number, pipelineId: run.pipelineId, pipelineName: run.pipelineName, status: run.status,
    stepIndex: -1, hints: [] as string[], errorLines: [], tail: [], flaky: false, changes: [], rolledBack: run.status === 'rolled_back', next: [] as string[],
  }
  if (run.status !== 'failed' && run.status !== 'rolled_back') return { ...base, failed: false, summary: 'A execução terminou com sucesso; nada a diagnosticar.' }
  const idx = (run.steps || []).findIndex((s) => s.status === 'failed')
  const step = idx >= 0 ? run.steps![idx] : undefined
  if (run.status === 'rolled_back') {
    return {
      ...base, failed: true, step, stepIndex: idx, category: 'saúde',
      summary: `O passo ${step?.name || 'deploy'} (deploy) falhou depois de 26s: deploy não saudável. Produção voltou sozinha à versão anterior.`,
      hints: ['O deploy subiu mas não ficou saudável a tempo: veja os logs do container no host, o healthcheck da imagem e deploy.health_timeout.'],
      errorLines: [{ n: 14, text: 'loja-web-web-1  | Error: connect ECONNREFUSED redis:6379' }, { n: 16, text: '✖ health check falhou: o container reiniciou 3 vezes' }],
      lastSuccess: { id: 'run_9', number: 9, commit: commits[4].sha, ref: 'main', status: 'success' },
      changes: [{ sha: commits[3].sha, short: commits[3].sha.slice(0, 7), author: commits[3].author, date: ago(commits[3].min), subject: commits[3].subject }],
      changesNote: '1 commit(s) desde o último sucesso (#9)',
      next: ['cicd_logs run_id=run_x step=deploy para o log completo do passo', 'git_compare base=b16b00b head=d15ea5e para ver o diff'],
    }
  }
  return {
    ...base, failed: true, step, stepIndex: idx, category: 'testes', flaky: run.id === 'run_p7',
    summary: `O passo ${step?.name || 'testes'} (run) falhou com código 1 depois de 17s: testes.`,
    hints: [
      ...(run.id === 'run_p7' ? ['O mesmo commit passou na execução #8: é instabilidade (teste flaky, rede, recurso do host), não o código.'] : []),
      'Testes falharam. As linhas com FAIL mostram quais; se passarem ao repetir no mesmo commit, o teste é instável (flaky).',
    ],
    errorLines: [
      { n: 9, text: '✗ src/estorno.test.ts > estorno parcial devolve o troco' },
      { n: 10, text: 'AssertionError: expected 1990 to be 2000 // Object.is equality' },
      { n: 12, text: 'Tests  1 failed | 41 passed (42)' },
    ],
    passedRun: run.id === 'run_p7' ? { id: 'run_p8', number: 8, commit: run.commit || '', ref: 'main', status: 'success' } : undefined,
    next: [`cicd_retry run_id=${run.id} (passou antes no mesmo commit)`, `cicd_logs run_id=${run.id} step=testes para o log completo do passo`],
  }
}

function refs() {
  return [
    { name: 'main', type: 'branch', commit: commits[0].sha },
    { name: 'release/2.3', type: 'branch', commit: commits[1].sha },
    { name: 'feat/cupom', type: 'branch', commit: commits[5].sha },
    { name: 'v2.3.0', type: 'tag', commit: commits[1].sha },
    { name: 'v2.2.0', type: 'tag', commit: commits[3].sha },
  ]
}

function staticLog(run: CIRun): string {
  const start = Date.parse(run.startedAt || run.createdAt)
  const c = (s: number) => `[${new Date(start + s * 1000).toTimeString().slice(0, 8)}] ▸ `
  const lines = [
    `${c(0)}Dockpilot CI/CD · ${run.pipelineName} · execução #${run.number} · gatilho ${run.trigger}`,
    `${c(0)}commit ${(run.commit || '').slice(0, 7)} · ${run.author} · ${run.commitMessage}`,
  ]
  const steps = run.steps || []
  steps.forEach((s, i) => {
    if (s.status === 'skipped') return
    lines.push(`${c(i * 10)}━━ passo ${i + 1}/${steps.length} · ${s.name} (${s.kind}) ━━`)
    if (s.kind === 'run') lines.push('> vitest run', s.status === 'failed' ? ' ✗ src/estorno.test.ts > estorno parcial devolve o troco' : ' Tests  42 passed (42)')
    if (s.kind === 'build') lines.push(`#9 naming to ${run.images?.[0]} done`)
    if (s.kind === 'deploy' && run.preview) {
      const d = run.deploys?.[0]
      lines.push(
        `${c(i * 10)}preview do PR #${run.prNumber}: projeto ${d?.target}, separado de produção`,
        `${c(i * 10)}preview: web: container_name removido (o nome de produção ficaria em conflito)`,
        `${c(i * 10)}preview: web: portas do host trocadas por portas aleatórias`,
        `${c(i * 10)}preview: web: rotas do Traefik desligadas no preview (o domínio é o de produção)`,
        `docker compose -p ${d?.target} up -d`,
        ' Container web-1  Started',
        ...(d?.urls || []).map((u) => `${c(i * 10 + 8)}preview: ${u}`),
      )
    } else if (s.kind === 'deploy') lines.push('docker compose up -d', s.status === 'failed' ? `${c(i * 10 + 40)}✖ health check falhou: o container reiniciou 3 vezes` : ' Container web-1  Started')
    lines.push(s.status === 'failed' ? `${c(i * 10 + 9)}✖ passo ${s.name} falhou` : `${c(i * 10 + 9)}passo ${s.name} ok`)
  })
  if (run.status === 'rolled_back') lines.push(`${c(130)}↺ rollback: voltou para a imagem anterior e ficou saudável`)
  if (run.status === 'success') lines.push(`${c(run.durationSeconds || 90)}✔ execução #${run.number} concluída com sucesso`)
  return lines.join('\n') + '\n'
}

function swarmCluster() {
  const GB = 1024 ** 3
  const node = (id: string, hostname: string, role: string, extra: Record<string, unknown>) => ({
    id, hostname, role, leader: false, state: 'ready', availability: 'active', engine: '27.3.1', os: 'linux', arch: 'x86_64',
    cpus: role === 'manager' ? 4 : 8, memoryBytes: (role === 'manager' ? 8 : 32) * GB, tasks: 0, agent: 'online', ...extra,
  })
  return {
    enabled: true, manager: true, managerHost: 'swarm', cluster: 'k3q9x1v7', service: 'dockpilot_agent', serviceFound: true, keyed: true,
    lastScan: new Date(now() - 6_000).toISOString(),
    nodes: [
      node('n1', 'manager-1', 'manager', { leader: true, reachability: 'reachable', addr: '10.0.1.10', tasks: 4, agent: 'self', hostId: 'swarm' }),
      node('n2', 'manager-2', 'manager', { reachability: 'reachable', addr: '10.0.1.11', tasks: 3, agentAddr: '10.0.9.3', hostId: 'node-manager-2' }),
      node('n3', 'worker-1', 'worker', { addr: '10.0.1.21', tasks: 7, agentAddr: '10.0.9.4', hostId: 'node-worker-1' }),
      node('n4', 'worker-2', 'worker', { addr: '10.0.1.22', tasks: 6, agentAddr: '10.0.9.5', hostId: 'node-worker-2' }),
      node('n5', 'worker-3', 'worker', { addr: '10.0.1.23', tasks: 0, availability: 'drain', agent: 'missing', cpus: 16, memoryBytes: 64 * GB }),
      node('n6', 'worker-gpu', 'worker', { addr: '10.0.1.30', state: 'down', tasks: 0, agent: 'offline', agentError: 'node down', engine: '26.1.4' }),
    ],
  }
}

class DemoError extends Error {
  constructor(
    public status: number,
    message: string,
    public extra: Record<string, unknown> = {},
  ) {
    super(message)
  }
}

// ── Swarm stacks: the editor, the placement check and the versions ───────
type DemoStackRev = { id: string; project: string; at: string; actor: string; action: string; compose: string; kind: 'swarm' }

const PAGAMENTOS_V1 = `services:
  api:
    image: registry.gitlab.com/acme/pagamentos:9b2c771
    environment:
      DB_URL: postgres://pagamentos@db:5432/pagamentos
    ports:
      - "8080:8080"
    deploy:
      replicas: 3
      placement:
        constraints:
          - node.role == worker
      update_config:
        order: start-first
  worker:
    image: registry.gitlab.com/acme/pagamentos:9b2c771
    command: ["./worker"]
    deploy:
      replicas: 2
      placement:
        constraints:
          - node.hostname == worker-2
`
const PAGAMENTOS_V2 = PAGAMENTOS_V1.split('9b2c771').join('4e1d9a0')

const BORDA_GENERATED = `version: "3.8"
services:
  traefik:
    image: traefik:v3.1
    command: ["--providers.swarm=true", "--entrypoints.web.address=:80"]
    ports:
      - target: 80
        published: 80
        protocol: tcp
        mode: ingress
    volumes:
      - type: bind
        source: /var/run/docker.sock
        target: /var/run/docker.sock
        read_only: true
    deploy:
      mode: global
      placement:
        constraints:
          - node.role == manager
`

const MONITOR_GENERATED = `version: "3.8"
services:
  node-exporter:
    image: prom/node-exporter:v1.8.2
    deploy:
      mode: global
`

const demoStackRevs: DemoStackRev[] = [
  { id: 'sw2', project: 'pagamentos', at: ago(3_600), actor: 'ana@acme.dev', action: 'deploy', compose: PAGAMENTOS_V2, kind: 'swarm' },
  { id: 'sw1', project: 'pagamentos', at: ago(86_400 * 2), actor: 'ci@acme.dev', action: 'deploy', compose: PAGAMENTOS_V1, kind: 'swarm' },
]
const demoGenerated: Record<string, string> = { borda: BORDA_GENERATED, monitor: MONITOR_GENERATED }

function demoStackCompose(stack: string) {
  const revs = demoStackRevs.filter((r) => r.project === stack)
  const services = demoStackServices(stack)
  if (revs.length > 0) return { stack, compose: revs[0].compose, source: 'dockpilot', revision: revs[0], services }
  const gen = demoGenerated[stack]
  if (!gen) throw new DemoError(404, `a stack ${stack} não existe neste Swarm`)
  return {
    stack, compose: gen, source: 'generated', services,
    notes: [
      'Compose escrito a partir dos serviços rodando: confira antes de subir.',
      'Secrets e configs entram como external: o conteúdo não sai do Swarm.',
    ],
  }
}

function demoStackServices(stack: string): string[] {
  const svc: Record<string, string[]> = { pagamentos: ['api', 'worker'], borda: ['traefik'], monitor: ['node-exporter'] }
  return svc[stack] || []
}

// demoPlacement reads the constraints of each service the way the server
// does for hostnames and roles, against the demo cluster.
function demoPlacement(compose: string) {
  const nodes = swarmCluster().nodes
  const problems: { service: string; constraints: string[]; reason: string }[] = []
  const byService: Record<string, string[]> = {}
  let current = ''
  for (const line of compose.split('\n')) {
    const svc = line.match(/^ {2}([A-Za-z0-9_.-]+):\s*$/)
    if (svc) current = svc[1]
    const c = line.match(/^\s*-\s*["']?(node\.(?:hostname|role)\s*(?:==|!=)\s*[^"'\s]+)/)
    if (c && current) (byService[current] ||= []).push(c[1])
  }
  for (const [service, cons] of Object.entries(byService)) {
    const fits = (n: (typeof nodes)[number]) =>
      cons.every((c) => {
        const [, key, op, want] = c.match(/node\.(hostname|role)\s*(==|!=)\s*(\S+)/) || []
        const have = key === 'hostname' ? n.hostname : n.role
        const eq = have.toLowerCase() === (want || '').toLowerCase()
        return op === '==' ? eq : !eq
      })
    const matching = nodes.filter(fits)
    const up = matching.filter((n) => n.state === 'ready' && n.availability === 'active')
    if (up.length > 0) continue
    const reason = matching.length
      ? `só ${matching.map((n) => `${n.hostname} (${n.state !== 'ready' ? n.state : n.availability})`).join(', ')} atende ${cons.join(' e ')}, e não recebe tarefas agora`
      : `nenhum node atende ${cons.join(' e ')} (nodes: ${nodes.map((n) => n.hostname).sort().join(', ')})`
    problems.push({ service, constraints: cons, reason })
  }
  return problems
}

function demoStackDeploy(stack: string, compose: string, force: boolean, action: string) {
  if (!/^[a-zA-Z0-9][a-zA-Z0-9_-]*$/.test(stack || '')) throw new DemoError(400, 'nome de stack inválido: use letras, números, - e _')
  if (!compose.trim()) throw new DemoError(400, 'compose vazio')
  const problems = force ? [] : demoPlacement(compose)
  if (problems.length > 0) {
    throw new DemoError(422, 'as tarefas ficariam pendentes: ' + problems.map((p) => `${p.service}: ${p.reason}`).join('; '), { code: 'placement', problems })
  }
  const rev: DemoStackRev = { id: `sw${demoStackRevs.length + 1}_${Date.now() % 100000}`, project: stack, at: new Date().toISOString(), actor: 'demo@dockpilot.dev', action, compose, kind: 'swarm' }
  demoStackRevs.unshift(rev)
  const names = Array.from(compose.matchAll(/^ {2}([A-Za-z0-9_.-]+):\s*$/gm)).map((m) => `${stack}_${m[1]}`)
  return { output: names.map((n) => `Updating service ${n}`).join('\n'), revision: rev }
}

// ── Streaming container logs ─────────────────────────────────────────────
function logStream(containerId: string, signal?: AbortSignal | null): Response {
  const c = containers.find((x) => x.id === containerId)
  const pool = logLines.filter((l) => l[0] === c?.name)
  const lines = pool.length ? pool.map((l) => l[3]) : ['servidor ouvindo em :8080', 'GET /health 200 2ms', 'GET /health 200 1ms']
  const enc = new TextEncoder()
  let timer: ReturnType<typeof setInterval> | undefined
  const stream = new ReadableStream<Uint8Array>({
    start(ctrl) {
      const ts = () => new Date().toISOString().replace('T', ' ').slice(0, 19)
      ctrl.enqueue(enc.encode(lines.map((l) => `${ts()} ${l}`).join('\n') + '\n'))
      let i = 0
      timer = setInterval(() => ctrl.enqueue(enc.encode(`${ts()} ${lines[i++ % lines.length]}\n`)), 1400)
      signal?.addEventListener('abort', () => {
        clearInterval(timer)
        try { ctrl.close() } catch { /* already closed */ }
      })
    },
    cancel() {
      clearInterval(timer)
    },
  })
  return new Response(stream, { status: 200, headers: { 'Content-Type': 'text/plain' } })
}

// ── Fake terminal ────────────────────────────────────────────────────────
class DemoSocket {
  static CONNECTING = 0
  static OPEN = 1
  static CLOSING = 2
  static CLOSED = 3
  readyState = 0
  binaryType = 'blob'
  onopen: ((ev: Event) => void) | null = null
  onmessage: ((ev: MessageEvent) => void) | null = null
  onclose: ((ev: CloseEvent) => void) | null = null
  onerror: ((ev: Event) => void) | null = null
  private line = ''
  private name: string

  constructor(public url: string) {
    const id = url.match(/containers\/([^/]+)\/terminal/)?.[1]
    this.name = containers.find((c) => c.id === id)?.name || 'container'
    setTimeout(() => {
      this.readyState = 1
      this.onopen?.(new Event('open'))
      this.emit(`\x1b[2mDemonstração: um shell simulado. Tente ls, ps, env ou uname -a.\x1b[0m\r\n\r\n`)
      this.prompt()
    }, 250)
  }
  private emit(text: string) {
    this.onmessage?.(new MessageEvent('message', { data: text }))
  }
  private prompt() {
    this.emit(`\x1b[38;5;141mroot@${this.name}\x1b[0m:\x1b[38;5;45m/app\x1b[0m# `)
  }
  send(data: string) {
    if (typeof data !== 'string' || data.startsWith('{')) return // resize messages
    for (const ch of data) {
      if (ch === '\r') {
        this.emit('\r\n')
        this.run(this.line.trim())
        this.line = ''
        this.prompt()
      } else if (ch === '\x7f') {
        if (this.line) {
          this.line = this.line.slice(0, -1)
          this.emit('\b \b')
        }
      } else if (ch >= ' ') {
        this.line += ch
        this.emit(ch)
      }
    }
  }
  private run(cmd: string) {
    const out = (s: string) => this.emit(s.replace(/\n/g, '\r\n') + '\r\n')
    if (!cmd) return
    const [bin] = cmd.split(/\s+/)
    switch (bin) {
      case 'ls': return out('Dockerfile  dist  node_modules  package.json  src')
      case 'pwd': return out('/app')
      case 'whoami': return out('root')
      case 'hostname': return out(this.name)
      case 'uname': return out('Linux ' + this.name + ' 6.6.32 #1 SMP x86_64 Linux')
      case 'date': return out(new Date().toString())
      case 'env': return out('NODE_ENV=production\nPORT=3000\nDATABASE_URL=postgres://loja@postgres/loja\nHOSTNAME=' + this.name)
      case 'ps': return out('PID   USER     TIME  COMMAND\n    1 root      0:42 node dist/server.js\n   38 root      0:00 sh')
      case 'cat': return out(cmd.includes('package.json') ? files['package.json'].trimEnd() : 'cat: arquivo não encontrado')
      case 'echo': return out(cmd.slice(5))
      case 'clear': return this.emit('\x1b[2J\x1b[H')
      case 'exit':
        this.close()
        return
      default: return out(`sh: ${bin}: comando não disponível na demonstração`)
    }
  }
  close() {
    if (this.readyState === 3) return
    this.readyState = 3
    this.onclose?.(new CloseEvent('close'))
  }
  addEventListener() {}
  removeEventListener() {}
}

// ── CI/CD em tempo real (Server-Sent Events) ─────────────────────────────
function sseResponse(start: (send: (event: string, data: unknown) => void, close: () => void) => () => void, signal?: AbortSignal | null): Response {
  const enc = new TextEncoder()
  let cleanup = () => {}
  let closed = false
  const stream = new ReadableStream<Uint8Array>({
    start(ctrl) {
      const send = (event: string, data: unknown) => {
        if (!closed) ctrl.enqueue(enc.encode(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`))
      }
      const close = () => {
        if (closed) return
        closed = true
        cleanup()
        ctrl.close()
      }
      cleanup = start(send, close)
      signal?.addEventListener('abort', () => {
        if (closed) return
        closed = true
        cleanup()
        try {
          ctrl.error(new DOMException('aborted', 'AbortError'))
        } catch {
          // already closed
        }
      })
    },
    cancel() {
      closed = true
      cleanup()
    },
  })
  return new Response(stream, { status: 200, headers: { 'Content-Type': 'text/event-stream' } })
}

const activeStatus = ['queued', 'running', 'waiting_approval']

function runStream(id: string, offset: number, signal?: AbortSignal | null): Response {
  return sseResponse((send, close) => {
    let last = ''
    let off = offset
    const tick = () => {
      const run = runById(id)
      if (!run) {
        send('error', { error: 'execução não encontrada' })
        return close()
      }
      const raw = JSON.stringify(run)
      if (raw !== last) {
        send('run', run)
        last = raw
      }
      const sim = sims.get(id)
      const text = sim ? logText(sim) : staticLog(run)
      if (text.length > off) {
        send('log', { text: text.slice(off), offset: off, next: text.length })
        off = text.length
      }
      if (!activeStatus.includes(run.status)) {
        send('done', { status: run.status })
        close()
      }
    }
    const t = setInterval(tick, 400)
    setTimeout(tick, 0)
    return () => clearInterval(t)
  }, signal)
}

function overviewStream(signal?: AbortSignal | null): Response {
  return sseResponse((send) => {
    let last = ''
    const tick = () => {
      const ov = overview()
      const raw = JSON.stringify(ov)
      if (raw !== last) {
        send('overview', ov)
        last = raw
      }
    }
    const t = setInterval(tick, 1000)
    setTimeout(tick, 0)
    return () => clearInterval(t)
  }, signal)
}

// ── Install ──────────────────────────────────────────────────────────────
export function installDemo() {
  const realFetch = window.fetch.bind(window)
  window.fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
    const raw = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
    const url = new URL(raw, window.location.origin)
    if (url.origin !== window.location.origin || !url.pathname.startsWith('/api/')) return realFetch(input, init)
    const p = url.pathname.slice('/api'.length)
    const method = (init?.method || (input instanceof Request ? input.method : 'GET')).toUpperCase()
    let body: Body = {}
    try {
      body = init?.body ? JSON.parse(String(init.body)) : {}
    } catch {
      body = {}
    }
    await new Promise((r) => setTimeout(r, 60 + Math.random() * 140))
    const logs = p.match(/^\/containers\/([^/]+)\/logs$/)
    if (logs) return logStream(logs[1], init?.signal)
    const runEvents = p.match(/^\/cicd\/runs\/([^/]+)\/events$/)
    if (runEvents) return runStream(runEvents[1], Number(url.searchParams.get('offset')) || 0, init?.signal)
    if (p === '/cicd/events') return overviewStream(init?.signal)
    if (p.match(/^\/reports\/.+\/pdf$/)) return new Response('PDF indisponível na demonstração', { status: 200 })
    try {
      const data = route(p, method, url, body)
      return new Response(JSON.stringify(data ?? {}), { status: 200, headers: { 'Content-Type': 'application/json' } })
    } catch (e) {
      const status = e instanceof DemoError ? e.status : appsErrorStatus(e) ?? 500
      const extra = e instanceof DemoError ? e.extra : {}
      return new Response(JSON.stringify({ error: (e as Error).message, ...extra }), { status, headers: { 'Content-Type': 'application/json' } })
    }
  }

  // The Apps run log streams over EventSource, which the fetch stand-in can't see.
  const RealEventSource = window.EventSource
  const PatchedES = function (url: string | URL, init?: EventSourceInit) {
    const u = new URL(String(url), window.location.origin)
    if (u.origin === window.location.origin && /^\/api\/runs\/[^/]+\/stream$/.test(u.pathname)) return new DemoEventSource(u.pathname)
    return new RealEventSource(url, init)
  } as unknown as typeof EventSource
  Object.assign(PatchedES, { CONNECTING: 0, OPEN: 1, CLOSED: 2, prototype: RealEventSource.prototype })
  window.EventSource = PatchedES

  const RealSocket = window.WebSocket
  const Patched = function (this: unknown, url: string | URL, protocols?: string | string[]) {
    if (String(url).includes('/api/')) return new DemoSocket(String(url))
    return new RealSocket(url, protocols)
  } as unknown as typeof WebSocket
  Object.assign(Patched, { CONNECTING: 0, OPEN: 1, CLOSING: 2, CLOSED: 3, prototype: RealSocket.prototype })
  window.WebSocket = Patched
}

export const DEMO_LOGIN = { email: USER.email, password: 'demonstracao' }

// ── pipeline automática e validação (demonstração) ──────────────────────────

/** A few of the server's checks, enough to show errors on their lines. */
function demoLint(yaml: string): { line?: number; message: string }[] {
  if (!yaml.trim()) return [{ message: 'pipeline vazia' }]
  const lines = yaml.split('\n')
  const out: { line?: number; message: string }[] = []
  const stepsAt = lines.findIndex((l) => /^steps\s*:/.test(l))
  if (stepsAt < 0) return [{ line: 1, message: 'nenhum passo em steps' }]
  const known = /^(env|steps)$/
  lines.forEach((l, i) => {
    const m = /^([A-Za-z_]\w*)\s*:/.exec(l)
    if (m && !known.test(m[1])) out.push({ line: i + 1, message: `YAML inválido: campo ${m[1]} desconhecido em Spec` })
    if (/^\t/.test(l)) out.push({ line: i + 1, message: 'YAML inválido: tabs não são permitidos na indentação' })
  })
  const steps = readSteps(yaml)
  if (steps.length === 0) out.push({ line: stepsAt + 1, message: 'nenhum passo em steps' })
  const seen = new Set<string>()
  steps.forEach((s, i) => {
    const label = `passo ${i + 1} (${s.name})`
    if (seen.has(s.name)) out.push({ line: s.line, message: `${label}: nome repetido` })
    seen.add(s.name)
    if (s.kind === 'run' && !s.image) out.push({ line: s.line, message: `${label}: run precisa de image` })
    if (s.kind === 'deploy' && !['compose', 'stack', 'service'].includes(s.deployType || '')) {
      const at = lines.findIndex((l, j) => j >= s.line - 1 && /^\s+type\s*:/.test(l))
      out.push({ line: at >= 0 ? at + 1 : s.line, message: s.deployType ? `${label}: deploy.type deve ser compose, stack ou service` : `${label}: deploy.type obrigatório (compose, stack ou service)` })
    }
    if (s.kind === 'build' && s.buildImage && /:[^/]+$/.test(s.buildImage)) {
      const at = lines.findIndex((l, j) => j >= s.line - 1 && /^\s+image\s*:/.test(l))
      out.push({ line: at >= 0 ? at + 1 : s.line, message: `${label}: build.image vai sem tag; use build.tags` })
    }
  })
  return out
}

function suggestFor(repo: GitRepo) {
  const name = repo.name.split('/').pop()!.toLowerCase()
  const head = (detected: string[]) =>
    `# Pipeline gerada pelo Dockpilot a partir do repositório.\n# Detectado: ${detected.join(', ')}\n# Variáveis: {{sha}} {{short}} {{ref}} {{tag}} {{run}} {{pipeline}}\n`
  if (repo.id === 'repo_2') {
    const detected = ['Go 1.25', 'Dockerfile', 'docker-stack.yml (Swarm)']
    return {
      commit: commits[0].sha, name, branches: [repo.defaultBranch], detected, existing: '.dockpilot.yml',
      notes: [
        'O repositório já tem .dockpilot.yml: ele tem prioridade sobre os passos salvos no painel.',
        'Deploy em Swarm: a imagem vai para o registry (push: true) para todos os nodes conseguirem baixar. Guarde REGISTRY_USERNAME e REGISTRY_PASSWORD no grupo de segredos da pipeline.',
      ],
      yaml: head(detected) + `
steps:
  - name: testes
    image: golang:1.25
    run: |
      go vet ./...
      go test ./...

  - name: imagem
    build:
      context: .
      image: registry.gitlab.com/acme/pagamentos
      tags: ["{{short}}", "latest"]
      push: true

  - name: produção
    only: [main]
    deploy:
      type: stack
      file: docker-stack.yml
      stack: pagamentos
      healthTimeout: 120
`,
    }
  }
  if (repo.id === 'repo_3') {
    const detected = ['Node.js (npm)', 'compose.yaml']
    return {
      commit: commits[0].sha, name, branches: [repo.defaultBranch], detected,
      notes: ['package.json não tem script de testes: o passo só instala as dependências e roda o build.'],
      yaml: head(detected) + `env:
  CI: "true"

steps:
  - name: testes
    image: node:22-alpine
    run: |
      npm ci
      npm run lint
      npm run build

  - name: produção
    only: [main]
    deploy:
      type: compose
      file: compose.yaml
      project: site
      healthTimeout: 60
`,
    }
  }
  if (repo.id === 'repo_1') {
    const detected = ['Node.js (pnpm)', 'Dockerfile', 'docker-compose.yml']
    return {
      commit: commits[0].sha, name: 'loja-web', branches: [repo.defaultBranch], detected, existing: '.dockpilot.yml',
      notes: ['O repositório já tem .dockpilot.yml: ele tem prioridade sobre os passos salvos no painel.'],
      yaml: head(detected) + `env:
  CI: "true"

steps:
  - name: testes
    image: node:22-alpine
    run: |
      corepack enable && pnpm install --frozen-lockfile
      pnpm run lint
      pnpm run test

  - name: imagem
    build:
      context: .
      image: ghcr.io/acme/loja
      tags: ["{{short}}", "latest"]
      push: false

  - name: produção
    only: [main]
    deploy:
      type: compose
      file: docker-compose.yml
      project: loja-web
      healthTimeout: 60
`,
    }
  }
  const detected = ['Dockerfile', 'docker-compose.yml']
  return {
    commit: commits[0].sha, name, branches: [repo.defaultBranch], detected,
    notes: ['Nenhuma linguagem reconhecida: ajuste o passo de testes com os comandos do projeto.'],
    yaml: head(detected) + `
steps:
  - name: testes
    image: alpine:3.20
    run: |
      echo "commit {{short}} em {{ref}}"
      ls -la

  - name: imagem
    build:
      context: .
      image: dockpilot/${name.replace(/[^a-z0-9-]/g, '-')}
      tags: ["{{short}}", "latest"]
      push: false

  - name: produção
    only: [${repo.defaultBranch}]
    deploy:
      type: compose
      file: docker-compose.yml
      project: ${name.replace(/[^a-z0-9_-]/g, '-')}
      healthTimeout: 60
`,
  }
}
