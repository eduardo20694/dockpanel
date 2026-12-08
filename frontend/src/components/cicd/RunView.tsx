import { useEffect, useMemo, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import { cicd, type Run, type Step } from '../../api/cicd'
import { ago, duration, isDone, shortSha, statusBadge, statusLabel, stepLabel, triggerLabel } from '../../lib/cicd'
import { useCanOperate } from '../../lib/roles'

const MAX_LOG = 1_500_000
const MAX_LINES = 5000
// eslint-disable-next-line no-control-regex
const ANSI = /\x1b\[[0-9;?]*[ -/]*[@-~]/g

function stepIcon(status: string) {
  switch (status) {
    case 'success':
      return <span className="text-tone-success">✔</span>
    case 'failed':
      return <span className="text-tone-danger">✗</span>
    case 'running':
      return <span className="inline-block w-3 h-3 rounded-full border-2 border-transparent border-t-brand animate-spin" />
    case 'skipped':
    case 'cancelled':
      return <span className="text-text-faint">↷</span>
    default:
      return <span className="text-text-faint">○</span>
  }
}

export function StepList({ steps }: { steps: Step[] }) {
  return (
    <ol className="space-y-1.5">
      {steps.map((s) => (
        <li
          key={s.name}
          className={`rounded-lg border px-3 py-2 text-sm ${
            s.status === 'running'
              ? 'border-accent-border bg-gradient-brand-subtle'
              : s.status === 'failed'
                ? 'border-danger-border bg-danger-muted'
                : 'border-border bg-surface/40'
          }`}
        >
          <div className="flex items-center gap-2.5">
            <span className="w-4 text-center shrink-0">{stepIcon(s.status)}</span>
            <span className={`font-medium ${s.status === 'pending' || s.status === 'skipped' ? 'text-text-muted' : 'text-text'}`}>
              {stepLabel[s.name] || s.name}
            </span>
            <span className="ml-auto text-xs text-text-faint tabular-nums">
              {s.startedAt ? duration(s.startedAt, s.endedAt) : ''}
            </span>
          </div>
          {s.detail && (
            <div className={`mt-1 pl-6 text-xs break-words ${s.status === 'failed' ? 'text-tone-danger' : 'text-text-muted'}`}>{s.detail}</div>
          )}
        </li>
      ))}
    </ol>
  )
}

function lineClass(line: string) {
  if (line.startsWith('▶')) return 'text-tone-brand-strong font-semibold mt-2'
  if (line.startsWith('✔')) return 'text-tone-success'
  if (line.startsWith('↷')) return 'text-text-faint'
  if (line.startsWith('↩') || /^(✗|erro|error|fatal|failed)\b/i.test(line)) return 'text-tone-danger'
  if (/\b(warn|warning|aviso)\b/i.test(line)) return 'text-tone-warning'
  return ''
}

export function RunSummary({ run }: { run: Run }) {
  return (
    <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-text-muted">
      <span className={statusBadge(run.status)}>{statusLabel[run.status] || run.status}</span>
      <span>{triggerLabel[run.trigger] || run.trigger}{run.actor ? ` · ${run.actor}` : ''}</span>
      {run.promotedFrom && (
        <span>
          de{' '}
          <Link className="link" to={`/apps/${run.promotedFrom.appId}?run=${run.promotedFrom.runId}`}>
            {run.promotedFrom.app} #{run.promotedFrom.number}
          </Link>
        </span>
      )}
      {run.preview ? <span className="badge-neutral">PR #{run.preview}</span> : null}
      {run.branch && <span className="font-mono">{run.branch}</span>}
      {run.commit && <span className="font-mono">{shortSha(run.commit)}</span>}
      {run.image && <span className="font-mono truncate max-w-[280px]" title={run.image}>{run.image}</span>}
      {run.startedAt && <span className="tabular-nums">{duration(run.startedAt, run.endedAt)}</span>}
      <span>{ago(run.createdAt)}</span>
      {run.scan && (
        <span className={run.scan.critical > 0 ? 'text-tone-danger' : run.scan.high > 0 ? 'text-tone-warning' : ''}>
          CVEs: {run.scan.critical} críticas · {run.scan.high} altas
        </span>
      )}
    </div>
  )
}

/** Follows a run: steps on the side, the log streamed over SSE. */
export default function RunView({ runId, onFinished, showApp }: { runId: string; onFinished?: (run: Run) => void; showApp?: boolean }) {
  const [run, setRun] = useState<Run | null>(null)
  const [log, setLog] = useState('')
  const [error, setError] = useState('')
  const [live, setLive] = useState(false)
  const [follow, setFollow] = useState(true)
  const [busy, setBusy] = useState(false)
  const boxRef = useRef<HTMLDivElement>(null)
  const finished = useRef(onFinished)
  finished.current = onFinished
  const canOperate = useCanOperate()

  useEffect(() => {
    setRun(null)
    setLog('')
    setError('')
    setFollow(true)
    let ended = false
    const es = new EventSource(cicd.streamUrl(runId))
    // Each (re)connection starts from the beginning of the log.
    es.onopen = () => {
      setLog('')
      setLive(true)
    }
    es.addEventListener('run', (e) => {
      try {
        setRun(JSON.parse((e as MessageEvent).data))
      } catch {
        /* ignore a malformed frame */
      }
    })
    es.addEventListener('log', (e) => {
      try {
        const chunk = String(JSON.parse((e as MessageEvent).data)).replace(ANSI, '').replace(/\r(?!\n)/g, '\n')
        setLog((prev) => {
          const next = prev + chunk
          return next.length > MAX_LOG ? next.slice(next.length - MAX_LOG) : next
        })
      } catch {
        /* ignore */
      }
    })
    es.addEventListener('done', () => {
      ended = true
      es.close()
      setLive(false)
      cicd
        .run(runId)
        .then((r) => {
          setRun(r.run)
          finished.current?.(r.run)
        })
        .catch(() => {})
    })
    es.onerror = () => {
      setLive(false)
      if (ended) return
      // The browser reconnects by itself; stop only when the run is gone.
      cicd.run(runId).catch((err: Error) => {
        setError(err.message)
        es.close()
      })
    }
    return () => {
      ended = true
      es.close()
    }
  }, [runId])

  useEffect(() => {
    if (follow && boxRef.current) boxRef.current.scrollTop = boxRef.current.scrollHeight
  }, [log, follow])

  const lines = useMemo(() => {
    const all = log.split('\n')
    return { hidden: Math.max(0, all.length - MAX_LINES), shown: all.slice(-MAX_LINES) }
  }, [log])

  function onScroll() {
    const el = boxRef.current
    if (!el) return
    const atBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 40
    if (atBottom !== follow) setFollow(atBottom)
  }

  async function cancel() {
    if (!run) return
    setBusy(true)
    try {
      await cicd.cancel(run.id)
    } catch (e: any) {
      setError(e.message)
    } finally {
      setBusy(false)
    }
  }

  function download() {
    const blob = new Blob([log], { type: 'text/plain;charset=utf-8' })
    const a = document.createElement('a')
    a.href = URL.createObjectURL(blob)
    a.download = `${run?.app || 'run'}-${run?.number || runId}.log`
    a.click()
    setTimeout(() => URL.revokeObjectURL(a.href), 1000)
  }

  return (
    <div className="grid lg:grid-cols-[280px_1fr] gap-4">
      <div className="space-y-4 min-w-0">
        {run ? (
          <>
            <div className="card-bordered p-4">
              <div className="flex items-start justify-between gap-2 mb-2">
                <div className="min-w-0">
                  {showApp && (
                    <Link to={`/apps/${run.appId}`} className="link text-sm font-semibold">
                      {run.app}
                    </Link>
                  )}
                  <div className="font-display font-bold text-lg">#{run.number}</div>
                </div>
                <span className={statusBadge(run.status)}>{statusLabel[run.status] || run.status}</span>
              </div>
              {run.message && <div className="text-sm text-text-secondary mb-2 break-words">{run.message}</div>}
              <RunSummary run={run} />
              {run.url && run.status === 'success' && (
                <a href={run.url} target="_blank" rel="noreferrer noopener" className="mt-3 inline-block link text-sm break-all">
                  {run.url} ↗
                </a>
              )}
              {run.error && <div className="mt-3 text-xs text-tone-danger break-words">{run.error}</div>}
              {run.guard && (
                <div className="mt-3 alert alert-warning !text-xs !px-3 !py-2.5 !font-normal">
                  <div>
                    <span className="font-semibold">↩ Derrubada pela guarda pós-deploy:</span> {run.guard}
                  </div>
                </div>
              )}
              {canOperate && !isDone(run.status) && (
                <button type="button" className="btn-danger btn-sm mt-3" disabled={busy} onClick={cancel}>
                  {busy ? 'Cancelando…' : 'Cancelar'}
                </button>
              )}
            </div>
            <StepList steps={run.steps || []} />
          </>
        ) : (
          <div className="card-bordered p-4 text-sm text-text-muted">{error || 'Conectando…'}</div>
        )}
      </div>

      <div className="card-bordered overflow-hidden flex flex-col min-h-[420px] max-h-[75vh] min-w-0">
        <div className="flex items-center justify-between gap-3 px-4 py-2.5 border-b border-border bg-panel2">
          <div className="flex items-center gap-2 text-xs text-text-muted">
            {live && run && !isDone(run.status) ? <span className="live-dot w-2 h-2" /> : null}
            <span className="font-mono">log{run ? ` · ${run.app} #${run.number}` : ''}</span>
          </div>
          <div className="flex items-center gap-2">
            {!follow && (
              <button type="button" className="btn-outline btn-sm" onClick={() => setFollow(true)}>
                Seguir o fim
              </button>
            )}
            <button type="button" className="btn-ghost btn-sm" onClick={() => navigator.clipboard?.writeText(log)}>
              Copiar
            </button>
            <button type="button" className="btn-ghost btn-sm" onClick={download}>
              Baixar
            </button>
          </div>
        </div>
        <div ref={boxRef} onScroll={onScroll} className="flex-1 overflow-auto p-4 font-mono text-xs leading-relaxed text-text-secondary bg-surface">
          {lines.hidden > 0 && <div className="text-text-faint mb-2">… {lines.hidden} linhas anteriores (use Baixar para o log inteiro)</div>}
          {log === '' ? (
            <span className="text-text-faint">{run && !isDone(run.status) ? 'Aguardando a primeira linha…' : 'Sem log.'}</span>
          ) : (
            lines.shown.map((l, i) => (
              <div key={i} className={`whitespace-pre-wrap break-all ${lineClass(l)}`}>
                {l || ' '}
              </div>
            ))
          )}
        </div>
      </div>
    </div>
  )
}
