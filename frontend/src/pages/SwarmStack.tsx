// The editor of a Swarm stack: open the compose of a stack that is running
// (even one deployed from Portainer or the CLI), change it and deploy, with
// the node of each placement checked first, every version kept and a way
// back to any of them.

import { lazy, Suspense, useCallback, useEffect, useMemo, useState } from 'react'
import { Link, useLocation, useNavigate, useParams } from 'react-router-dom'
import { api, ApiError } from '../api/client'
import type { ClusterNode, PlacementProblem, SwarmStackCurrent, SwarmStackResult, SwarmStackRevision } from '../api/swarmTypes'
import { useHost } from '../context/HostContext'
import { useCanOperate } from '../lib/roles'
import { ago } from '../lib/pipelines'
import { LoadingState } from '../components/BackendState'
import { PageShell, PageInner, PageHeader, Card, Section, Btn, Field } from '../components/ui'

const YamlEditor = lazy(() => import('../components/YamlEditor'))

const NEW_STACK = `services:
  web:
    image: nginx:alpine
    ports:
      - "8080:80"
    deploy:
      replicas: 1
      placement:
        constraints:
          - node.role == worker
`

type Pending = { kind: 'deploy' } | { kind: 'rollback'; id: string }

export default function SwarmStack() {
  const params = useParams()
  const stack = params.name || ''
  const isNew = !stack
  const navigate = useNavigate()
  const location = useLocation()
  const { hostId, hostKind, hostRole, hostLabel, hosts, setHostId } = useHost()
  const canOperate = useCanOperate()
  const isManager = hostKind === 'swarm' && hostRole === 'manager'

  const [cur, setCur] = useState<SwarmStackCurrent | null>(null)
  const [compose, setCompose] = useState(isNew ? NEW_STACK : '')
  const [base, setBase] = useState(isNew ? NEW_STACK : '')
  const [name, setName] = useState('')
  const [revisions, setRevisions] = useState<SwarmStackRevision[]>([])
  const [nodes, setNodes] = useState<ClusterNode[]>([])
  const [loading, setLoading] = useState(!isNew)
  const [loadError, setLoadError] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [problems, setProblems] = useState<{ list: PlacementProblem[]; pending: Pending } | null>(null)
  // A stack just created arrives here with the deploy's result.
  const [result, setResult] = useState<{ res: SwarmStackResult; what: string } | null>((location.state as any)?.created ? { res: (location.state as any).created, what: 'Stack criada' } : null)

  const dirty = compose !== base

  const loadRevisions = useCallback(() => {
    if (isNew || !isManager) return
    api.swarm
      .stackRevisions(stack)
      .then((r) => setRevisions(r.revisions || []))
      .catch(() => setRevisions([]))
  }, [isNew, isManager, stack])

  // quiet keeps the page on screen (after a rollback) instead of the spinner.
  const loadCompose = useCallback((quiet = false) => {
    if (isNew || !isManager || !canOperate) {
      setLoading(false)
      return
    }
    if (!quiet) setLoading(true)
    api.swarm
      .stackCompose(stack)
      .then((c) => {
        setCur(c)
        setCompose(c.compose)
        setBase(c.compose)
        setLoadError('')
      })
      .catch((e: Error) => setLoadError(e.message))
      .finally(() => setLoading(false))
  }, [isNew, isManager, canOperate, stack])

  useEffect(() => {
    loadCompose()
    loadRevisions()
  }, [loadCompose, loadRevisions, hostId])

  useEffect(() => {
    if (!isManager) return
    api.swarm
      .cluster()
      .then((c) => setNodes(c.nodes || []))
      .catch(() => setNodes([]))
  }, [isManager, hostId])

  // Closing the tab with changes not deployed asks first.
  useEffect(() => {
    if (!dirty) return
    const warn = (e: BeforeUnloadEvent) => {
      e.preventDefault()
      e.returnValue = ''
    }
    window.addEventListener('beforeunload', warn)
    return () => window.removeEventListener('beforeunload', warn)
  }, [dirty])

  const target = isNew ? name.trim() : stack
  const validName = /^[a-zA-Z0-9][a-zA-Z0-9_-]*$/.test(target)

  async function run(pending: Pending, force = false) {
    setBusy(true)
    setError('')
    setResult(null)
    try {
      const res =
        pending.kind === 'deploy'
          ? await api.swarm.stackDeploy(target, compose, force)
          : await api.swarm.stackRollback(stack, pending.id, force)
      setProblems(null)
      if (pending.kind === 'deploy') {
        setBase(compose)
        if (isNew) {
          navigate(`/swarm/stacks/${encodeURIComponent(target)}`, { replace: true, state: { created: res } })
          return
        }
      }
      setResult({ res, what: pending.kind === 'deploy' ? (isNew ? 'Stack criada' : 'Stack atualizada') : 'Versão restaurada' })
      // The editor now opens what was just deployed: source, version, drift.
      loadRevisions()
      loadCompose(true)
    } catch (e: any) {
      if (e instanceof ApiError && e.status === 422 && e.body?.code === 'placement') {
        setProblems({ list: e.body.problems || [], pending })
      } else {
        setProblems(null)
        setError(e.message)
      }
    } finally {
      setBusy(false)
    }
  }

  function rollback(r: SwarmStackRevision) {
    const when = new Date(r.at).toLocaleString('pt-BR')
    const lost = dirty ? ' As mudanças não salvas no editor serão descartadas.' : ''
    if (!window.confirm(`Subir de novo a versão de ${when} da stack ${stack}? Volumes não são apagados.${lost}`)) return
    run({ kind: 'rollback', id: r.id })
  }

  const managers = useMemo(() => hosts.filter((h) => h.kind === 'swarm' && h.role === 'manager' && h.status !== 'offline'), [hosts])
  const title = isNew ? 'Nova stack' : stack

  if (!isManager) {
    return (
      <PageShell>
        <PageInner>
          <PageHeader large eyebrow="Swarm · stack" title={title} />
          <Card className="p-6">
            <p className="text-sm text-text-secondary mb-4">
              Stacks do Swarm são lidas e subidas pelo manager. Você está em {hostLabel}.
            </p>
            <div className="flex flex-wrap gap-2">
              {managers.map((h) => (
                <Btn key={h.id} label={`Abrir em ${h.label}`} variant="primary" size="sm" onClick={() => setHostId(h.id)} />
              ))}
              <Link to="/swarm" className="btn-outline btn-sm">Voltar ao Swarm</Link>
            </div>
          </Card>
        </PageInner>
      </PageShell>
    )
  }

  if (loading) return <LoadingState label="Abrindo a stack…" />

  const current = cur?.revision?.id

  return (
    <PageShell>
      <PageInner wide>
        <PageHeader
          large
          eyebrow="Swarm · stack"
          title={title}
          description={
            isNew
              ? 'Escreva o compose como no Portainer: o node de cada serviço vai em deploy.placement. Antes de subir, o Dockpilot confere se algum node atende.'
              : 'Edite o compose e suba de novo. Cada deploy vira uma versão; dá para voltar a qualquer uma.'
          }
          badge={cur ? <SourceBadge cur={cur} /> : undefined}
          action={<Link to="/swarm" className="btn-outline btn-sm">Voltar ao Swarm</Link>}
        />

        {!canOperate && !isNew && (
          <div className="alert-info mb-6">
            <span>O compose traz valores de ambiente: abrir e subir exige o papel de operador. As versões abaixo mostram quem subiu e quando.</span>
          </div>
        )}
        {loadError && <div role="alert" className="alert-danger mb-6">{loadError}</div>}

        {cur?.drift && (
          <div className="alert-warning mb-6 block">
            <div className="font-semibold mb-1">A stack mudou por fora desde o último deploy daqui</div>
            <p className="text-sm mb-3">
              O editor abriu o último compose subido pelo Dockpilot. Os serviços rodando agora são outros (deploy pelo Portainer ou CLI?). Subir este compose desfaz essa mudança.
            </p>
            {cur.generated && <Btn size="sm" label="Usar o que está rodando" onClick={() => setCompose(cur.generated!)} />}
          </div>
        )}
        {cur?.source === 'generated' && (
          <div className="alert-info mb-6 block">
            <div className="font-semibold mb-1">Compose escrito a partir dos serviços rodando</div>
            <p className="text-sm">
              Esta stack não foi subida pelo Dockpilot (Portainer ou CLI). Subir sem mudar nada mantém os serviços como estão; a partir daí cada deploy vira uma versão.
            </p>
            {cur.notes && cur.notes.length > 0 && (
              <ul className="list-disc pl-5 mt-2 text-sm space-y-0.5">
                {cur.notes.map((n) => (
                  <li key={n}>{n}</li>
                ))}
              </ul>
            )}
          </div>
        )}

        {(canOperate || isNew) && (
          <div className="grid xl:grid-cols-[minmax(0,1fr)_300px] gap-6 mb-9">
            <div className="min-w-0">
              {isNew && (
                <Field label="Nome da stack" hint="Letras, números, - e _. Vira o prefixo dos serviços (nome_web)." className="mb-4 max-w-sm">
                  <input className="input" value={name} onChange={(e) => setName(e.target.value)} autoComplete="off" spellCheck={false} />
                </Field>
              )}
              <Suspense fallback={<div className="yaml-editor animate-pulse" style={{ minHeight: 420 }} />}>
                <YamlEditor value={compose} onChange={setCompose} completion={false} minHeight={420} ariaLabel={`Compose da stack ${title}`} />
              </Suspense>

              <div className="mt-4 flex flex-wrap items-center gap-3">
                <Btn
                  variant="primary"
                  label={busy ? 'Subindo…' : isNew ? 'Subir stack' : 'Atualizar stack'}
                  disabled={busy || !compose.trim() || (isNew && !validName) || (!isNew && !dirty && cur?.source === 'dockpilot' && !cur.drift)}
                  onClick={() => run({ kind: 'deploy' })}
                />
                {dirty && !isNew && <Btn label="Desfazer mudanças" disabled={busy} onClick={() => setCompose(base)} />}
                <span className="text-xs text-text-faint" aria-live="polite">
                  {isNew && name && !validName ? 'Nome inválido: use letras, números, - e _.' : dirty && !isNew ? 'Mudanças ainda não subidas.' : ''}
                </span>
              </div>

              <div className="mt-4 space-y-4">
                {problems && (
                  <div role="alert" className="alert-danger block">
                    <div className="font-semibold mb-1">Nenhum node disponível atende o placement</div>
                    <p className="text-sm mb-2">As tarefas ficariam pendentes, sem erro. Confira o nome do node, o label ou se o node está fora (down ou drain):</p>
                    <ul className="text-sm space-y-1 mb-3">
                      {problems.list.map((p) => (
                        <li key={p.service}>
                          <span className="font-semibold">{p.service}</span>: {p.reason}
                        </li>
                      ))}
                    </ul>
                    <Btn size="sm" variant="danger" label="Subir mesmo assim" disabled={busy} onClick={() => run(problems.pending, true)} />
                  </div>
                )}
                {error && (
                  <div role="alert" className="alert-danger block">
                    <div className="font-semibold mb-1">O deploy falhou</div>
                    <pre className="text-xs whitespace-pre-wrap font-mono">{error}</pre>
                  </div>
                )}
                {result && (
                  <div role="status" className="alert-success block">
                    <div className="font-semibold">
                      {result.what}. Registrado nas versões em {new Date(result.res.revision.at).toLocaleString('pt-BR')}
                      {result.res.revision.actor ? `, por ${result.res.revision.actor}` : ''}.
                    </div>
                    {result.res.output && (
                      <details className="mt-2">
                        <summary className="text-sm cursor-pointer">Saída do docker stack deploy</summary>
                        <pre className="text-xs whitespace-pre-wrap font-mono mt-2">{result.res.output}</pre>
                      </details>
                    )}
                  </div>
                )}
              </div>
            </div>

            <aside aria-labelledby="nodes-title">
              <Card className="p-5">
                <h2 id="nodes-title" className="section-title">Nodes para o placement</h2>
                <p className="text-xs text-text-faint mb-3">Valores que deploy.placement.constraints aceita neste cluster.</p>
                {nodes.length === 0 ? (
                  <p className="text-sm text-text-muted">Nenhum node lido.</p>
                ) : (
                  <ul className="space-y-3">
                    {nodes.map((n) => (
                      <li key={n.id} className="text-sm">
                        <div className="flex items-center gap-2">
                          <span className={`node-dot ${n.state !== 'ready' || (n.availability && n.availability !== 'active') ? 'node-dot-down' : ''}`} aria-hidden />
                          <span className="font-semibold">{n.hostname}</span>
                          <span className="text-xs text-text-faint">
                            {n.role}
                            {n.state !== 'ready' ? ` · ${n.state}` : ''}
                            {n.availability && n.availability !== 'active' ? ` · ${n.availability}` : ''}
                          </span>
                        </div>
                        <code className="block font-mono text-[12px] text-text-secondary mt-1 select-all">node.hostname == {n.hostname}</code>
                        {Object.entries(n.labels || {}).map(([k, v]) => (
                          <code key={k} className="block font-mono text-[12px] text-text-secondary select-all">
                            node.labels.{k} == {v}
                          </code>
                        ))}
                      </li>
                    ))}
                  </ul>
                )}
              </Card>
            </aside>
          </div>
        )}

        {!isNew && (
          <Section title="Versões">
            {revisions.length === 0 ? (
              <Card className="p-5">
                <p className="text-sm text-text-muted">Nenhuma versão ainda: a primeira é guardada no próximo deploy feito pelo Dockpilot (painel ou MCP).</p>
              </Card>
            ) : (
              <Card className="overflow-hidden">
                <ul>
                  {revisions.map((r, i) => (
                    <li key={r.id} className="px-5 py-3.5 border-b border-border last:border-0">
                      <div className="flex flex-wrap items-center justify-between gap-3">
                        <div className="min-w-0">
                          <div className="text-sm font-semibold text-text">
                            {new Date(r.at).toLocaleString('pt-BR')}
                            {r.id === current && !cur?.drift && <span className="pill pill-ok ml-2"><span className="pill-dot" />no ar</span>}
                          </div>
                          <div className="text-xs text-text-faint">
                            {r.action === 'rollback' ? 'volta de versão' : 'deploy'} · {r.actor || 'sem autor'} · {ago(r.at)}
                          </div>
                        </div>
                        {canOperate && (i > 0 || cur?.drift) && (
                          <Btn size="sm" label="Voltar para esta" disabled={busy} onClick={() => rollback(r)} />
                        )}
                      </div>
                      {r.compose && (
                        <details className="mt-2">
                          <summary className="text-xs cursor-pointer text-text-secondary">Ver o compose desta versão</summary>
                          <pre className="code-block mt-2 text-[12px] whitespace-pre-wrap">{r.compose}</pre>
                        </details>
                      )}
                    </li>
                  ))}
                </ul>
              </Card>
            )}
          </Section>
        )}
      </PageInner>
    </PageShell>
  )
}

function SourceBadge({ cur }: { cur: SwarmStackCurrent }) {
  if (cur.source === 'generated') return <span className="pill pill-warn"><span className="pill-dot" />vinda de fora do Dockpilot</span>
  const r = cur.revision
  return (
    <span className="pill pill-ok">
      <span className="pill-dot" />
      último deploy daqui{r ? ` · ${ago(r.at)}${r.actor ? ` · ${r.actor}` : ''}` : ''}
    </span>
  )
}
