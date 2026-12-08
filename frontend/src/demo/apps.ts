// Demo data for the Apps CI/CD (repo → build → deploy). Runs advance with the
// clock, so a deploy started in the demo goes through every step and its log
// streams over a stand-in EventSource, as it would against a real panel.
import type { App, AppContainer, Delivery, JobInfo, JobRun, Plan, ProxyStatus, Release, Run, RunStatus, Step, Uptime } from '../api/cicd'

const now = () => Date.now()
const iso = (ms: number) => new Date(ms).toISOString()
const ago = (min: number) => iso(now() - min * 60_000)

class AppsError extends Error {
  constructor(public status: number, message: string) {
    super(message)
  }
}

// Step plan of a build from the repository, with how long each step takes here.
const PLAN: [string, number, string][] = [
  ['checkout', 3, 'Checkout'],
  ['build', 12, 'Build'],
  ['test', 7, 'Testes'],
  ['scan', 4, 'Scan de CVEs'],
  ['deploy', 4, 'Deploy'],
  ['healthcheck', 3, 'Healthcheck'],
  ['cleanup', 1, 'Limpeza'],
]
const IMAGE_PLAN: [string, number, string][] = [
  ['pull', 5, 'Pull da imagem'],
  ['deploy', 4, 'Deploy'],
  ['healthcheck', 3, 'Healthcheck'],
  ['cleanup', 1, 'Limpeza'],
]
const ROLLBACK_PLAN: [string, number, string][] = [
  ['release', 2, 'Imagem da release'],
  ['deploy', 4, 'Deploy'],
  ['healthcheck', 3, 'Healthcheck'],
]

interface SimRun {
  run: Run
  plan: [string, number, string][]
  /** Epoch ms the run started. */
  start: number
  /** Index of the step that fails, if any. */
  failAt?: number
  cancelled?: number
}

const commits = [
  ['9f1c2ab7d0e4c8b1a2f3e4d5c6b7a8f9e0d1c2b3', 'Checkout com Pix', 'Ana Costa'],
  ['a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0', 'Corrige frete para o Norte', 'Rui Lima'],
  ['c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0c1d2', 'Cupom no carrinho', 'Ana Costa'],
  ['5e6f7a8b9c0d1e2f3a4b5c6d7e8f9a0b1c2d3e4f', 'Atualiza dependências', 'Bia Souza'],
  ['7a8b9c0d1e2f3a4b5c6d7e8f9a0b1c2d3e4f5a6b', 'Página de rastreio', 'Rui Lima'],
]

const apps: App[] = [
  {
    id: 'app_loja', orgId: 'default', name: 'loja-web', description: 'Loja virtual (Next.js)', hostId: 'prod',
    repo: { url: 'https://github.com/acme/loja.git', branch: 'main', provider: 'github', reportStatus: true },
    build: { type: 'auto', testCmd: 'npm test', scan: 'high' },
    deploy: { port: 3000, domains: ['loja.acme.dev'], healthPath: '/health', strategy: 'rolling', memory: '512m', watchSeconds: 0 },
    preview: { enabled: true, domain: 'preview.acme.dev' },
    env: { NODE_ENV: 'production', API_URL: 'https://api.acme.dev', SESSION_SECRET: '••••••••' },
    autoDeploy: true, createdAt: ago(60 * 24 * 40), updatedAt: ago(90), createdBy: 'ana@acme.dev', nextRun: 43,
    hasCredential: true, hasWebhookSecret: true, hasDeployToken: true,
    jobs: [{ id: 'job_limpa', name: 'limpa-carrinhos', schedule: '0 3 * * *', command: 'node scripts/limpa-carrinhos.js', tz: 'America/Sao_Paulo', enabled: true }],
  },
  {
    id: 'app_pag', orgId: 'default', name: 'api-pagamentos', description: 'API de pagamentos (Go)', hostId: 'prod',
    repo: { url: 'git@gitlab.com:acme/pagamentos.git', branch: 'main', provider: 'gitlab', reportStatus: true, watchPaths: ['cmd/**', 'internal/**', 'go.mod'] },
    build: { type: 'dockerfile', dockerfile: 'Dockerfile', testCmd: 'go test ./...', scan: 'critical' },
    deploy: { port: 8080, domains: ['api.acme.dev'], healthPath: '/healthz', strategy: 'rolling', memory: '256m', cpus: '1', preDeployCmd: './migrate up' },
    preview: { enabled: false },
    access: { allowIps: ['10.0.0.0/8'] },
    env: { DATABASE_URL: '••••••••', PSP_TOKEN: '••••••••' },
    autoDeploy: true, createdAt: ago(60 * 24 * 90), updatedAt: ago(600), createdBy: 'rui@acme.dev', nextRun: 119,
    hasCredential: true, hasWebhookSecret: true, hasDeployToken: false,
  },
  {
    id: 'app_site', orgId: 'default', name: 'site-staging', description: 'Site institucional, staging', hostId: 'filial',
    repo: {},
    build: { type: 'image', image: 'ghcr.io/acme/site:latest' },
    deploy: { port: 80, domains: ['staging.acme.dev'], healthPath: '/' },
    preview: { enabled: false },
    access: { password: 'all', user: 'acme' },
    autoDeploy: false, createdAt: ago(60 * 24 * 12), updatedAt: ago(60 * 30), createdBy: 'ana@acme.dev', nextRun: 8,
    hasCredential: false, hasWebhookSecret: true, hasDeployToken: true, hasAccessPassword: true,
  },
]

