import { useCallback, useState } from 'react'
import { cicd, type App, type UptimeInfo } from '../../api/cicd'
import { ago, barState, barsPercent, elapsed, formatPercent, monitorGap, uptimeBadge, uptimeBars, uptimeLabel, type UptimeBar } from '../../lib/cicd'
import { useCanOperate } from '../../lib/roles'
import { usePoll } from '../../lib/usePoll'
import { Card } from '../ui'

const barColor = { none: 'bg-panel2', up: 'bg-success', down: 'bg-danger', partial: 'bg-warning' } as const
const SLOT_MS = (24 * 3600 * 1000) / 48

const clock = (t: number) => new Date(t).toLocaleTimeString('pt-BR', { hour: '2-digit', minute: '2-digit' })
const when = (iso: string) => new Date(iso).toLocaleString('pt-BR', { day: '2-digit', month: '2-digit', hour: '2-digit', minute: '2-digit' })

function barTitle(b: UptimeBar) {
  const range = `${clock(b.at)}–${clock(b.at + SLOT_MS)}`
  if (!b.up && !b.down) return `${range} · sem verificações`
  const parts = [`${b.up} ok`]
  if (b.down) parts.push(b.down === 1 ? '1 falha' : `${b.down} falhas`)
  if (b.avgMs) parts.push(`${b.avgMs} ms em média`)
  return `${range} · ${parts.join(' · ')}`
}

function certText(days: number) {
  if (days < 0) return 'Certificado HTTPS vencido'
  if (days === 0) return 'Certificado HTTPS vence hoje'
  return `Certificado HTTPS vence em ${days === 1 ? '1 dia' : `${days} dias`}`
}

function every(seconds: number) {
  if (!seconds) return ''
  return seconds % 60 === 0 ? `a cada ${seconds / 60} min` : `a cada ${seconds} s`
}

/** The monitor's view of the app: 24 hours of probes, incidents and the HTTPS certificate. */
export default function UptimeCard({ app }: { app: App }) {
  const canOperate = useCanOperate()
  const [info, setInfo] = useState<UptimeInfo | null>(null)
  const [error, setError] = useState('')
  const [checking, setChecking] = useState(false)
  const load = useCallback(() => {
    cicd
      .uptime(app.id)
      .then((r) => {
        setInfo(r)
        setError('')
      })
      .catch((e: Error) => setError(e.message))
  }, [app.id])
  usePoll(load, [load], 30_000)

  async function check() {
    setChecking(true)
    try {
      const r = await cicd.checkUptime(app.id)
      setInfo((prev) => (prev ? { ...prev, uptime: r.uptime } : prev))
      setError('')
    } catch (e: any) {
      setError(e.message)
    } finally {
      setChecking(false)
    }
  }

  const u = info?.uptime || null
  const gap = info ? monitorGap(app, info.enabled) : ''
  const bars = uptimeBars(u?.buckets || [])
  const percent = barsPercent(bars)
  const incidents = [...(u?.incidents || [])].reverse().slice(0, 5)
  const cert = u?.cert
  const certTone = !cert ? '' : cert.daysLeft < 3 ? 'text-tone-danger' : cert.daysLeft < 14 ? 'text-tone-warning' : 'text-text-muted'

  return (
    <Card className="p-5 space-y-4">
      <div className="flex flex-wrap items-center gap-3">
        <div className="text-[11px] font-semibold uppercase tracking-wider text-text-faint">Disponibilidade · 24 h</div>
        {u && (
          <span className={uptimeBadge(u.state)}>
            {uptimeLabel[u.state] || u.state}
            {u.since ? ` há ${elapsed(Date.now() - new Date(u.since).getTime())}` : ''}
          </span>
        )}
        {canOperate && info?.monitored && (
          <button type="button" className="btn-outline btn-sm ml-auto" disabled={checking} onClick={check}>
            {checking ? 'Verificando…' : 'Verificar agora'}
          </button>
        )}
      </div>

      {error && <div className="text-sm text-tone-danger">{error}</div>}
      {!info && !error && <div className="text-sm text-text-muted">Carregando…</div>}
      {gap && <div className="text-sm text-text-muted">{gap}</div>}

      {u && (
        <>
          <div className="flex flex-wrap items-baseline gap-x-6 gap-y-1">
            <div>
              <span className="font-display text-2xl font-bold tabular-nums">{formatPercent(percent)}</span>
              <span className="text-xs text-text-muted ml-1.5">no ar</span>
            </div>
            {u.state === 'up' && u.latencyMs ? <div className="text-sm tabular-nums">{u.latencyMs} ms</div> : null}
            {u.checkedAt && (
              <div className="text-xs text-text-muted">
                verificado {ago(u.checkedAt)}
                {info?.monitored && info.everySeconds ? ` · ${every(info.everySeconds)}` : ''}
              </div>
            )}
          </div>
          <div>
            <div className="flex items-end gap-[2px] h-8" role="img" aria-label={`Disponibilidade nas últimas 24 horas: ${formatPercent(percent)}`}>
              {bars.map((b) => {
                const st = barState(b)
                return <div key={b.at} title={barTitle(b)} data-state={st} className={`flex-1 rounded-sm ${barColor[st]} ${st === 'none' ? 'h-2 opacity-60' : 'h-full'}`} />
              })}
            </div>
            <div className="flex justify-between text-[10px] text-text-faint mt-1">
              <span>24 h atrás</span>
              <span>agora</span>
            </div>
          </div>
          <div className="text-xs space-y-1 min-w-0">
            <div className="font-mono text-text-muted truncate" title={u.url}>{u.url}</div>
            {u.state === 'down' && u.error && <div className="text-tone-danger break-words">{u.error}</div>}
            {u.note && <div className="text-text-muted break-words">{u.note}</div>}
            {cert && (
              <div className={certTone}>
                {certText(cert.daysLeft)} ({new Date(cert.notAfter).toLocaleDateString('pt-BR')})
                {cert.issuer ? <span className="text-text-faint"> · {cert.issuer}</span> : null}
              </div>
            )}
          </div>
          {incidents.length > 0 && (
            <div>
              <div className="text-[11px] font-semibold uppercase tracking-wider text-text-faint mb-1.5">Quedas recentes</div>
              <ul className="space-y-1 text-xs">
                {incidents.map((i) => (
                  <li key={i.start} className="flex flex-wrap gap-x-2">
                    <span className="tabular-nums text-text-muted">{when(i.start)}</span>
                    <span className={i.end ? 'text-text-secondary' : 'text-tone-danger font-medium'}>
                      {i.end ? `fora por ${elapsed(new Date(i.end).getTime() - new Date(i.start).getTime())}` : 'em andamento'}
                    </span>
                    {i.reason && <span className="text-text-faint break-all">{i.reason}</span>}
                  </li>
                ))}
              </ul>
            </div>
          )}
        </>
      )}
      {info && !u && !gap && <div className="text-sm text-text-muted">A primeira verificação sai em instantes.</div>}
    </Card>
  )
}
