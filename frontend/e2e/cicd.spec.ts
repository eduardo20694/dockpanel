import { expect, test, type Page } from '@playwright/test'

const now = new Date().toISOString()
const appId = 'app_00000000000000a1'
const runId = 'run_00000000000000a1'

const run = {
  id: runId, appId, app: 'web', orgId: 'default', number: 7, trigger: 'webhook', actor: 'push:ana', branch: 'main',
  commit: 'a1b2c3d4e5f60718293a4b5c6d7e8f9012345678', message: 'feat: checkout novo', status: 'success', url: 'https://web.acme.dev', image: 'dockpilot/web:7-a1b2c3d',
  steps: ['checkout', 'build', 'test', 'deploy', 'healthcheck', 'cleanup'].map((name) => ({ name, status: 'success', startedAt: now, endedAt: now })),
  createdAt: now, startedAt: now, endedAt: now,
}
const older = {
  ...run, id: 'run_00000000000000a0', number: 6, commit: '0f1e2d3c4b5a69788796a5b4c3d2e1f001234567', message: 'fix: frete',
  guard: 'reiniciou 3 vezes (último código 1); voltando para a #5 (execução #8)',
}
const deliveries = [
  { at: now, source: 'github', event: 'push', ref: 'main', commit: run.commit, action: 'deploy', runId, number: 7 },
  { at: now, source: 'github', event: 'push', ref: 'feat/x', commit: older.commit, action: 'ignored', reason: 'push em feat/x; a app publica main' },
  { at: now, source: 'github', action: 'rejected', reason: 'assinatura inválida: confira o segredo do webhook no Git' },
]

const jobId = 'job_00000000000000a1'
const backup = { id: jobId, name: 'backup', schedule: '0 3 * * *', tz: 'America/Sao_Paulo', command: './backup.sh', enabled: true }
const failedJobRun = {
  id: 'jrun_00000000000000a1', appId, jobId, job: 'backup', trigger: 'schedule', actor: 'agendador', status: 'failed', exitCode: 2,
  error: 'saiu com código 2', release: 7, image: 'dockpilot/web:7-a1b2c3d', skipped: 1, startedAt: now, endedAt: now,
}
const manualJobRun = 'jrun_00000000000000b2'

const app = {
  id: appId, orgId: 'default', name: 'web', hostId: 'prod', repo: { url: 'https://github.com/acme/web.git', branch: 'main' },
  build: { type: 'auto', testCmd: 'npm test' }, deploy: { port: 3000, domains: ['web.acme.dev'], healthPath: '/health' },
  preview: { enabled: true, domain: 'preview.acme.dev' }, env: { NODE_ENV: 'production', API_KEY: 'segredo-123' }, autoDeploy: true,
  createdAt: now, updatedAt: now, nextRun: 8, current: { runId, number: 7, commit: run.commit, url: 'https://web.acme.dev', branch: 'main', at: now },
  previews: { '12': { runId: 'run_00000000000000b2', number: 5, commit: run.commit, url: 'https://pr-12.preview.acme.dev', branch: 'feat/x', title: 'Checkout', at: now } },
  hasCredential: true, hasWebhookSecret: true, hasDeployToken: false, lastRun: run, jobs: [backup],
}

// Staging: the same repository, with release #3 in the air.
const stagingId = 'app_00000000000000b7'
const stagingRunId = 'run_00000000000000b7'
const staging = {
  ...app, id: stagingId, name: 'web-staging', deploy: { port: 3000, domains: ['staging.acme.dev'] }, preview: { enabled: false },
  current: { ...app.current, runId: stagingRunId, number: 3, url: 'https://staging.acme.dev' }, previews: {}, lastRun: undefined, jobs: [],
}
const appliedRunId = 'run_00000000000000f6'
const promotedRunId = 'run_00000000000000f7'
const pushedRunId = 'run_00000000000000f8'
// The configuration changed a minute after release #7 went out.
const later = new Date(Date.parse(now) + 60_000).toISOString()

