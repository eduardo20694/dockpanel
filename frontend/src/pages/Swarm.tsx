import { useCallback, useEffect, useRef, useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { api } from '../api/client'
import type { ClusterNode, SwarmCluster } from '../api/swarmTypes'
import { useHost } from '../context/HostContext'
import { PageShell, PageInner, PageHeader, Card, Section, Btn, MetricCard } from '../components/ui'
import { IconCpu, IconMemory, IconServer, IconSync } from '../components/icons'
import { formatBytes } from '../lib/format'
import { ago } from '../lib/pipelines'
import { useCanOperate } from '../lib/roles'

const AGENT: Record<string, { label: string; cls: string; hint: string }> = {
  self: { label: 'este manager', cls: 'pill-live', hint: 'O Dockpilot roda aqui e lê este node pelo próprio socket.' },
  online: { label: 'agente online', cls: 'pill-ok', hint: 'Containers, logs, métricas e terminal deste node no Dockpilot.' },
  offline: { label: 'agente sem resposta', cls: 'pill-bad', hint: '' },
  starting: { label: 'agente subindo', cls: 'pill-warn', hint: '' },
  missing: { label: 'sem agente', cls: 'pill-idle', hint: 'Só o que o manager vê: papel, estado e tarefas.' },
}

export default function Swarm() {
  const { hostId, hostKind, hostRole, hostLabel, hostDetail, hosts, setHostId, refresh } = useHost()
  const navigate = useNavigate()
  const [cluster, setCluster] = useState<SwarmCluster | null>(null)
  const [services, setServices] = useState<{ name: string; image: string; replicas: number; running: number; stack?: string; mode?: string }[]>([])
  const [stacks, setStacks] = useState<{ name: string; services: string[] }[]>([])
  const [error, setError] = useState('')
  const [scanning, setScanning] = useState(false)
  const [notice, setNotice] = useState('')
  const known = useRef('')
  const canOperate = useCanOperate()

  const isManager = hostKind === 'swarm' && hostRole === 'manager'

  // New nodes become hosts on the server: reload the host list when the set
  // of nodes with an agent changes, so the switcher shows them.
  const take = useCallback(
    (c: SwarmCluster) => {
      c = { ...c, nodes: c.nodes || [] }
      setCluster(c)
      const ids = c.nodes.filter((n) => n.hostId).map((n) => n.hostId).sort().join(',')
      if (known.current && ids !== known.current) refresh()
      known.current = ids
    },
    [refresh],
  )

  useEffect(() => {
    let stop = false
    const load = () =>
      api.swarm
        .cluster()
        .then((c) => {
          if (!stop) take(c)
        })
        .catch(() => {})
    load()
    const t = setInterval(load, 15000)
    return () => {
      stop = true
      clearInterval(t)
    }
  }, [take])

  const loadServices = useCallback(() => {
    if (!isManager) {
      setServices([])
      setStacks([])
      setError('')
      return
    }
    Promise.all([api.swarm.services(), api.swarm.stacks()])
      .then(([s, st]) => {
        setServices(s.services || [])
        setStacks(st.stacks || [])
        setError('')
      })
      .catch((e: Error) => setError(e.message))
  }, [isManager])

  useEffect(loadServices, [loadServices, hostId])

  async function rollbackService(name: string) {
    if (!window.confirm(`Voltar o serviço ${name} para a configuração anterior (docker service rollback)?`)) return
    setNotice('')
    try {
      await api.swarm.rollback(name)
      setNotice(`${name} voltou para a configuração anterior.`)
      loadServices()
    } catch (e: any) {
      setError(e.message)
    }
  }

  async function scan() {
    setScanning(true)
    try {
      take(await api.swarm.scan())
      refresh()
    } catch (e: any) {
      setError(e.message)
    } finally {
      setScanning(false)
    }
  }

  function open(n: ClusterNode) {
    if (!n.hostId) return
    setHostId(n.hostId)
    navigate('/containers')
  }

  const nodes = cluster?.nodes || []
  const managers = nodes.filter((n) => n.role === 'manager').length
  const reachable = nodes.filter((n) => n.agent === 'online' || n.agent === 'self').length
  const ready = nodes.filter((n) => n.state === 'ready').length
  const cpus = nodes.reduce((a, n) => a + (n.cpus || 0), 0)
  const mem = nodes.reduce((a, n) => a + (n.memoryBytes || 0), 0)
  const managerLabel = hosts.find((h) => h.id === cluster?.managerHost)?.label

  return (
    <PageShell>
      <PageInner wide>
        <PageHeader
          large
          eyebrow="Cluster"
          title="Swarm"
          description="O cluster inteiro a partir do manager: cada node com o agente do Dockpilot vira um ambiente, com containers, logs, métricas, terminal e alertas, sem configurar nada à mão."
          badge={
            cluster?.manager ? (
              <span className="flex flex-wrap gap-2">
                <span className="pill pill-ok"><span className="pill-dot" />{nodes.length} node{nodes.length === 1 ? '' : 's'}</span>
                {cluster.lastScan && <span className="pill pill-idle" title="A descoberta roda a cada 20 s"><span className="pill-dot" />lido {ago(cluster.lastScan)}</span>}
              </span>
            ) : undefined
          }
          action={cluster?.enabled ? <Btn label={scanning ? 'Procurando…' : 'Procurar nodes agora'} icon={<IconSync size={15} />} onClick={scan} disabled={scanning} /> : undefined}
        />
        {error && <div role="alert" className="alert-danger mb-6">{error}</div>}
        {notice && <div role="status" className="alert-success mb-6">{notice}</div>}
        {cluster?.error && <div className="alert-warning mb-6"><span>Descoberta: {cluster.error}</span></div>}

        {cluster && !cluster.manager && (
          <Card className="p-6 mb-8">
            <div className="section-title">Nenhum manager do Swarm</div>
            <p className="text-sm text-text-secondary">
              {hostKind === 'swarm' && hostRole === 'worker' ? `${hostLabel} é worker. ${hostDetail}` : 'Nenhum ambiente configurado é manager de um Swarm.'} Instale o
              Dockpilot num manager e ele passa a enxergar todos os nodes sozinho.
            </p>
            <InstallHint service={cluster.service} />
          </Card>
        )}

        {cluster?.manager && (
          <>
            <div className="grid grid-cols-2 lg:grid-cols-4 gap-4 mb-8">
              <MetricCard label="Nodes" value={nodes.length} sub={`${managers} manager${managers === 1 ? '' : 's'} · ${nodes.length - managers} worker${nodes.length - managers === 1 ? '' : 's'}`} tone="brand" icon={<IconServer size={16} />} />
              <MetricCard label="Prontos" value={`${ready}/${nodes.length}`} sub={ready === nodes.length ? 'todos ready' : `${nodes.length - ready} fora do ar`} tone={ready === nodes.length ? 'success' : 'warning'} />
              <MetricCard label="Com agente" value={`${reachable}/${nodes.length}`} sub={cluster.serviceFound ? `serviço ${cluster.service}${cluster.keyed ? ' · com chave' : ''}` : 'agente não instalado'} tone={reachable === nodes.length ? 'success' : 'warning'} />
              <MetricCard label="CPUs" value={Math.round(cpus * 10) / 10} sub={`${formatBytes(mem)} de memória`} icon={<IconCpu size={16} />} />
            </div>

            {!cluster.serviceFound && (
              <div className="alert-info mb-6 block">
                <div className="font-semibold mb-1">Instale o agente para ver dentro de cada node</div>
                <div className="text-sm">
                  O manager já mostra todos os nodes e as tarefas. Com o serviço <code className="font-mono">{cluster.service}</code> rodando em modo global, cada node aparece como ambiente.
                </div>
                <InstallHint service={cluster.service} />
              </div>
            )}

            <Section title="Nodes" action={managerLabel ? <span className="text-xs text-text-faint">lido pelo manager {managerLabel}</span> : undefined}>
              <div className="grid md:grid-cols-2 xl:grid-cols-3 gap-4">
                {nodes.map((n) => (
                  <NodeCard key={n.id} n={n} current={n.hostId === hostId} onOpen={() => open(n)} />
                ))}
              </div>
            </Section>
          </>
        )}

        {isManager ? (
          <>
            <Section title="Serviços">
              <Card className="overflow-hidden">
                <div className="overflow-x-auto">
                  <table className="data-table">
                    <thead><tr><th>Nome</th><th>Imagem</th><th>Réplicas</th><th>Stack</th><th></th></tr></thead>
                    <tbody>
                      {services.map((s) => (
                        <tr key={s.name}>
                          <td className="font-semibold">{s.name}</td>
                          <td className="font-mono text-sm">{s.image}</td>
                          <td className="tabular-nums">{s.mode === 'global' ? `${s.running} · global` : `${s.running}/${s.replicas}`}</td>
                          <td>{s.stack || '—'}</td>
                          <td className="text-right">
                            {canOperate && (
                              <button type="button" className="text-sm font-semibold" aria-label={`Rollback de ${s.name}`} onClick={() => rollbackService(s.name)}>
                                Rollback
                              </button>
                            )}
                          </td>
                        </tr>
                      ))}
                      {services.length === 0 && <tr><td colSpan={5} className="text-text-muted">Nenhum serviço.</td></tr>}
                    </tbody>
                  </table>
                </div>
              </Card>
            </Section>
            <Section title="Stacks" action={canOperate ? <Link to="/swarm/nova-stack" className="btn-primary btn-sm">Nova stack</Link> : undefined}>
              <Card className="overflow-hidden">
                {stacks.length === 0 ? (
                  <p className="text-sm text-text-muted p-5">Nenhuma stack com o rótulo do Swarm.</p>
                ) : (
                  <ul>
                    {stacks.map((s) => (
                      <li key={s.name} className="px-5 py-3 border-b border-border last:border-0 flex flex-wrap items-center justify-between gap-3">
                        <span className="min-w-0">
                          <span className="font-semibold">{s.name}</span>{' '}
                          <span className="text-text-secondary text-sm">{s.services.join(', ')}</span>
                        </span>
                        <Link to={`/swarm/stacks/${encodeURIComponent(s.name)}`} className="btn-outline btn-sm" aria-label={`${canOperate ? 'Editar' : 'Versões de'} ${s.name}`}>
                          {canOperate ? 'Editar' : 'Versões'}
                        </Link>
                      </li>
                    ))}
                  </ul>
                )}
              </Card>
            </Section>
          </>
        ) : (
          cluster?.manager &&
          cluster.managerHost && (
            <Card className="p-5 flex flex-wrap items-center justify-between gap-3">
              <span className="text-sm text-text-secondary">Serviços, stacks, secrets e configs ficam no manager. Você está em {hostLabel}.</span>
              <Btn label="Abrir o manager" variant="primary" size="sm" onClick={() => setHostId(cluster.managerHost!)} />
            </Card>
          )
        )}
      </PageInner>
    </PageShell>
  )
}

function NodeCard({ n, current, onOpen }: { n: ClusterNode; current: boolean; onOpen: () => void }) {
  const a = AGENT[n.agent] || AGENT.missing
  const down = n.state !== 'ready'
  const note = n.agentError || (n.agent === 'missing' ? a.hint : '')
  return (
    <Card hover={!!n.hostId} className="p-5 flex flex-col gap-3.5">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <div className="flex items-center gap-2">
            <span className={`node-dot ${down ? 'node-dot-down' : ''}`} aria-hidden />
            <span className="font-display text-[15px] font-semibold tracking-tight text-text truncate">{n.hostname}</span>
          </div>
          <div className="text-xs text-text-faint font-mono mt-0.5 truncate">
            {n.addr || n.id.slice(0, 12)}
            {n.engine ? ` · Docker ${n.engine}` : ''}
          </div>
        </div>
        <span className="flex flex-wrap justify-end gap-1.5 shrink-0">
          <span className={`ref-chip ${n.role === 'manager' ? 'ref-chip-host' : ''}`}>{n.leader ? 'líder' : n.role}</span>
          {down && <span className="badge-critical">{n.state}</span>}
          {n.availability !== 'active' && <span className="badge-neutral">{n.availability}</span>}
        </span>
      </div>
      <div className="grid grid-cols-3 gap-2 text-center">
        <Stat icon={<IconCpu size={13} />} value={n.cpus ? `${Math.round(n.cpus * 10) / 10}` : '—'} label="CPU" />
        <Stat icon={<IconMemory size={13} />} value={n.memoryBytes ? formatBytes(n.memoryBytes) : '—'} label="memória" />
        <Stat value={String(n.tasks)} label={n.tasks === 1 ? 'tarefa' : 'tarefas'} />
      </div>
      <div className="flex items-center justify-between gap-3 pt-3 border-t border-border-subtle mt-auto">
        <span className="min-w-0">
          <span className={`pill ${a.cls}`} title={n.agentError || a.hint}>
            <span className="pill-dot" />
            {a.label}
          </span>
          {note && <span className="block text-[11px] text-text-faint mt-1.5 leading-snug">{note}</span>}
        </span>
        {n.hostId && (current ? <span className="text-xs text-text-faint shrink-0">aberto</span> : <Btn label="Abrir" size="sm" variant="primary" onClick={onOpen} />)}
      </div>
    </Card>
  )
}

function Stat({ icon, value, label }: { icon?: JSX.Element; value: string; label: string }) {
  return (
    <div className="rounded-lg px-2 py-2" style={{ background: 'var(--c-overlay)' }}>
      <div className="text-[13px] font-semibold text-text tabular-nums flex items-center justify-center gap-1">
        {icon}
        {value}
      </div>
      <div className="text-[10px] uppercase tracking-wide text-text-faint mt-0.5">{label}</div>
    </div>
  )
}

function InstallHint({ service }: { service: string }) {
  const stack = service.endsWith('_agent') ? service.slice(0, -'_agent'.length) : 'dockpilot'
  const cmd = stack === 'dockpilot' ? './deploy/swarm/install.sh' : `DOCKPILOT_STACK=${stack} ./deploy/swarm/install.sh`
  return <pre className="code-block mt-3 text-[12px] whitespace-pre-wrap">{`# num manager, na pasta do repositório\n${cmd}`}</pre>
}