const sims: SimRun[] = []
let seq = 0
/** Previews closed in this session (app:pr). */
const closedPreviews = new Set<string>()

function planFor(app: App, trigger: string) {
  if (trigger === 'rollback') return ROLLBACK_PLAN
  return app.build.type === 'image' ? IMAGE_PLAN : PLAN
}

function startRun(app: App, opts: { trigger: string; actor?: string; startMin?: number; failAt?: number; commit?: string[]; preview?: number; title?: string; rollbackOf?: string }): SimRun {
  const [sha, message, author] = opts.commit || commits[0]
  const number = app.nextRun++
  const start = opts.startMin !== undefined ? now() - opts.startMin * 60_000 : now()
  const plan = planFor(app, opts.trigger)
  const branch = opts.preview ? `pr-${opts.preview}` : app.repo.branch || 'main'
  const sim: SimRun = {
    plan, start, failAt: opts.failAt,
    run: {
      id: `run_${(++seq).toString(16).padStart(6, '0')}`, appId: app.id, app: app.name, orgId: 'default', hostId: app.hostId, number,
      trigger: opts.trigger, actor: opts.actor || (opts.trigger === 'webhook' ? `push:${author.split(' ')[0].toLowerCase()}` : 'ana@acme.dev'),
      branch, commit: app.build.type === 'image' ? undefined : sha, message: app.build.type === 'image' ? undefined : message, author,
      image: app.build.type === 'image' ? app.build.image : `dockpilot/${app.name}:${number}-${sha.slice(0, 7)}`,
      preview: opts.preview, title: opts.title, rollbackOf: opts.rollbackOf,
      status: 'running', steps: [], createdAt: iso(start), startedAt: iso(start),
    },
  }
  sims.unshift(sim)
  return sim
}

/** The run as it stands at `t`: steps done, the one running, and the outcome. */
function snapshot(sim: SimRun, t = now()): Run {
  const app = apps.find((a) => a.id === sim.run.appId)
  const steps: Step[] = []
  let at = sim.start
  let status: RunStatus = 'success'
  let error: string | undefined
  let ended: number | undefined
  for (let i = 0; i < sim.plan.length; i++) {
    const [name, secs] = sim.plan[i]
    const end = at + secs * 1000
    const cancelled = sim.cancelled !== undefined && sim.cancelled < end
    if (status === 'failed' || status === 'cancelled') {
      steps.push({ name, status: 'skipped' })
      continue
    }
    if (t < at) {
      steps.push({ name, status: 'pending' })
      status = 'running'
      continue
    }
    if (cancelled) {
      steps.push({ name, status: 'cancelled', startedAt: iso(at), endedAt: iso(sim.cancelled!) })
      status = 'cancelled'
      ended = sim.cancelled
      continue
    }
    if (t < end) {
      steps.push({ name, status: 'running', startedAt: iso(at) })
      status = 'running'
      // The remaining steps are pending.
      for (let j = i + 1; j < sim.plan.length; j++) steps.push({ name: sim.plan[j][0], status: 'pending' })
      break
    }
    if (sim.failAt === i) {
      steps.push({ name, status: 'failed', startedAt: iso(at), endedAt: iso(end), detail: 'exit code 1' })
      status = 'failed'
      error = name === 'test' ? 'testes falharam: 1 de 214' : `${name} falhou`
      ended = end
      at = end
      continue
    }
    steps.push({ name, status: 'success', startedAt: iso(at), endedAt: iso(end), detail: detailFor(name, sim) })
    at = end
    ended = end
  }
  const run: Run = { ...sim.run, steps, status, error }
  if (status !== 'running') run.endedAt = iso(ended ?? at)
  if (status === 'success') {
    run.url = sim.run.preview ? `https://pr-${sim.run.preview}.${app?.preview.domain}` : `https://${app?.deploy.domains?.[0]}`
    if (sim.plan === PLAN) run.scan = { critical: 0, high: sim.run.number % 3 === 0 ? 1 : 0, total: 14 + (sim.run.number % 7) }
  }
  return run
}