const minutesAgo = (m: number) => new Date(Date.now() - m * 60_000).toISOString()
const uptimeDown = {
  appId, url: 'https://web.acme.dev', state: 'down', since: minutesAgo(5), checkedAt: minutesAgo(0.5), code: 502, error: 'HTTP 502 Bad Gateway', failures: 3,
  cert: { notAfter: new Date(Date.now() + 10 * 86400_000).toISOString(), issuer: "Let's Encrypt R11", daysLeft: 10 },
  buckets: [
    { at: minutesAgo(180), up: 5, down: 0, sumMs: 600 },
    { at: minutesAgo(120), up: 3, down: 2, sumMs: 360 },
    { at: minutesAgo(5), up: 0, down: 3, sumMs: 0 },
  ],
  incidents: [
    { start: minutesAgo(125), end: minutesAgo(115), reason: 'tempo esgotado' },
    { start: minutesAgo(5), reason: 'HTTP 502 Bad Gateway' },
  ],
}

type Seen = {
  created?: any; deployed?: string; rollback?: any; updated?: any; ranJob?: string; cancelledJob?: string
  applied?: string; promoted?: { target: string; runId: string }; checked?: boolean; revealed?: boolean; rotated?: boolean
}
type Extra = { apps?: Record<string, any>[]; uptime?: Record<string, any> | null }

