import { expect, test, type Page } from '@playwright/test'
import AxeBuilder from '@axe-core/playwright'
import fs from 'node:fs'
import path from 'node:path'

const shots = '/opt/cursor/artifacts/screenshots'

const lojaCompose = `version: "3.8"
services:
  web:
    image: nginx:1.27
    deploy:
      replicas: 2
      placement:
        constraints:
          - node.hostname == manager
`

async function mockApi(page: Page, opts?: { anonymous?: boolean }) {
  const stackRevs: { id: string; project: string; at: string; actor: string; action: string; compose: string; kind: string }[] = []
  let gitEnabled = true
  let ciApproved = false
  let previewRemoved = false
  let ciRolledBack = false
  let deliveryMode = 'both'
  const gitStatus = () => ({
    enabled: gitEnabled,
    pollSeconds: 300,
    webhookConfigured: true,
    stacks: [{ stack: 'api', repoUrl: 'https://github.com/acme/api.git', branch: 'main', mode: 'approval', enabled: true, pending: true, pendingDiff: '--- aplicado\n+image: api:2\n', credentialSet: true }],
    history: [{ at: new Date().toISOString(), stack: 'api', status: 'pending', trigger: 'webhook' }],
  })
  await page.route('**/*', async (route) => {
    const url = new URL(route.request().url())
    const p = url.pathname
    if (!p.startsWith('/api/')) return route.continue()
    const method = route.request().method()
    const json = (data: unknown, status = 200) =>
      route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) })

    if (p.endsWith('/auth/config')) return json({ enabled: true })
    if (p.endsWith('/auth/sso')) return json({ enabled: true, issuer: 'https://login.example.com', clientId: 'dockpilot', mode: 'hmac' })
    if (p.endsWith('/auth/login') && method === 'POST') {
      return json({ user: { id: 'admin', email: 'ana@org.dev', name: 'Ana Costa', role: 'admin', orgId: 'default' } })
    }
    if (p.endsWith('/auth/me')) {
      if (opts?.anonymous) return json({ user: null })
      return json({ user: { id: 'admin', email: 'ana@org.dev', name: 'Ana Costa', role: 'admin', orgId: 'default' } })
    }
    if (p.endsWith('/auth/logout')) return json({ ok: true })
    if (p === '/api/delivery') {
      if (method === 'PUT') deliveryMode = route.request().postDataJSON().mode
      return json({ mode: deliveryMode, source: method === 'PUT' ? 'saved' : 'auto', locked: false, apps: 2, pipelines: 1, updatedBy: method === 'PUT' ? 'ana@org.dev' : undefined })
    }
    if (p.endsWith('/hosts')) {
      return json({ defaultHost: 'prod', hosts: [
        { id: 'prod', label: 'Produção', dockerHost: '', kind: 'docker', detectedKind: 'docker', status: 'online', detail: 'Docker sem Swarm ativo.', capabilities: ['containers', 'compose', 'imagens'] },
        { id: 'swarm', label: 'Swarm local', dockerHost: '', kind: 'swarm', detectedKind: 'swarm', role: 'manager', status: 'online', detail: 'Docker com Swarm ativo. Este nó é manager.', capabilities: ['containers', 'swarm'] },
        { id: 'worker', label: 'Worker', dockerHost: '', kind: 'swarm', detectedKind: 'swarm', role: 'worker', status: 'online', detail: 'Este nó é worker: a gestão do Swarm fica no manager.' },
        { id: 'kind', label: 'Kind', dockerHost: '', kind: 'kubernetes', detectedKind: 'kubernetes', status: 'online', detail: 'Contexto kind-dockpilot descoberto no kubeconfig.' },
        { id: 'old', label: 'Cluster antigo', dockerHost: '', kind: 'kubernetes', detectedKind: 'kubernetes', status: 'offline', detail: 'Falha de conexão: connection refused' },
      ] })
    }
    if (p.endsWith('/swarm/discovery') || p.endsWith('/swarm/discovery/scan')) {
      const node = (id: string, hostname: string, role: string, agent: string, hostId?: string) => ({
        id, hostname, role, leader: id === 'n1', state: 'ready', availability: 'active', engine: '27.3.1', cpus: 4, memoryBytes: 8 * 1024 ** 3, tasks: 2, agent, hostId,
      })
      return json({
        enabled: true, manager: true, managerHost: 'swarm', service: 'dockpilot_agent', serviceFound: true, keyed: true, lastScan: new Date().toISOString(),
        nodes: [node('n1', 'manager', 'manager', 'self', 'swarm'), node('n2', 'worker', 'worker', 'online', 'worker'), node('n3', 'worker-sem-agente', 'worker', 'missing')],
      })
    }
    if (p.endsWith('/swarm/nodes')) return json({ nodes: [{ id: 'n1', hostname: 'manager', role: 'manager', state: 'ready', leader: true }] })
    if (p.endsWith('/swarm/services')) return json({ services: [{ id: 's1', name: 'web', image: 'nginx:1.27', replicas: 2, running: 2, stack: 'loja' }] })
    if (p.endsWith('/swarm/stacks') && method === 'POST') {
      const b = route.request().postDataJSON()
      if (!b.force && /manager-x/.test(b.compose)) {
        return json({ error: 'as tarefas ficariam pendentes', code: 'placement', problems: [{ service: 'web', constraints: ['node.hostname == manager-x'], reason: 'nenhum node atende node.hostname == manager-x (nodes: manager, worker, worker-sem-agente)' }] }, 422)
      }
      const rev = { id: `r${stackRevs.length + 1}`, project: b.name, at: new Date().toISOString(), actor: 'ana@org.dev', action: 'deploy', compose: b.compose, kind: 'swarm' }
      stackRevs.unshift(rev)
      return json({ output: 'Updating service loja_web', revision: rev })
    }
    if (p.endsWith('/swarm/stacks/loja/compose')) {
      if (stackRevs.length) return json({ stack: 'loja', compose: stackRevs[0].compose, source: 'dockpilot', revision: stackRevs[0], services: ['web'] })
      return json({ stack: 'loja', compose: lojaCompose, source: 'generated', services: ['web'], notes: ['Compose escrito a partir dos serviços rodando: confira antes de subir.'] })
    }
    if (p.endsWith('/swarm/stacks/loja/revisions')) return json({ revisions: stackRevs })
    if (p.endsWith('/swarm/stacks/loja/rollback')) {
      const b = route.request().postDataJSON()
      const old = stackRevs.find((r) => r.id === b.revisionId)!
      const rev = { ...old, id: `r${stackRevs.length + 1}`, at: new Date().toISOString(), action: 'rollback' }
      stackRevs.unshift(rev)
      return json({ output: 'Updating service loja_web', revision: rev })
    }
    if (p.endsWith('/swarm/stacks')) return json({ stacks: [{ name: 'loja', services: ['loja_web'] }] })
    if (p.endsWith('/k8s/namespaces')) return json({ namespaces: [{ name: 'default', status: 'Active' }, { name: 'app', status: 'Active' }] })
    if (p.endsWith('/k8s/workloads')) return json({ workloads: [{ kind: 'Deployment', namespace: 'app', name: 'api', replicas: 2, ready: 2, image: 'ghcr.io/acme/api:1.4.0' }] })
    if (p.endsWith('/k8s/pods')) return json({ pods: [{ namespace: 'app', name: 'api-0', phase: 'Running', restarts: 0, ready: '1/1' }] })
    if (p.endsWith('/k8s/broke')) return json({ problems: [{ namespace: 'app', pod: 'worker', reason: 'CrashLoopBackOff', severity: 'critical' }] })
    if (p.endsWith('/k8s/services')) return json({ services: [] })
    if (p.endsWith('/executive')) {
      return json({
        totalCritical: 1, totalWarning: 2, stacksCritical: 0, securityCritical: 1,
        hosts: [{ id: 'prod', label: 'Produção', online: true, critical: 1, warning: 2, stacksCritical: 0, diskReclaimGB: 1.2 }],
        topProblems: [{ containerId: 'abc', name: 'api', reason: 'crash loop (5+ reinícios)' }],
        recentAlerts: [{ title: 'api reiniciando', containerName: 'api' }],
      })
    }
    if (p.endsWith('/system/info')) return json({ info: { NCPU: 8, MemTotal: 16e9, Containers: 12, Images: 20 } })
    if (p.endsWith('/system/security') || p.endsWith('/system/security/all')) {
      return json({ securityScore: 72, criticalCount: 1, warningCount: 3, latestTagCount: 2, findings: [
        { severity: 'critical', name: 'api', category: 'privileged', detail: 'container privilegiado', containerId: 'abc' },
      ] })
    }
    if (p.endsWith('/system/problems') && method === 'GET') {
      return json([{ containerId: 'abc', name: 'api', severity: 'critical', state: 'restarting', exitCode: 1, restartCount: 8, reason: 'crash loop (5+ reinícios)' }])
    }
    if (p.endsWith('/system/problems/resolve')) return json({ ok: true, resolved: [] })
    if (p.endsWith('/system/problems/resolved')) return json({ resolved: [] })
    if (p.endsWith('/system/readonly')) return json({ readOnly: false })
    if (p.endsWith('/system/safe-prune')) return json({ danglingImages: [], unusedVolumes: [], stoppedOldContainers: [], estimatedReclaimBytes: 0 })
    if (p.endsWith('/system/df')) return json({})
    if (p.endsWith('/triage')) {
      return json({
        suggestion: 'rollback', previousTag: '1.3.0', runningTag: '1.4.0',
        suggestionReason: 'O ship 1.4.0 entrou há pouco e a saúde piorou. Volte para 1.3.0.',
        story: 'Último ship 1.4.0 (antes: 1.3.0), projeto api. Sinais agora: 1 crítico(s), 0 aviso(s), 8 restart(s). O que fazer: rollback para 1.3.0.',
        health: 'unhealthy', restartCount: 8, oomKilled: false, criticalCount: 1, warningCount: 0,
        lastShip: { at: '2026-10-30T18:00:00Z', tag: '1.4.0' },
        problems: [{ containerId: 'abc', name: 'api', reason: 'crash loop (5+ reinícios)' }],
        incidents: [{ startMs: Date.now() - 60_000, endMs: Date.now(), containers: ['api'], entryCount: 12, sampleLines: ['api: panic: nil pointer'] }],
      })
    }
    if (p.endsWith('/stacks') || p.endsWith('/stacks/all')) {
      return json([{ hostId: 'prod', project: 'api', severity: 'warning', running: 2, total: 3, critical: 1, services: [] }])
    }
    if (p.endsWith('/containers/stats/live')) return json([])
    if (p.includes('/containers/') && p.endsWith('/investigate')) {
      return json({
        hostLabel: 'Produção',
        diagnosis: { name: 'api', state: 'restarting', exitCode: 1, restartCount: 8, severity: 'critical', findings: ['crash loop'], errorLines: ['panic: nil pointer'], recommendation: 'Rollback para 1.3.0' },
        metricHistory: [{ cpuPct: 20, memPct: 40 }, { cpuPct: 80, memPct: 70 }],
        security: [],
        inspect: { State: { Status: 'restarting' } },
      })
    }
    if (p.endsWith('/containers/')) {
      return json([{ id: 'abc', name: 'api', image: 'ghcr.io/acme/api:1.4.0', status: 'Up', state: 'running', created: Date.now() / 1000, ports: [], labels: {} }])
    }
    if (p.includes('/logs/search')) return json({ entries: [{ id: 1, containerName: 'api', message: 'panic: nil pointer', severity: 'critical', timestampMs: Date.now(), stream: 'stderr' }] })
    if (p.includes('/logs/incidents/retention') || p.endsWith('/logs/retention')) return json({ days: 60, maxDays: 60 })
    if (p.includes('/logs/incidents')) return json({ incidents: [] })
    if (p.endsWith('/history/alerts')) return json([{ title: 'api reiniciando', containerName: 'api', at: new Date().toISOString() }])
    if (p.endsWith('/images/')) return json([])
    if (p.endsWith('/volumes/')) return json([])
    if (p.endsWith('/networks/')) return json([])
    if (p.includes('/metrics/')) return json([])
    if (p.endsWith('/orgs')) return json({ orgs: [{ id: 'default', name: 'Cooperativa', slug: 'default' }] })
    if (p.endsWith('/users') && method === 'GET') {
      return json({ users: [
        { id: 'admin', email: 'ana@org.dev', name: 'Ana Costa', role: 'admin', source: 'env' },
        { id: 'u2', email: 'ops@org.dev', name: 'Equipe Ops', role: 'operator', source: 'directory' },
      ] })
    }
    if (p.endsWith('/teams')) return json({ teams: [{ id: 't1', name: 'Plataforma', orgId: 'default' }], memberships: [] })
    if (p.endsWith('/audit')) return json({ events: [{ at: new Date().toISOString(), actor: 'ana@org.dev', action: 'POST /api/stacks/rollback', status: 200 }] })
    if (p.endsWith('/insights/cost')) return json({ usdPerDay: 1.2, note: 'estimativa', items: [{ name: 'api', usdPerDay: 1.2, cpuCores: 1, memGB: 2 }] })
    if (p.endsWith('/api-keys') && method === 'GET') {
      return json({ keys: [{ id: 'k1', name: 'Claude', prefix: 'dp_live_ab12', role: 'admin', userId: 'admin' }] })
    }
    if (p.endsWith('/api-keys') && method === 'POST') {
      return json({ token: 'dp_live_secret_once', key: { id: 'k2', prefix: 'dp_live_secr' } })
    }
    if (p.includes('/api-keys/') && method === 'DELETE') return json({ ok: true })
    if (p.endsWith('/deploy/presets')) return json({ dockerHost: '', presets: [] })
    if (p === '/api/gitops' && method === 'PUT') {
      gitEnabled = false
      return json(gitStatus())
    }
    if (p === '/api/gitops') return json(gitStatus())
    if (p === '/api/secrets/scan') return json({ findings: [{ line: 4, key: 'PASSWORD', suggestion: 'Grave no cofre e troque por ${PASSWORD}.' }] })
    if (p === '/api/secrets' && method === 'PUT') {
      return json({ secret: { id: 's2', stack: 'api', name: 'db', kind: 'env', target: 'DB_PASSWORD' } })
    }
    if (p === '/api/secrets') return json({ secrets: [{ id: 's1', stack: 'api', name: 'db', kind: 'env', target: 'DB_PASSWORD' }] })
    if (p.endsWith('/updates/check')) return json({ items: [{ container: 'api', image: 'ghcr.io/acme/api:1.4.0', current: 'sha256:old', latest: 'sha256:new', outdated: true }] })
    if (p.endsWith('/updates/apply')) return json({ result: { status: 'updated', detail: 'aplicado' } })
    if (p.endsWith('/updates/policy')) return json({ mode: 'auto', intervalSeconds: 3600, notify: true })
    if (p === '/api/updates') return json({ policy: { mode: 'approval', intervalSeconds: 0 }, history: [], items: [{ container: 'api', image: 'ghcr.io/acme/api:1.4.0', current: 'sha256:old', latest: 'sha256:new', outdated: true }] })
    if (p === '/api/sessions' && method === 'POST') {
      return json({ token: 'dp_live_guest_once', session: { id: 'g1', name: 'Lia Costa', role: 'operator', stacks: ['api'], hosts: ['prod'], expiresAt: new Date().toISOString() } })
    }
    if (p.includes('/sessions/') && p.endsWith('/timeline')) {
      return json({ events: [{ at: new Date().toISOString(), action: 'guest invite Lia Costa', detail: 'key:g1' }] })
    }
    if (p === '/api/sessions') return json({ sessions: [] })
    if (p === '/api/templates') {
      return json({ templates: [
        { id: 'postgres', name: 'Postgres', summary: 'PostgreSQL 16 com volume.', vars: [{ key: 'POSTGRES_USER', label: 'Usuário', default: 'app' }, { key: 'POSTGRES_PASSWORD', label: 'Senha', secret: true }] },
        { id: 'redis', name: 'Redis', summary: 'Redis 7 com senha.', vars: [] },
        { id: 'nginx-ssl', name: 'Nginx + SSL', summary: "Nginx com Let's Encrypt.", vars: [] },
        { id: 'n8n', name: 'n8n', summary: 'Automação.', vars: [] },
        { id: 'mysql', name: 'MySQL', summary: 'MySQL 8.', vars: [] },
        { id: 'mongodb', name: 'MongoDB', summary: 'MongoDB 7.', vars: [] },
        { id: 'traefik', name: 'Traefik', summary: 'Proxy com ACME.', vars: [] },
        { id: 'grafana-prometheus', name: 'Grafana + Prometheus', summary: 'Métricas.', vars: [] },
      ] })
    }
    if (p.endsWith('/auth/identity')) return json({ providers: [{ id: 'google', name: 'Google' }, { id: 'entra', name: 'Microsoft Entra' }, { id: 'keycloak', name: 'Keycloak' }, { id: 'ldap', name: 'LDAP / Active Directory' }], ldap: false, mfa: ['totp', 'passkey'] })
    if (p.endsWith('/observability')) return json({ metricsPath: '/metrics', otel: false, grafana: 'docs/grafana/dockpilot.json', sample: '# TYPE dockpilot_hosts gauge\ndockpilot_hosts 3\n' })
    if (p === '/api/agents' && method === 'POST') return json({ token: 'enroll_once', agent: { id: 'ag_1', name: 'filial-sp' } })
    if (p.endsWith('/agents/revoke')) return json({ ok: true })
    if (p === '/api/agents') return json({ agents: [{ id: 'ag_1', name: 'filial-sp', online: true, revoked: false }] })
    if (p.endsWith('/notify/rules') && method === 'PUT') return json({ rules: [{ event: 'deploy', minSeverity: 'critical', channels: ['slack', 'pagerduty'] }] })
    if (p.endsWith('/notify/preview')) return json({ channels: ['slack', 'pagerduty'], limited: true })
    if (p.endsWith('/notify/rules')) return json({ rules: [], channels: ['slack', 'teams', 'telegram', 'discord', 'email', 'webhook', 'pagerduty'] })
    if (p.endsWith('/compose/preview')) return json({ services: [{ name: 'api', image: 'ghcr.io/acme/api:1.4.0', ports: ['8080:80'], env: [] }], yaml: 'services:\n  api:\n    image: ghcr.io/acme/api:1.4.0\n' })
    if (p.endsWith('/compose/render')) return json({ yaml: 'services:\n  api:\n    image: ghcr.io/acme/api:1.5.0\n' })
    if (p.endsWith('/files')) return json({ entries: [{ name: 'config.yml', path: '/app/config.yml', dir: false, size: 12 }, { name: 'data', path: '/app/data', dir: true, size: 4096 }] })
    if (p === '/api/reports' && method === 'POST') {
      return json({ id: 'r1', markdown: '# Relatório de atendimento\n\n**Dockpilot**\n\ncrash loop' })
    }
    if (p.startsWith('/api/cicd/')) {
      const t = (min: number) => new Date(Date.now() - min * 60_000).toISOString()
      const steps = (live: boolean) => [
        { name: 'checkout', kind: 'checkout', status: 'success', startedAt: t(3), finishedAt: t(2.9) },
        { name: 'testes', kind: 'run', status: 'success', startedAt: t(2.9), finishedAt: t(2), exitCode: 0 },
        { name: 'imagem', kind: 'build', status: 'success', startedAt: t(2), finishedAt: t(1), detail: 'ghcr.io/acme/loja:9f1c2ab' },
        { name: 'produção', kind: 'deploy', status: live ? 'running' : 'pending', startedAt: live ? t(0.5) : undefined },
      ]
      const run = (status: string, extra: Record<string, unknown> = {}) => ({
        id: 'run_1', number: 12, pipelineId: 'pipe_1', pipelineName: 'loja-web', repoId: 'repo_1', ref: 'main', refType: 'branch',
        commit: '9f1c2ab7d0e4c8b1a2f3e4d5c6b7a8f9e0d1c2b3', commitMessage: 'Checkout com Pix', author: 'Ana Costa', trigger: 'webhook',
        status, steps: steps(status === 'running'), images: ['ghcr.io/acme/loja:9f1c2ab'], createdAt: t(3), startedAt: t(3), hostId: 'prod', ...extra,
      })
      const history = [
        run('waiting_approval'),
        { ...run('success'), id: 'run_0', number: 11, commitMessage: 'Corrige frete', commit: 'a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0', durationSeconds: 94, finishedAt: t(40), createdAt: t(42) },
        { ...run('rolled_back'), id: 'run_x', number: 10, commitMessage: 'Atualiza dependências', durationSeconds: 131, createdAt: t(300), error: 'health check: loja-web reiniciou 3 vezes' },
      ]
      const pipeline = {
        id: 'pipe_1', orgId: 'default', name: 'loja-web', repoId: 'repo_1', enabled: true, hostId: 'prod', branches: ['main', 'release/*'], tags: 'v*',
        pullRequests: true, previews: true, previewBaseUrl: 'https://preview.acme.dev', previewTtlHours: 168,
        pollSeconds: 0, configPath: '.dockpilot.yml', requireApproval: true, autoRollback: true, reportStatus: true, notify: true,
        secretsFrom: 'ci-loja-web', createdAt: t(9000), updatedAt: t(60), repoName: 'acme/loja', repoUrl: 'https://github.com/acme/loja.git', lastRun: history[0],
      }
      const repo = {
        id: 'repo_1', orgId: 'default', name: 'acme/loja', url: 'https://github.com/acme/loja.git', provider: 'github', defaultBranch: 'main',
        credentialSet: true, credentialKind: 'token', credentialEncrypted: true, webhookPath: '/api/cicd/webhook/repo_1', webhookSecretSet: true,
        createdAt: t(9000), updatedAt: t(60), lastFetchAt: t(2),
      }
      if (p === '/api/cicd/overview') {
        return json({ repos: 1, pipelines: 1, running: 0, queued: 0, waitingApproval: 1, runs24h: 9, success24h: 7, failed24h: 1, successRate: 0.875, avgDurationSeconds: 102, deploys24h: 6, recent: history })
      }
      if (p === '/api/cicd/previews') {
        return json([
          {
            id: 'prv_58', orgId: 'default', pipelineId: 'pipe_1', pipelineName: 'loja-web', repoId: 'repo_1', pr: 58, title: 'Checkout em 1 clique',
            author: 'Ana Costa', baseRef: 'main', type: 'compose', target: 'loja-web-pr-58', commit: pipeline.lastRun.commit, runId: 'run_1',
            status: previewRemoved ? 'removed' : 'active', urls: previewRemoved ? undefined : ['web → https://preview.acme.dev:32790'],
            createdAt: t(190), updatedAt: t(25), removedAt: previewRemoved ? t(0) : undefined, removedReason: previewRemoved ? 'removido manualmente' : undefined,
          },
        ])
      }
      if (p === '/api/cicd/previews/prv_58' && route.request().method() === 'DELETE') {
        previewRemoved = true
        return json({ id: 'prv_58', status: 'removed' })
      }
      const dora = (overall: string) => ({
        deploys: 18, failedDeploys: 1, deploysPerDay: 0.6, deploysPerWeek: 4.2, leadTimeP50Seconds: 5400, leadTimeP90Seconds: 20_000, leadTimeSamples: 17,
        changeFailureRate: 0.055, recoveryP50Seconds: 140, recoveries: 1, unrecovered: 0,
        frequencyLevel: 'high', leadTimeLevel: 'elite', failureLevel: 'high', recoveryLevel: 'elite', overall,
      })
      const entry = (id: string, n: number, commit: string, message: string, healthy = true, trigger = 'webhook') => ({
        runId: id, number: n, commit, ref: 'main', message, author: 'Ana Costa', trigger, image: `ghcr.io/acme/loja:${commit.slice(0, 7)}`,
        at: t(n === 11 ? 40 : 300), healthy, status: healthy ? 'success' : 'rolled_back',
      })
      if (p === '/api/cicd/metrics') {
        const series = Array.from({ length: 30 }, (_, i) => ({ day: new Date(Date.now() - (29 - i) * 86_400_000).toISOString().slice(0, 10), runs: i % 3 + 1, failed: i === 20 ? 1 : 0, deploys: i % 2, failedDeploys: i === 20 ? 1 : 0 }))
        return json({
          days: Number(url.searchParams.get('days') || 30), since: t(43_200), pipelineId: url.searchParams.get('pipeline') || undefined, runs: 41, successRate: 0.9,
          durationP50Seconds: 102, durationP95Seconds: 188, queueP50Seconds: 3, queueP95Seconds: 21, dora: dora('high'), previous: { ...dora('medium'), deploys: 11, leadTimeP50Seconds: 9000 }, series,
          pipelines: [{ pipelineId: 'pipe_1', pipelineName: 'loja-web', runs: 41, success: 37, failed: 3, cancelled: 0, rolledBack: 1, successRate: 0.9, durationP50Seconds: 102, durationP95Seconds: 188, deploys: 18, leadTimeP50Seconds: 5400, changeFailureRate: 0.055, lastStatus: 'success', lastRunId: 'run_0' }],
          slowSteps: [{ pipelineName: 'loja-web', step: 'imagem', kind: 'build', runs: 40, failures: 0, avgSeconds: 51, p95Seconds: 80 }],
          failingSteps: [{ pipelineName: 'loja-web', step: 'testes', kind: 'run', runs: 41, failures: 2, avgSeconds: 44, p95Seconds: 60 }],
          flaky: [{ pipelineId: 'pipe_1', pipelineName: 'loja-web', commit: 'a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0', ref: 'main', attempts: 2, failures: 1, failedSteps: ['testes'], lastRunId: 'run_0' }],
          levels: { elite: 'várias vezes por dia', high: 'entre uma vez por dia e uma por semana', medium: 'entre uma vez por semana e uma por mês', low: 'menos de uma vez por mês' },
        })
      }
      if (p === '/api/cicd/environments') {
        const current = entry('run_0', 11, 'a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0', 'Corrige frete')
        const previous = { ...entry('run_9', 9, 'c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0c1d2', 'Cupom no carrinho'), at: t(2000) }
        return json([{
          key: 'prod/compose/loja-web', pipelineId: 'pipe_1', pipelineName: 'loja-web', hostId: 'prod', type: 'compose', target: 'loja-web', status: 'healthy',
          current, previous, lastAttempt: current, history: [current, entry('run_x', 10, '9f1c2ab7d0e4c8b1a2f3e4d5c6b7a8f9e0d1c2b3', 'Atualiza dependências', false), previous], deploys30d: 18,
        }])
      }
      if (p === '/api/cicd/pipelines/pipe_1/rollback') {
        ciRolledBack = true
        return json({ run: { ...run('queued'), id: 'run_rb', number: 13, trigger: 'rollback' }, to: entry('run_9', 9, 'c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0c1d2', 'Cupom no carrinho'), reason: 'volta para a versão anterior' })
      }
      if (p === '/api/cicd/schedules') {
        return json([{
          id: 'sch_noturno', cron: '0 3 * * *', ref: 'main', timezone: 'America/Sao_Paulo', enabled: true, description: 'Suíte completa toda noite', vars: { SUITE: 'full' },
          lastRunAt: t(600), lastRunId: 'run_0', createdAt: t(9000), pipelineId: 'pipe_1', pipelineName: 'loja-web', human: 'todo dia às 03:00 (America/Sao_Paulo)',
          next: [new Date(Date.now() + 3_600_000 * 7).toISOString(), new Date(Date.now() + 3_600_000 * 31).toISOString()], lastStatus: 'success',
        }])
      }
      if (p === '/api/cicd/runs/run_rb' && ciRolledBack) return json(run('running', { id: 'run_rb', number: 13, trigger: 'rollback', actor: 'ana@org.dev' }))
      if (p === '/api/cicd/runs/run_rb/log') return json({ text: '', offset: 0, next: 0, size: 0, done: false, status: 'running' })
      if (p === '/api/cicd/runs/run_x') return json({ ...history[2], steps: [...steps(false).slice(0, 3), { name: 'produção', kind: 'deploy', status: 'failed', startedAt: t(298), finishedAt: t(296), error: 'health check falhou' }], finishedAt: t(296) })
      if (p === '/api/cicd/runs/run_x/log') {
        const text = '[14:02:01] ▸ ━━ passo 4/4 · produção (deploy) ━━\nloja-web-1 exited with code 1\nError: Cannot find module \'pix-sdk\'\n[14:04:10] ▸ rollback automático: produção voltou para a106\n'
        return json({ text: url.searchParams.get('offset') === '0' ? text : '', offset: 0, next: text.length, size: text.length, done: true, status: 'rolled_back' })
      }
      if (p === '/api/cicd/runs/run_x/diagnosis') {
        return json({
          runId: 'run_x', number: 10, pipelineId: 'pipe_1', pipelineName: 'loja-web', status: 'rolled_back', failed: true, stepIndex: 3,
          step: { name: 'produção', kind: 'deploy', status: 'failed' }, category: 'saúde',
          summary: 'O deploy subiu, mas o container não ficou saudável e a produção voltou sozinha para a versão anterior.',
          hints: ['Rode a imagem nova localmente e veja por que ela encerra logo ao subir.', 'Confira se a dependência pix-sdk está no package.json.'],
          errorLines: [{ n: 3, text: "Error: Cannot find module 'pix-sdk'" }], tail: [{ n: 2, text: 'loja-web-1 exited with code 1' }, { n: 3, text: "Error: Cannot find module 'pix-sdk'" }],
          flaky: false, lastSuccess: { id: 'run_9', number: 9, commit: 'c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0c1d2', ref: 'main', status: 'success', finishedAt: t(2000) },
          changes: [{ sha: '9f1c2ab7d0e4c8b1a2f3e4d5c6b7a8f9e0d1c2b3', short: '9f1c2ab', author: 'Ana Costa', date: t(310), subject: 'Atualiza dependências' }],
          rolledBack: true, next: ['Corrigir e fazer push: a pipeline roda de novo sozinha.'],
        })
      }
      if (p === '/api/cicd/pipelines') return json([pipeline])
      if (p === '/api/cicd/pipelines/pipe_1') return json(pipeline)
      if (p === '/api/cicd/pipelines/pipe_1/spec') return json({ source: 'repo', path: '.dockpilot.yml', commit: pipeline.lastRun.commit, yaml: 'steps:\n  - name: testes\n    image: node:20-alpine\n    run: npm test\n', errors: [] })
      if (p === '/api/cicd/runs') return json(history)
      if (p === '/api/cicd/runs/run_1/approve') {
        ciApproved = true
        return json(run('running', { approvedBy: 'ana@org.dev' }))
      }
      if (p === '/api/cicd/runs/run_1') return json(ciApproved ? run('running', { approvedBy: 'ana@org.dev' }) : run('waiting_approval'))
      if (p === '/api/cicd/runs/run_1/log') {
        const text = [
          '[14:02:01] ▸ Dockpilot CI/CD · loja-web · execução #12 · gatilho webhook',
          '[14:02:01] ▸ commit 9f1c2ab · Ana Costa · Checkout com Pix',
          '[14:02:02] ▸ ━━ passo 2/4 · testes (run) ━━',
          '> loja@2.3.0 test', ' PASS  src/checkout.test.ts (42 testes)',
          '[14:02:50] ▸ passo testes ok em 48s',
          '[14:02:50] ▸ ━━ passo 3/4 · imagem (build) ━━',
          '#7 naming to ghcr.io/acme/loja:9f1c2ab done',
          '[14:03:40] ▸ ⏸ aguardando aprovação para o deploy',
        ].join('\n') + '\n'
        return json({ text: url.searchParams.get('offset') === '0' ? text : '', offset: 0, next: text.length, size: text.length, done: false, status: 'waiting_approval' })
      }
      if (p === '/api/cicd/repos') return json([repo])
      if (p === '/api/cicd/repos/repo_1/refs') return json([{ name: 'main', type: 'branch', commit: pipeline.lastRun.commit }, { name: 'release/2.3', type: 'branch', commit: 'a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0' }, { name: 'v2.3.0', type: 'tag', commit: 'a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0' }])
      if (p === '/api/cicd/repos/repo_1/commits') {
        return json([
          { sha: '9f1c2ab7d0e4c8b1a2f3e4d5c6b7a8f9e0d1c2b3', short: '9f1c2ab', author: 'Ana Costa', date: t(5), subject: 'Checkout com Pix' },
          { sha: 'a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0', short: 'a1b2c3d', author: 'Rui Lima', date: t(90), subject: 'Corrige frete', parents: ['x', 'y'] },
        ])
      }
      if (p === '/api/cicd/repos/repo_1/tree') return json({ commit: pipeline.lastRun.commit, path: '', entries: [{ name: 'src', path: 'src', type: 'dir' }, { name: '.dockpilot.yml', path: '.dockpilot.yml', type: 'file', size: 412 }, { name: 'Dockerfile', path: 'Dockerfile', type: 'file', size: 220 }] })
      if (p === '/api/cicd/repos/repo_1/file') return json({ commit: pipeline.lastRun.commit, path: '.dockpilot.yml', content: 'steps:\n  - name: testes\n', binary: false, truncated: false, size: 412 })
      if (p === '/api/cicd/example') return json({ yaml: 'steps:\n  - name: testes\n    image: node:20-alpine\n    run: npm test\n' })
      if (p === '/api/cicd/validate') {
        const yaml = String(route.request().postDataJSON()?.yaml || '')
        if (yaml.includes('kubernetes')) {
          return json({ valid: false, errors: ['passo 2 (produção): deploy.type deve ser compose, stack ou service'], issues: [{ line: 8, message: 'passo 2 (produção): deploy.type deve ser compose, stack ou service' }] })
        }
        return json({ valid: true, errors: [], issues: [] })
      }
      if (p === '/api/cicd/repos/repo_1/suggest') {
        return json({
          commit: pipeline.lastRun.commit, name: 'loja', branches: ['main'], detected: ['Node.js (pnpm)', 'Dockerfile', 'docker-compose.yml'],
          notes: ['Para o deploy usar a imagem desta execução, troque a imagem do serviço em docker-compose.yml por ${DOCKPILOT_IMAGE}.'],
          yaml: 'steps:\n  - name: testes\n    image: node:22-alpine\n    run: pnpm test\n\n  - name: imagem\n    build:\n      image: ghcr.io/acme/loja\n\n  - name: produção\n    deploy:\n      type: compose\n',
        })
      }
      return json({})
    }
    // CI/CD
    const now = new Date().toISOString()
    const run = {
      id: 'run_00000000000000a1', appId: 'app_00000000000000a1', app: 'web', orgId: 'default', number: 7, trigger: 'webhook', actor: 'push:ana',
      branch: 'main', commit: 'a1b2c3d4e5f60718293a4b5c6d7e8f9012345678', message: 'feat: checkout novo', status: 'success', url: 'https://web.acme.dev',
      steps: [
        { name: 'checkout', status: 'success', startedAt: now, endedAt: now },
        { name: 'build', status: 'success', startedAt: now, endedAt: now },
        { name: 'deploy', status: 'success', startedAt: now, endedAt: now },
        { name: 'healthcheck', status: 'success', startedAt: now, endedAt: now },
      ],
      createdAt: now, startedAt: now, endedAt: now,
    }
    const app = {
      id: 'app_00000000000000a1', orgId: 'default', name: 'web', hostId: 'prod', repo: { url: 'https://github.com/acme/web.git', branch: 'main' },
      build: { type: 'auto' }, deploy: { port: 3000, domains: ['web.acme.dev'], healthPath: '/health' }, preview: { enabled: true, domain: 'preview.acme.dev' },
      env: { NODE_ENV: 'production' }, autoDeploy: true, createdAt: now, updatedAt: now, nextRun: 8,
      current: { runId: run.id, number: 7, commit: run.commit, url: 'https://web.acme.dev', branch: 'main', at: now },
      previews: { '12': { runId: 'run_00000000000000b2', number: 6, commit: run.commit, url: 'https://pr-12.preview.acme.dev', branch: 'feat/x', title: 'Checkout', at: now } },
      hasCredential: true, hasWebhookSecret: true, hasDeployToken: false, lastRun: run,
    }
    if (p === '/api/apps' && method === 'GET') return json({ apps: [app] })
    if (p === '/api/apps/detect') return json({ plan: { kind: 'node', buildType: 'auto', port: 3000, notes: ['Node 22 com npm ci'] } })
    if (p === '/api/edge') return json({ proxies: [{ hostId: 'prod', settings: { installed: true, https: true, email: 'ops@acme.dev' }, state: 'running', image: 'traefik:v3.6' }] })
    if (p === `/api/apps/${app.id}`) return json({ app, proxy: { installed: true, https: true } })
    if (p === `/api/apps/${app.id}/runs` || p === '/api/runs') return json({ runs: [run] })
    if (p === `/api/apps/${app.id}/containers`) return json({ containers: [{ name: 'dp-web-7', state: 'running', status: 'Up 2 hours (healthy)', image: 'dockpilot/web:7-a1b2c3d', slot: 'main', release: 7 }] })
    if (p === `/api/runs/${run.id}`) return json({ run, active: false })
    if (p === `/api/runs/${run.id}/stream`) {
      const body = `event: run\ndata: ${JSON.stringify(run)}\n\nevent: log\ndata: ${JSON.stringify('▶ Build\n#1 [internal] load build definition\n✔ Build (41s)\n▶ Deploy\n✔ Deploy (3s)\n')}\n\nevent: done\ndata: {"status":"success"}\n\n`
      return route.fulfill({ status: 200, contentType: 'text/event-stream', body })
    }
    return json({})
  })
}

