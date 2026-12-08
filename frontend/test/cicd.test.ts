import assert from 'node:assert/strict'
import test from 'node:test'
import {
  accessSummary,
  barState,
  barsPercent,
  configPending,
  cronPresets,
  describeCron,
  duration,
  elapsed,
  formatEnv,
  formatPercent,
  imageRepo,
  isDone,
  monitorGap,
  parseEnv,
  promoteTargets,
  repoKey,
  repoName,
  shortSha,
  slotLabel,
  splitList,
  statusBadge,
  stepLabel,
  triggerLabel,
  until,
  uptimeBadge,
  uptimeBars,
} from '../src/lib/cicd.ts'

test('variáveis CHAVE=valor', () => {
  const { env, error } = parseEnv('# comentário\nDATABASE_URL=postgres://u:p@db/app?x=1\n\nexport NODE_ENV=production\nQUOTED="a b"\nEMPTY=\n')
  assert.equal(error, undefined)
  assert.deepEqual(env, { DATABASE_URL: 'postgres://u:p@db/app?x=1', NODE_ENV: 'production', QUOTED: 'a b', EMPTY: '' })
  assert.match(parseEnv('SEM_IGUAL').error || '', /linha 1/)
  assert.match(parseEnv('OK=1\n1BAD=2').error || '', /linha 2/)
  assert.equal(formatEnv({ B: '2', A: '1' }), 'A=1\nB=2')
  assert.equal(formatEnv(undefined), '')
})

test('nome a partir do repositório', () => {
  assert.equal(repoName('https://github.com/acme/My_API.git'), 'my-api')
  assert.equal(repoName('git@github.com:acme/web.git'), 'web')
  assert.equal(repoName('https://gitlab.com/group/sub/app/'), 'app')
})

test('listas, estados e durações', () => {
  assert.deepEqual(splitList('a.com, b.com\n c.com'), ['a.com', 'b.com', 'c.com'])
  assert.equal(shortSha('a1b2c3d4e5f6'), 'a1b2c3d')
  assert.equal(statusBadge('failed'), 'badge-critical')
  assert.equal(statusBadge('running'), 'badge-brand')
  assert.ok(isDone('cancelled') && !isDone('queued'))
  assert.equal(duration('2026-01-01T00:00:00Z', '2026-01-01T00:01:05Z'), '1m 05s')
  assert.equal(duration('2026-01-01T00:00:00Z', '2026-01-01T00:00:09Z'), '9s')
  assert.equal(duration(undefined), '')
})

test('agendamentos em palavras', () => {
  const cases: [string, string][] = [
    ['* * * * *', 'a cada minuto'],
    ['*/15 * * * *', 'a cada 15 minutos'],
    ['0 * * * *', 'de hora em hora'],
    ['@hourly', 'de hora em hora'],
    ['30 * * * *', 'de hora em hora, no minuto 30'],
    ['0 */6 * * *', 'a cada 6 horas'],
    ['0 3 * * *', 'todo dia às 03:00'],
    ['@daily', 'todo dia às 00:00'],
    ['  15   4 * * * ', 'todo dia às 04:15'],
    ['0 9 * * 1-5', 'de segunda a sexta às 09:00'],
    ['0 9 * * MON-FRI', 'de segunda a sexta às 09:00'],
    ['0 4 * * 0', 'todo domingo às 04:00'],
    ['0 4 * * 7', 'todo domingo às 04:00'],
    ['@weekly', 'todo domingo às 00:00'],
    ['0 8 * * 1', 'toda segunda às 08:00'],
    ['0 8 * * 1,3,5', 'toda segunda, quarta e sexta às 08:00'],
    ['0 2 1 * *', 'todo dia 1º do mês às 02:00'],
    ['0 2 15 * *', 'todo dia 15 do mês às 02:00'],
    ['@yearly', 'todo 1º de janeiro às 00:00'],
    ['0 0 1 6 *', ''],
    ['0 9 1 * 1', ''],
    ['bobagem', ''],
  ]
  for (const [spec, want] of cases) assert.equal(describeCron(spec), want, spec)
  for (const [spec, label] of cronPresets) assert.equal(describeCron(spec), label, spec)
})

test('onde roda cada container', () => {
  assert.equal(slotLabel('main'), 'produção')
  assert.equal(slotLabel(''), 'produção')
  assert.equal(slotLabel('pr-12'), 'PR #12')
  assert.equal(slotLabel('job'), 'tarefa')
  assert.equal(slotLabel('predeploy'), 'pré-deploy')
})

test('quanto falta para a próxima execução', () => {
  const now = Date.parse('2026-12-07T10:00:00Z')
  const at = (secs: number) => new Date(now + secs * 1000).toISOString()
  assert.equal(until(undefined, now), '')
  assert.equal(until(at(-30), now), 'agora')
  assert.equal(until(at(20), now), 'em menos de 1 min')
  assert.equal(until(at(5 * 60), now), 'em 5 min')
  assert.equal(until(at(2 * 3600 + 30 * 60), now), 'em 2 h 30 min')
  assert.equal(until(at(3 * 3600), now), 'em 3 h')
  assert.equal(until(at(3600 + 59 * 60 + 50), now), 'em 2 h')
  assert.equal(until(at(14 * 3600 + 20 * 60), now), 'em 14 h')
  assert.equal(until(at(3 * 86400), now), 'em 3 d')
})

test('configuração pendente depois da release no ar', () => {
  const current = { runId: 'run_1', number: 1, at: '2026-12-07T10:00:00Z' }
  assert.equal(configPending({ configAt: '2026-12-07T10:05:00Z', current }), true)
  assert.equal(configPending({ configAt: '2026-12-07T09:59:00Z', current }), false)
  assert.equal(configPending({ configAt: '2026-12-07T10:05:00Z' }), false)
  assert.equal(configPending({ current }), false)
  assert.equal(triggerLabel.config, 'configuração')
  assert.equal(triggerLabel.promote, 'promoção')
  assert.equal(stepLabel.promote, 'Promoção')
})