async function mock(page: Page, role = 'admin', overrides: Record<string, unknown> = {}, extra: Extra = {}): Promise<Seen> {
  const seen: Seen = {}
  // What the server holds: a save changes what the next poll returns.
  let current: Record<string, any> = { ...app, ...overrides }
  let jobRuns: Record<string, any>[] = [{ ...failedJobRun }]
  let uptime = extra.uptime ?? null
  let started: Record<string, any>[] = []
  let promotedRun: Record<string, any> | null = null
  await page.route('**/*', async (route) => {
    const req = route.request()
    const p = new URL(req.url()).pathname
    // Only the backend: Vite serves the app's own modules under /src/api/ too.
    if (!p.startsWith('/api/')) return route.continue()
    const method = req.method()
    const json = (data: unknown, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) })
    const viewer = role === 'viewer'
    const shownApp = viewer ? { ...current, env: { NODE_ENV: '••••', API_KEY: '••••' } } : current

    if (p === '/api/auth/config') return json({ enabled: true })
    if (p === '/api/auth/me') return json({ user: { id: 'u1', email: 'ana@org.dev', name: 'Ana', role, orgId: 'default' } })
    if (p === '/api/delivery') return json({ mode: 'both', source: 'auto', locked: false, apps: 1, pipelines: 0 })
    if (p === '/api/hosts') return json({ defaultHost: 'prod', hosts: [{ id: 'prod', label: 'Produção', dockerHost: '', kind: 'docker', status: 'online' }] })
    if (p === '/api/edge') return json({ proxies: [{ hostId: 'prod', settings: { installed: true, https: true, email: 'ops@acme.dev' }, state: 'running' }] })
    if (p === '/api/apps' && method === 'GET') return json({ apps: [shownApp, ...(extra.apps || [])] })
    if (p === '/api/apps' && method === 'POST') {
      seen.created = req.postDataJSON()
      const created = { ...app, id: 'app_00000000000000c3', name: seen.created.name, current: undefined, lastRun: undefined, previews: {} }
      return json({ app: created, webhookSecret: 'whsec_mostrado_uma_vez' })
    }
    if (p === '/api/apps/detect') return json({ plan: { kind: 'node', buildType: 'auto', port: 3000, notes: ['Node 22 com npm ci', 'start: npm start'] } })
    if (p === '/api/runs') return json({ runs: [run, older] })
    if (p.endsWith('/deploy') && method === 'POST') {
      seen.deployed = p
      return json({ run: { ...run, id: 'run_00000000000000d4', appId: p.split('/')[3], status: 'queued', number: 1 } })
    }
    if (p.endsWith('/rollback') && method === 'POST') {
      seen.rollback = req.postDataJSON()
      return json({ run: { ...run, id: 'run_00000000000000e5', trigger: 'rollback', number: 8 } })
    }
    if (p.endsWith('/deploy-token') && method === 'POST') return json({ token: 'dph_token_mostrado_uma_vez', path: `/api/cicd/hook/${appId}` })
    if (p.endsWith('/apply') && method === 'POST') {
      seen.applied = p.split('/')[3]
      const r = { ...run, id: appliedRunId, number: 8, trigger: 'config', actor: 'ana@org.dev', status: 'running', message: 'configuração aplicada à #7', endedAt: undefined }
      started = [r]
      return json({ runs: [r] })
    }
    const promote = /^\/api\/apps\/([^/]+)\/promote$/.exec(p)
    if (promote && method === 'POST') {
      const body = req.postDataJSON()
      seen.promoted = { target: promote[1], runId: body.runId }
      const from = body.runId === stagingRunId ? { appId: stagingId, app: 'web-staging', runId: stagingRunId, number: 3 } : { appId, app: 'web', runId: body.runId, number: 7 }
      // Each promotion is a run of its own.
      const id = promotedRun ? pushedRunId : promotedRunId
      promotedRun = { ...run, id, appId: promote[1], number: 9, trigger: 'promote', actor: 'ana@org.dev', promotedFrom: from, message: `promoção de ${from.app} #${from.number}` }
      return json({ run: promotedRun })
    }
    if (p.endsWith('/uptime') && method === 'GET') return json({ uptime, enabled: true, monitored: true, everySeconds: 60 })
    if (p.endsWith('/uptime/check') && method === 'POST') {
      seen.checked = true
      const at = new Date().toISOString()
      const base = uptime || uptimeDown
      uptime = {
        ...base, state: 'up', since: at, checkedAt: at, code: 200, latencyMs: 87, error: undefined, failures: 0,
        buckets: [...base.buckets, { at, up: 1, down: 0, sumMs: 87 }],
        incidents: base.incidents.map((i: any) => ({ ...i, end: i.end || at })),
      }
      return json({ uptime })
    }
    if (p.endsWith('/access/reveal') && method === 'POST') {
      seen.revealed = true
      return json({ user: current.access?.user || 'dockpilot', password: 'Xk7pQ2mN9rT4vW8yB3cD6fG5' })
    }
    if (p.endsWith('/access/rotate') && method === 'POST') {
      seen.rotated = true
      // A new password is new configuration for the containers.
      current = { ...current, configAt: new Date(Date.now() + 60_000).toISOString() }
      return json({ user: current.access?.user || 'dockpilot', password: 'Nv4sEnhaGer4daPel0Painel' })
    }
    if (p.startsWith('/api/apps/') && p.endsWith('/runs')) return json({ runs: [...started, run, older] })
    if (p.endsWith('/containers')) {
      return json({
        containers: [
          { name: 'dp-web-7', state: 'running', status: 'Up 2 hours (healthy)', image: 'dockpilot/web:7-a1b2c3d', slot: 'main', release: 7 },
          { name: 'dp-web-job-5e6f7a8b', state: 'running', status: 'Up 4 seconds', image: 'dockpilot/web:7-a1b2c3d', slot: 'job', release: 7 },
        ],
      })
    }
    if (p.endsWith('/logs')) return json({ logs: 'listening on :3000\n' })
    if (p.endsWith('/deliveries')) return json({ deliveries })
    if (p.endsWith('/jobs') && method === 'GET') {
      const running = Object.fromEntries(jobRuns.filter((r) => r.status === 'running').map((r) => [r.jobId, r.id]))
      const next = new Date(Date.now() + 5 * 3600_000 + 60_000).toISOString()
      return json({ jobs: (current.jobs || []).map((j: any) => ({ ...j, next: j.enabled ? next : undefined, running: running[j.id] })), runs: jobRuns })
    }
    const startJob = /^\/api\/apps\/[^/]+\/jobs\/([^/]+)\/run$/.exec(p)
    if (startJob && method === 'POST') {
      seen.ranJob = startJob[1]
      const r = { ...failedJobRun, id: manualJobRun, trigger: 'manual', actor: 'ana@org.dev', status: 'running', exitCode: undefined, error: undefined, skipped: 0, endedAt: undefined }
      jobRuns = [r, ...jobRuns]
      return json({ run: r })
    }
    const jobRun = /^\/api\/apps\/[^/]+\/jobs\/runs\/([^/]+)\/(log|cancel)$/.exec(p)
    if (jobRun) {
      const r = jobRuns.find((x) => x.id === jobRun[1])
      if (!r) return json({ error: 'execução não encontrada' }, 404)
      if (jobRun[2] === 'cancel') {
        seen.cancelledJob = r.id
        Object.assign(r, { status: 'cancelled', error: 'cancelada por ana@org.dev', endedAt: new Date().toISOString() })
        return json({ ok: true })
      }
      const log =
        r.status === 'failed'
          ? 'Dockpilot · web · tarefa backup · release #7 · agendada\n$ ./backup.sh\npg_dump: conexão recusada\n\n✖ falhou: saiu com código 2\n'
          : 'Dockpilot · web · tarefa backup · release #7 · ana@org.dev\n$ ./backup.sh\ndump 40%\n'
      return json({ run: r, log })
    }
    if (p.startsWith('/api/apps/') && method === 'PUT') {
      seen.updated = req.postDataJSON()
      // New variables replace a copy sealed with another key; repository
      // fields change one by one, as on the server, and new jobs get an id.
      current = { ...current, ...seen.updated, repo: { ...current.repo, ...(seen.updated.repo || {}) }, ...(seen.updated.env ? { envLocked: false } : {}) }
      if (current.jobs) current.jobs = current.jobs.map((j: any, i: number) => ({ ...j, id: j.id || `job_00000000000000f${i}` }))
      // The server makes the access password the first time it is asked for.
      current.hasAccessPassword = !!current.access?.password
      return json({ app: current })
    }
    if (p.startsWith('/api/apps/')) {
      const other = (extra.apps || []).find((a) => a.id === p.split('/')[3])
      return json({ app: other || shownApp, proxy: { installed: true, https: true } })
    }
    if (p.endsWith('/stream')) {
      const id = p.split('/')[3]
      const r = id === older.id ? older : promotedRun && id === promotedRun.id ? promotedRun : { ...run, id }
      const log = '▶ Checkout\n✔ Checkout (1s)\n▶ Build\n#5 [build 3/4] RUN npm run build\n✔ Build (41s)\n▶ Healthcheck\n✔ Healthcheck (6s)\n'
      return route.fulfill({
        status: 200,
        contentType: 'text/event-stream',
        body: `event: run\ndata: ${JSON.stringify(r)}\n\nevent: log\ndata: ${JSON.stringify(log)}\n\nevent: done\ndata: {"status":"success"}\n\n`,
      })
    }
    if (p.startsWith('/api/runs/')) {
      const shown = p.includes(older.id) ? older : promotedRun && p.includes(promotedRun.id) ? promotedRun : run
      return json({ run: shown, active: false })
    }
    return json({})
  })
  return seen
}

