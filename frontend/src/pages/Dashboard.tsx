import { useCallback, useEffect, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import { api } from '../api/client'
import type { CIOverview } from '../api/pipelineTypes'
import { cicd as appsApi, type Run as AppRun } from '../api/cicd'
import { useDelivery } from '../context/DeliveryContext'
import { useHost } from '../context/HostContext'
import { BackendError, LoadingState } from '../components/BackendState'
import { PageShell, PageInner, MetricCard, Card, Section } from '../components/ui'
import { StatusGlyph } from '../components/pipelines'
import { usePoll } from '../lib/usePoll'
import { ago, duration, refLabel } from '../lib/pipelines'
import {
  IconAlert, IconArrowRight, IconBox, IconCpu, IconGitBranch, IconImage, IconLayers, IconMemory, IconServer, IconShield, IconZap,
} from '../components/icons'

export default function Dashboard() {
  const { hostId, hostLabel, hostKind, hostRole } = useHost()
  const [data, setData] = useState<any>(null)
  const [security, setSecurity] = useState<any>(null)
  const [hostInfo, setHostInfo] = useState<any>(null)
  const [ci, setCi] = useState<CIOverview | null>(null)
  const [appRuns, setAppRuns] = useState<AppRun[] | null>(null)
  const delivery = useDelivery()
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const firstLoad = useRef(true)

  useEffect(() => {
    firstLoad.current = true
  }, [hostId])

  const load = useCallback(() => {
    const spin = firstLoad.current
    if (spin) setLoading(true)
    Promise.all([
      api.executive.summary(),
      api.security.audit(),
      api.system.info().catch(() => null),
      // Only the CI/CD that is on: the other one answers 409.
      delivery.pipelines ? api.cicd.overview().catch(() => null) : null,
      delivery.apps ? appsApi.allRuns(50).catch(() => null) : null,
    ])
      .then(([exec, sec, infoRes, ciRes, appRes]) => {
        setData(exec)
        setSecurity(sec)
        setHostInfo(infoRes?.info || infoRes)
        setCi(ciRes && typeof ciRes.runs24h === 'number' ? ciRes : null)
        setAppRuns(appRes && Array.isArray(appRes.runs) ? appRes.runs : null)
        setError(null)
      })
      .catch((e: Error) => setError(e.message))
      .finally(() => {
        if (spin) {
          setLoading(false)
          firstLoad.current = false
        }
      })
  }, [delivery.apps, delivery.pipelines])

  usePoll(load, [hostId, load])

  if (loading) return <LoadingState label="Sincronizando infraestrutura…" />
  if (error) return <BackendError page message={error} />

  const critical = data?.totalCritical ?? 0
  const warning = data?.totalWarning ?? 0
  const healthScore = Math.max(0, 100 - critical * 25 - warning * 5)
  const tone = healthScore >= 80 ? 'success' : healthScore >= 50 ? 'warning' : 'danger'
  const mem = hostInfo?.MemTotal || hostInfo?.memTotal
  const hosts = (data?.hosts || []).filter((h: any) => h.id !== 'local')
  const kind = hostKind === 'swarm' ? `Swarm ${hostRole === 'manager' ? 'manager' : hostRole === 'worker' ? 'worker' : ''}`.trim() : hostKind === 'podman' ? 'Podman' : 'Docker'

  return (
    <PageShell>
      <PageInner wide>
        <section className="hero-banner">
          <div className="flex flex-col lg:flex-row lg:items-center justify-between gap-8">
            <div className="min-w-0">
              <div className="flex flex-wrap items-center gap-2 mb-4">
                <span className={`pill ${critical ? 'pill-bad' : warning ? 'pill-warn' : 'pill-ok'}`}>
                  <span className="pill-dot" />
                  {critical ? `${critical} crítico(s)` : warning ? `${warning} aviso(s)` : 'Tudo saudável'}
                </span>
                <span className="pill pill-idle"><IconServer size={12} />{kind}</span>
              </div>
              <h1 className="font-display font-semibold text-[40px] sm:text-[48px] leading-[1.02] tracking-tight text-gradient">{hostLabel}</h1>
              <p className="mt-3 text-text-muted text-[15px] max-w-xl leading-relaxed">
                Diagnóstico, segurança, stacks e entregas do ambiente. Quando algo quebrar, o Dockpilot mostra o que mudou e o que fazer.
              </p>
              <div className="mt-6 flex flex-wrap gap-2.5">
                {critical > 0 ? (
                  <Link to="/broke" className="btn-primary"><IconZap size={15} />O que quebrou?</Link>
                ) : (
                  <Link to={delivery.pipelines ? '/cicd' : '/apps'} className="btn-primary"><IconGitBranch size={15} />Entregas</Link>
                )}
                <Link to="/containers" className="btn-outline">Containers</Link>
                <Link to="/security" className="btn-ghost">Auditoria de segurança</Link>
              </div>
            </div>
            <HealthRing score={healthScore} tone={tone} critical={critical} warning={warning} />
          </div>
        </section>

        {hostInfo && (
          <div className="grid grid-cols-2 lg:grid-cols-4 gap-4 mb-6">
            <MetricCard label="CPUs" value={hostInfo.NCPU ?? hostInfo.ncpu ?? '—'} icon={<IconCpu size={18} />} />
            <MetricCard label="Memória" value={mem ? `${Math.round(mem / 1e9)} GB` : '—'} icon={<IconMemory size={18} />} />
            <MetricCard label="Containers" value={hostInfo.Containers ?? hostInfo.containers ?? '—'} icon={<IconBox size={18} />} tone="brand" />
            <MetricCard label="Imagens" value={hostInfo.Images ?? hostInfo.images ?? '—'} icon={<IconImage size={18} />} />
          </div>
        )}

        <div className="grid grid-cols-2 lg:grid-cols-4 gap-4 mb-10">
          <MetricCard label="Crítico" value={critical} tone={critical ? 'danger' : 'default'} icon={<IconAlert size={18} />} sub="containers com falha" />
          <MetricCard label="Aviso" value={warning} tone={warning ? 'warning' : 'default'} icon={<IconAlert size={18} />} sub="pedem atenção" />
          <MetricCard label="Stacks" value={data?.stacksCritical ?? 0} tone={data?.stacksCritical ? 'danger' : 'default'} sub="com falha" icon={<IconLayers size={18} />} />
          <MetricCard label="Segurança" value={data?.securityCritical ?? 0} tone={data?.securityCritical ? 'danger' : 'success'} sub="riscos críticos" icon={<IconShield size={18} />} />
        </div>

        {data?.diskPressure && (
          <div className="alert-warning mb-8">Pressão de disco: mais de 5 GB recuperáveis em imagens soltas. <Link to="/cleanup" className="link">Limpar</Link></div>
        )}

        <div className="grid lg:grid-cols-5 gap-6">
          <div className="lg:col-span-3 space-y-0">
            <Section title="Problemas recentes" action={<Link to="/problems" className="text-xs font-semibold text-text-faint hover:text-text">Ver todos</Link>}>
              <Card className="overflow-hidden">
                {(data?.topProblems || []).length === 0 && (
                  <div className="px-6 py-12 text-center">
                    <div className="mx-auto mb-3 w-10 h-10 glyph glyph-ok"><IconShield size={18} /></div>
                    <div className="text-sm font-semibold text-text">Nenhum problema detectado</div>
                    <div className="text-xs text-text-faint mt-1">Crash loop, OOM e saídas com erro aparecem aqui.</div>
                  </div>
                )}
                {(data?.topProblems || []).map((p: any) => (
                  <Link key={p.containerId} to={`/investigate/${p.containerId}`} className="list-item group">
                    <div className="flex items-center gap-3.5 min-w-0">
                      <span className="glyph glyph-bad w-8 h-8"><IconAlert size={15} /></span>
                      <div className="min-w-0">
                        <div className="font-semibold text-text truncate">{p.name}</div>
                        <div className="text-xs text-text-faint truncate">{p.reason}</div>
                      </div>
                    </div>
                    <IconArrowRight size={16} className="text-text-faint group-hover:text-text group-hover:translate-x-0.5 transition-transform" />
                  </Link>
                ))}
              </Card>
            </Section>

            {ci && (
              <Section title={delivery.apps && appRuns ? 'Pipelines' : 'Entregas'} action={<Link to="/cicd" className="text-xs font-semibold text-text-faint hover:text-text">Abrir pipelines</Link>}>
                <Card className="overflow-hidden">
                  <div className="grid grid-cols-3 divide-x divide-border-subtle border-b border-border-subtle">
                    <MiniStat label="Execuções 24h" value={ci.runs24h} />
                    <MiniStat label="Sucesso" value={ci.runs24h ? `${Math.round(ci.successRate * 100)}%` : '—'} tone={ci.runs24h && ci.successRate < 0.8 ? 'warn' : 'ok'} />
                    <MiniStat label="Deploys 24h" value={ci.deploys24h} />
                  </div>
                  {(ci.recent || []).slice(0, 4).map((r) => (
                    <Link key={r.id} to={`/cicd/runs/${r.id}`} className="list-item group">
                      <div className="flex items-center gap-3.5 min-w-0">
                        <StatusGlyph status={r.status} size="sm" />
                        <div className="min-w-0">
                          <div className="text-[13px] font-semibold text-text truncate">{r.pipelineName} <span className="text-text-faint font-normal">#{r.number}</span></div>
                          <div className="text-xs text-text-faint truncate">{r.commitMessage || 'Execução manual'} · {refLabel(r)}</div>
                        </div>
                      </div>
                      <span className="text-xs text-text-faint whitespace-nowrap">{r.durationSeconds ? duration(r.durationSeconds) : ago(r.createdAt)}</span>
                    </Link>
                  ))}
                  {(ci.recent || []).length === 0 && (
                    <div className="px-6 py-8 text-center text-sm text-text-muted">
                      Nenhuma execução ainda. <Link to="/cicd/pipelines/novo" className="link">Criar um pipeline</Link>
                    </div>
                  )}
                </Card>
              </Section>
            )}

            {appRuns && <AppDeliveries runs={appRuns} title={ci ? 'Apps' : 'Entregas'} />}
          </div>

          <div className="lg:col-span-2">
            <Section title="Segurança">
              <Card glow className="p-5">
                {security ? (
                  <div className="grid grid-cols-3 gap-2.5 mb-5">
                    <SecStat label="Crítico" value={security.criticalCount} cls="text-tone-danger" />
                    <SecStat label="Aviso" value={security.warningCount} cls="text-tone-warning" />
                    <SecStat label=":latest" value={security.latestTagCount} cls="text-text" />
                  </div>
                ) : (
                  <span className="text-text-muted text-sm">—</span>
                )}
                <Link to="/security" className="link text-sm inline-flex items-center gap-1.5">
                  Auditoria completa <IconArrowRight size={14} />
                </Link>
              </Card>
            </Section>

            <Section title="Alertas">
              <Card className="overflow-hidden max-h-64 overflow-y-auto">
                {(data?.recentAlerts || []).length === 0 && <div className="p-6 text-sm text-text-muted text-center">Nenhum alerta.</div>}
                {(data?.recentAlerts || []).map((a: any, i: number) => (
                  <div key={i} className="list-item !py-3">
                    <div className="min-w-0">
                      <div className="font-semibold text-tone-danger text-[13px] truncate">{a.title}</div>
                      <div className="text-text-faint font-mono text-[11px] mt-0.5 truncate">{a.containerName}</div>
                    </div>
                  </div>
                ))}
              </Card>
            </Section>

            {hosts.length > 0 && (
              <Section title="Ambientes">
                <div className="space-y-2.5">
                  {hosts.map((h: any) => (
                    <Card key={h.id} hover className="px-4 py-3.5 flex items-center justify-between gap-3">
                      <div className="flex items-center gap-3 min-w-0">
                        <span className={`status-dot ${h.online ? 'status-dot-online' : 'status-dot-offline'}`} />
                        <div className="min-w-0">
                          <div className="font-semibold text-text text-[13px] truncate">{h.label}</div>
                          <div className="text-[11px] text-text-faint font-mono">{h.id}</div>
                        </div>
                      </div>
                      <div className="flex items-center gap-3 text-[11px] text-text-muted tabular-nums whitespace-nowrap">
                        <span><b className="text-tone-danger">{h.critical}</b> crít.</span>
                        <span><b className="text-tone-warning">{h.warning}</b> aviso</span>
                        {h.diskReclaimGB > 0 && <span className="text-tone-brand font-semibold">~{h.diskReclaimGB.toFixed(1)} GB</span>}
                      </div>
                    </Card>
                  ))}
                </div>
              </Section>
            )}
          </div>
        </div>
      </PageInner>
    </PageShell>
  )
}

function HealthRing({ score, tone, critical, warning }: { score: number; tone: 'success' | 'warning' | 'danger'; critical: number; warning: number }) {
  const r = 54
  const c = 2 * Math.PI * r
  const color = tone === 'success' ? 'var(--c-success)' : tone === 'warning' ? 'var(--c-warning)' : 'var(--c-danger)'
  return (
    <div className="flex items-center gap-6 shrink-0">
      <div className="relative w-[148px] h-[148px]">
        <svg viewBox="0 0 128 128" className="w-full h-full -rotate-90 overflow-visible" aria-hidden>
          <defs>
            <linearGradient id="ring-grad" x1="0" y1="0" x2="1" y2="1">
              <stop offset="0%" stopColor={color} />
              <stop offset="100%" stopColor="var(--c-accent)" />
            </linearGradient>
          </defs>
          <circle cx="64" cy="64" r={r} fill="none" strokeWidth="10" className="ring-track" opacity="0.6" />
          <circle
            cx="64" cy="64" r={r} fill="none" strokeWidth="10" strokeLinecap="round" stroke="url(#ring-grad)"
            strokeDasharray={c} strokeDashoffset={c * (1 - score / 100)}
            style={{ transition: 'stroke-dashoffset 1s cubic-bezier(0.16, 1, 0.3, 1)', filter: `drop-shadow(0 0 10px ${color})` }}
          />
        </svg>
        <div className="absolute inset-0 flex flex-col items-center justify-center">
          <div className="font-display text-[40px] font-semibold tabular-nums leading-none text-text">{score}</div>
          <div className="text-[10px] font-semibold uppercase tracking-[0.18em] text-text-faint mt-1.5">saúde</div>
        </div>
      </div>
      <div className="space-y-2.5">
        <div className="stat-box">
          <div className="text-[10px] font-semibold uppercase tracking-[0.14em] text-text-faint mb-0.5">Crítico</div>
          <div className="text-xl font-display font-semibold text-tone-danger tabular-nums">{critical}</div>
        </div>
        <div className="stat-box">
          <div className="text-[10px] font-semibold uppercase tracking-[0.14em] text-text-faint mb-0.5">Aviso</div>
          <div className="text-xl font-display font-semibold text-tone-warning tabular-nums">{warning}</div>
        </div>
      </div>
    </div>
  )
}

function AppDeliveries({ runs, title }: { runs: AppRun[]; title: string }) {
  const since = Date.now() - 24 * 3600 * 1000
  const day = runs.filter((r) => new Date(r.createdAt).getTime() >= since)
  const finished = day.filter((r) => r.status === 'success' || r.status === 'failed')
  const ok = finished.filter((r) => r.status === 'success').length
  const rate = finished.length ? ok / finished.length : 0
  const deploys = day.filter((r) => r.status === 'success' && !r.preview).length
  return (
    <Section title={title} action={<Link to="/deploys" className="text-xs font-semibold text-text-faint hover:text-text">Abrir deploys</Link>}>
      <Card className="overflow-hidden">
        <div className="grid grid-cols-3 divide-x divide-border-subtle border-b border-border-subtle">
          <MiniStat label="Deploys 24h" value={day.length} />
          <MiniStat label="Sucesso" value={finished.length ? `${Math.round(rate * 100)}%` : '—'} tone={finished.length && rate < 0.8 ? 'warn' : 'ok'} />
          <MiniStat label="No ar 24h" value={deploys} />
        </div>
        {runs.slice(0, 4).map((r) => (
          <Link key={r.id} to={`/runs/${r.id}`} className="list-item group">
            <div className="flex items-center gap-3.5 min-w-0">
              <StatusGlyph status={r.status} size="sm" />
              <div className="min-w-0">
                <div className="text-[13px] font-semibold text-text truncate">{r.app} <span className="text-text-faint font-normal">#{r.number}</span></div>
                <div className="text-xs text-text-faint truncate">{r.message || (r.rollbackOf ? 'Rollback' : 'Deploy manual')}{r.branch ? ` · ${r.branch}` : ''}</div>
              </div>
            </div>
            <span className="text-xs text-text-faint whitespace-nowrap">{ago(r.createdAt)}</span>
          </Link>
        ))}
        {runs.length === 0 && (
          <div className="px-6 py-8 text-center text-sm text-text-muted">
            Nenhum deploy ainda. <Link to="/apps/new" className="link">Criar uma app</Link>
          </div>
        )}
      </Card>
    </Section>
  )
}

function MiniStat({ label, value, tone }: { label: string; value: number | string; tone?: 'ok' | 'warn' }) {
  return (
    <div className="px-5 py-4">
      <div className="text-[10px] font-semibold uppercase tracking-[0.14em] text-text-faint mb-1.5">{label}</div>
      <div className={`font-display text-2xl font-semibold tabular-nums ${tone === 'warn' ? 'text-tone-warning' : tone === 'ok' ? 'text-tone-success' : 'text-text'}`}>{value}</div>
    </div>
  )
}

function SecStat({ label, value, cls }: { label: string; value: number; cls: string }) {
  return (
    <div className="text-center rounded-xl px-2 py-3" style={{ background: 'var(--c-overlay)', border: '1px solid var(--c-border)' }}>
      <div className={`text-2xl font-display font-semibold tabular-nums ${cls}`}>{value ?? 0}</div>
      <div className="text-[10px] text-text-faint font-semibold uppercase tracking-[0.12em] mt-1">{label}</div>
    </div>
  )
}