async function shot(page: Page, name: string) {
  fs.mkdirSync(shots, { recursive: true })
  await page.screenshot({ path: path.join(shots, `${name}.png`) })
}

async function useTheme(page: Page, theme: 'light' | 'dark') {
  await page.addInitScript((value) => {
    localStorage.setItem('dockerpilot-theme', value)
  }, theme)
}

// The host a screen needs: the Swarm screens read the manager.
const hostOf: Record<string, string> = { '/swarm': 'swarm', '/swarm/stacks/loja': 'swarm', '/kubernetes': 'kind' }

const tour: [string, string, string][] = [
  ['/', 'Produção', 'dashboard'],
  ['/apps', 'Apps', 'apps'],
  ['/apps/new', 'Nova app', 'app-new'],
  ['/apps/app_00000000000000a1', 'web', 'app-detail'],
  ['/apps/app_00000000000000a1?run=run_00000000000000a1', 'web', 'app-run'],
  ['/deploys', 'Deploys', 'deploys'],
  ['/broke', 'Algo quebrou', 'broke'],
  ['/problems', 'Erros & diagnóstico', 'problems'],
  ['/stacks', 'Stacks', 'stacks'],
  ['/swarm', 'Swarm', 'swarm'],
  ['/swarm/stacks/loja', 'loja', 'swarm-stack'],
  ['/kubernetes', 'Kubernetes', 'kubernetes'],
  ['/security', 'Segurança', 'security'],
  ['/alerts', 'Alertas', 'alerts'],
  ['/metrics', 'Métricas', 'metrics'],
  ['/logs', 'Log Center', 'logs'],
  ['/containers', 'Containers', 'containers'],
  ['/investigate/abc', 'api', 'investigate'],
  ['/images', 'Imagens', 'images'],
  ['/volumes', 'Volumes', 'volumes'],
  ['/networks', 'Redes', 'networks'],
  ['/cleanup', 'Limpeza', 'cleanup'],
  ['/deploy', 'Compose', 'deploy'],
  ['/settings', 'Organização', 'settings'],
  ['/chaves', 'Chaves de API', 'api-keys'],
  ['/gitops', 'GitOps', 'gitops'],
  ['/segredos', 'Segredos', 'secrets'],
  ['/atualizacoes', 'Atualizações', 'updates'],
  ['/acesso', 'Acesso temporário', 'access'],
  ['/templates', 'Templates', 'templates'],
  ['/relatorio', 'Relatório', 'report'],
  ['/identidade', 'Identidade', 'identity'],
  ['/agentes', 'Agentes', 'agents'],
  ['/observabilidade', 'Observabilidade', 'observe'],
  ['/notificacoes', 'Notificações', 'notify'],
  ['/editor', 'Editor', 'editor'],
  ['/arquivos', 'Arquivos', 'files'],
  ['/cicd', 'Pipelines', 'cicd'],
  ['/cicd/runs/run_1', 'loja-web #12', 'cicd-run'],
  ['/cicd/metrics', 'Métricas DORA', 'cicd-metrics'],
  ['/cicd/runs/run_x', 'loja-web #10', 'cicd-diagnosis'],
  ['/cicd/pipelines/pipe_1', 'loja-web', 'cicd-pipeline'],
  ['/git', 'Repositórios', 'git'],
]