test('apps: lista, detalhe, log ao vivo e rollback', async ({ page }) => {
  const seen = await mock(page)
  await page.goto('/apps')
  await expect(page.getByRole('heading', { name: 'Apps' })).toBeVisible()
  await expect(page.getByText('web.acme.dev').first()).toBeVisible()
  await expect(page.getByText('no ar', { exact: true }).first()).toBeVisible()
  await page.locator(`a[href="/apps/${appId}"]`).first().click()

  await expect(page.getByRole('heading', { name: 'web' })).toBeVisible()
  await expect(page.getByText('dp-web-7')).toBeVisible()
  await page.getByRole('button', { name: 'Deploys' }).click()
  await page.getByRole('button', { name: '#7' }).click()
  await expect(page.getByText('#5 [build 3/4] RUN npm run build')).toBeVisible()
  await expect(page.getByText('Healthcheck').first()).toBeVisible()

  page.once('dialog', (d) => d.accept())
  await page.getByRole('button', { name: 'Voltar para esta' }).click()
  await expect.poll(() => seen.rollback?.runId).toBe(older.id)

  await page.getByRole('button', { name: 'Webhook e CI' }).click()
  await expect(page.locator('input[value$="/api/cicd/webhook/app_00000000000000a1"]')).toBeVisible()
  await page.getByRole('button', { name: 'Gerar token' }).click()
  await page.getByRole('button', { name: 'Mostrar' }).click()
  await expect(page.locator('input[value="dph_token_mostrado_uma_vez"]')).toBeVisible()
  await expect(page.getByText('DOCKPILOT_STATUS=success').first()).toBeVisible()

  await page.getByRole('button', { name: 'Variáveis' }).click()
  await expect(page.locator('textarea')).toHaveValue(/API_KEY=segredo-123/)
  await page.locator('textarea').fill('API_KEY=novo\nNODE_ENV=production')
  await page.getByRole('button', { name: 'Salvar variáveis' }).click()
  await expect.poll(() => seen.updated?.env).toEqual({ API_KEY: 'novo', NODE_ENV: 'production' })
})

