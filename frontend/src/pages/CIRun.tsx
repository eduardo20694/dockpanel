import { useEffect, useMemo, useRef, useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { api } from '../api/client'
import { useAuth } from '../context/AuthContext'
import { PageShell, PageInner, PageHeader, Card, Btn, Section } from '../components/ui'
import { RunStatusPill, StatusGlyph } from '../components/pipelines'
import { ago, duration, elapsed, isActive, refLabel, shortSha, triggerLabel } from '../lib/pipelines'
import { LoadingState, BackendError } from '../components/BackendState'
import { useRunFeed } from '../lib/useRunFeed'
import { PreviewLinks } from '../components/PreviewList'
import { DiagnosisCard } from '../components/devops'
import type { Diagnosis } from '../api/pipelineTypes'

export default function CIRunPage() {
  const { id = '' } = useParams()
  const navigate = useNavigate()
  const { user } = useAuth()
  const { run, setRun, log, logDone, error, mode } = useRunFeed(id)
  const [actionError, setActionError] = useState('')
  const [busy, setBusy] = useState('')
  const [now, setNow] = useState(Date.now())
  const logRef = useRef<HTMLDivElement>(null)
  const stick = useRef(true)
  const [diag, setDiag] = useState<Diagnosis | null>(null)
  const failed = run?.status === 'failed' || run?.status === 'rolled_back'

  // Once a run fails, explain why (step, error lines, likely cause, what changed).
  useEffect(() => {
    setDiag(null)
    if (!failed || !run) return
    let stop = false
    api.cicd.diagnosis(run.id).then((d) => !stop && setDiag(d)).catch(() => {})
    return () => {
      stop = true
    }
  }, [failed, run?.id, logDone])

  useEffect(() => {
    if (!run || !isActive(run)) return
    const t = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(t)
  }, [run])

  useEffect(() => {
    const el = logRef.current
    if (el && stick.current) el.scrollTop = el.scrollHeight
  }, [log])

  const lines = useMemo(() => log.split('\n').filter((l, i, a) => i < a.length - 1 || l !== ''), [log])

  async function act(kind: 'cancel' | 'approve' | 'retry' | 'redeploy') {
    if (!run) return
    setBusy(kind)
    setActionError('')
    try {
      const r = await api.cicd[kind](run.id)
      if (kind === 'retry' || kind === 'redeploy') {
        navigate(`/cicd/runs/${r.id}`)
      } else {
        setRun(r)
      }
    } catch (e: any) {
      setActionError(e.message)
    } finally {
      setBusy('')
    }
  }

  function jumpTo(step: string) {
    const el = logRef.current
    if (!el) return
    const target = el.querySelector<HTMLElement>(`[data-step="${CSS.escape(step)}"]`)
    if (target) {
      stick.current = false
      el.scrollTo({ top: target.offsetTop - 8, behavior: 'smooth' })
    }
  }

  if (error && !run) return <BackendError page message={error} hint="A execução pode ter sido removida pela retenção (400 por organização)." />
  if (!run) return <LoadingState label="Carregando execução…" />

  const active = isActive(run)
  const total = run.durationSeconds ?? elapsed(run.startedAt, run.finishedAt, now)
  const hasDeploy = (run.steps || []).some((s) => s.kind === 'deploy')
  const selfApproval = run.actor && user && run.actor === user.email && user.role !== 'admin'

  return (
    <PageShell>
      <PageInner wide>
        <div className="mb-4 text-xs text-text-faint">
          <Link to="/cicd" className="hover:text-text">Pipelines</Link>
          <span className="mx-1.5">/</span>
          <Link to={`/cicd/pipelines/${run.pipelineId}`} className="hover:text-text">{run.pipelineName}</Link>
          <span className="mx-1.5">/</span>
          <span className="text-text-muted">#{run.number}</span>
        </div>
        <PageHeader
          title={`${run.pipelineName} #${run.number}`}
          description={run.commitMessage || (run.deployOnly ? 'Redeploy de uma execução anterior' : undefined)}
          badge={<RunStatusPill status={run.status} />}
          action={
            <div className="flex flex-wrap gap-2 justify-end">
              {run.status === 'waiting_approval' && (
                <Btn label={busy === 'approve' ? 'Aprovando…' : 'Aprovar deploy'} variant="primary" onClick={() => act('approve')} disabled={!!busy || !!selfApproval} />
              )}
              {active && <Btn label={busy === 'cancel' ? 'Cancelando…' : 'Cancelar'} variant="danger" onClick={() => act('cancel')} disabled={!!busy} />}
              {!active && <Btn label="Executar de novo" onClick={() => act('retry')} disabled={!!busy} />}
              {!active && run.status === 'success' && hasDeploy && <Btn label="Redeploy" onClick={() => act('redeploy')} disabled={!!busy} />}
            </div>
          }
        />

        {actionError && <div role="alert" className="alert-danger mb-6">{actionError}</div>}
        {run.status === 'waiting_approval' && (
          <div className="alert-warning mb-6">
            <span>
              Os testes e o build passaram. O deploy em <strong>{run.hostId || 'host padrão'}</strong> espera uma aprovação (até 24 h).
              {selfApproval && ' Quem disparou a execução não pode aprovar o próprio deploy.'}
            </span>
          </div>
        )}
        {run.error && !active && !diag && (
          <div className={run.status === 'rolled_back' ? 'alert-warning mb-6' : run.status === 'cancelled' ? 'alert-info mb-6' : 'alert-danger mb-6'}>
            <span className="font-mono text-[13px] break-all">{run.error}</span>
          </div>
        )}
        {diag && diag.failed && <DiagnosisCard d={diag} onRetry={() => act('retry')} onJump={jumpTo} />}

        <div className="run-meta mb-8">
          <Meta
            label="Ref"
            value={
              <span className="flex flex-wrap gap-1.5">
                <span className="ref-chip">{refLabel(run)}</span>
                {run.baseRef && <span className="ref-chip">→ {run.baseRef}</span>}
                {run.preview && <span className="ref-chip ref-chip-host" title="Este PR sobe num ambiente próprio, separado de produção">preview</span>}
                {Object.entries(run.vars || {}).map(([k, v]) => (
                  <span key={k} className="ref-chip" title="Variável desta execução">{k}={v.length > 24 ? `${v.slice(0, 24)}…` : v}</span>
                ))}
              </span>
            }
          />
          <Meta label="Commit" value={<span className="font-mono">{shortSha(run.commit)}</span>} />
          <Meta label="Autor" value={run.author || '—'} />
          <Meta label="Origem" value={`${triggerLabel[run.trigger] || run.trigger}${run.actor ? ` · ${run.actor}` : ''}`} />
          <Meta label="Duração" value={<span className="tabular-nums">{duration(total)}</span>} />
          <Meta label="Criada" value={ago(run.createdAt, now)} />
        </div>

        <div className="grid lg:grid-cols-[300px_minmax(0,1fr)] gap-6 items-start">
          <div className="space-y-6 lg:sticky lg:top-4">
            <Card className="p-2">
              <div className="px-3 pt-2 pb-3 section-title mb-0">Passos</div>
              <ol className="steps">
                {(run.steps || []).map((s, i) => {
                  const d = elapsed(s.startedAt, s.finishedAt, now)
                  return (
                    <li key={`${s.name}-${i}`}>
                      <button type="button" className="step" data-status={s.status} onClick={() => jumpTo(s.name)}>
                        <StatusGlyph status={s.status} size="sm" />
                        <span className="min-w-0 flex-1 text-left">
                          <span className="block truncate text-[13px] font-semibold text-text">{s.name}</span>
                          <span className="block truncate text-[11px] text-text-faint">{s.kind}{s.detail ? ` · ${s.detail}` : ''}</span>
                        </span>
                        <span className="text-[11px] tabular-nums text-text-faint">{d !== undefined ? duration(d) : ''}</span>
                      </button>
                    </li>
                  )
                })}
                {(run.steps || []).length === 0 && <li className="px-3 py-4 text-xs text-text-faint">Os passos aparecem quando o repositório for lido.</li>}
              </ol>
            </Card>

            {(run.images?.length || 0) > 0 && (
              <Card className="p-5">
                <div className="section-title">Imagens</div>
                <ul className="space-y-1.5">
                  {run.images!.map((img) => <li key={img} className="font-mono text-xs text-text-secondary break-all">{img}</li>)}
                </ul>
              </Card>
            )}
            {(run.deploys?.length || 0) > 0 && (
              <Card className="p-5">
                <div className="section-title">Deploys</div>
                <ul className="space-y-3">
                  {run.deploys!.map((d, i) => (
                    <li key={i} className="flex items-start gap-3">
                      <StatusGlyph status={d.healthy ? 'success' : 'failed'} size="sm" />
                      <div className="min-w-0">
                        <div className="text-[13px] font-semibold text-text">{d.type} · {d.target}</div>
                        <div className="text-[11px] text-text-faint break-all">{d.hostId || 'host padrão'}{d.image ? ` · ${d.image}` : ''}</div>
                        {d.urls?.length ? <div className="mt-2"><PreviewLinks urls={d.urls} /></div> : null}
                      </div>
                    </li>
                  ))}
                </ul>
              </Card>
            )}
          </div>

          <Section title="Log" className="mb-0" action={
              active && !logDone ? (
                <span className="pill pill-live" title={mode === 'stream' ? 'Recebendo eventos do servidor em tempo real' : 'Atualizando a cada 1–2 s'}>
                  <span className="pill-dot" />
                  {mode === 'stream' ? 'ao vivo' : 'atualizando'}
                </span>
              ) : (
                <span className="text-[11px] text-text-faint">{active ? '' : 'concluído'}</span>
              )
            }>
            <div
              className="log-view"
              ref={logRef}
              onScroll={(e) => {
                const el = e.currentTarget
                stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 40
              }}
              aria-label="Log da execução"
            >
              {lines.length === 0 && <div className="log-line log-sys">{active ? 'Esperando o executor…' : 'Sem log.'}</div>}
              {lines.map((l, i) => {
                const kind = classify(l)
                const step = kind === 'step' ? stepName(l) : undefined
                return (
                  <div key={i} className={`log-line log-${kind}`} data-step={step}>
                    <span className="log-n">{i + 1}</span>
                    <span className="log-t">{l}</span>
                  </div>
                )
              })}
              {active && <div className="log-line log-sys"><span className="log-n" /><span className="log-cursor" /></div>}
            </div>
          </Section>
        </div>
      </PageInner>
    </PageShell>
  )
}

function Meta({ label, value }: { label: string; value: React.ReactNode }) {
  return (
    <div className="min-w-0">
      <div className="text-[10px] font-bold uppercase tracking-[0.14em] text-text-faint mb-1.5">{label}</div>
      <div className="text-[13px] font-medium text-text truncate">{value}</div>
    </div>
  )
}

function classify(line: string): string {
  const i = line.indexOf('] ▸ ')
  if (i < 0 || i > 12) return 'out'
  const msg = line.slice(i + 4)
  if (msg.startsWith('━━')) return 'step'
  if (msg.startsWith('✔')) return 'ok'
  if (msg.startsWith('✖')) return 'err'
  if (msg.startsWith('↺') || msg.startsWith('⏸') || msg.startsWith('aviso')) return 'warn'
  return 'sys'
}

function stepName(line: string): string | undefined {
  const m = line.match(/━━ passo \d+\/\d+ · (.+) \([a-z]+\) ━━/)
  return m?.[1]
}