function detailFor(name: string, sim: SimRun) {
  switch (name) {
    case 'checkout': return `commit ${sim.run.commit?.slice(0, 7)}`
    case 'build': return sim.run.image
    case 'test': return '214 testes'
    case 'scan': return 'nenhuma CVE crítica'
    case 'deploy': return 'slot azul → verde'
    case 'healthcheck': return '200 em 38 ms'
    case 'pull': return sim.run.image
    default: return undefined
  }
}

function logOf(sim: SimRun, t = now()): string {
  const run = snapshot(sim, t)
  const out: string[] = [`Dockpilot · ${run.app} · deploy #${run.number} · ${run.trigger === 'webhook' ? 'push' : run.trigger}`]
  if (run.commit) out.push(`commit ${run.commit.slice(0, 7)} · ${run.author} · ${run.message}`)
  const body: Record<string, string[]> = {
    checkout: ['$ git fetch --depth 1 origin ' + (run.branch || 'main'), `HEAD is now at ${run.commit?.slice(0, 7)}`],
    build: ['#1 [internal] load build definition from Dockerfile', '#5 [deps 2/3] RUN npm ci', 'added 812 packages in 21s', '#8 [build 3/3] RUN npm run build', '#12 exporting to image', `#12 naming to ${run.image} done`],
    test: ['$ npm test', ' PASS  src/checkout.test.ts (42 testes)', ' PASS  src/frete.test.ts (18 testes)', 'Tests: 214 passed, 214 total'],
    scan: ['trivy image --severity HIGH,CRITICAL', 'Total: 14 (HIGH: 0, CRITICAL: 0)'],
    pull: [`$ docker pull ${run.image}`, 'Status: Downloaded newer image'],
    release: ['imagem da release anterior ainda no host'],
    deploy: [`subindo dp-${run.app}-${run.number} no slot verde`, 'proxy: rota trocada para o slot verde'],
    healthcheck: [`GET http://dp-${run.app}-${run.number}:${apps.find((a) => a.id === run.appId)?.deploy.port}${apps.find((a) => a.id === run.appId)?.deploy.healthPath || '/'} → 200 (38 ms)`],
    cleanup: ['slot azul removido · 2 imagens antigas apagadas'],
  }
  for (let i = 0; i < run.steps.length; i++) {
    const s = run.steps[i]
    if (s.status === 'pending' || s.status === 'skipped') break
    const label = sim.plan[i][2]
    out.push('', `▶ ${label}`)
    const lines = body[s.name] || []
    if (s.status === 'running') {
      const elapsed = (t - Date.parse(s.startedAt!)) / 1000
      const share = Math.min(lines.length, Math.ceil((elapsed / sim.plan[i][1]) * lines.length))
      out.push(...lines.slice(0, share))
      break
    }
    if (s.status === 'failed') {
      out.push(...lines.slice(0, 2), ' FAIL  src/checkout.test.ts', "  ● pix › gera QR code: expected 200, received 500", `✖ ${label}: ${run.error}`)
      break
    }
    out.push(...lines, `✔ ${label} (${sim.plan[i][1]}s)`)
  }
  if (run.status === 'success') out.push('', `✔ no ar em ${run.url}`)
  if (run.status === 'cancelled') out.push('', '✖ cancelado')
  return out.join('\n') + '\n'
}

