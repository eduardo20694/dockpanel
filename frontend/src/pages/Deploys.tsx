import { useCallback, useMemo, useState } from 'react'
import { Link, useParams } from 'react-router-dom'
import { cicd, type Run } from '../api/cicd'
import { ago, duration, isDone, shortSha, statusBadge, statusLabel, triggerLabel } from '../lib/cicd'
import { usePoll } from '../lib/usePoll'
import { PageShell, PageInner, PageHeader, Card } from '../components/ui'
import { BackendError } from '../components/BackendState'
import RunView from '../components/cicd/RunView'

const filters = [
  { id: '', label: 'Todos' },
  { id: 'active', label: 'Rodando' },
  { id: 'failed', label: 'Falhas' },
  { id: 'success', label: 'Sucesso' },
  { id: 'preview', label: 'Previews' },
]

/** Every CI/CD run of the organization, newest first. */
export default function Deploys() {
  const [runs, setRuns] = useState<Run[] | null>(null)
  const [error, setError] = useState('')
  const [filter, setFilter] = useState('')
  const load = useCallback(() => {
    cicd
      .allRuns(200)
      .then((r) => {
        setRuns(r.runs || [])
        setError('')
      })
      .catch((e: Error) => setError(e.message))
  }, [])
  usePoll(load, [load], 4000)

  const shown = useMemo(
    () =>
      (runs || []).filter((r) => {
        switch (filter) {
          case 'active':
            return !isDone(r.status)
          case 'failed':
            return r.status === 'failed'
          case 'success':
            return r.status === 'success'
          case 'preview':
            return !!r.preview
        }
        return true
      }),
    [runs, filter],
  )

  return (
    <PageShell>
      <PageInner wide>
        <PageHeader large title="Deploys" description="Todas as execuções do CI/CD: push, deploy hook, manual, rollback e previews. Clique para ver o log." />
        {error && <BackendError message={error} />}
        <div className="flex flex-wrap gap-1.5 mb-4">
          {filters.map((f) => (
            <button key={f.id} type="button" onClick={() => setFilter(f.id)} className={`btn-outline btn-sm ${filter === f.id ? 'ring-1 ring-accent-border bg-gradient-brand-subtle' : ''}`}>
              {f.label}
            </button>
          ))}
        </div>
        <Card className="overflow-hidden">
          <table className="data-table">
            <thead>
              <tr>
                <th>App</th>
                <th>Status</th>
                <th>Origem</th>
                <th>Versão</th>
                <th>Duração</th>
                <th>Quando</th>
              </tr>
            </thead>
            <tbody>
              {shown.map((r) => (
                <tr key={r.id}>
                  <td>
                    <Link to={`/runs/${r.id}`} className="link font-semibold">
                      {r.app} #{r.number}
                    </Link>
                  </td>
                  <td>
                    <span className={statusBadge(r.status)}>{statusLabel[r.status]}</span>
                  </td>
                  <td className="text-xs">
                    {r.preview ? <span className="badge-neutral mr-1">PR #{r.preview}</span> : null}
                    {triggerLabel[r.trigger] || r.trigger}
                    {r.actor && <div className="text-text-faint truncate max-w-[200px]">{r.actor}</div>}
                  </td>
                  <td className="text-xs max-w-[320px]">
                    {r.commit && <span className="font-mono">{shortSha(r.commit)} </span>}
                    {r.image && !r.commit && <span className="font-mono">{r.image}</span>}
                    {r.message && <div className="text-text-muted truncate" title={r.message}>{r.message}</div>}
                    {r.error && <div className="text-tone-danger truncate" title={r.error}>{r.error}</div>}
                  </td>
                  <td className="text-xs tabular-nums">{duration(r.startedAt, r.endedAt)}</td>
                  <td className="text-xs text-text-muted" title={new Date(r.createdAt).toLocaleString('pt-BR')}>{ago(r.createdAt)}</td>
                </tr>
              ))}
              {runs && shown.length === 0 && (
                <tr>
                  <td colSpan={6} className="text-text-muted">
                    {runs.length === 0 ? (
                      <>
                        Nenhum deploy ainda. <Link to="/apps" className="link">Conecte uma app</Link>.
                      </>
                    ) : (
                      'Nada neste filtro.'
                    )}
                  </td>
                </tr>
              )}
              {!runs && !error && (
                <tr>
                  <td colSpan={6} className="text-text-muted">Carregando…</td>
                </tr>
              )}
            </tbody>
          </table>
        </Card>
      </PageInner>
    </PageShell>
  )
}

/** One run, full screen. */
export function RunPage() {
  const { id = '' } = useParams()
  return (
    <PageShell>
      <PageInner wide>
        <div className="mb-5">
          <Link to="/deploys" className="text-xs text-text-muted hover:text-text">← Deploys</Link>
        </div>
        <RunView key={id} runId={id} showApp />
      </PageInner>
    </PageShell>
  )
}
