// Presentation helpers shared by the CI/CD pages. No browser globals at import
// time, so the Node test runner can load this file.
import type { AccessSpec, App, UptimeBucket } from '../api/cicd'

export const statusLabel: Record<string, string> = {
  pending: 'pendente',
  queued: 'na fila',
  running: 'rodando',
  success: 'sucesso',
  failed: 'falhou',
  cancelled: 'cancelado',
  skipped: 'pulado',
}

export function statusBadge(status?: string): string {
  switch (status) {
    case 'success':
      return 'badge-ok'
    case 'failed':
      return 'badge-critical'
    case 'running':
    case 'queued':
      return 'badge-brand'
    case 'cancelled':
      return 'badge-warning'
    default:
      return 'badge-neutral'
  }
}

export const triggerLabel: Record<string, string> = {
  manual: 'manual',
  webhook: 'push',
  hook: 'deploy hook',
  rollback: 'rollback',
  mcp: 'MCP',
  preview: 'preview',
  config: 'configuração',
  promote: 'promoção',
}

export const stepLabel: Record<string, string> = {
  checkout: 'Checkout',
  guard: 'Verificação do compose',
  build: 'Build',
  test: 'Testes',
  scan: 'Scan de CVEs',
  pull: 'Pull da imagem',
  release: 'Imagem da release',
  promote: 'Promoção',
  predeploy: 'Pré-deploy',
  deploy: 'Deploy',
  healthcheck: 'Healthcheck',
  cleanup: 'Limpeza',
}

export const kindLabel: Record<string, string> = {
  compose: 'Docker Compose',
  dockerfile: 'Dockerfile',
  node: 'Node.js',
  'node-static': 'Node.js (site estático)',
  go: 'Go',
  python: 'Python',
  static: 'Site estático',
  image: 'Imagem pronta',
}

/** Where a container of the app belongs: production, a preview, a job running now. */
export function slotLabel(slot?: string) {
  if (!slot || slot === 'main') return 'produção'
  if (slot === 'job') return 'tarefa'
  if (slot === 'predeploy') return 'pré-deploy'
  const pr = /^pr-(\d+)$/.exec(slot)
  return pr ? `PR #${pr[1]}` : slot
}

/** Ready-made schedules for the job form. */
export const cronPresets: [string, string][] = [
  ['*/5 * * * *', 'a cada 5 minutos'],
  ['*/15 * * * *', 'a cada 15 minutos'],
  ['0 * * * *', 'de hora em hora'],
  ['0 3 * * *', 'todo dia às 03:00'],
  ['0 9 * * 1-5', 'de segunda a sexta às 09:00'],
  ['0 4 * * 0', 'todo domingo às 04:00'],
  ['0 2 1 * *', 'todo dia 1º do mês às 02:00'],
]

const cronMacros: Record<string, string> = {
  '@yearly': '0 0 1 1 *',
  '@annually': '0 0 1 1 *',
  '@monthly': '0 0 1 * *',
  '@weekly': '0 0 * * 0',
  '@daily': '0 0 * * *',
  '@midnight': '0 0 * * *',
  '@hourly': '0 * * * *',
}

const weekdays = ['domingo', 'segunda', 'terça', 'quarta', 'quinta', 'sexta', 'sábado']
const weekdayNames: Record<string, number> = { sun: 0, mon: 1, tue: 2, wed: 3, thu: 4, fri: 5, sat: 6 }

function cronDay(v: string): number | null {
  const named = weekdayNames[v.toLowerCase()]
  if (named !== undefined) return named
  if (!/^[0-7]$/.test(v)) return null
  return Number(v) % 7
}