// History: a few weeks of deploys per app, a failed one and an open preview.
;(function seed() {
  const loja = apps[0]
  const pag = apps[1]
  const site = apps[2]
  loja.nextRun = 36
  for (let i = 6; i >= 1; i--) startRun(loja, { trigger: i === 3 ? 'manual' : 'webhook', startMin: i * 340 + 30, commit: commits[i % commits.length], failAt: i === 2 ? 2 : undefined })
  startRun(loja, { trigger: 'preview', startMin: 190, commit: commits[0], preview: 58, title: 'Checkout em 1 clique' })
  pag.nextRun = 114
  for (let i = 5; i >= 1; i--) startRun(pag, { trigger: i === 1 ? 'hook' : 'webhook', startMin: i * 610 + 75, commit: commits[(i + 2) % commits.length] })
  site.nextRun = 6
  startRun(site, { trigger: 'manual', startMin: 60 * 26 })
  startRun(site, { trigger: 'hook', startMin: 60 * 5 })
  for (const app of apps) refreshCurrent(app)
})()

function refreshCurrent(app: App) {
  const runs = sims.filter((s) => s.run.appId === app.id).map((s) => snapshot(s))
  const done = runs.filter((r) => !r.preview && r.status === 'success')
  const cur = done[0]
  if (cur) {
    app.current = { runId: cur.id, number: cur.number, commit: cur.commit, image: cur.image, container: `dp-${app.name}-${cur.number}`, url: cur.url, branch: cur.branch, at: cur.endedAt! }
  }
  const previews: Record<string, Release> = {}
  for (const r of runs) {
    if (r.preview && r.status === 'success' && !previews[r.preview] && !closedPreviews.has(`${app.id}:${r.preview}`)) {
      previews[r.preview] = { runId: r.id, number: r.number, commit: r.commit, url: r.url, branch: r.branch, title: r.title, at: r.endedAt! }
    }
  }
  app.previews = Object.keys(previews).length ? previews : undefined
  app.lastRun = runs[0]
  app.uptime = app.current ? { state: 'up', since: ago(60 * 26), percent: app.id === 'app_pag' ? 99.94 : 100, latencyMs: app.id === 'app_pag' ? 24 : 41, certDays: 61 } : undefined
}

const jobRuns: JobRun[] = [
  { id: 'jr_2', appId: 'app_loja', jobId: 'job_limpa', job: 'limpa-carrinhos', trigger: 'schedule', status: 'success', exitCode: 0, release: 40, startedAt: ago(60 * 9), endedAt: ago(60 * 9 - 0.4) },
  { id: 'jr_1', appId: 'app_loja', jobId: 'job_limpa', job: 'limpa-carrinhos', trigger: 'schedule', status: 'success', exitCode: 0, release: 39, startedAt: ago(60 * 33), endedAt: ago(60 * 33 - 0.5) },
]

function findApp(appId: string) {
  const app = apps.find((a) => a.id === appId)
  if (!app) throw new AppsError(404, 'app não encontrada')
  return app
}

function findSim(runId: string) {
  const sim = sims.find((s) => s.run.id === runId)
  if (!sim) throw new AppsError(404, 'execução não encontrada')
  return sim
}

function viewApp(app: App): App {
  refreshCurrent(app)
  return { ...app }
}

function uptimeOf(app: App): Uptime {
  const buckets = Array.from({ length: 48 }, (_, i) => {
    const down = app.id === 'app_pag' && i === 31 ? 2 : 0
    return { at: iso(now() - (48 - i) * 30 * 60_000), up: 30 - down, down, sumMs: (30 - down) * (app.id === 'app_pag' ? 24 : 41) }
  })
  return {
    appId: app.id, url: `https://${app.deploy.domains?.[0]}${app.deploy.healthPath || '/'}`, state: 'up', since: ago(60 * 8), checkedAt: ago(0.5), code: 200,
    latencyMs: app.id === 'app_pag' ? 24 : 41, cert: { notAfter: iso(now() + 61 * 86_400_000), issuer: "Let's Encrypt", daysLeft: 61 },
    buckets, incidents: app.id === 'app_pag' ? [{ start: ago(60 * 8 + 2), end: ago(60 * 8), reason: '502 Bad Gateway' }] : [],
  }
}