test('nova app: detecta, cria e mostra o webhook', async ({ page }) => {
  const seen = await mock(page)
  await page.goto('/apps/new')
  await page.getByPlaceholder('https://github.com/acme/api.git').fill('https://github.com/acme/loja.git')
  await page.getByRole('button', { name: 'Detectar a stack' }).click()
  await expect(page.getByText('Node.js · porta 3000')).toBeVisible()
  await page.getByRole('button', { name: 'Continuar' }).click()
  await expect(page.locator('input[value="loja"]')).toBeVisible()
  await page.getByPlaceholder('app.exemplo.com').fill('loja.acme.dev')
  await page.getByPlaceholder('NODE_ENV=production', { exact: false }).fill('DATABASE_URL=postgres://db/loja')
  await page.getByRole('button', { name: 'Criar app' }).click()
  await expect(page.getByText('Webhook do repositório')).toBeVisible()
  expect(seen.created).toMatchObject({
    name: 'loja',
    hostId: 'prod',
    repo: { url: 'https://github.com/acme/loja.git', branch: 'main' },
    deploy: { port: 3000, domains: ['loja.acme.dev'] },
    env: { DATABASE_URL: 'postgres://db/loja' },
    autoDeploy: true,
  })
  await page.getByRole('button', { name: 'Mostrar' }).click()
  await expect(page.locator('input[value="whsec_mostrado_uma_vez"]')).toBeVisible()
  await page.getByRole('button', { name: 'Fazer o primeiro deploy' }).click()
  await expect(page).toHaveURL(/\/apps\/app_00000000000000c3\?run=run_00000000000000d4/)
  expect(seen.deployed).toBe('/api/apps/app_00000000000000c3/deploy')
})

test('viewer: só lê, sem botões de escrita e com env mascarado', async ({ page }) => {
  await mock(page, 'viewer')
  await page.goto('/apps')
  await expect(page.getByRole('heading', { name: 'Apps' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Nova app' })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Instalar' })).toHaveCount(0)
  await page.goto(`/apps/${appId}?tab=env`)
  await expect(page.locator('textarea')).toHaveValue(/API_KEY=••••/)
  await expect(page.getByRole('button', { name: 'Deploy agora' })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Salvar variáveis' })).toHaveCount(0)
  // Jobs and their output are visible; starting or changing one is not.
  await page.getByRole('button', { name: 'Tarefas' }).click()
  await expect(page.getByText('$ ./backup.sh')).toBeVisible()
  await expect(page.getByText('saiu com código 2')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Rodar agora' })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Editar' })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Nova tarefa' })).toHaveCount(0)
})

test.describe('tarefas agendadas', () => {
  // The form suggests the browser's time zone for a new job.
  test.use({ timezoneId: 'America/Sao_Paulo' })

  test('lista, roda agora, acompanha o log, cancela, cria e pausa', async ({ page }) => {
    const seen = await mock(page)
    await page.goto(`/apps/${appId}?tab=jobs`)
    const row = page.locator('tr', { hasText: '$ ./backup.sh' })
    await expect(row.getByText('todo dia às 03:00')).toBeVisible()
    await expect(row.getByText('America/Sao_Paulo', { exact: false })).toBeVisible()
    await expect(row.getByText(/^em 5 h/)).toBeVisible()
    await expect(page.getByText('saiu com código 2')).toBeVisible()
    await expect(page.getByText('1 agendamento pulado enquanto rodava')).toBeVisible()

    // Run now: the log follows the execution, which can be cancelled.
    await row.getByRole('button', { name: 'Rodar agora' }).click()
    await expect.poll(() => seen.ranJob).toBe(jobId)
    await expect(page).toHaveURL(new RegExp(`tab=jobs&job=${manualJobRun}`))
    await expect(page.getByText('dump 40%')).toBeVisible()
    await expect(row.getByRole('button', { name: 'Rodar agora' })).toBeDisabled()
    page.once('dialog', (d) => d.accept())
    await page.getByRole('button', { name: 'Cancelar', exact: true }).click()
    await expect.poll(() => seen.cancelledJob).toBe(manualJobRun)
    await expect(page.getByText('cancelada por ana@org.dev').first()).toBeVisible()
    await page.getByRole('button', { name: 'Fechar' }).click()
    await expect(page).not.toHaveURL(/job=/)

    // The scheduled run that failed keeps its output.
    await page.getByRole('button', { name: 'backup', exact: true }).last().click()
    await expect(page.getByText('pg_dump: conexão recusada')).toBeVisible()
    await expect(page.getByText('✖ falhou: saiu com código 2')).toBeVisible()

    // A new job, from a ready-made schedule, in the browser's zone.
    await page.getByRole('button', { name: 'Nova tarefa' }).click()
    await page.getByPlaceholder('backup do banco').fill('limpeza')
    await page.getByRole('button', { name: 'a cada 15 minutos' }).click()
    await expect(page.getByText('→ a cada 15 minutos (America/Sao_Paulo)')).toBeVisible()
    await page.getByPlaceholder('node scripts/limpar-sessoes.js').fill('node scripts/limpar.js')
    await page.getByLabel('Tempo máximo').selectOption('300')
    await page.getByRole('button', { name: 'Salvar tarefa' }).click()
    await expect.poll(() => seen.updated?.jobs).toEqual([
      backup,
      { name: 'limpeza', schedule: '*/15 * * * *', tz: 'America/Sao_Paulo', command: 'node scripts/limpar.js', timeout: 300, enabled: true },
    ])
    await expect(page.locator('tr', { hasText: '$ node scripts/limpar.js' }).getByText('a cada 15 minutos')).toBeVisible()

    // Pausing keeps the job and its id.
    await row.getByRole('button', { name: 'Editar' }).click()
    await page.getByText('Ativa', { exact: true }).click()
    await page.getByRole('button', { name: 'Salvar tarefa' }).click()
    await expect.poll(() => seen.updated?.jobs?.[0]).toEqual({ ...backup, enabled: false })
    await expect(row.getByText('pausada')).toBeVisible()
  })

  test('um cron que o painel recusa mostra o motivo no editor', async ({ page }) => {
    await mock(page)
    await page.route('**/api/apps/*', async (route) => {
      if (route.request().method() !== 'PUT') return route.fallback()
      return route.fulfill({ status: 400, contentType: 'application/json', body: JSON.stringify({ error: 'tarefa x: hora fora de 0–23: 25' }) })
    })
    await page.goto(`/apps/${appId}?tab=jobs`)
    await page.getByRole('button', { name: 'Nova tarefa' }).click()
    await page.getByPlaceholder('backup do banco').fill('x')
    await page.getByPlaceholder('0 3 * * *').fill('0 25 * * *')
    await page.getByPlaceholder('node scripts/limpar-sessoes.js').fill('true')
    await page.getByRole('button', { name: 'Salvar tarefa' }).click()
    await expect(page.getByText('tarefa x: hora fora de 0–23: 25')).toBeVisible()
    await expect(page.getByRole('button', { name: 'Salvar tarefa' })).toBeVisible()
  })
})