test('login e entrada', async ({ page }) => {
  await useTheme(page, 'dark')
  await mockApi(page, { anonymous: true })
  await page.goto('/login')
  await expect(page.getByRole('heading', { name: 'Dockpilot' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Noite' })).toHaveAttribute('aria-pressed', 'true')
  await shot(page, 'login')
  await page.getByRole('button', { name: 'Dia', exact: true }).click()
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'light')
  await shot(page, 'login-dia')
  await page.getByLabel('Email').fill('ana@org.dev')
  await page.getByLabel('Senha').fill('secret-pass')
  await page.getByRole('button', { name: 'Entrar' }).click()
  await expect(page.getByRole('heading', { name: 'Produção' })).toBeVisible()
})

test('entrega: o admin escolhe só as apps e as pipelines somem do painel', async ({ page }) => {
  await mockApi(page)
  await page.goto('/settings#entrega')
  const group = page.getByRole('group', { name: /Qual CI\/CD este painel oferece/ })
  await expect(group).toBeVisible()
  await expect(group.getByRole('radio', { name: /As duas/ })).toBeChecked()
  const nav = page.getByRole('navigation', { name: 'Navegação' })
  await expect(nav.getByRole('link', { name: 'Pipelines', exact: true })).toBeVisible()

  await group.getByText('Apps', { exact: true }).click()
  await expect(group.getByRole('radio', { name: /^Apps/ })).toBeChecked()
  await expect(page.getByRole('note')).toContainText('1 pipeline(s) param de rodar')
  await page.getByRole('button', { name: 'Salvar entrega' }).click()
  await expect(page.getByText('Entrega salva: Apps.')).toBeVisible()
  await expect(nav.getByRole('link', { name: 'Pipelines', exact: true })).toHaveCount(0)
  await expect(nav.getByRole('link', { name: 'Apps', exact: true })).toBeVisible()

  // A bookmark to a screen of the CI/CD that is off explains what happened.
  await page.goto('/cicd')
  await expect(page.getByRole('heading', { name: 'As pipelines estão desligadas neste painel' })).toBeVisible()
  await expect(page.getByRole('link', { name: 'Abrir Apps' })).toBeVisible()
  await page.getByRole('link', { name: 'Escolher a entrega' }).click()
  await expect(page).toHaveURL(/\/settings#entrega$/)
})

test('tema segue o sistema, persiste e troca pela paleta', async ({ page }) => {
  await page.emulateMedia({ colorScheme: 'light' })
  await mockApi(page)
  await page.goto('/')
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'light')
  await page.getByRole('button', { name: 'Noite', exact: true }).click()
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
  await page.reload()
  await expect(page.getByRole('heading', { name: 'Produção' })).toBeVisible()
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
  await page.keyboard.press('Control+K')
  await page.getByLabel('Buscar tela').fill('dia')
  await page.getByRole('option', { name: /Tema Dia/ }).click()
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'light')
  await expect(page.getByRole('button', { name: 'Dia', exact: true })).toHaveAttribute('aria-pressed', 'true')
})

test('telas principais nos dois temas', async ({ page }) => {
  test.setTimeout(240_000)
  await mockApi(page)
  await useTheme(page, 'dark')
  for (const [href, heading, file] of tour) {
    const hostFor = hostOf
    if (hostFor[href]) await page.evaluate((id) => localStorage.setItem('dockerpilot-host', id), hostFor[href])
    await page.goto(href)
    await expect(page.getByRole('heading', { name: heading }).first()).toBeVisible()
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
    await shot(page, file)
  }

  // The cluster: every node, its agent, and opening one switches the host.
  await page.evaluate(() => localStorage.setItem('dockerpilot-host', 'swarm'))
  await page.goto('/swarm')
  await expect(page.getByText('worker-sem-agente')).toBeVisible()
  await expect(page.getByText('sem agente', { exact: true })).toBeVisible()
  await expect(page.getByText('2/3')).toBeVisible()
  await page.getByRole('button', { name: 'Procurar nodes agora' }).click()
  await page.getByRole('button', { name: 'Abrir', exact: true }).click()
  await expect(page.getByRole('heading', { name: 'Containers' })).toBeVisible()
  expect(await page.evaluate(() => localStorage.getItem('dockerpilot-host'))).toBe('worker')

  await page.goto('/chaves')
  await page.getByRole('button', { name: 'Gerar chave' }).click()
  await expect(page.getByText('dp_live_secret_once')).toBeVisible()

  await page.goto('/cicd')
  await expect(page.getByRole('heading', { name: 'Previews de pull request' })).toBeVisible()
  await expect(page.getByRole('link', { name: /preview\.acme\.dev:32790/ })).toHaveAttribute('href', 'https://preview.acme.dev:32790')
  page.once('dialog', (d) => d.accept())
  await page.getByRole('button', { name: 'Remover' }).click()
  await expect(page.getByText('Nenhum preview no ar')).toBeVisible()
  await page.getByRole('button', { name: /Mostrar 1 removido/ }).click()
  await expect(page.getByText(/removido manualmente/)).toBeVisible()
  await expect(page.getByRole('heading', { name: 'Entrega · últimos 30 dias' })).toBeVisible()
  await expect(page.getByText('Suíte completa toda noite')).toBeVisible()
  await page.getByRole('button', { name: 'Voltar versão' }).click()
  await page.getByRole('button', { name: 'Voltar para #9' }).click()
  await expect(page).toHaveURL(/\/cicd\/runs\/run_rb$/)
  await page.goto('/cicd/metrics')
  await expect(page.getByRole('heading', { name: 'Métricas DORA' })).toBeVisible()
  await expect(page.getByText('1 falha(s) em 2')).toBeVisible()
  await page.goto('/cicd/runs/run_x')
  await expect(page.getByText('Diagnóstico', { exact: true })).toBeVisible()
  await expect(page.getByText('produção preservada')).toBeVisible()
  await expect(page.getByText('Atualiza dependências').first()).toBeVisible()

  await page.goto('/cicd/runs/run_1')
  await expect(page.getByText('passo testes ok em 48s')).toBeVisible()
  await page.getByRole('button', { name: 'Aprovar deploy' }).click()
  await expect(page.getByText('rodando').first()).toBeVisible()
  await page.goto('/cicd/pipelines/pipe_1')
  await page.getByRole('tab', { name: 'Passos' }).click()
  await page.getByRole('button', { name: 'Usar exemplo' }).click()
  await expect(page.getByText(/YAML válido · 1 passo/)).toBeVisible()
  await page.getByRole('button', { name: 'Gerar a partir do repositório' }).click()
  await expect(page.getByText('Node.js (pnpm)')).toBeVisible()
  await expect(page.getByLabel('Passos da pipeline').getByText('ghcr.io/acme/loja')).toBeVisible()
  await expect(page.getByText(/YAML válido · 3 passos/)).toBeVisible()
  // Typing a wrong deploy type underlines its line and lists it.
  await page.locator('.cm-line', { hasText: 'type: compose' }).click()
  await page.keyboard.press('End')
  for (let i = 0; i < 'compose'.length; i++) await page.keyboard.press('Backspace')
  await page.keyboard.type('kubernetes')
  await expect(page.getByRole('button', { name: 'linha 8' })).toBeVisible()
  await expect(page.locator('.cm-lintRange-error')).toHaveCount(1)
  await shot(page, 'cicd-editor')
  await page.goto('/git')
  await page.getByRole('tab', { name: 'Arquivos' }).click()
  await page.getByRole('button', { name: /\.dockpilot\.yml/ }).click()
  await expect(page.locator('pre').filter({ hasText: 'name: testes' })).toBeVisible()
  await page.getByRole('button', { name: 'Conectar repositório' }).click()
  await expect(page.getByRole('dialog', { name: 'Conectar repositório' })).toBeVisible()
  await page.getByLabel('URL do repositório').fill('git@github.com:acme/api.git')
  await expect(page.getByLabel('Chave SSH privada (deploy key)')).toBeVisible()
  await shot(page, 'git-connect')

  await page.goto('/gitops')
  await page.getByRole('button', { name: 'Desativar GitOps' }).click()
  await expect(page.getByText('desativado')).toBeVisible()
  await page.goto('/segredos')
  await page.getByLabel('Valor').fill('super-secret-value')
  await page.getByRole('button', { name: 'Guardar segredo' }).click()
  await expect(page.getByText('DB_PASSWORD').first()).toBeVisible()
  await expect(page.getByText('super-secret-value')).toHaveCount(0)
  await page.goto('/acesso')
  await page.getByRole('button', { name: 'Gerar acesso' }).click()
  await expect(page.getByText('dp_live_guest_once')).toBeVisible()
  await page.goto('/templates')
  await page.getByRole('button', { name: /Postgres/ }).click()
  await expect(page.getByLabel('Senha')).toBeVisible()
  await page.goto('/atualizacoes')
  await page.getByRole('button', { name: 'Atualizar' }).click()
  await expect(page.getByText(/updated/)).toBeVisible()
  await page.goto('/relatorio')
  await page.getByRole('button', { name: 'Gerar relatório' }).click()
  await expect(page.locator('pre').filter({ hasText: 'Dockpilot' })).toBeVisible()

  await page.routeWebSocket(/terminal\/ws/, (ws) => { ws.onMessage(() => {}) })
  await page.goto('/containers')
  await page.getByRole('button', { name: 'Ações do container' }).click()
  await page.getByRole('menuitem', { name: 'Terminal' }).click()
  await expect(page.getByText('comandos entram na auditoria')).toBeVisible()
  await shot(page, 'terminal')

  await page.evaluate(() => localStorage.setItem('dockerpilot-host', 'old'))
  await page.goto('/')
  await expect(page.getByLabel('Ambiente')).toHaveValue('old')
  await expect(page.getByText('Falha de conexão: connection refused')).toBeVisible()
  await shot(page, 'ambiente')
  await page.evaluate(() => localStorage.setItem('dockerpilot-host', 'prod'))

  await page.goto('/problems')
  await page.getByRole('button', { name: 'Marcar resolvido', exact: true }).click()
  await expect(page.getByRole('heading', { name: 'Erros & diagnóstico' })).toBeVisible()

  await page.keyboard.press('Control+K')
  await expect(page.getByRole('dialog', { name: 'Paleta de comandos' })).toBeVisible()
  await page.getByLabel('Buscar tela').fill('quebrou')
  await shot(page, 'command-palette')
  await page.getByRole('option', { name: /Algo quebrou/ }).click()
  await expect(page.getByRole('heading', { name: 'Algo quebrou' })).toBeVisible()
  await expect(page.locator('.badge-critical', { hasText: 'rollback para 1.3.0' })).toBeVisible()

  await useTheme(page, 'light')
  await page.evaluate(() => localStorage.setItem('dockerpilot-host', 'prod'))
  for (const [href, heading, file] of tour) {
    const hostFor = hostOf
    if (hostFor[href]) await page.evaluate((id) => localStorage.setItem('dockerpilot-host', id), hostFor[href])
    await page.goto(href)
    await expect(page.getByRole('heading', { name: heading }).first()).toBeVisible()
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'light')
    await shot(page, `${file}-dia`)
  }
  await page.evaluate(() => localStorage.setItem('dockerpilot-host', 'worker'))
  await page.goto('/')
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'light')
  await expect(page.getByText('Este nó é worker: a gestão do Swarm fica no manager.')).toBeVisible()
  await shot(page, 'ambiente-dia')
  await page.evaluate(() => localStorage.setItem('dockerpilot-host', 'prod'))
  await page.goto('/containers')
  await page.getByRole('button', { name: 'Ações do container' }).click()
  await page.getByRole('menuitem', { name: 'Terminal' }).click()
  await expect(page.getByText('comandos entram na auditoria')).toBeVisible()
  await shot(page, 'terminal-dia')
  await page.keyboard.press('Control+K')
  await page.getByLabel('Buscar tela').fill('noite')
  await expect(page.getByRole('option', { name: /Tema Noite/ })).toBeVisible()
  await shot(page, 'command-palette-dia')
})