/** A cron expression in words, for the common shapes; '' when it is not one of them. */
export function describeCron(spec: string): string {
  let s = spec.trim().replace(/\s+/g, ' ')
  s = cronMacros[s.toLowerCase()] || s
  const f = s.split(' ')
  if (f.length !== 5) return ''
  const [min, hour, dom, mon, dow] = f
  const num = (v: string) => /^\d{1,2}$/.test(v)
  const at = () => `${hour.padStart(2, '0')}:${min.padStart(2, '0')}`
  if (mon !== '*') {
    if (num(min) && num(hour) && dom === '1' && mon === '1' && dow === '*') return `todo 1º de janeiro às ${at()}`
    return ''
  }
  if (hour === '*' && dom === '*' && dow === '*') {
    if (min === '*') return 'a cada minuto'
    const every = /^\*\/(\d{1,2})$/.exec(min)
    if (every) return every[1] === '1' ? 'a cada minuto' : `a cada ${every[1]} minutos`
    if (min === '0') return 'de hora em hora'
    if (num(min)) return `de hora em hora, no minuto ${min}`
    return ''
  }
  if (!num(min)) return ''
  const everyHours = /^\*\/(\d{1,2})$/.exec(hour)
  if (everyHours && dom === '*' && dow === '*') return `a cada ${everyHours[1]} horas`
  if (!num(hour)) return ''
  if (dom === '*' && dow === '*') return `todo dia às ${at()}`
  if (dom === '*') {
    const range = /^(\w+)-(\w+)$/.exec(dow)
    if (range) {
      const a = cronDay(range[1])
      const b = cronDay(range[2])
      if (a === 1 && b === 5) return `de segunda a sexta às ${at()}`
      if (a !== null && b !== null) return `de ${weekdays[a]} a ${weekdays[b]} às ${at()}`
      return ''
    }
    const days = dow.split(',').map(cronDay)
    if (days.some((d) => d === null)) return ''
    const names = days.map((d) => weekdays[d as number])
    const plural = names.length > 1
    const list = plural ? `${names.slice(0, -1).join(', ')} e ${names[names.length - 1]}` : names[0]
    // "todo domingo", "todo sábado", "toda segunda"
    const article = !plural && (days[0] === 0 || days[0] === 6) ? 'todo' : 'toda'
    return `${article} ${list} às ${at()}`
  }
  if (dow === '*' && num(dom)) return `todo dia ${dom === '1' ? '1º' : dom} do mês às ${at()}`
  return ''
}

export function isDone(status?: string) {
  return status === 'success' || status === 'failed' || status === 'cancelled' || status === 'skipped'
}

export function shortSha(sha?: string) {
  return sha ? sha.slice(0, 7) : ''
}

export function ago(iso?: string) {
  if (!iso) return ''
  const s = Math.max(0, Math.round((Date.now() - new Date(iso).getTime()) / 1000))
  if (s < 60) return `${s}s atrás`
  if (s < 3600) return `${Math.floor(s / 60)} min atrás`
  if (s < 86400) return `${Math.floor(s / 3600)} h atrás`
  return `${Math.floor(s / 86400)} d atrás`
}

/** How long until a moment ahead: "em 5 min", "em 2 h 30 min", "em 3 d". */
export function until(iso?: string, now = Date.now()) {
  if (!iso) return ''
  const s = Math.round((new Date(iso).getTime() - now) / 1000)
  if (s < 60) return s <= 0 ? 'agora' : 'em menos de 1 min'
  if (s < 3600) return `em ${Math.round(s / 60)} min`
  if (s < 86400) {
    let h = Math.floor(s / 3600)
    let m = Math.round((s % 3600) / 60)
    if (m === 60) {
      h++
      m = 0
    }
    return h >= 10 || m === 0 ? `em ${h} h` : `em ${h} h ${m} min`
  }
  return `em ${Math.round(s / 86400)} d`
}

export function duration(start?: string, end?: string) {
  if (!start) return ''
  const ms = (end ? new Date(end).getTime() : Date.now()) - new Date(start).getTime()
  const s = Math.max(0, Math.round(ms / 1000))
  if (s < 60) return `${s}s`
  return `${Math.floor(s / 60)}m ${String(s % 60).padStart(2, '0')}s`
}