test('configuração: comando pré-deploy e caminhos observados', async ({ page }) => {
  const seen = await mock(page, 'admin', { repo: { ...app.repo, path: 'apps/web' } })
  await page.goto(`/apps/${appId}?tab=config`)
  await page.getByLabel('Comando pré-deploy').fill('npm run migrate')
  await page.getByRole('button', { name: 'Usar a pasta da app (apps/web)' }).click()
  const watch = page.getByLabel('Só fazer deploy quando o push mexer em')
  await expect(watch).toHaveValue('apps/web/**')
  await watch.fill('apps/web/**\n!**/*.md')
  await page.getByRole('button', { name: 'Salvar', exact: true }).click()
  await expect.poll(() => seen.updated?.deploy?.preDeployCmd).toBe('npm run migrate')
  expect(seen.updated.repo.watchPaths).toEqual(['apps/web/**', '!**/*.md'])

  await page.getByRole('main').getByRole('button', { name: 'Visão geral' }).click()
  await expect(page.getByText('npm run migrate')).toBeVisible()
  await expect(page.getByText('apps/web/**, !**/*.md')).toBeVisible()
  await expect(page.locator('tr', { hasText: 'dp-web-job-5e6f7a8b' }).getByText('tarefa #7')).toBeVisible()
})

test('variáveis cifradas com outra chave: aviso e regravação', async ({ page }) => {
  const seen = await mock(page, 'admin', { env: undefined, envLocked: true })
  await page.goto(`/apps/${appId}`)
  await expect(page.getByText('cifradas com outra chave do cofre')).toBeVisible()
  await page.getByRole('button', { name: 'Ver variáveis' }).click()
  await expect(page).toHaveURL(/tab=env/)
  await expect(page.getByText('o painel não consegue abri-las')).toBeVisible()
  await page.locator('textarea').fill('API_KEY=nova')
  await page.getByRole('button', { name: 'Salvar variáveis' }).click()
  await expect.poll(() => seen.updated?.env).toEqual({ API_KEY: 'nova' })
  await expect(page.getByText('o painel não consegue abri-las')).toHaveCount(0)
})