// Every screen, in both themes, without serious or critical axe violations.
for (const theme of ['dark', 'light'] as const) {
  test(`acessibilidade: telas no tema ${theme === 'dark' ? 'Noite' : 'Dia'}`, async ({ page }) => {
    test.setTimeout(300_000)
    await mockApi(page)
    await useTheme(page, theme)
    const found: { screen: string; id: string; impact: string; help: string; targets: string[] }[] = []
    await page.goto('/')
    for (const [href, heading, file] of tour) {
      const hostFor = hostOf
      await page.evaluate((id) => localStorage.setItem('dockerpilot-host', id), hostFor[href] || 'prod')
      await page.goto(href)
      await expect(page.getByRole('heading', { name: heading }).first()).toBeVisible()
      await page.waitForTimeout(300)
      // One title per screen: it names the tab and is where focus lands after navigating.
      const h1 = await page.locator('main h1').count()
      if (h1 !== 1) found.push({ screen: file, id: 'one-h1', impact: 'serious', help: `a tela tem ${h1} h1`, targets: [] })
      else expect(await page.title()).toMatch(/· Dockpilot$/)
      const res = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa']).analyze()
      for (const v of res.violations) {
        if (v.impact !== 'serious' && v.impact !== 'critical') continue
        found.push({ screen: file, id: v.id, impact: v.impact, help: v.help, targets: v.nodes.slice(0, 4).map((n) => n.target.join(' ') + (n.failureSummary ? ` :: ${n.failureSummary.split('\n').slice(1, 2).join('')}` : '')) })
      }
    }
    if (process.env.A11Y_REPORT) fs.writeFileSync(`${process.env.A11Y_REPORT}-${theme}.json`, JSON.stringify(found, null, 2))
    expect(found, found.map((f) => `${f.screen}: ${f.id} (${f.impact}) ${f.help}\n    ${f.targets.join('\n    ')}`).join('\n')).toEqual([])
  })
}