/** KEY=VALUE lines ⇄ map. Lines starting with # and blank lines are ignored. */
export function parseEnv(text: string): { env: Record<string, string>; error?: string } {
  const env: Record<string, string> = {}
  const lines = text.split('\n')
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i].trim()
    if (!line || line.startsWith('#')) continue
    const eq = line.indexOf('=')
    if (eq <= 0) return { env, error: `linha ${i + 1}: use CHAVE=valor` }
    const key = line.slice(0, eq).trim().replace(/^export\s+/, '')
    let value = line.slice(eq + 1)
    if (value.length >= 2 && ((value.startsWith('"') && value.endsWith('"')) || (value.startsWith("'") && value.endsWith("'")))) {
      value = value.slice(1, -1)
    }
    if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(key)) return { env, error: `linha ${i + 1}: nome inválido "${key}"` }
    env[key] = value
  }
  return { env }
}

export function formatEnv(env?: Record<string, string>) {
  return Object.keys(env || {})
    .sort()
    .map((k) => `${k}=${env![k]}`)
    .join('\n')
}

export function splitList(text: string) {
  return text
    .split(/[\s,]+/)
    .map((s) => s.trim())
    .filter(Boolean)
}

export function repoName(url: string) {
  const clean = url.trim().replace(/\.git$/, '').replace(/\/+$/, '')
  const last = clean.split(/[/:]/).pop() || ''
  return last
    .toLowerCase()
    .replace(/[^a-z0-9-]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 40)
}

export function webhookUrl(appId: string) {
  return `${window.location.origin}/api/cicd/webhook/${appId}`
}

export function hookUrl(appId: string) {
  return `${window.location.origin}/api/cicd/hook/${appId}`
}

/** The configuration changed after the release in the air went out: "Aplicar agora" brings it. */
export function configPending(app: Pick<App, 'configAt' | 'current'>): boolean {
  if (!app.configAt || !app.current) return false
  return new Date(app.configAt).getTime() > new Date(app.current.at).getTime()
}

