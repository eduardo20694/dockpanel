import type { CIRun, RunStatus, StepStatus } from '../api/cicdTypes'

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
  mcp: 'MCP',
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