test('acessibilidade: login, paleta, modal e teclado', async ({ page }) => {
  test.setTimeout(120_000)
  const axe = async (where: string) => {
    const res = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa']).analyze()
    const bad = res.violations.filter((v) => v.impact === 'serious' || v.impact === 'critical')
    expect(bad.map((v) => `${where}: ${v.id} ${v.nodes.map((n) => n.target.join(' ')).slice(0, 3).join(' | ')}`)).toEqual([])
  }

  await mockApi(page, { anonymous: true })
  for (const theme of ['light', 'dark'] as const) {
    await useTheme(page, theme)
    await page.goto('/login')
    await expect(page.getByRole('button', { name: 'Entrar' })).toBeVisible()
    await axe(`login ${theme}`)
  }
  await page.unrouteAll({ behavior: 'ignoreErrors' })
  await mockApi(page)
  await page.goto('/')
  await expect(page.getByRole('heading', { name: 'Produção' }).first()).toBeVisible()

  // The first Tab reaches the skip link, which jumps past the menu.
  await page.keyboard.press('Tab')
  const skip = page.getByRole('link', { name: 'Pular para o conteúdo' })
  await expect(skip).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(page.locator('main')).toBeFocused()

  // The palette: focus starts in the search, arrows mark the option, Escape closes and returns focus.
  await page.keyboard.press('Control+k')
  const search = page.getByRole('combobox', { name: 'Buscar tela' })
  await expect(search).toBeFocused()
  await search.fill('contain')
  await expect(page.getByRole('option', { name: /Containers/ }).first()).toHaveAttribute('aria-selected', 'true')
  await axe('paleta')
  await page.keyboard.press('Enter')
  await expect(page).toHaveURL(/\/containers$/)
  // After navigating, focus is on the new page title and the tab is named after it.
  await expect(page.getByRole('heading', { level: 1, name: 'Containers' })).toBeFocused()
  await expect(page).toHaveTitle('Containers · Dockpilot')

  // A modal keeps Tab inside and gives focus back to the button that opened it.
  await page.goto('/git')
  const open = page.getByRole('button', { name: 'Conectar repositório' }).first()
  await open.click()
  const dialog = page.getByRole('dialog', { name: 'Conectar repositório' })
  await expect(dialog).toBeVisible()
  await axe('modal')
  for (let i = 0; i < 25; i++) {
    await page.keyboard.press('Tab')
    expect(await dialog.evaluate((d) => d.contains(document.activeElement))).toBe(true)
  }
  await page.keyboard.press('Escape')
  await expect(dialog).toHaveCount(0)
  await expect(open).toBeFocused()
})