test('repositórios de imagem e de código', () => {
  assert.equal(imageRepo('nginx:1.27'), 'nginx')
  assert.equal(imageRepo('docker.io/library/nginx@sha256:' + 'a'.repeat(64)), 'nginx')
  assert.equal(imageRepo('registry.acme.dev:5000/web:2'), 'registry.acme.dev:5000/web')
  assert.equal(imageRepo('ghcr.io/library/nginx'), 'ghcr.io/library/nginx')
  assert.equal(repoKey('https://github.com/Acme/API.git'), 'github.com/acme/api')
  assert.equal(repoKey('git@github.com:acme/api.git'), 'github.com/acme/api')
  assert.equal(repoKey('ssh://git@github.com/acme/api'), 'github.com/acme/api')
  assert.equal(repoKey(''), '')
})

test('para onde uma release pode ser promovida', () => {
  type A = Parameters<typeof promoteTargets>[1]
  const app = (id: string, type: string, src: string): A =>
    ({ id, build: type === 'image' ? { type, image: src } : { type }, repo: type === 'image' ? {} : { url: src } }) as A
  const staging = app('stg', 'dockerfile', 'https://github.com/acme/api.git')
  const apps = [
    staging,
    app('prod', 'auto', 'git@github.com:acme/api.git'),
    app('other', 'dockerfile', 'https://github.com/acme/other.git'),
    app('stack', 'compose', 'https://github.com/acme/api.git'),
    app('img', 'image', 'nginx:1.27'),
    app('img2', 'image', 'docker.io/library/nginx:1.28'),
    app('edge', 'image', 'httpd:2.4'),
    app('blank', 'dockerfile', ''),
  ]
  assert.deepEqual(promoteTargets(apps, staging).map((a) => a.id), ['prod'])
  assert.deepEqual(promoteTargets(apps, apps[4]).map((a) => a.id), ['img2'])
  assert.deepEqual(promoteTargets(apps, apps[3]), [])
  assert.deepEqual(promoteTargets(apps, apps[7]), [])
})

test('disponibilidade em barras e números', () => {
  const now = Date.parse('2026-12-07T12:00:00Z')
  const bars = uptimeBars(
    [
      { at: '2026-12-06T11:55:00Z', up: 9, down: 0, sumMs: 900 }, // more than 24 h ago
      { at: '2026-12-06T12:00:00Z', up: 1, down: 0, sumMs: 100 },
      { at: '2026-12-07T11:30:00Z', up: 2, down: 1, sumMs: 60 },
      { at: '2026-12-07T11:55:00Z', up: 0, down: 3, sumMs: 0 },
    ],
    now,
  )
  assert.equal(bars.length, 48)
  assert.deepEqual([bars[0].up, bars[0].avgMs, barState(bars[0])], [1, 100, 'up'])
  assert.deepEqual([bars[47].up, bars[47].down, bars[47].avgMs, barState(bars[47])], [2, 4, 30, 'partial'])
  assert.equal(barState(bars[20]), 'none')
  assert.equal(barState({ at: 0, up: 0, down: 2, avgMs: 0 }), 'down')
  assert.equal(formatPercent(-1), '—')
  assert.equal(formatPercent(100), '100%')
  assert.equal(formatPercent(99.95), '99,95%')
  assert.equal(formatPercent(87.5), '87,5%')
  assert.equal(uptimeBadge('down'), 'badge-critical')
  assert.equal(uptimeBadge('pending'), 'badge-neutral')
})

test('proteção de acesso em palavras', () => {
  assert.equal(accessSummary(undefined), '')
  assert.equal(accessSummary({ password: 'previews' }), 'senha nos previews')
  assert.equal(accessSummary({ password: 'all', allowIps: ['10.0.0.0/8', '203.0.113.7'] }), 'senha no app e nos previews · 2 IPs ou faixas liberadas')
  assert.equal(accessSummary({ allowIps: ['203.0.113.7'] }), '1 IP ou faixa liberada')
})

test('quanto tempo e por que o monitor não olha', () => {
  assert.equal(elapsed(40_000), '40 s')
  assert.equal(elapsed(3 * 60_000 + 20_000), '3 min')
  assert.equal(elapsed(125 * 60_000), '2 h 5 min')
  assert.equal(elapsed(2 * 3600_000), '2 h')
  assert.equal(elapsed(28 * 3600_000), '1 d 4 h')
  assert.equal(barsPercent([]), -1)
  assert.equal(barsPercent([{ at: 0, up: 1999, down: 1, avgMs: 0 }]), 99.95)
  const current = { runId: 'run_1', number: 1, at: '2026-12-07T10:00:00Z', url: 'https://web.acme.dev' }
  const app = { current, stopped: false, deploy: { domains: ['web.acme.dev'] } }
  assert.equal(monitorGap(app, true), '')
  assert.match(monitorGap({ ...app, deploy: {} }, true), /domínio/)
  assert.match(monitorGap(app, false), /desligado neste painel/)
  assert.match(monitorGap({ ...app, deploy: { ...app.deploy, uptimeOff: true } }, true), /Desligado nesta app/)
  assert.match(monitorGap({ ...app, stopped: true }, true), /parada/)
  assert.match(monitorGap({ ...app, current: undefined }, true), /primeiro deploy/)
  assert.match(monitorGap({ ...app, current: { ...current, url: '' } }, true), /aplique a configuração/)
})