function plan(body: Record<string, any>): Plan {
  const url = String(body.url || '')
  if (body.build?.type === 'image') return { kind: 'image', buildType: 'image', port: 80, notes: ['Imagem pronta: o Dockpilot só faz o pull e publica.'] }
  if (/go|pagamentos/i.test(url)) return { kind: 'go', buildType: 'dockerfile', dockerfile: 'Dockerfile', port: 8080, notes: ['Dockerfile encontrado na raiz.', 'Go 1.23 com build em duas etapas.'] }
  if (/compose|stack/i.test(url)) return { kind: 'compose', buildType: 'compose', composeFile: 'docker-compose.yml', services: ['web', 'worker', 'redis'], notes: ['docker-compose.yml com 3 serviços; o web recebe o domínio.'] }
  return { kind: 'node', buildType: 'auto', port: 3000, notes: ['Node 22 com npm ci (package-lock.json).', 'Sem Dockerfile: o Dockpilot gera um, multi-stage e sem root.', 'Script de start: npm start.'] }
}

const edge: ProxyStatus[] = [
  { hostId: 'prod', settings: { installed: true, https: true, email: 'ops@acme.dev', image: 'traefik:v3.6', at: ago(60 * 24 * 40) }, state: 'running', image: 'traefik:v3.6' },
  { hostId: 'filial', settings: { installed: true, https: true, email: 'ops@acme.dev', image: 'traefik:v3.6', at: ago(60 * 24 * 12) }, state: 'running', image: 'traefik:v3.6' },
]

const deliveries = (app: App): Delivery[] =>
  sims
    .filter((s) => s.run.appId === app.id && (s.run.trigger === 'webhook' || s.run.trigger === 'preview' || s.run.trigger === 'hook'))
    .slice(0, 6)
    .map((s): Delivery => ({
      at: s.run.createdAt, source: s.run.trigger === 'hook' ? 'deploy hook' : app.repo.provider || 'github', event: s.run.trigger === 'preview' ? 'pull_request' : 'push',
      ref: s.run.preview ? `refs/pull/${s.run.preview}/head` : `refs/heads/${s.run.branch}`, commit: s.run.commit,
      action: s.run.trigger === 'preview' ? 'preview' : 'deploy', runId: s.run.id, number: s.run.number,
    }))
    .concat([{ at: ago(60 * 30), source: app.repo.provider || 'github', event: 'push', ref: 'refs/heads/docs', action: 'ignored', reason: 'branch fora da configuração' }])