test('acessibilidade: menu do celular pelo teclado', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await mockApi(page)
  await page.goto('/')
  await expect(page.getByRole('heading', { name: 'Produção' }).first()).toBeVisible()
  // Closed, the drawer's links are out of Tab: thirty Tabs never land in it.
  for (let i = 0; i < 30; i++) {
    await page.keyboard.press('Tab')
    expect(await page.evaluate(() => !!document.activeElement?.closest('aside[aria-label="Menu"]'))).toBe(false)
  }
  const toggle = page.getByRole('button', { name: 'Abrir menu' })
  await toggle.click()
  const menu = page.getByRole('dialog', { name: 'Menu' })
  await expect(menu).toBeVisible()
  expect(await menu.evaluate((m) => m.contains(document.activeElement))).toBe(true)
  const res = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa']).analyze()
  expect(res.violations.filter((v) => v.impact === 'serious' || v.impact === 'critical').map((v) => v.id)).toEqual([])
  await page.keyboard.press('Escape')
  // It slides out and turns inert; focus goes back to the button that opened it.
  await expect(page.locator('div:has(> aside[aria-label="Menu"])')).toHaveAttribute('inert', '')
  await expect(page.getByRole('button', { name: 'Abrir menu' })).toBeFocused()
  // Choosing a screen closes the menu and puts focus on the new page title.
  await page.getByRole('button', { name: 'Abrir menu' }).click()
  await menu.getByRole('link', { name: 'Containers', exact: true }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Containers' })).toBeFocused()
})

