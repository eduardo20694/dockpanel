import { Fragment } from 'react'
import type { LiteStep } from '../lib/specLite'
import { IconArrowRight, IconBox, IconCode, IconGitBranch, IconLock, IconRocket } from './icons'

const KIND = {
  checkout: { label: 'checkout', Icon: IconGitBranch },
  run: { label: 'run', Icon: IconCode },
  build: { label: 'build', Icon: IconBox },
  deploy: { label: 'deploy', Icon: IconRocket },
} as const

function detail(s: LiteStep): string {
  switch (s.kind) {
    case 'run':
      return s.image || 'sem image'
    case 'build':
      return (s.buildImage || 'dockpilot/<pipeline>') + (s.push ? ' · push' : '')
    case 'deploy':
      return [s.deployType || '?', s.target].filter(Boolean).join(' · ')
  }
}

/** The steps of a pipeline as a left-to-right flow; click a step to jump to it. */
export default function PipelineGraph({
  steps,
  requireApproval,
  onPick,
}: {
  steps: LiteStep[]
  requireApproval?: boolean
  onPick?: (line: number) => void
}) {
  if (steps.length === 0) {
    return <div className="text-xs text-text-faint py-3">Os passos aparecem aqui conforme o YAML é escrito.</div>
  }
  const firstDeploy = steps.findIndex((s) => s.kind === 'deploy')
  const nodes: { key: string; el: JSX.Element }[] = [
    {
      key: 'checkout',
      el: (
        <div className="pipe-node" data-kind="checkout">
          <span className="pipe-kind flex items-center gap-1.5"><IconGitBranch size={12} />checkout</span>
          <span className="text-[13px] font-semibold text-text">código do commit</span>
          <span className="text-[11px] text-text-faint">automático</span>
        </div>
      ),
    },
  ]
  steps.forEach((s, i) => {
    if (requireApproval && i === firstDeploy) {
      nodes.push({
        key: 'gate',
        el: (
          <div className="pipe-gate" title="O deploy espera alguém aprovar">
            <IconLock size={14} />
            aprovação
          </div>
        ),
      })
    }
    const { Icon, label } = KIND[s.kind]
    nodes.push({
      key: `${i}-${s.name}`,
      el: (
        <button type="button" className="pipe-node" data-kind={s.kind} onClick={() => onPick?.(s.line)} title={`Ir para a linha ${s.line}`}>
          <span className="pipe-kind flex items-center gap-1.5">
            <Icon size={12} />
            {label}
            <span className="ml-auto font-mono font-medium normal-case tracking-normal text-text-faint">#{i + 1}</span>
          </span>
          <span className="text-[13px] font-semibold text-text truncate">{s.name}</span>
          <span className="text-[11px] text-text-muted font-mono truncate">{detail(s)}</span>
          {s.kind === 'run' && s.run && <span className="text-[11px] text-text-faint font-mono truncate">$ {s.run}</span>}
          {(s.only?.length || s.timeout || s.artifacts) && (
            <span className="flex flex-wrap gap-1 mt-0.5">
              {s.only?.length ? <span className="badge-neutral !text-[10px]">só {s.only.join(', ')}</span> : null}
              {s.timeout ? <span className="badge-neutral !text-[10px]">⏱ {s.timeout}</span> : null}
              {s.artifacts ? <span className="badge-neutral !text-[10px]">{s.artifacts} artefato{s.artifacts > 1 ? 's' : ''}</span> : null}
            </span>
          )}
        </button>
      ),
    })
  })
  return (
    <div className="pipe-graph" aria-label="Passos da pipeline">
      {nodes.map((n, i) => (
        <Fragment key={n.key}>
          {i > 0 && (
            <span className="pipe-edge" aria-hidden>
              <IconArrowRight size={14} />
            </span>
          )}
          {n.el}
        </Fragment>
      ))}
    </div>
  )
}