test('webhook e CI: entregas, status no commit e guarda pós-deploy', async ({ page }) => {
  const seen = await mock(page)
  await page.goto(`/apps/${appId}?tab=integrations`)
  await expect(page.getByText('Entregas recentes')).toBeVisible()
  await expect(page.getByText('push em feat/x; a app publica main')).toBeVisible()
  await expect(page.getByText('recusado', { exact: true })).toBeVisible()
  await expect(page.getByText('assinatura inválida: confira o segredo do webhook no Git')).toBeVisible()

  await expect(page.getByText('Status no commit e preview no PR')).toBeVisible()
  await expect(page.locator('option', { hasText: 'detectar (GitHub)' })).toHaveCount(1)
  await expect(page.getByText('Commit statuses: write', { exact: false })).toBeVisible()
  await page.getByText('Publicar o deploy no commit e comentar o preview no PR').click()
  await page.getByRole('button', { name: 'Salvar', exact: true }).click()
  await expect.poll(() => seen.updated?.repo).toEqual({ reportStatus: true, provider: '' })
  await expect(page.getByText('o próximo deploy aparece no commit')).toBeVisible()

  // The run behind a delivery opens from the table.
  await page.getByRole('button', { name: '#7' }).click()
  await expect(page).toHaveURL(/run=run_00000000000000a1/)
  await expect(page.getByText('derrubada pela guarda')).toBeVisible()
  await page.getByRole('button', { name: '#6' }).click()
  await expect(page.getByText('Derrubada pela guarda pós-deploy:')).toBeVisible()

  await page.getByRole('button', { name: 'Configuração' }).click()
  await page.getByLabel('Guarda pós-deploy').selectOption('-1')
  await page.getByRole('button', { name: 'Salvar', exact: true }).click()
  await expect.poll(() => seen.updated?.deploy?.watchSeconds).toBe(-1)
})

test('deploys: feed com filtro e página da execução', async ({ page }) => {
  await mock(page)
  await page.goto('/deploys')
  await expect(page.getByRole('heading', { name: 'Deploys' })).toBeVisible()
  await expect(page.getByRole('link', { name: 'web #7' })).toBeVisible()
  await page.getByRole('button', { name: 'Falhas' }).click()
  await expect(page.getByText('Nada neste filtro.')).toBeVisible()
  await page.getByRole('button', { name: 'Todos' }).click()
  await page.getByRole('link', { name: 'web #6' }).click()
  await expect(page).toHaveURL(/\/runs\/run_00000000000000a0/)
  await expect(page.getByText('✔ Build (41s)')).toBeVisible()
})