test('swarm: editar uma stack vinda de fora, node errado, versões', async ({ page }) => {
  test.setTimeout(120_000)
  await mockApi(page)
  await useTheme(page, 'dark')
  await page.goto('/')
  await page.evaluate(() => localStorage.setItem('dockerpilot-host', 'swarm'))
  await page.goto('/swarm')
  await page.getByRole('link', { name: 'Editar loja' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'loja' })).toBeVisible()
  await expect(page.getByText('vinda de fora do Dockpilot')).toBeVisible()
  await expect(page.getByText('Compose escrito a partir dos serviços rodando: confira')).toBeVisible()
  await expect(page.getByText('node.hostname == worker-sem-agente')).toBeVisible()

  // A node typed wrong: the deploy says which service and offers to go anyway.
  const editor = page.getByRole('textbox', { name: 'Compose da stack loja' })
  await editor.click()
  await page.keyboard.press('ControlOrMeta+A')
  await page.keyboard.insertText(lojaCompose.replace('== manager', '== manager-x'))
  await expect(page.getByText('Mudanças ainda não subidas.')).toBeVisible()
  await page.getByRole('button', { name: 'Atualizar stack' }).click()
  const alert = page.getByRole('alert').filter({ hasText: 'Nenhum node disponível atende o placement' })
  await expect(alert).toContainText('web')
  await expect(alert).toContainText('manager-x')
  await shot(page, 'swarm-stack-placement')
  const axe = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa']).analyze()
  expect(axe.violations.filter((v) => v.impact === 'serious' || v.impact === 'critical').map((v) => `${v.id}: ${v.nodes.map((n) => n.target.join(' ')).join(', ')}`)).toEqual([])
  await alert.getByRole('button', { name: 'Subir mesmo assim' }).click()
  await expect(page.getByRole('status').filter({ hasText: 'Stack atualizada' })).toBeVisible()
  await expect(page.getByText('Mudanças ainda não subidas.')).toBeHidden()

  // A second version, then back to the first.
  await editor.click()
  await page.keyboard.press('ControlOrMeta+A')
  await page.keyboard.insertText(lojaCompose.replace('replicas: 2', 'replicas: 3'))
  await page.getByRole('button', { name: 'Atualizar stack' }).click()
  await expect(page.getByRole('status').filter({ hasText: 'Stack atualizada' })).toBeVisible()
  await expect(page.getByText('no ar')).toHaveCount(1)
  page.once('dialog', (d) => d.accept())
  await page.getByRole('button', { name: 'Voltar para esta' }).first().click()
  await expect(page.getByRole('status').filter({ hasText: 'Versão restaurada' })).toBeVisible()
  await expect(page.getByText('volta de versão')).toBeVisible()
  await shot(page, 'swarm-stack')
})