/** Answers the Apps routes; `p` starts after /api. */
export function appsRoute(p: string, method: string, url: URL, body: Record<string, any>): unknown {
  if (p === '/edge') return { proxies: edge }
  if (p === '/edge/install') {
    const host = String(body.hostId || 'prod')
    const entry = { hostId: host, settings: { installed: true, https: true, email: body.email, image: 'traefik:v3.6', at: iso(now()) }, state: 'running', image: 'traefik:v3.6' }
    const i = edge.findIndex((e) => e.hostId === host)
    if (i >= 0) edge[i] = entry
    else edge.push(entry)
    return { settings: entry.settings, log: '$ docker run -d --name dockpilot-edge traefik:v3.6\n✔ proxy no ar. Rotas das apps já publicadas passam a valer em instantes.\n' }
  }
  if (p === '/edge/remove') {
    const i = edge.findIndex((e) => e.hostId === body.hostId)
    if (i >= 0) edge.splice(i, 1)
    return { ok: true }
  }

  if (p === '/runs') return { runs: sims.slice(0, Number(url.searchParams.get('limit')) || 100).map((s) => snapshot(s)) }
  let m = p.match(/^\/runs\/([^/]+)(\/log|\/cancel)?$/)
  if (m) {
    const sim = findSim(m[1])
    if (m[2] === '/log') return { log: logOf(sim), status: snapshot(sim).status }
    if (m[2] === '/cancel') {
      if (snapshot(sim).status === 'running') sim.cancelled = now()
      return { ok: true }
    }
    const run = snapshot(sim)
    return { run, active: run.status === 'running' }
  }

  if (p === '/apps' && method === 'GET') return { apps: apps.map(viewApp) }
  if (p === '/apps' && method === 'POST') {
    const name = String(body.name || 'nova-app').toLowerCase().replace(/[^a-z0-9-]/g, '-')
    if (apps.some((a) => a.name === name)) throw new AppsError(409, `já existe uma app chamada ${name}`)
    const app: App = {
      id: `app_${name}`, orgId: 'default', name, description: body.description, hostId: body.hostId || 'prod',
      repo: { url: body.repo?.url, branch: body.repo?.branch || 'main', path: body.repo?.path, provider: body.repo?.provider, reportStatus: body.repo?.reportStatus },
      build: body.build || { type: 'auto' }, deploy: body.deploy || {}, preview: body.preview || { enabled: false }, access: body.access,
      env: body.env, autoDeploy: body.autoDeploy ?? true, createdAt: iso(now()), updatedAt: iso(now()), createdBy: 'ana@acme.dev', nextRun: 1,
      hasCredential: !!body.repo?.credential, hasWebhookSecret: true, hasDeployToken: false, jobs: body.jobs,
    }
    apps.unshift(app)
    startRun(app, { trigger: 'manual' })
    return { app: viewApp(app), webhookSecret: 'whsec_demo_mostrado_uma_vez' }
  }
  if (p === '/apps/detect') return { plan: plan(body) }

  m = p.match(/^\/apps\/([^/]+)(\/.*)?$/)
  if (!m) return undefined
  const app = findApp(decodeURIComponent(m[1]))
  const rest = m[2] || ''
  if (rest === '') {
    if (method === 'PUT') {
      Object.assign(app, { ...body, repo: { ...app.repo, ...(body.repo || {}) }, updatedAt: iso(now()), configAt: iso(now()) })
      return { app: viewApp(app) }
    }
    if (method === 'DELETE') {
      apps.splice(apps.indexOf(app), 1)
      return { ok: true }
    }
    return { app: viewApp(app), proxy: edge.find((e) => e.hostId === app.hostId)?.settings || { installed: false, https: false } }
  }
  if (rest === '/deploy') {
    const sim = startRun(app, { trigger: 'manual', commit: body.commit ? commits.find((c) => c[0].startsWith(body.commit)) || [String(body.commit), 'Deploy de um commit', 'Ana Costa'] : commits[0] })
    return { run: snapshot(sim) }
  }
  if (rest === '/rollback' || rest === '/promote') {
    const from = findSim(String(body.runId))
    const sim = startRun(app, { trigger: rest === '/rollback' ? 'rollback' : 'manual', rollbackOf: rest === '/rollback' ? from.run.id : undefined, commit: [from.run.commit || commits[0][0], from.run.message || '', from.run.author || ''] })
    return { run: snapshot(sim) }
  }
  if (rest === '/apply') {
    app.configAt = undefined
    return { runs: [snapshot(startRun(app, { trigger: 'manual' }))] }
  }
  if (rest === '/uptime') return { uptime: uptimeOf(app), enabled: true, monitored: !app.deploy.uptimeOff, everySeconds: 60 }
  if (rest === '/uptime/check') return { uptime: { ...uptimeOf(app), checkedAt: iso(now()) } }
  if (rest === '/access/reveal' || rest === '/access/rotate') return { user: app.access?.user || 'acme', password: rest === '/access/rotate' ? 'nova-senha-gerada-9f2k' : 'tigre-azul-quatro-74' }
  if (rest === '/start' || rest === '/stop' || rest === '/restart') {
    app.stopped = rest === '/stop'
    return { ok: true }
  }
  if (rest === '/runs') return { runs: sims.filter((s) => s.run.appId === app.id).map((s) => snapshot(s)) }
  if (rest === '/logs') {
    const lines = Array.from({ length: 40 }, (_, i) => `${iso(now() - (40 - i) * 15_000)} GET ${['/', '/produtos', '/carrinho', app.deploy.healthPath || '/health'][i % 4]} 200 ${12 + (i * 7) % 40}ms`)
    return { logs: lines.join('\n') + '\n' }
  }
  if (rest === '/containers') {
    const list: AppContainer[] = []
    if (app.current) list.push({ name: app.current.container || `dp-${app.name}`, state: app.stopped ? 'exited' : 'running', status: app.stopped ? 'Exited (0) 1 minute ago' : 'Up 8 hours (healthy)', image: app.current.image || '', slot: 'main', release: app.current.number, created: app.current.at })
    for (const [pr, r] of Object.entries(app.previews || {})) list.push({ name: `dp-${app.name}-pr-${pr}`, state: 'running', status: 'Up 3 hours (healthy)', image: `dockpilot/${app.name}:${r.number}`, slot: `pr-${pr}`, release: r.number })
    return { containers: list }
  }
  if (rest === '/deliveries') return { deliveries: deliveries(app) }
  if (rest === '/jobs') {
    const jobs: JobInfo[] = (app.jobs || []).map((j, i) => ({ ...j, id: j.id || `job_${i}`, next: iso(now() + 7 * 3_600_000) }))
    return { jobs, runs: jobRuns.filter((r) => r.appId === app.id) }
  }
  m = rest.match(/^\/jobs\/([^/]+)\/run$/)
  if (m) {
    const job = (app.jobs || []).find((j) => j.id === m![1])
    const run: JobRun = { id: `jr_${jobRuns.length + 1}`, appId: app.id, jobId: m[1], job: job?.name || m[1], trigger: 'manual', actor: 'ana@acme.dev', status: 'success', exitCode: 0, release: app.current?.number, startedAt: iso(now()), endedAt: iso(now() + 400) }
    jobRuns.unshift(run)
    return { run }
  }
  m = rest.match(/^\/jobs\/runs\/([^/]+)\/(log|cancel)$/)
  if (m) {
    const run = jobRuns.find((r) => r.id === m![1])
    if (!run) throw new AppsError(404, 'execução não encontrada')
    if (m[2] === 'cancel') return { ok: true }
    return { run, log: `tarefa ${run.job} · release #${run.release}\n$ ${(app.jobs || [])[0]?.command || 'true'}\n312 carrinhos expirados removidos\n✔ terminou em 0,4s\n` }
  }
  if (rest === '/webhook-secret') return { webhookSecret: 'whsec_demo_novo_mostrado_uma_vez', path: `/api/cicd/hook/${app.id}` }
  if (rest === '/deploy-token') {
    app.hasDeployToken = method !== 'DELETE'
    return method === 'DELETE' ? { ok: true } : { token: 'dph_demo_mostrado_uma_vez', path: `/api/cicd/hook/${app.id}` }
  }
  m = rest.match(/^\/previews\/(\d+)$/)
  if (m) {
    closedPreviews.add(`${app.id}:${m[1]}`)
    return { ok: true }
  }
  return undefined
}

