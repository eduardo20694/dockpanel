import { Link, useNavigate } from 'react-router-dom'
import type { CIRun } from '../api/pipelineTypes'
import { ago, duration, elapsed, refLabel, runStatusLabel, runTone, shortSha, stepStatusLabel, triggerLabel } from '../lib/pipelines'

export function RunStatusPill({ status, step }: { status: string; step?: boolean }) {
  const tone = runTone(status)
  const label = (step ? stepStatusLabel : runStatusLabel)[status] || status
  return (
    <span className={`pill pill-${tone}`}>
      <span className="pill-dot" />
      {label}
    </span>
  )
}

export function StatusGlyph({ status, size = 'md' }: { status: string; size?: 'sm' | 'md' }) {
  const tone = runTone(status)
  const s = size === 'sm' ? 'w-5 h-5' : 'w-7 h-7'
  // The icon is drawn for the eye; screen readers get the status in words.
  return (
    <>
    <span className="sr-only">{runStatusLabel[status] || stepStatusLabel[status] || status}</span>
    <span className={`glyph glyph-${tone} ${s}`} aria-hidden>
      {tone === 'ok' && (
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.6"><path d="M5 12.5l4.5 4.5L19 7.5" strokeLinecap="round" strokeLinejoin="round" /></svg>
      )}
      {tone === 'bad' && (
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.6"><path d="M7 7l10 10M17 7L7 17" strokeLinecap="round" /></svg>
      )}
      {tone === 'warn' && (
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.4"><path d="M12 7v6M12 17h.01" strokeLinecap="round" /></svg>
      )}
      {tone === 'live' && (status === 'queued' ? <span className="glyph-queue" /> : <span className="glyph-spin" />)}
      {tone === 'idle' && (
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.4"><path d="M7 12h10" strokeLinecap="round" /></svg>
      )}
    </span>
    </>
  )
}

export function RunsTable({ runs, showPipeline = true, empty = 'Nenhuma execução ainda.' }: { runs: CIRun[]; showPipeline?: boolean; empty?: string }) {
  const navigate = useNavigate()
  return (
    <div className="overflow-x-auto">
      <table className="data-table">
        <thead>
          <tr>
            <th className="w-10"><span className="sr-only">Status</span></th>
            {showPipeline && <th>Pipeline</th>}
            <th>Commit</th>
            <th>Ref</th>
            <th>Origem</th>
            <th>Duração</th>
            <th className="text-right">Quando</th>
          </tr>
        </thead>
        <tbody>
          {runs.map((r) => (
            <tr key={r.id} className="cursor-pointer" onClick={() => navigate(`/cicd/runs/${r.id}`)}>
              <td><StatusGlyph status={r.status} size="sm" /></td>
              {showPipeline && (
                <td>
                  <div className="font-semibold text-text">{r.pipelineName}</div>
                  <div className="text-xs text-text-faint">#{r.number} · {runStatusLabel[r.status] || r.status}</div>
                </td>
              )}
              <td className="max-w-[320px]">
                {/* The row opens on click; the link makes it reachable by keyboard too. */}
                <Link to={`/cicd/runs/${r.id}`} className="block truncate text-text hover:underline focus-ring rounded" onClick={(e) => e.stopPropagation()}>
                  {r.commitMessage || (r.deployOnly ? 'Redeploy' : 'Execução manual')}
                  {!showPipeline && <span className="sr-only"> · execução #{r.number}</span>}
                </Link>
                <div className="text-xs text-text-faint font-mono">{shortSha(r.commit)}{r.author ? ` · ${r.author}` : ''}</div>
              </td>
              <td><span className="ref-chip">{refLabel(r)}</span></td>
              <td className="text-text-muted">{triggerLabel[r.trigger] || r.trigger}</td>
              <td className="tabular-nums text-text-muted">{duration(r.durationSeconds ?? elapsed(r.startedAt, r.finishedAt))}</td>
              <td className="text-right text-text-muted whitespace-nowrap">{ago(r.createdAt)}</td>
            </tr>
          ))}
          {runs.length === 0 && (
            <tr>
              <td colSpan={showPipeline ? 7 : 6} className="text-text-muted text-center py-10">{empty}</td>
            </tr>
          )}
        </tbody>
      </table>
    </div>
  )
}
