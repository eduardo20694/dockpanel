import { ReactNode } from 'react'
import { Link } from 'react-router-dom'
import { useDelivery } from '../context/DeliveryContext'
import { useIsAdmin } from '../lib/roles'
import { LoadingState } from './BackendState'
import { PageInner, PageShell } from './ui'

const names = {
  apps: { title: 'Apps', other: 'Pipelines', otherTo: '/cicd', what: 'repositório que vira app com domínio, HTTPS e rollback' },
  pipelines: { title: 'Pipelines', other: 'Apps', otherTo: '/apps', what: 'passos em YAML que fazem deploy em compose, stack do Swarm ou serviço' },
} as const

/** Shows the screen only while its CI/CD is on in Organização → Entrega. */
export default function DeliveryGate({ side, children }: { side: 'apps' | 'pipelines'; children: ReactNode }) {
  const delivery = useDelivery()
  const admin = useIsAdmin()
  if (delivery.loading) return <LoadingState />
  if (delivery[side]) return <>{children}</>

  const n = names[side]
  const otherOn = delivery[side === 'apps' ? 'pipelines' : 'apps']
  return (
    <PageShell>
      <PageInner>
        <section role="status" aria-labelledby="delivery-off-title" className="card relative overflow-hidden px-8 py-14 text-center max-w-2xl mx-auto mt-6">
          <div className="pointer-events-none absolute inset-0" aria-hidden style={{ background: 'radial-gradient(28rem 14rem at 50% 0%, var(--c-accent-muted), transparent 70%)' }} />
          <div className="relative">
            <p className="text-xs uppercase tracking-[0.18em] text-text-muted mb-3">Entrega (CI/CD)</p>
            <h1 id="delivery-off-title" className="font-display font-semibold text-2xl tracking-tight text-text mb-3">
              As {n.title.toLowerCase()} estão desligadas neste painel
            </h1>
            <p className="text-sm text-text-muted max-w-md mx-auto leading-relaxed">
              {n.title}: {n.what}. {admin ? 'Você pode ligar em Organização → Entrega.' : 'Um admin pode ligar em Organização → Entrega.'}
              {otherOn ? ` Enquanto isso, as ${n.other.toLowerCase()} estão ligadas.` : ''}
            </p>
            <div className="mt-7 flex flex-wrap justify-center gap-3">
              {admin && (
                <Link to="/settings#entrega" className="btn-primary">
                  Escolher a entrega
                </Link>
              )}
              {otherOn && (
                <Link to={n.otherTo} className="btn-outline">
                  Abrir {n.other}
                </Link>
              )}
            </div>
          </div>
        </section>
      </PageInner>
    </PageShell>
  )
}