/** HTTP status of an error thrown by appsRoute, for the fetch stand-in. */
export function appsErrorStatus(e: unknown) {
  return e instanceof AppsError ? e.status : undefined
}

/**
 * EventSource stand-in for /api/runs/{id}/stream: sends the run when it changes,
 * the new log text, and `done` when the run ends, like the server does.
 */
export class DemoEventSource extends EventTarget {
  static readonly CONNECTING = 0
  static readonly OPEN = 1
  static readonly CLOSED = 2
  readonly CONNECTING = 0
  readonly OPEN = 1
  readonly CLOSED = 2
  readyState = 0
  withCredentials = false
  onopen: ((e: Event) => void) | null = null
  onerror: ((e: Event) => void) | null = null
  onmessage: ((e: MessageEvent) => void) | null = null
  private timer?: ReturnType<typeof setInterval>

  constructor(readonly url: string) {
    super()
    const runId = decodeURIComponent(url.match(/\/runs\/([^/]+)\/stream/)?.[1] || '')
    const sim = sims.find((s) => s.run.id === runId)
    setTimeout(() => {
      if (this.readyState === 2) return
      if (!sim) {
        this.readyState = 2
        this.onerror?.(new Event('error'))
        return
      }
      this.readyState = 1
      this.onopen?.(new Event('open'))
      let sent = 0
      let last = ''
      const tick = () => {
        const run = snapshot(sim)
        const raw = JSON.stringify(run)
        if (raw !== last) {
          last = raw
          this.dispatchEvent(new MessageEvent('run', { data: raw }))
        }
        const text = logOf(sim)
        if (text.length > sent) {
          this.dispatchEvent(new MessageEvent('log', { data: JSON.stringify(text.slice(sent)) }))
          sent = text.length
        }
        if (run.status !== 'running') {
          this.dispatchEvent(new MessageEvent('done', { data: JSON.stringify({ status: run.status }) }))
          this.close()
        }
      }
      tick()
      this.timer = setInterval(tick, 700)
    }, 80)
  }

  close() {
    this.readyState = 2
    if (this.timer) clearInterval(this.timer)
  }
}
