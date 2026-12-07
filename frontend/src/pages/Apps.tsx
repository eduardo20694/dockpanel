import { useCallback, useMemo, useRef, useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { cicd, type App, type ProxyStatus, type Run } from '../api/cicd'
import { accessSummary, ago, formatPercent, isDone, kindLabel, shortSha, statusBadge, statusLabel, triggerLabel } from '../lib/cicd'
import { useCanOperate } from '../lib/roles'
import { usePoll } from '../lib/usePoll'
import { useHost } from '../context/HostContext'
import { PageShell, PageInner, PageHeader, MetricCard, EmptyState } from '../components/ui'
import { BackendError, LoadingState } from '../components/BackendState'
import EdgePanel, { proxyRunning } from '../components/cicd/EdgePanel'

function repoShort(url?: string) {
  if (!url) return ''
  return url
    .replace(/^https?:\/\/(www\.)?/, '')
    .replace(/^git@/, '')
    .replace(/\.git$/, '')
    .replace(/^([^/:]+)[:/]/, '$1/')
}

export function appState(a: App): { label: string; cls: string } {
  const last = a.lastRun
  if (last && !isDone(last.status)) return { label: last.status === 'queued' ? 'na fila' : 'deploy rodando', cls: 'badge-brand' }
  if (a.stopped) return { label: 'parado', cls: 'badge-warning' }
  if (a.current && a.uptime?.state === 'down') return { label: 'fora do ar', cls: 'badge-critical' }
  if (last?.status === 'failed' && a.current) return { label: 'no ar · último deploy falhou', cls: 'badge-warning' }
  if (a.current) return { label: 'no ar', cls: 'badge-ok' }
  if (last?.status === 'failed') return { label: 'falhou', cls: 'badge-critical' }
  return { label: 'sem deploy', cls: 'badge-neutral' }
}

function AppCard({ a, hostLabel }: { a: App; hostLabel: string }) {
  const state = appState(a)
  const url = a.current?.url || (a.deploy.domains?.[0] ? `https://${a.deploy.domains[0]}` : '')
  const source = a.build.type === 'image' ? a.build.image : `${repoShort(a.repo.url)}${a.repo.branch ? ` · ${a.repo.branch}` : ''}`
  return (
    <Link to={`/apps/${a.id}`} className="card-hover p-5 block focus-ring group">
      <div className="flex items-start justify-between gap-3 mb-3">
        <div className="min-w-0">
          <div className="font-display font-semibold text-lg text-text truncate">{a.name}</div>
          <div className="text-xs text-text-muted font-mono truncate" title={source}>{source}</div>
        </div>
        <span className={`${state.cls} shrink-0`}>{state.label}</span>
      </div>
      <div className="flex flex-wrap gap-1.5 mb-3">
        <span className="badge-neutral">{a.build.type === 'auto' ? 'detecção automática' : kindLabel[a.build.type] || a.build.type}</span>
        {a.autoDeploy && a.build.type !== 'image' && <span className="badge-neutral">deploy no push</span>}
        {a.preview?.enabled && <span className="badge-neutral">previews</span>}
        {accessSummary(a.access) && (
          <span className="badge-neutral" title={accessSummary(a.access)}>
            protegida
          </span>
        )}
        {a.uptime && a.uptime.state !== 'down' && a.uptime.percent >= 0 && (
          <span className={a.uptime.percent >= 99 ? 'badge-ok' : 'badge-warning'} title="Disponibilidade nas últimas 24 h, medida pelo painel">
            {formatPercent(a.uptime.percent)} em 24 h
          </span>
        )}
        {hostLabel && <span className="badge-neutral">{hostLabel}</span>}
      </div>
      {url ? (
        <div className="text-sm text-tone-brand-strong truncate mb-3">{url.replace(/^https?:\/\//, '')}</div>
      ) : (
        <div className="text-sm text-text-faint mb-3">sem domínio</div>
      )}
      <div className="grid grid-cols-2 gap-3 text-xs border-t border-border-subtle pt-3">
        <div className="min-w-0">
          <div className="text-text-faint uppercase tracking-wider text-[10px] font-semibold mb-0.5">No ar</div>
          {a.current ? (
            <div className="text-text-secondary truncate">
              #{a.current.number}
              {a.current.commit ? ` · ${shortSha(a.current.commit)}` : ''} · {ago(a.current.at)}
            </div>
          ) : (
            <div className="text-text-faint">—</div>
          )}
        </div>
        <div className="min-w-0">
          <div className="text-text-faint uppercase tracking-wider text-[10px] font-semibold mb-0.5">Último deploy</div>
          {a.lastRun ? (
            <div className="flex items-center gap-1.5 min-w-0">
              <span className={`${statusBadge(a.lastRun.status)} !text-[10px]`}>{statusLabel[a.lastRun.status]}</span>
              <span className="text-text-muted truncate">{triggerLabel[a.lastRun.trigger] || a.lastRun.trigger} · {ago(a.lastRun.createdAt)}</span>
            </div>
          ) : (
            <div className="text-text-faint">nenhum</div>
          )}
        </div>
      </div>
    </Link>
  )
}

export default function Apps() {
  const canOperate = useCanOperate()
  const navigate = useNavigate()
  const { hosts } = useHost()
  const [apps, setApps] = useState<App[] | null>(null)
  const [runs, setRuns] = useState<Run[]>([])
  const [error, setError] = useState('')
  const [proxies, setProxies] = useState<ProxyStatus[] | null>(null)
  const [filter, setFilter] = useState('')
  const edgeRef = useRef<HTMLDivElement>(null)

  const load = useCallback(() => {
    Promise.all([cicd.apps(), cicd.allRuns(200)])
      .then(([a, r]) => {
        setApps(a.apps || [])
        setRuns(r.runs || [])
        setError('')
      })
      .catch((e: Error) => setError(e.message))
  }, [])
  usePoll(load, [load], 5000)

  const stats = useMemo(() => {
    const day = Date.now() - 24 * 3600 * 1000
    const recent = runs.filter((r) => new Date(r.createdAt).getTime() >= day)
    return {
      live: (apps || []).filter((a) => a.current && !a.stopped).length,
      down: (apps || []).filter((a) => a.current && !a.stopped && a.uptime?.state === 'down').length,
      today: recent.length,
      failed: recent.filter((r) => r.status === 'failed').length,
      running: runs.filter((r) => !isDone(r.status)).length,
    }
  }, [apps, runs])

  const hostLabel = (id?: string) => (hosts.length > 1 ? hosts.find((h) => h.id === id)?.label || id || '' : '')
  const needsProxy = useMemo(() => {
    if (!proxies || !apps) return false
    return apps.some((a) => (a.deploy.domains?.length || 0) > 0 && !proxyRunning(proxies.find((p) => p.hostId === (a.hostId || ''))))
  }, [apps, proxies])
  const shown = (apps || []).filter((a) => !filter || a.name.includes(filter.toLowerCase()) || (a.repo.url || a.build.image || '').toLowerCase().includes(filter.toLowerCase()))

  if (apps === null && !error) return <LoadingState label="Carregando apps…" />

  return (
    <PageShell>
      <PageInner wide>
        <PageHeader
          large
          title="Apps"
          description="Do git push ao ar: build, testes, scan de CVEs, deploy sem downtime com healthcheck, rollback automático, HTTPS e um ambiente por pull request."
          action={
            canOperate ? (
              <button type="button" className="btn-primary" onClick={() => navigate('/apps/new')}>
                Nova app
              </button>
            ) : undefined
          }
        />
        {error && (
          <div className="mb-5">
            <BackendError message={error} hint="O CI/CD guarda tudo em DATA_DIR/cicd. Confira se o backend está de pé." />
          </div>
        )}

        {needsProxy && (
          <div className="alert alert-warning mb-5 flex flex-wrap items-center justify-between gap-3">
            <span>Há apps com domínio em hosts sem o proxy de borda: os domínios não respondem até ele ser instalado.</span>
            <button type="button" className="btn-outline btn-sm" onClick={() => edgeRef.current?.scrollIntoView({ behavior: 'smooth' })}>
              Instalar o proxy
            </button>
          </div>
        )}

        <div className="grid grid-cols-2 lg:grid-cols-4 gap-4 mb-6">
          <MetricCard
            label="Apps"
            value={apps?.length ?? 0}
            tone={stats.down > 0 ? 'danger' : 'brand'}
            sub={stats.down > 0 ? `${stats.live - stats.down} no ar · ${stats.down} fora do ar` : `${stats.live} no ar`}
          />
          <MetricCard label="Deploys em 24h" value={stats.today} sub="todas as apps" />
          <MetricCard label="Falhas em 24h" value={stats.failed} tone={stats.failed > 0 ? 'danger' : 'success'} sub={stats.failed > 0 ? 'veja o log em Deploys' : 'tudo verde'} />
          <MetricCard label="Rodando agora" value={stats.running} tone={stats.running > 0 ? 'warning' : 'default'} sub={stats.running > 0 ? 'na fila ou em execução' : 'fila vazia'} />
        </div>

        {apps && apps.length > 0 && (
          <div className="flex items-center justify-between gap-3 mb-4">
            <input className="input max-w-xs" placeholder="Filtrar apps…" value={filter} onChange={(e) => setFilter(e.target.value)} />
            <Link to="/deploys" className="link text-sm">Ver todos os deploys →</Link>
          </div>
        )}

        {apps && apps.length === 0 ? (
          <div className="mb-8">
            <EmptyState
              title="Nenhuma app ainda"
              description="Conecte um repositório (GitHub, GitLab, Gitea, Bitbucket) ou uma imagem. O Dockpilot detecta a stack, constrói, testa e publica com HTTPS — e refaz tudo a cada push."
            />
            {canOperate && (
              <div className="text-center -mt-10 relative">
                <button type="button" className="btn-primary" onClick={() => navigate('/apps/new')}>
                  Conectar o primeiro repositório
                </button>
              </div>
            )}
          </div>
        ) : (
          <div className="grid sm:grid-cols-2 xl:grid-cols-3 gap-4 mb-10">
            {shown.map((a) => (
              <AppCard key={a.id} a={a} hostLabel={hostLabel(a.hostId)} />
            ))}
          </div>
        )}

        <div ref={edgeRef} className="scroll-mt-6">
          <EdgePanel onChange={setProxies} />
        </div>
      </PageInner>
    </PageShell>
  )
}
