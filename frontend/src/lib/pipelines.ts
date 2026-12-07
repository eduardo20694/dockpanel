import type { CIRun, RunStatus, StepStatus } from '../api/pipelineTypes'

export const runStatusLabel: Record<string, string> = {
  queued: 'na fila',
  running: 'rodando',
  waiting_approval: 'aguardando aprovação',
  success: 'sucesso',
  failed: 'falhou',
  cancelled: 'cancelado',
  rolled_back: 'revertido',
}

export const stepStatusLabel: Record<string, string> = {
  pending: 'pendente',
  running: 'rodando',
  success: 'ok',
  failed: 'falhou',
  skipped: 'pulado',
  cancelled: 'cancelado',
}

export const triggerLabel: Record<string, string> = {
  manual: 'manual',
  webhook: 'webhook',
  poll: 'polling',
  retry: 'nova tentativa',
  redeploy: 'redeploy',
  rollback: 'rollback',
  schedule: 'agendamento',
  mcp: 'MCP',
}

export const doraLevelLabel: Record<string, string> = {
  elite: 'elite',
  high: 'alto',
  medium: 'médio',
  low: 'baixo',
  '': 'sem dados',
}

/** Long durations (lead time, recovery) the way people say them. */
export function humanSpan(seconds?: number): string {
  if (!seconds || seconds <= 0) return '—'
  if (seconds < 60) return `${Math.round(seconds)} s`
  if (seconds < 3600) return `${Math.round(seconds / 60)} min`
  if (seconds < 48 * 3600) return `${(seconds / 3600).toFixed(seconds < 36000 ? 1 : 0)} h`
  return `${(seconds / 86400).toFixed(1)} dias`
}

/** "A=1" lines (or commas) to variables; returns an error message on bad input. */
export function parseVars(text: string): { vars: Record<string, string>; error: string } {
  const vars: Record<string, string> = {}
  const sep = text.includes('\n') ? '\n' : ','
  for (const raw of text.split(sep)) {
    const item = raw.trim()
    if (!item) continue
    const i = item.indexOf('=')
    if (i <= 0) return { vars, error: `“${item}” precisa de NOME=valor` }
    const k = item.slice(0, i).trim()
    if (!/^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(k)) return { vars, error: `nome inválido: ${k}` }
    vars[k] = item.slice(i + 1).trim()
  }
  return { vars, error: '' }
}

export function varsText(vars?: Record<string, string>): string {
  return Object.entries(vars || {}).map(([k, v]) => `${k}=${v}`).join('\n')
}

export type Tone = 'ok' | 'bad' | 'warn' | 'live' | 'idle'

export function runTone(s: RunStatus | StepStatus | string): Tone {
  switch (s) {
    case 'success':
      return 'ok'
    case 'failed':
    case 'rolled_back':
      return 'bad'
    case 'waiting_approval':
      return 'warn'
    case 'running':
    case 'queued':
      return 'live'
    default:
      return 'idle'
  }
}

export function isActive(r: Pick<CIRun, 'status'>) {
  return r.status === 'queued' || r.status === 'running' || r.status === 'waiting_approval'
}

export function duration(seconds?: number): string {
  if (!seconds || seconds < 0) return '—'
  const total = Math.round(seconds)
  if (total < 60) return `${total}s`
  const m = Math.floor(total / 60)
  const s = total % 60
  if (m < 60) return s ? `${m}m ${s}s` : `${m}m`
  const h = Math.floor(m / 60)
  return `${h}h ${m % 60}m`
}

/** Duration of a run or step: finished ones use their stored times, live ones count up. */
export function elapsed(start?: string, end?: string, now = Date.now()): number | undefined {
  if (!start || start.startsWith('0001')) return undefined
  const a = Date.parse(start)
  const b = end && !end.startsWith('0001') ? Date.parse(end) : now
  if (Number.isNaN(a) || Number.isNaN(b)) return undefined
  return Math.max(0, (b - a) / 1000)
}

export function ago(iso?: string, now = Date.now()): string {
  if (!iso || iso.startsWith('0001')) return '—'
  const t = Date.parse(iso)
  if (Number.isNaN(t)) return '—'
  const s = Math.max(0, Math.round((now - t) / 1000))
  if (s < 45) return 'agora'
  if (s < 3600) return `há ${Math.round(s / 60)} min`
  if (s < 86400) return `há ${Math.round(s / 3600)} h`
  return `há ${Math.round(s / 86400)} d`
}

export function refLabel(r: Pick<CIRun, 'ref' | 'refType' | 'prNumber'>): string {
  if (r.prNumber) return `PR #${r.prNumber}`
  return r.ref || '—'
}

export function shortSha(sha?: string) {
  return sha ? sha.slice(0, 7) : '—'
}

export const providerLabel: Record<string, string> = {
  github: 'GitHub',
  gitlab: 'GitLab',
  gitea: 'Gitea',
  generic: 'Git',
}
