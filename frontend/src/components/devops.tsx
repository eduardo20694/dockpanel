import { useEffect, useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { api } from '../api/client'
import type { CIEnvironment, CIMetrics, DayStat, Diagnosis, Dora, DoraLevel, ScheduleView } from '../api/pipelineTypes'
import { Btn, Card, Field, Modal } from './ui'
import { ago, doraLevelLabel, humanSpan, parseVars, runStatusLabel, shortSha, triggerLabel, varsText } from '../lib/pipelines'

// --- DORA -------------------------------------------------------------------

function LevelBadge({ level }: { level: DoraLevel }) {
  return <span className="dora-level" data-level={level || 'none'}>{doraLevelLabel[level] ?? level}</span>
}

/** Change against the previous period, colored by whether it got better. */
function Delta({ now, before, higherIsBetter, format }: { now: number; before: number; higherIsBetter: boolean; format: (v: number) => string }) {
  if (!before || now === before) return <span className="text-text-faint">antes {before ? format(before) : '—'}</span>
  const better = higherIsBetter ? now > before : now < before
  return (
    <span className={better ? 'text-tone-success' : 'text-tone-danger'} title={`período anterior: ${format(before)}`}>
      {now > before ? '▲' : '▼'} antes {format(before)}
    </span>
  )
}

function DoraCard({ label, value, unit, level, hint, delta }: { label: string; value: string; unit?: string; level: DoraLevel; hint: string; delta: React.ReactNode }) {
  return (
    <div className="dora-card" data-level={level || 'none'}>
      <div className="flex flex-wrap items-start justify-between gap-x-2 gap-y-1.5">
        <div className="metric-label min-w-0">{label}</div>
        <LevelBadge level={level} />
      </div>
      <div className="metric-value mt-1">
        {value}
        {unit && <span className="dora-unit">{unit}</span>}
      </div>
      <div className="text-[11px] text-text-faint mt-2 truncate" title={hint}>{hint}</div>
      <div className="text-[11px] mt-1 tabular-nums">{delta}</div>
    </div>
  )
}

const pct = (v: number) => `${Math.round(v * 100)}%`
const perDay = (v: number) => (v >= 1 ? `${v.toFixed(1)}/dia` : `${(v * 7).toFixed(1)}/sem`)

export function DoraGrid({ m }: { m: CIMetrics }) {
  const d: Dora = m.dora
  const p: Dora = m.previous
  const freq = d.deploysPerDay >= 1 ? d.deploysPerDay.toFixed(1) : d.deploysPerWeek.toFixed(1)
  return (
    <div className="grid grid-cols-2 xl:grid-cols-4 gap-4">
      <DoraCard
        label="Deploys"
        value={freq}
        unit={d.deploysPerDay >= 1 ? '/dia' : '/semana'}
        level={d.frequencyLevel}
        hint={`${d.deploys} deploy(s) em ${m.days} dias`}
        delta={<Delta now={d.deploysPerDay} before={p.deploysPerDay} higherIsBetter format={perDay} />}
      />
      <DoraCard
        label="Lead time"
        value={humanSpan(d.leadTimeP50Seconds)}
        level={d.leadTimeLevel}
        hint={`do commit à produção · p50 · p90 ${humanSpan(d.leadTimeP90Seconds)}`}
        delta={<Delta now={d.leadTimeP50Seconds} before={p.leadTimeP50Seconds} higherIsBetter={false} format={humanSpan} />}
      />
      <DoraCard
        label="Taxa de falha"
        value={d.deploys + d.failedDeploys ? pct(d.changeFailureRate) : '—'}
        level={d.failureLevel}
        hint={`${d.failedDeploys} de ${d.deploys + d.failedDeploys} deploys falharam`}
        delta={<Delta now={d.changeFailureRate} before={p.changeFailureRate} higherIsBetter={false} format={pct} />}
      />
      <DoraCard
        label="Recuperação"
        value={humanSpan(d.recoveryP50Seconds)}
        level={d.recoveryLevel}
        hint={`${d.recoveries} recuperação(ões)${d.unrecovered ? ` · ${d.unrecovered} ainda quebrado(s)` : ''}`}
        delta={<Delta now={d.recoveryP50Seconds} before={p.recoveryP50Seconds} higherIsBetter={false} format={humanSpan} />}
      />
    </div>
  )
}

/** Deploys per day: good above the line, failed below. */
export function DeployBars({ series, height = 96 }: { series: DayStat[]; height?: number }) {
  const max = Math.max(1, ...series.map((s) => Math.max(s.deploys, s.failedDeploys)))
  const w = 100 / Math.max(1, series.length)
  const mid = height * 0.68
  return (
    <svg className="deploy-bars" style={{ height }} viewBox={`0 0 100 ${height}`} preserveAspectRatio="none" role="img" aria-label="Deploys por dia">
      <line x1="0" x2="100" y1={mid} y2={mid} className="deploy-bars-axis" vectorEffect="non-scaling-stroke" />
      {series.map((s, i) => {
        const up = (s.deploys / max) * (mid - 4)
        const down = (s.failedDeploys / max) * (height - mid - 4)
        return (
          <g key={s.day}>
            <title>{`${s.day}: ${s.deploys} deploy(s), ${s.failedDeploys} com falha, ${s.runs} execução(ões)`}</title>
            <rect x={i * w + w * 0.18} width={w * 0.64} y={mid - up} height={up} rx="0.6" className="deploy-bars-ok" />
            {down > 0 && <rect x={i * w + w * 0.18} width={w * 0.64} y={mid + 1} height={down} rx="0.6" className="deploy-bars-bad" />}
          </g>
        )
      })}
    </svg>
  )
}

// --- Ambientes --------------------------------------------------------------

const envStatus: Record<string, { label: string; cls: string }> = {
  healthy: { label: 'no ar', cls: 'pill pill-ok' },
  rolled_back: { label: 'voltou sozinho', cls: 'pill pill-warn' },
  failed: { label: 'quebrado', cls: 'pill pill-bad' },
}

export function EnvironmentList({ envs, onChange }: { envs: CIEnvironment[]; onChange?: () => void }) {
  const [confirm, setConfirm] = useState<CIEnvironment | null>(null)
  if (envs.length === 0) {
    return (
      <Card className="px-6 py-8 text-sm text-text-muted text-center">
        Nenhum deploy ainda. Quando um pipeline com passo <span className="font-mono">deploy</span> rodar, cada alvo (projeto compose, stack ou service) aparece aqui com a versão no ar.
      </Card>
    )
  }
  return (
    <>
      <div className="grid md:grid-cols-2 gap-4">
        {envs.map((e) => {
          const st = envStatus[e.status] || envStatus.failed
          const cur = e.current
          const canRollback = (e.status === 'failed' && cur && e.lastAttempt?.runId !== cur.runId) || !!e.previous
          return (
            <Card key={e.key} className="p-5 flex flex-col gap-4" >
              <div className="flex items-start justify-between gap-3">
                <div className="min-w-0">
                  <div className="font-display text-[15px] font-semibold tracking-tight text-text truncate">{e.target}</div>
                  <div className="text-xs text-text-faint truncate mt-0.5">
                    {e.type} · {e.hostId || 'host padrão'} · <Link className="hover:text-text" to={`/cicd/pipelines/${e.pipelineId}`}>{e.pipelineName}</Link>
                  </div>
                </div>
                <span className={st.cls}><span className="pill-dot" />{st.label}</span>
              </div>
              {cur ? (
                <div className="env-version">
                  <div className="text-[10px] font-bold uppercase tracking-[0.14em] text-text-faint mb-1">Versão no ar</div>
                  <Link to={`/cicd/runs/${cur.runId}`} className="block min-w-0 hover:underline underline-offset-4">
                    <span className="font-semibold text-text">#{cur.number}</span>{' '}
                    <span className="font-mono text-xs text-text-secondary">{shortSha(cur.commit)}</span>{' '}
                    <span className="text-text-muted text-[13px]">{cur.message || ''}</span>
                  </Link>
                  <div className="text-[11px] text-text-faint mt-1 truncate">
                    {ago(cur.at)} · {triggerLabel[cur.trigger] || cur.trigger}{cur.actor ? ` · ${cur.actor}` : ''}{cur.image ? ` · ${cur.image}` : ''}
                  </div>
                </div>
              ) : (
                <div className="text-[13px] text-text-muted">Nenhuma versão saudável ainda.</div>
              )}
              {e.status !== 'healthy' && e.lastAttempt && (
                <div className="text-xs text-tone-danger">
                  Último deploy <Link className="underline" to={`/cicd/runs/${e.lastAttempt.runId}`}>#{e.lastAttempt.number}</Link> {runStatusLabel[e.lastAttempt.status] || e.lastAttempt.status} {ago(e.lastAttempt.at)}
                </div>
              )}
              <div className="env-history" aria-label="Histórico de deploys">
                {e.history.slice(0, 12).reverse().map((h) => (
                  <Link key={h.runId + h.at} to={`/cicd/runs/${h.runId}`} className="env-tick" data-ok={h.healthy && h.status === 'success'} title={`#${h.number} ${shortSha(h.commit)} · ${runStatusLabel[h.status] || h.status} · ${ago(h.at)}`} />
                ))}
              </div>
              <div className="mt-auto flex items-center justify-between gap-3 pt-3 border-t border-border-subtle">
                <span className="text-xs text-text-faint">{e.deploys30d} deploy(s) em 30 dias</span>
                <Btn label="Voltar versão" size="sm" onClick={() => setConfirm(e)} disabled={!canRollback} />
              </div>
            </Card>
          )
        })}
      </div>
      {confirm && <RollbackDialog env={confirm} onClose={() => setConfirm(null)} onDone={onChange} />}
    </>
  )
}

function RollbackDialog({ env, onClose, onDone }: { env: CIEnvironment; onClose: () => void; onDone?: () => void }) {
  const navigate = useNavigate()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const broken = env.status === 'failed' && env.current && env.lastAttempt?.runId !== env.current.runId
  const to = broken ? env.current : env.previous
  async function go() {
    setBusy(true)
    setError('')
    try {
      const res = await api.cicd.rollback(env.pipelineId)
      onDone?.()
      navigate(`/cicd/runs/${res.run.id}`)
    } catch (e: any) {
      setError(e.message)
      setBusy(false)
    }
  }
  return (
    <Modal title={`Voltar ${env.pipelineName}`} onClose={onClose}>
      <div className="space-y-4 text-sm text-text-secondary">
        <p>
          {broken ? 'O último deploy quebrou e não voltou sozinho. ' : ''}
          Reimplanta o que a execução <strong className="text-text">#{to?.number}</strong> ({shortSha(to?.commit)}) construiu: sem testes, sem build e sem pedir aprovação.
          Todos os alvos desta pipeline voltam juntos.
        </p>
        {to?.message && <div className="font-mono text-xs text-text-muted">{to.message}</div>}
        {error && <div role="alert" className="alert-danger">{error}</div>}
        <div className="flex justify-end gap-2 pt-2">
          <Btn label="Cancelar" variant="ghost" onClick={onClose} />
          <Btn label={busy ? 'Voltando…' : `Voltar para #${to?.number}`} variant="primary" onClick={go} disabled={busy || !to} />
        </div>
      </div>
    </Modal>
  )
}

// --- Agendamentos -----------------------------------------------------------

export function ScheduleList({ schedules }: { schedules: ScheduleView[] }) {
  if (schedules.length === 0) return null
  return (
    <Card className="overflow-hidden">
      <ul className="divide-y divide-border-subtle">
        {schedules.map((s) => (
          <li key={s.id} className="flex flex-col sm:flex-row sm:items-center gap-2 sm:gap-4 px-5 py-3.5">
            <span className={`${s.enabled ? 'pill pill-live' : 'pill pill-idle'} sm:w-[92px] justify-center shrink-0`}><span className="pill-dot" />{s.enabled ? 'ligado' : 'pausado'}</span>
            <div className="min-w-0 flex-1">
              <div className="text-[13px] font-semibold text-text truncate">
                <Link to={`/cicd/pipelines/${s.pipelineId}`} className="hover:underline underline-offset-4">{s.pipelineName}</Link>
                <span className="text-text-muted font-normal"> · {s.human}</span>
                {s.ref && <span className="ref-chip ml-2">{s.ref}</span>}
              </div>
              <div className="text-[11px] text-text-faint truncate">
                <span className="font-mono">{s.cron}</span>
                {s.description ? ` · ${s.description}` : ''}
                {s.vars && Object.keys(s.vars).length ? ` · ${Object.keys(s.vars).join(', ')}` : ''}
                {s.lastError ? <span className="text-tone-warning"> · {s.lastError}</span> : null}
              </div>
            </div>
            <div className="text-xs text-text-muted sm:text-right shrink-0">
              {s.next?.[0] ? <>próxima <span className="text-text tabular-nums">{new Date(s.next[0]).toLocaleString('pt-BR', { weekday: 'short', day: '2-digit', month: '2-digit', hour: '2-digit', minute: '2-digit' })}</span></> : '—'}
              {s.lastRunId && (
                <div>
                  <Link to={`/cicd/runs/${s.lastRunId}`} className="hover:text-text">última: {runStatusLabel[s.lastStatus || ''] || s.lastStatus || '—'}</Link>
                </div>
              )}
            </div>
          </li>
        ))}
      </ul>
    </Card>
  )
}

// --- Diagnóstico ------------------------------------------------------------

const categoryLabel: Record<string, string> = {
  disco: 'disco cheio', memória: 'sem memória', tempo: 'tempo esgotado', registry: 'login no registry', imagem: 'imagem inexistente',
  rede: 'rede ou DNS', porta: 'porta ocupada', build: 'docker build', dependência: 'dependências', compilação: 'compilação',
  testes: 'testes', saúde: 'deploy não saudável', permissão: 'permissão', configuração: 'configuração',
}

export function DiagnosisCard({ d, onRetry, onJump }: { d: Diagnosis; onRetry?: () => void; onJump?: (step: string) => void }) {
  return (
    <Card className="diagnosis p-5 sm:p-6 mb-8">
      <div className="flex flex-wrap items-center gap-2 mb-3">
        <span className="section-title mb-0">Diagnóstico</span>
        {d.category && <span className="pill pill-bad"><span className="pill-dot" />{categoryLabel[d.category] || d.category}</span>}
        {d.flaky && <span className="pill pill-warn" title="O mesmo commit passou em outra execução">instável (flaky)</span>}
        {d.rolledBack && <span className="pill pill-ok">produção preservada</span>}
      </div>
      <p className="text-[15px] font-medium text-text leading-relaxed">{d.summary}</p>
      <ul className="mt-3 space-y-1.5">
        {d.hints.map((h) => (
          <li key={h} className="flex gap-2 text-[13px] text-text-secondary leading-relaxed">
            <span className="text-tone-brand-strong shrink-0">→</span>
            <span>{h}</span>
          </li>
        ))}
      </ul>
      {d.errorLines.length > 0 && (
        <div className="mt-5">
          <div className="text-[10px] font-bold uppercase tracking-[0.14em] text-text-faint mb-2">Linhas de erro{d.step ? ` · passo ${d.step.name}` : ''}</div>
          <div className="log-view diagnosis-lines">
            {d.errorLines.slice(0, 12).map((l) => (
              <div key={l.n} className="log-line log-out">
                <span className="log-n">{l.n}</span>
                <span className="log-t">{l.text}</span>
              </div>
            ))}
          </div>
        </div>
      )}
      {(d.changes.length > 0 || d.changesNote) && !d.flaky && (
        <div className="mt-5">
          <div className="text-[10px] font-bold uppercase tracking-[0.14em] text-text-faint mb-2">
            O que mudou{d.lastSuccess ? <> desde o último sucesso (<Link className="hover:text-text" to={`/cicd/runs/${d.lastSuccess.id}`}>#{d.lastSuccess.number}</Link>)</> : ''}
          </div>
          {d.changes.length > 0 ? (
            <ul className="space-y-1">
              {d.changes.slice(0, 8).map((c) => (
                <li key={c.sha} className="text-[13px] text-text-secondary truncate">
                  <span className="font-mono text-xs text-text-faint mr-2">{c.short || shortSha(c.sha)}</span>
                  {c.subject}
                  <span className="text-text-faint"> · {c.author}</span>
                </li>
              ))}
            </ul>
          ) : (
            <div className="text-xs text-text-faint">{d.changesNote}</div>
          )}
        </div>
      )}
      {d.flaky && d.passedRun && (
        <div className="mt-4 text-[13px] text-text-secondary">
          Passou em <Link className="underline" to={`/cicd/runs/${d.passedRun.id}`}>#{d.passedRun.number}</Link> com o mesmo commit.
        </div>
      )}
      <div className="mt-5 flex flex-wrap gap-2">
        {d.step && onJump && <Btn label={`Ir ao log de ${d.step.name}`} size="sm" variant="ghost" onClick={() => onJump(d.step!.name)} />}
        {onRetry && <Btn label="Executar de novo" size="sm" onClick={onRetry} />}
      </div>
    </Card>
  )
}

export function StepTable({ title, rows, mode }: { title: string; rows: CIMetrics['slowSteps']; mode: 'slow' | 'fail' }) {
  return (
    <Card className="p-5">
      <div className="section-title">{title}</div>
      {rows.length === 0 ? (
        <div className="text-xs text-text-faint py-2">{mode === 'slow' ? 'Sem passos medidos ainda.' : 'Nenhum passo falhou no período.'}</div>
      ) : (
        <ul className="space-y-2.5">
          {rows.map((s) => {
            const max = mode === 'slow' ? Math.max(...rows.map((r) => r.avgSeconds)) : Math.max(...rows.map((r) => r.failures))
            const v = mode === 'slow' ? s.avgSeconds : s.failures
            return (
              <li key={s.pipelineName + s.step}>
                <div className="flex items-baseline justify-between gap-3 text-[13px]">
                  <span className="min-w-0 truncate text-text"><span className="text-text-faint">{s.pipelineName} ›</span> {s.step}</span>
                  <span className="tabular-nums text-text-secondary shrink-0">
                    {mode === 'slow' ? `${humanSpan(s.avgSeconds)} · p95 ${humanSpan(s.p95Seconds)}` : `${s.failures} de ${s.runs}`}
                  </span>
                </div>
                <div className="meter mt-1.5"><span style={{ width: `${Math.max(4, (v / (max || 1)) * 100)}%` }} data-tone={mode === 'fail' ? 'bad' : undefined} /></div>
              </li>
            )
          })}
        </ul>
      )}
    </Card>
  )
}


// --- Editor de agendamentos -------------------------------------------------

const cronPresets: { label: string; cron: string }[] = [
  { label: 'Todo dia às 03:00', cron: '0 3 * * *' },
  { label: 'Dias úteis às 09:00', cron: '0 9 * * 1-5' },
  { label: 'Toda segunda às 06:00', cron: '0 6 * * 1' },
  { label: 'A cada hora', cron: '0 * * * *' },
  { label: 'A cada 30 min', cron: '*/30 * * * *' },
  { label: 'Dia 1 de cada mês', cron: '0 4 1 * *' },
]

export function ScheduleEditor({ pipelineId, defaultRef }: { pipelineId: string; defaultRef?: string }) {
  const browserTz = (() => {
    try {
      return Intl.DateTimeFormat().resolvedOptions().timeZone || ''
    } catch {
      return ''
    }
  })()
  const blank = { id: '', cron: '0 3 * * *', timezone: browserTz, ref: defaultRef || '', description: '', vars: '', enabled: true }
  const [list, setList] = useState<ScheduleView[]>([])
  const [form, setForm] = useState(blank)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [loaded, setLoaded] = useState(false)

  const load = () =>
    api.cicd
      .schedules()
      .then((all) => setList((all || []).filter((s) => s.pipelineId === pipelineId)))
      .catch((e: Error) => setError(e.message))
      .finally(() => setLoaded(true))
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => {
    load()
  }, [pipelineId])

  async function save(e: React.FormEvent) {
    e.preventDefault()
    const { vars, error: varsError } = parseVars(form.vars)
    if (varsError) return setError(varsError)
    setBusy(true)
    setError('')
    try {
      await api.cicd.saveSchedule(pipelineId, { cron: form.cron, timezone: form.timezone, ref: form.ref, description: form.description, vars, enabled: form.enabled }, form.id)
      setForm(blank)
      await load()
    } catch (err: any) {
      setError(err.message)
    } finally {
      setBusy(false)
    }
  }

  async function toggle(s: ScheduleView) {
    setError('')
    try {
      await api.cicd.saveSchedule(pipelineId, { cron: s.cron, timezone: s.timezone, ref: s.ref, description: s.description, vars: s.vars, enabled: !s.enabled }, s.id)
      await load()
    } catch (err: any) {
      setError(err.message)
    }
  }

  async function remove(s: ScheduleView) {
    setError('')
    try {
      await api.cicd.deleteSchedule(pipelineId, s.id)
      if (form.id === s.id) setForm(blank)
      await load()
    } catch (err: any) {
      setError(err.message)
    }
  }

  return (
    <div className="grid xl:grid-cols-[minmax(0,1fr)_420px] gap-6 items-start">
      <div className="space-y-3">
        {loaded && list.length === 0 && (
          <Card className="px-6 py-8 text-sm text-text-muted">
            Nenhum agendamento. Use para build noturno, teste de fumaça periódico ou atualizar a imagem base toda semana. Horários perdidos com o painel fora do ar não são compensados.
          </Card>
        )}
        {list.map((s) => (
          <Card key={s.id} className="p-5">
            <div className="flex flex-wrap items-start justify-between gap-3">
              <div className="min-w-0">
                <div className="font-semibold text-text">{s.human}</div>
                <div className="text-xs text-text-faint mt-0.5">
                  <span className="font-mono">{s.cron}</span>
                  {s.timezone ? ` · ${s.timezone}` : ' · UTC'}
                  {` · ${s.ref || 'branch padrão'}`}
                  {s.description ? ` · ${s.description}` : ''}
                </div>
                {s.vars && Object.keys(s.vars).length > 0 && (
                  <div className="flex flex-wrap gap-1.5 mt-2">
                    {Object.entries(s.vars).map(([k, v]) => <span key={k} className="ref-chip">{k}={v}</span>)}
                  </div>
                )}
              </div>
              <span className={s.enabled ? 'pill pill-live' : 'pill pill-idle'}><span className="pill-dot" />{s.enabled ? 'ligado' : 'pausado'}</span>
            </div>
            <div className="mt-3 text-xs text-text-muted">
              {s.next?.length ? (
                <>Próximas: {s.next.map((n) => new Date(n).toLocaleString('pt-BR', { weekday: 'short', day: '2-digit', month: '2-digit', hour: '2-digit', minute: '2-digit' })).join(' · ')}</>
              ) : (
                'Não dispara enquanto estiver pausado (ou com a pipeline desligada).'
              )}
            </div>
            {s.lastRunId && (
              <div className="mt-1 text-xs text-text-muted">
                Última: <Link className="hover:text-text underline-offset-4 hover:underline" to={`/cicd/runs/${s.lastRunId}`}>{runStatusLabel[s.lastStatus || ''] || s.lastStatus || 'ver'}</Link>
                {s.lastRunAt && !s.lastRunAt.startsWith('0001') ? ` · ${ago(s.lastRunAt)}` : ''}
              </div>
            )}
            {s.lastError && <div className="mt-2 text-xs text-tone-warning">{s.lastError}</div>}
            <div className="mt-4 flex flex-wrap gap-2">
              <Btn label={s.enabled ? 'Pausar' : 'Ligar'} size="sm" onClick={() => toggle(s)} />
              <Btn
                label="Editar"
                size="sm"
                variant="ghost"
                onClick={() => setForm({ id: s.id, cron: s.cron, timezone: s.timezone || '', ref: s.ref || '', description: s.description || '', vars: varsText(s.vars), enabled: s.enabled })}
              />
              <Btn label="Apagar" size="sm" variant="ghost" className="ml-auto" onClick={() => remove(s)} />
            </div>
          </Card>
        ))}
      </div>

      <Card className="p-6">
        <form onSubmit={save} className="space-y-4">
          <div className="section-title">{form.id ? 'Editar agendamento' : 'Novo agendamento'}</div>
          <div className="flex flex-wrap gap-1.5">
            {cronPresets.map((p) => (
              <button key={p.cron} type="button" className="chip-detect" data-on={form.cron === p.cron} onClick={() => setForm({ ...form, cron: p.cron })}>
                {p.label}
              </button>
            ))}
          </div>
          <Field label="Cron" hint="minuto hora dia mês dia-da-semana, ou @daily, @hourly. Intervalo mínimo de 5 min.">
            <input className="input font-mono" value={form.cron} onChange={(e) => setForm({ ...form, cron: e.target.value })} required />
          </Field>
          <div className="grid grid-cols-2 gap-3">
            <Field label="Fuso">
              <input className="input" value={form.timezone} onChange={(e) => setForm({ ...form, timezone: e.target.value })} placeholder="UTC" />
            </Field>
            <Field label="Branch">
              <input className="input" value={form.ref} onChange={(e) => setForm({ ...form, ref: e.target.value })} placeholder="padrão" />
            </Field>
          </div>
          <Field label="Descrição">
            <input className="input" value={form.description} onChange={(e) => setForm({ ...form, description: e.target.value })} placeholder="build noturno" maxLength={120} />
          </Field>
          <Field label="Variáveis" hint="Uma por linha, NOME=valor.">
            <textarea className="input font-mono text-[12.5px] min-h-[64px]" value={form.vars} onChange={(e) => setForm({ ...form, vars: e.target.value })} placeholder="SUITE=full" spellCheck={false} />
          </Field>
          {error && <div role="alert" className="alert-danger">{error}</div>}
          <div className="flex gap-2">
            <Btn label={busy ? 'Salvando…' : form.id ? 'Salvar' : 'Agendar'} variant="primary" type="submit" disabled={busy} />
            {form.id && <Btn label="Cancelar" variant="ghost" onClick={() => setForm(blank)} />}
          </div>
        </form>
      </Card>
    </div>
  )
}