test('configuração alterada: aplicar sem build', async ({ page }) => {
  const seen = await mock(page, 'admin', { configAt: later })
  await page.goto(`/apps/${appId}`)
  await expect(page.getByText('A configuração mudou depois da release #7')).toBeVisible()
  await page.getByRole('button', { name: 'Aplicar agora' }).click()
  await expect.poll(() => seen.applied).toBe(appId)
  await expect(page).toHaveURL(new RegExp(`run=${appliedRunId}`))
  // While the run goes, the notice follows it instead of offering a second one.
  await expect(page.getByText('Aplicando a configuração nova')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Aplicar agora' })).toHaveCount(0)
  await page.getByRole('button', { name: 'Acompanhar' }).click()
  await expect(page).toHaveURL(new RegExp(`run=${appliedRunId}`))
})

test('promoção entre ambientes: trazer da staging e levar para lá', async ({ page }) => {
  const seen = await mock(page, 'admin', {}, { apps: [staging] })
  await page.goto(`/apps/${appId}`)
  // Production takes the release staging has in the air, without a build.
  await page.getByRole('button', { name: 'Promover de outra app…' }).click()
  await expect(page.getByLabel('Da app')).toHaveValue(stagingId)
  await expect(page.getByText('web-staging #3 · commit a1b2c3d → web')).toBeVisible()
  await page.getByRole('button', { name: 'Promover', exact: true }).click()
  await expect.poll(() => seen.promoted).toEqual({ target: appId, runId: stagingRunId })
  await expect(page).toHaveURL(new RegExp(`/apps/${appId}\\?run=${promotedRunId}`))
  await expect(page.getByRole('link', { name: 'web-staging #3' })).toBeVisible()

  // And the other way: release #7 of web goes to staging.
  await page.locator('tr', { hasText: 'feat: checkout novo' }).getByRole('button', { name: 'Promover…' }).click()
  await expect(page.getByLabel('Para a app')).toHaveValue(stagingId)
  await page.getByRole('button', { name: 'Promover', exact: true }).click()
  await expect.poll(() => seen.promoted).toEqual({ target: stagingId, runId })
  await expect(page).toHaveURL(new RegExp(`/apps/${stagingId}\\?run=${pushedRunId}`))
  await expect(page.getByRole('heading', { name: 'web-staging' })).toBeVisible()
  await expect(page.getByRole('link', { name: 'web #7' })).toBeVisible()
  await expect(page.getByText('Promover a #7')).toHaveCount(0)
})

test('disponibilidade: queda, histórico, certificado e verificar agora', async ({ page }) => {
  const seen = await mock(page, 'admin', { uptime: { state: 'down', since: uptimeDown.since, percent: 61.54 } }, { uptime: uptimeDown })
  await page.goto('/apps')
  await expect(page.getByText('0 no ar · 1 fora do ar')).toBeVisible()
  const card = page.locator(`a[href="/apps/${appId}"]`).first()
  await expect(card.getByText('fora do ar', { exact: true })).toBeVisible()
  await card.click()

  await expect(page.getByText('Disponibilidade · 24 h')).toBeVisible()
  await expect(page.getByText(/^fora do ar há \d+ min$/)).toBeVisible()
  await expect(page.getByText('61,5%')).toBeVisible()
  await expect(page.getByText('HTTP 502 Bad Gateway').first()).toBeVisible()
  await expect(page.getByText('em andamento', { exact: true })).toBeVisible()
  await expect(page.getByText('fora por 10 min')).toBeVisible()
  await expect(page.getByText(/vence em 10 dias/)).toBeVisible()
  await expect(page.locator('[data-state="partial"]')).toHaveCount(1)
  await expect(page.locator('[data-state="down"]')).toHaveCount(1)

  await page.getByRole('button', { name: 'Verificar agora' }).click()
  await expect.poll(() => seen.checked).toBe(true)
  await expect(page.getByText(/^no ar há \d+ s$/)).toBeVisible()
  await expect(page.getByText('87 ms')).toBeVisible()
  await expect(page.getByText('em andamento', { exact: true })).toHaveCount(0)
})

test('proteção de acesso: senha gerada, IPs liberados e troca de senha', async ({ page }) => {
  const seen = await mock(page)
  await page.goto(`/apps/${appId}?tab=config`)
  await page.getByLabel('Senha').selectOption('all')
  await page.getByLabel('Usuário').fill('time')
  await page.getByLabel('IPs liberados').fill('203.0.113.7\n10.0.0.0/8')
  await page.getByRole('button', { name: 'Salvar', exact: true }).click()
  await expect.poll(() => seen.updated?.access).toEqual({ password: 'all', user: 'time', allowIps: ['203.0.113.7', '10.0.0.0/8'] })

  await expect(page.getByText('senha no app e nos previews · 2 IPs ou faixas liberadas')).toBeVisible()
  await page.getByRole('button', { name: 'Mostrar a senha' }).click()
  await expect.poll(() => seen.revealed).toBe(true)
  await page.getByRole('button', { name: 'Mostrar', exact: true }).click()
  await expect(page.locator('input[value="Xk7pQ2mN9rT4vW8yB3cD6fG5"]')).toBeVisible()

  page.once('dialog', (d) => d.accept())
  await page.getByRole('button', { name: 'Gerar outra senha' }).click()
  await expect.poll(() => seen.rotated).toBe(true)
  await expect(page.locator('input[value="Nv4sEnhaGer4daPel0Painel"]')).toBeVisible()
  await expect(page.getByText('A senha nova passa a valer quando você aplicar a configuração')).toBeVisible()
  await expect(page.getByText('A configuração mudou depois da release #7')).toBeVisible()
})

test('viewer: vê disponibilidade e proteção, sem verificar nem ver a senha', async ({ page }) => {
  await mock(page, 'viewer', { access: { password: 'previews', user: 'qa' }, hasAccessPassword: true }, { uptime: uptimeDown, apps: [staging] })
  await page.goto(`/apps/${appId}`)
  await expect(page.getByText('Disponibilidade · 24 h')).toBeVisible()
  await expect(page.getByText('HTTP 502 Bad Gateway').first()).toBeVisible()
  await expect(page.getByRole('button', { name: 'Verificar agora' })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Promover de outra app…' })).toHaveCount(0)
  await page.getByRole('button', { name: 'Configuração' }).click()
  await expect(page.getByText('senha nos previews', { exact: true })).toBeVisible()
  await expect(page.getByText('Só operadores veem a senha.')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Mostrar a senha' })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Gerar outra senha' })).toHaveCount(0)
})
