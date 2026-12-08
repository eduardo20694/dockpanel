import { useState } from 'react'
import { Link } from 'react-router-dom'
import { api } from '../api/client'
import type { PreviewEnv } from '../api/pipelineTypes'
import { Btn, Card } from './ui'
import { IconArrowRight, IconRocket } from './icons'
import { ago, shortSha } from '../lib/pipelines'

/** "web → http://host:32768" from the backend, as label and link. */
export function splitPreviewURL(u: string): { service: string; href: string } {
  const i = u.indexOf(' → ')
  if (i < 0) return { service: '', href: u }
  return { service: u.slice(0, i), href: u.slice(i + 3) }
}

export function PreviewLinks({ urls }: { urls?: string[] }) {
  if (!urls?.length) return null
  return (
    <span className="flex flex-wrap gap-1.5">
      {urls.map((u) => {
        const { service, href } = splitPreviewURL(u)
        return (
          <a key={u} href={href} target="_blank" rel="noreferrer noopener" className="preview-link" title={`Abrir ${service || href}`}>
            {service && <span className="text-text-faint">{service}</span>}
            <span className="font-mono">{href.replace(/^https?:\/\//, '')}</span>
            <IconArrowRight size={11} />
          </a>
        )
      })}
    </span>
  )
}

const STATUS = {
  active: { label: 'no ar', cls: 'pill-ok' },
  failed: { label: 'falhou', cls: 'pill-bad' },
  removed: { label: 'removido', cls: 'pill-idle' },
} as const

/** The environments of pull requests, live ones first; removed ones fold away. */
export default function PreviewList({ previews, onChange }: { previews: PreviewEnv[]; onChange: () => void }) {
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const [showOld, setShowOld] = useState(false)
  const live = previews.filter((p) => p.status !== 'removed')
  const old = previews.filter((p) => p.status === 'removed')

  async function remove(p: PreviewEnv) {
    if (!confirm(`Derrubar o preview do PR #${p.pr} (${p.target})? Containers, volumes e a imagem do PR saem do host.`)) return
    setBusy(p.id)
    setError('')
    try {
      await api.cicd.removePreview(p.id)
      onChange()
    } catch (e: any) {
      setError(e.message)
    } finally {
      setBusy('')
    }
  }

  const row = (p: PreviewEnv) => {
    const st = STATUS[p.status] || STATUS.removed
    return (
      <div key={p.id} className="preview-row" data-status={p.status}>
        <div className="min-w-0 flex-1 space-y-1.5">
          <div className="flex flex-wrap items-center gap-2">
            <span className="font-display text-[14px] font-semibold text-text">PR #{p.pr}</span>
            <span className={`pill ${st.cls}`}><span className="pill-dot" />{st.label}</span>
            <span className="ref-chip">{p.pipelineName}</span>
            <span className="ref-chip ref-chip-host">{p.type} · {p.target}</span>
          </div>
          {p.title && <div className="text-[13px] text-text-secondary truncate">{p.title}</div>}
          {p.status === 'active' && <PreviewLinks urls={p.urls} />}
          {p.status === 'active' && !p.urls?.length && <div className="text-xs text-text-faint">No ar, sem portas publicadas: acesse pela rede interna do host.</div>}
          {p.error && <div className="text-xs text-tone-danger break-words">{p.error}</div>}
          <div className="text-[11px] text-text-faint flex flex-wrap gap-x-3 gap-y-0.5">
            {p.commit && <span className="font-mono">{shortSha(p.commit)}</span>}
            {p.author && <span>{p.author}</span>}
            {p.baseRef && <span>→ {p.baseRef}</span>}
            <span>{p.status === 'removed' ? `removido ${ago(p.removedAt)}${p.removedReason ? ` · ${p.removedReason}` : ''}` : `atualizado ${ago(p.updatedAt)}`}</span>
            {p.runId && <Link to={`/cicd/runs/${p.runId}`} className="hover:text-text underline-offset-4 hover:underline">execução</Link>}
          </div>
        </div>
        {p.status !== 'removed' && (
          <Btn label={busy === p.id ? 'Removendo…' : 'Remover'} size="sm" variant="danger" onClick={() => remove(p)} disabled={!!busy} />
        )}
      </div>
    )
  }

  return (
    <Card className="overflow-hidden">
      {error && <div role="alert" className="alert-danger m-4">{error}</div>}
      {live.length === 0 ? (
        <div className="flex items-center gap-3 px-5 py-6 text-[13px] text-text-muted">
          <IconRocket size={16} />
          Nenhum preview no ar. Abra um pull request para a branch da pipeline e ele sobe aqui, com link.
        </div>
      ) : (
        <div className="divide-y divide-border-subtle">{live.map(row)}</div>
      )}
      {old.length > 0 && (
        <div className="border-t border-border-subtle">
          <button type="button" className="w-full text-left px-5 py-3 text-xs text-text-faint hover:text-text" onClick={() => setShowOld((v) => !v)}>
            {showOld ? 'Esconder' : 'Mostrar'} {old.length} removido{old.length > 1 ? 's' : ''}
          </button>
          {showOld && <div className="divide-y divide-border-subtle opacity-75">{old.map(row)}</div>}
        </div>
      )}
    </Card>
  )
}