/** An image's repository the way Docker names it: nginx, library/nginx and docker.io/library/nginx are one. */
export function imageRepo(ref?: string): string {
  let r = (ref || '').trim().toLowerCase()
  const at = r.indexOf('@')
  if (at >= 0) r = r.slice(0, at)
  const colon = r.lastIndexOf(':')
  if (colon > r.lastIndexOf('/')) r = r.slice(0, colon)
  for (const p of ['docker.io/', 'index.docker.io/', 'registry-1.docker.io/']) {
    if (r.startsWith(p)) {
      r = r.slice(p.length)
      break
    }
  }
  return r.replace(/^library\//, '')
}

/** A Git address without protocol, user and .git, as the panel compares them (https and ssh forms match). */
export function repoKey(url?: string): string {
  let r = (url || '').trim().toLowerCase()
  if (r.endsWith('.git')) r = r.slice(0, -4)
  for (const p of ['https://', 'http://', 'ssh://', 'git@']) {
    if (r.startsWith(p)) r = r.slice(p.length)
  }
  return r.replace(/:/g, '/').replace(/^\/+|\/+$/g, '')
}

/** The apps a release of `from` can be promoted to: the same kind of build from the same source. */
export function promoteTargets<T extends Pick<App, 'id' | 'build' | 'repo'>>(apps: T[], from: T): T[] {
  if (from.build.type === 'compose') return []
  const fromImage = from.build.type === 'image'
  return apps.filter((a) => {
    if (a.id === from.id || a.build.type === 'compose' || (a.build.type === 'image') !== fromImage) return false
    if (fromImage) return imageRepo(a.build.image) === imageRepo(from.build.image)
    const key = repoKey(a.repo.url)
    return key !== '' && key === repoKey(from.repo.url)
  })
}

export const uptimeLabel: Record<string, string> = {
  up: 'no ar',
  down: 'fora do ar',
  pending: 'aguardando resposta',
}

export function uptimeBadge(state?: string): string {
  if (state === 'up') return 'badge-ok'
  if (state === 'down') return 'badge-critical'
  return 'badge-neutral'
}

/** 99,95% · 100% · — without probes. */
export function formatPercent(p?: number): string {
  if (p === undefined || p < 0) return '—'
  if (p >= 100) return '100%'
  return `${p.toFixed(p >= 99 ? 2 : 1).replace('.', ',')}%`
}

export interface UptimeBar {
  at: number
  up: number
  down: number
  avgMs: number
}

/** The 24 hours before now in `slots` bars, oldest first, from the monitor's 5-minute buckets. */
export function uptimeBars(buckets: UptimeBucket[], now = Date.now(), slots = 48): UptimeBar[] {
  const day = 24 * 3600 * 1000
  const span = day / slots
  const start = now - day
  const bars = Array.from({ length: slots }, (_, i) => ({ at: start + i * span, up: 0, down: 0, sum: 0 }))
  for (const b of buckets) {
    const t = new Date(b.at).getTime()
    if (Number.isNaN(t) || t < start || t > now) continue
    const bar = bars[Math.min(slots - 1, Math.floor((t - start) / span))]
    bar.up += b.up
    bar.down += b.down
    bar.sum += b.sumMs
  }
  return bars.map(({ sum, ...b }) => ({ ...b, avgMs: b.up ? Math.round(sum / b.up) : 0 }))
}

/** none (no probe), up, down or partial: the colour of a bar. */
export function barState(b: UptimeBar): 'none' | 'up' | 'down' | 'partial' {
  if (!b.up && !b.down) return 'none'
  if (!b.down) return 'up'
  return b.up ? 'partial' : 'down'
}

/** The share of probes that worked across the bars, two decimals; -1 without probes. */
export function barsPercent(bars: UptimeBar[]): number {
  let up = 0
  let all = 0
  for (const b of bars) {
    up += b.up
    all += b.up + b.down
  }
  return all ? Math.round((up * 10000) / all) / 100 : -1
}

/** A stretch of time in words: 40 s, 3 min, 2 h 5 min, 1 d 4 h. */
export function elapsed(ms: number): string {
  const s = Math.max(0, Math.round(ms / 1000))
  if (s < 60) return `${s} s`
  const min = Math.floor(s / 60)
  if (min < 60) return `${min} min`
  const h = Math.floor(min / 60)
  if (h < 24) return min % 60 ? `${h} h ${min % 60} min` : `${h} h`
  const d = Math.floor(h / 24)
  return h % 24 ? `${d} d ${h % 24} h` : `${d} d`
}

/** Why the monitor does not probe the app, or '' when it does (cicd.Monitored on the server). */
export function monitorGap(app: Pick<App, 'current' | 'deploy' | 'stopped'>, enabled: boolean): string {
  if (!app.deploy.domains?.length) return 'Adicione um domínio para o painel vigiar a app.'
  if (!enabled) return 'O monitor está desligado neste painel (DOCKERPILOT_CICD_MONITOR_SECONDS=off).'
  if (app.deploy.uptimeOff) return 'Desligado nesta app: ligue em Configuração.'
  if (app.stopped) return 'A app está parada.'
  if (!app.current) return 'Começa depois do primeiro deploy.'
  if (!app.current.url) return 'A release no ar ainda não tem o domínio: aplique a configuração ou faça um deploy.'
  return ''
}

/** The access protection in a few words; '' when the app is open. */
export function accessSummary(a?: AccessSpec): string {
  const parts: string[] = []
  if (a?.password === 'all') parts.push('senha no app e nos previews')
  if (a?.password === 'previews') parts.push('senha nos previews')
  const ips = a?.allowIps?.length || 0
  if (ips) parts.push(ips === 1 ? '1 IP ou faixa liberada' : `${ips} IPs ou faixas liberadas`)
  return parts.join(' · ')
}
