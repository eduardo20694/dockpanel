import { useCallback, useEffect, useState } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router-dom'
import { cicd, type App, type AppContainer, type Delivery, type Provider, type ProxySettings, type Run } from '../api/cicd'
import { ago, configPending, duration, formatEnv, isDone, kindLabel, parseEnv, promoteTargets, shortSha, slotLabel, statusBadge, statusLabel, triggerLabel } from '../lib/cicd'
import { useCanOperate } from '../lib/roles'
import { usePoll } from '../lib/usePoll'
import { useHost } from '../context/HostContext'
import { PageShell, PageInner, Card, EmptyState } from '../components/ui'
import { BackendError, LoadingState } from '../components/BackendState'
import RunView from '../components/cicd/RunView'
import { ConfigFields, draftFromApp, Field, inputFromDraft, Toggle, type Draft } from '../components/cicd/AppForm'
import WebhookHelp, { CopyField, hookSnippets } from '../components/cicd/WebhookHelp'
import Jobs from '../components/cicd/Jobs'
import UptimeCard from '../components/cicd/UptimeCard'
import PromotePanel from '../components/cicd/PromotePanel'
import AccessCard from '../components/cicd/AccessCard'
import { appState } from './Apps'

type Tab = 'overview' | 'deploys' | 'logs' | 'jobs' | 'config' | 'env' | 'integrations' | 'previews'

const tabLabels: Record<Tab, string> = {
  overview: 'Visão geral',
  deploys: 'Deploys',
  logs: 'Logs',
  jobs: 'Tarefas',
  config: 'Configuração',
  env: 'Variáveis',
  integrations: 'Webhook e CI',
  previews: 'Previews',
}

function Overview({ app, runs, onOpenRun, canPull, onChanged }: { app: App; runs: Run[]; onOpenRun: (id: string) => void; canPull: boolean; onChanged: () => void }) {
  const [containers, setContainers] = useState<AppContainer[] | null>(null)
  const [error, setError] = useState('')
  const [pulling, setPulling] = useState(false)
  const load = useCallback(() => {
    cicd
      .containers(app.id)
      .then((r) => {
        setContainers(r.containers || [])
        setError('')
      })
      .catch((e: Error) => setError(e.message))
  }, [app.id])
  usePoll(load, [load], 10_000)
  const rel = app.current
  return (
    <div className="grid lg:grid-cols-3 gap-5">
      <div className="lg:col-span-2 space-y-5">
        <Card className="p-5">
          <div className="text-[11px] font-semibold uppercase tracking-wider text-text-faint mb-3">Release no ar</div>
          {rel ? (
            <div className="grid sm:grid-cols-2 gap-4 text-sm">
              <div>
                <div className="font-display text-2xl font-bold">#{rel.number}</div>
                <div className="text-text-muted text-xs">{ago(rel.at)} · {new Date(rel.at).toLocaleString('pt-BR')}</div>
              </div>
              <div className="space-y-1 min-w-0">
                {rel.commit && <div className="font-mono text-xs">commit {shortSha(rel.commit)}{rel.branch ? ` · ${rel.branch}` : ''}</div>}
                {rel.image && <div className="font-mono text-xs truncate" title={rel.image}>{rel.image}</div>}
                {rel.url && (
                  <a className="link text-sm break-all" href={rel.url} target="_blank" rel="noreferrer noopener">
                    {rel.url} ↗
                  </a>
                )}
                <button type="button" className="link text-xs block" onClick={() => onOpenRun(rel.runId)}>
                  ver o deploy
                </button>
              </div>
            </div>
          ) : (
            <div className="text-sm text-text-muted">Nada publicado ainda. Use “Deploy agora” ou faça um push.</div>
          )}
          {canPull && !pulling && (
            <button type="button" className="btn-outline btn-sm mt-4" onClick={() => setPulling(true)}>
              Promover de outra app…
            </button>
          )}
        </Card>
        {pulling && <PromotePanel app={app} onClose={() => setPulling(false)} onDone={onChanged} />}
        {(app.deploy.domains?.length || 0) > 0 && <UptimeCard key={app.id} app={app} />}

        <Card className="overflow-hidden">
          <div className="px-5 py-3 border-b border-border bg-panel2 text-sm font-semibold">Containers</div>
          {error && <div className="px-5 py-3 text-sm text-tone-danger">{error}</div>}
          <table className="data-table">
            <thead>
              <tr>
                <th>Nome</th>
                <th>Ambiente</th>
                <th>Estado</th>
                <th>Imagem</th>
              </tr>
            </thead>
            <tbody>
              {(containers || []).map((c) => (
                <tr key={c.name}>
                  <td className="font-mono text-xs">{c.name}{c.service ? <span className="text-text-faint"> · {c.service}</span> : null}</td>
                  <td>{slotLabel(c.slot)}{c.release ? ` #${c.release}` : ''}</td>
                  <td>
                    <span className={c.state === 'running' ? 'badge-ok' : c.state === 'exited' || c.state === 'dead' ? 'badge-critical' : 'badge-warning'}>{c.state}</span>
                    <div className="text-[11px] text-text-faint mt-0.5">{c.status}</div>
                  </td>
                  <td className="font-mono text-xs truncate max-w-[240px]" title={c.image}>{c.image}</td>
                </tr>
              ))}
              {containers && containers.length === 0 && (
                <tr>
                  <td colSpan={4} className="text-text-muted">Nenhum container desta app no host.</td>
                </tr>
              )}
              {!containers && !error && (
                <tr>
                  <td colSpan={4} className="text-text-muted">Consultando o host…</td>
                </tr>
              )}
            </tbody>
          </table>
        </Card>
      </div>

      <div className="space-y-5">
        <Card className="p-5 text-sm space-y-2">
          <div className="text-[11px] font-semibold uppercase tracking-wider text-text-faint mb-1">Origem</div>
          {app.build.type === 'image' ? (
            <div className="font-mono text-xs break-all">{app.build.image}</div>
          ) : (
            <>
              <div className="font-mono text-xs break-all">{app.repo.url}</div>
              <div className="text-xs text-text-muted">
                branch <span className="font-mono">{app.repo.branch}</span>
                {app.repo.path ? <> · pasta <span className="font-mono">{app.repo.path}</span></> : null}
              </div>
              {app.autoDeploy && app.repo.watchPaths?.length ? (
                <div className="text-xs text-text-muted">
                  push só faz deploy quando mexe em <span className="font-mono break-all">{app.repo.watchPaths.join(', ')}</span>
                </div>
              ) : null}
            </>
          )}
          {app.deploy.preDeployCmd && (
            <div className="text-xs text-text-muted">
              antes de cada deploy: <span className="font-mono break-all">{app.deploy.preDeployCmd}</span>
            </div>
          )}
          <div className="text-xs text-text-muted">
            {app.build.type === 'auto' ? 'detecção automática' : kindLabel[app.build.type] || app.build.type}
            {app.deploy.port ? ` · porta ${app.deploy.port}` : ''}
            {app.deploy.healthPath ? ` · health ${app.deploy.healthPath}` : ''}
          </div>
          {(app.deploy.domains || []).map((d) => (
            <a key={d} className="link text-sm block truncate" href={`https://${d}`} target="_blank" rel="noreferrer noopener">
              {d} ↗
            </a>
          ))}
        </Card>
        <Card className="p-5">
          <div className="text-[11px] font-semibold uppercase tracking-wider text-text-faint mb-3">Últimos deploys</div>
          <div className="space-y-2">
            {runs.slice(0, 6).map((r) => (
              <button key={r.id} type="button" onClick={() => onOpenRun(r.id)} className="w-full text-left flex items-center gap-2 text-xs hover:bg-overlay-hover rounded-md px-2 py-1.5 -mx-2">
                <span className={`${statusBadge(r.status)} !text-[10px] shrink-0`}>{statusLabel[r.status]}</span>
                <span className="font-semibold">#{r.number}</span>
                <span className="text-text-muted truncate">{r.preview ? `PR #${r.preview} · ` : ''}{r.message || triggerLabel[r.trigger] || r.trigger}</span>
                <span className="ml-auto text-text-faint shrink-0">{ago(r.createdAt)}</span>
              </button>
            ))}
            {runs.length === 0 && <div className="text-sm text-text-muted">Nenhum deploy ainda.</div>}
          </div>
        </Card>
      </div>
    </div>
  )
}

function Deploys({ app, runs, runId, onOpenRun, onChanged, canPush }: { app: App; runs: Run[]; runId: string; onOpenRun: (id: string) => void; onChanged: () => void; canPush: boolean }) {
  const canOperate = useCanOperate()
  const [error, setError] = useState('')
  const [promoting, setPromoting] = useState<Run | null>(null)
  async function rollback(r: Run) {
    if (!confirm(`Voltar ${app.name} para a release #${r.number}${r.commit ? ` (${shortSha(r.commit)})` : ''}?`)) return
    try {
      const res = await cicd.rollback(app.id, r.id)
      onOpenRun(res.run.id)
      onChanged()
    } catch (e: any) {
      setError(e.message)
    }
  }
  return (
    <div className="space-y-5">
      {error && <div role="alert" className="alert alert-danger">{error}</div>}
      {promoting && <PromotePanel key={promoting.id} app={app} run={promoting} onClose={() => setPromoting(null)} onDone={onChanged} />}
      {runId && <RunView key={runId} runId={runId} onFinished={onChanged} />}
      <Card className="overflow-hidden">
        <table className="data-table">
          <thead>
            <tr>
              <th>#</th>
              <th>Status</th>
              <th>Origem</th>
              <th>Versão</th>
              <th>Duração</th>
              <th>Quando</th>
              <th></th>
            </tr>
          </thead>
          <tbody>
            {runs.map((r) => {
              const live = app.current?.runId === r.id
              return (
                <tr key={r.id} className={r.id === runId ? 'bg-overlay-hover' : ''}>
                  <td className="font-semibold">
                    <button type="button" className="link" onClick={() => onOpenRun(r.id)}>#{r.number}</button>
                  </td>
                  <td>
                    <span className={statusBadge(r.status)}>{statusLabel[r.status]}</span>
                    {live && <span className="badge-brand ml-1.5">no ar</span>}
                    {r.guard && (
                      <span className="badge-warning ml-1.5" title={r.guard}>
                        derrubada pela guarda
                      </span>
                    )}
                  </td>
                  <td className="text-xs">
                    {r.preview ? <span className="badge-neutral mr-1">PR #{r.preview}</span> : null}
                    {triggerLabel[r.trigger] || r.trigger}
                    {r.promotedFrom && (
                      <div className="truncate max-w-[180px]">
                        de{' '}
                        <Link className="link" to={`/apps/${r.promotedFrom.appId}?run=${r.promotedFrom.runId}`}>
                          {r.promotedFrom.app} #{r.promotedFrom.number}
                        </Link>
                      </div>
                    )}
                    {r.actor ? <div className="text-text-faint truncate max-w-[180px]">{r.actor}</div> : null}
                  </td>
                  <td className="text-xs max-w-[260px]">
                    {r.commit && <span className="font-mono">{shortSha(r.commit)} </span>}
                    {r.image && !r.commit && <span className="font-mono truncate inline-block max-w-[220px] align-bottom" title={r.image}>{r.image}</span>}
                    {r.message && <div className="text-text-muted truncate" title={r.message}>{r.message}</div>}
                    {r.error && <div className="text-tone-danger truncate" title={r.error}>{r.error}</div>}
                  </td>
                  <td className="text-xs tabular-nums">{duration(r.startedAt, r.endedAt)}</td>
                  <td className="text-xs text-text-muted" title={new Date(r.createdAt).toLocaleString('pt-BR')}>{ago(r.createdAt)}</td>
                  <td className="text-right whitespace-nowrap">
                    {canOperate && r.status === 'success' && !r.preview && !live && (r.image || r.commit) && (
                      <button type="button" className="btn-outline btn-sm" onClick={() => rollback(r)}>
                        Voltar para esta
                      </button>
                    )}
                    {canPush && r.status === 'success' && !r.preview && r.image && (
                      <button type="button" className="btn-ghost btn-sm ml-1.5" onClick={() => setPromoting(r)}>
                        Promover…
                      </button>
                    )}
                  </td>
                </tr>
              )
            })}
            {runs.length === 0 && (
              <tr>
                <td colSpan={7} className="text-text-muted">Nenhum deploy ainda.</td>
              </tr>
            )}
          </tbody>
        </table>
      </Card>
    </div>
  )
}

function Logs({ app }: { app: App }) {
  const [tail, setTail] = useState(300)
  const [text, setText] = useState('')
  const [error, setError] = useState('')
  const [auto, setAuto] = useState(false)
  const load = useCallback(() => {
    cicd
      .logs(app.id, tail)
      .then((r) => {
        setText(r.logs || '')
        setError('')
      })
      .catch((e: Error) => setError(e.message))
  }, [app.id, tail])
  useEffect(() => {
    load()
  }, [load])
  useEffect(() => {
    if (!auto) return
    const id = setInterval(load, 3000)
    return () => clearInterval(id)
  }, [auto, load])
  return (
    <Card className="overflow-hidden">
      <div className="flex flex-wrap items-center gap-3 px-4 py-2.5 border-b border-border bg-panel2">
        <span className="text-sm font-semibold">Logs da produção</span>
        <select className="input !w-auto !py-1 text-xs" value={tail} onChange={(e) => setTail(Number(e.target.value))}>
          {[100, 300, 1000, 3000].map((n) => (
            <option key={n} value={n}>últimas {n} linhas</option>
          ))}
        </select>
        <label className="text-xs flex items-center gap-1.5">
          <input type="checkbox" checked={auto} onChange={(e) => setAuto(e.target.checked)} /> atualizar sozinho
        </label>
        <button type="button" className="btn-outline btn-sm ml-auto" onClick={load}>
          Atualizar
        </button>
      </div>
      {error && <div className="px-4 py-2 text-sm text-tone-danger">{error}</div>}
      <pre className="font-mono text-xs text-text-secondary whitespace-pre-wrap break-all max-h-[65vh] overflow-y-auto bg-surface p-4">{text || 'Sem saída.'}</pre>
    </Card>
  )
}

/** What a save means for the containers in the air. */
function savedNote(app: App) {
  if (!configPending(app)) return 'Salvo. Vale a partir do próximo deploy.'
  if (app.build.type === 'compose') return 'Salvo. Os containers no ar mudam no próximo deploy.'
  return 'Salvo. Os containers no ar mudam quando você aplicar a configuração (aviso no topo) ou no próximo deploy.'
}

function Config({ app, proxy, onSaved, onChanged }: { app: App; proxy: ProxySettings | null; onSaved: (a: App) => void; onChanged: () => void }) {
  const canOperate = useCanOperate()
  const navigate = useNavigate()
  const { hosts } = useHost()
  const [d, setD] = useState<Draft>(() => draftFromApp(app))
  const [errors, setErrors] = useState<string[]>([])
  const [saved, setSaved] = useState(false)
  const [saving, setSaving] = useState(false)
  const [purgeVolumes, setPurgeVolumes] = useState(false)
  const set = <K extends keyof Draft>(key: K, value: Draft[K]) => {
    setSaved(false)
    setD((prev) => ({ ...prev, [key]: value }))
  }
  useEffect(() => setD(draftFromApp(app)), [app.id]) // eslint-disable-line react-hooks/exhaustive-deps

  async function save() {
    const { input, errors: errs } = inputFromDraft(d, 'update')
    setErrors(errs)
    if (errs.length) return
    if (d.hostId !== (app.hostId || '')) input.hostId = d.hostId
    setSaving(true)
    try {
      const res = await cicd.update(app.id, input)
      onSaved(res.app)
      setD({ ...draftFromApp(res.app) })
      setSaved(true)
    } catch (e: any) {
      setErrors([e.message])
    } finally {
      setSaving(false)
    }
  }

  async function remove() {
    const msg = purgeVolumes
      ? `Apagar ${app.name}, os containers, as imagens E OS VOLUMES (dados)? Não dá para desfazer.`
      : `Apagar ${app.name}? Containers e imagens saem do host; volumes ficam.`
    if (!confirm(msg)) return
    try {
      const res = await cicd.remove(app.id, purgeVolumes)
      if (res.warning) alert(res.warning)
      navigate('/apps')
    } catch (e: any) {
      setErrors([e.message])
    }
  }

  const image = d.source === 'image'
  const deployed = !!app.current
  return (
    <div className="space-y-5">
      {errors.length > 0 && (
        <div className="alert alert-danger">
          {errors.map((e) => (
            <div key={e}>{e}</div>
          ))}
        </div>
      )}
      {saved && <div role="status" className="alert alert-success">{savedNote(app)}</div>}
      {!canOperate && <div className="alert alert-warning">Você pode ver a configuração; alterar exige o papel de operador.</div>}
      <Card className="p-6">
        <fieldset disabled={!canOperate} className="grid md:grid-cols-2 gap-4 mb-6">
          {!image && (
            <>
              <Field label="Repositório" wide>
                <input className="input font-mono" value={d.repoUrl} onChange={(e) => set('repoUrl', e.target.value)} />
              </Field>
              <Field label="Branch de produção">
                <input className="input font-mono" value={d.branch} onChange={(e) => set('branch', e.target.value)} />
              </Field>
              <Field label="Pasta da app">
                <input className="input font-mono" value={d.path} onChange={(e) => set('path', e.target.value)} />
              </Field>
              <Field label="Credencial" hint={app.hasCredential ? 'Já existe uma credencial guardada. Preencha só para trocar.' : 'Token ou chave SSH, para repositórios privados.'} wide>
                <textarea className="input font-mono" rows={1} value={d.credential} placeholder={app.hasCredential ? '•••••••• (guardada)' : ''} onChange={(e) => set('credential', e.target.value)} />
              </Field>
              {app.hasCredential && (
                <div className="md:col-span-2">
                  <Toggle checked={d.clearCredential} onChange={(v) => set('clearCredential', v)} label="Remover a credencial guardada" />
                </div>
              )}
            </>
          )}
          {image && (
            <Field label="Imagem" hint="Mude a tag para trocar a versão no próximo deploy." wide>
              <input className="input font-mono" value={d.image} onChange={(e) => set('image', e.target.value)} />
            </Field>
          )}
          <Field label="Host" hint={deployed ? 'Depois do primeiro deploy a app fica no mesmo host.' : undefined}>
            <select className="input" value={d.hostId} disabled={deployed} onChange={(e) => set('hostId', e.target.value)}>
              {!hosts.some((h) => h.id === d.hostId) && <option value={d.hostId}>{d.hostId || 'host padrão'}</option>}
              {hosts
                .filter((h) => h.kind !== 'kubernetes' && h.kind !== 'k8s')
                .map((h) => (
                  <option key={h.id} value={h.id}>{h.label || h.id}</option>
                ))}
            </select>
          </Field>
          <Field label="Proxy de borda">
            <div className="text-sm pt-2">
              {proxy?.installed ? (proxy.https ? 'Traefik com HTTPS automático' : 'Traefik só com HTTP (informe um e-mail para HTTPS)') : <Link className="link" to="/apps">não instalado neste host — instalar</Link>}
            </div>
          </Field>
        </fieldset>
        <ConfigFields d={d} set={set} readOnly={!canOperate} deployed={deployed} />
        {canOperate && (
          <div className="flex justify-end mt-6">
            <button type="button" className="btn-primary" disabled={saving} onClick={save}>
              {saving ? 'Salvando…' : 'Salvar'}
            </button>
          </div>
        )}
      </Card>
      {app.access?.password && <AccessCard app={app} onChanged={onChanged} />}
      {canOperate && (
        <Card className="p-5 border-danger-border">
          <div className="font-semibold text-sm text-tone-danger mb-1">Apagar a app</div>
          <p className="text-xs text-text-muted mb-3">Para os containers (produção e previews), remove as imagens e o histórico de deploys.</p>
          <div className="flex flex-wrap items-center gap-4">
            <Toggle checked={purgeVolumes} onChange={setPurgeVolumes} label="Apagar também os volumes (dados)" />
            <button type="button" className="btn-danger btn-sm ml-auto" onClick={remove}>
              Apagar {app.name}
            </button>
          </div>
        </Card>
      )}
    </div>
  )
}

function Variables({ app, onSaved }: { app: App; onSaved: (a: App) => void }) {
  const canOperate = useCanOperate()
  const [text, setText] = useState(formatEnv(app.env))
  const [error, setError] = useState('')
  const [saved, setSaved] = useState(false)
  useEffect(() => setText(formatEnv(app.env)), [app.id]) // eslint-disable-line react-hooks/exhaustive-deps
  async function save() {
    const parsed = parseEnv(text)
    if (parsed.error) {
      setError(parsed.error)
      return
    }
    try {
      const res = await cicd.update(app.id, { env: parsed.env })
      onSaved(res.app)
      setError('')
      setSaved(true)
    } catch (e: any) {
      setError(e.message)
    }
  }
  return (
    <Card className="p-6 space-y-4">
      <p className="text-sm text-text-secondary">
        Uma por linha, <span className="font-mono">CHAVE=valor</span>. Chegam ao container por arquivo (nunca pela linha de comando), não entram na imagem e aparecem
        mascaradas para viewers e auditores. Segredos do cofre com a stack <span className="font-mono">{app.name}</span> também entram (env e arquivos em /run/secrets).
      </p>
      {app.envLocked && (
        <div className="alert alert-warning">
          As variáveis desta app foram cifradas com outra <span className="font-mono">DOCKERPILOT_SECRETS_KEY</span> e o painel não consegue abri-las: os deploys
          ficam parados até você subir o painel com a chave original ou gravar as variáveis de novo aqui (o que substitui as antigas).
        </div>
      )}
      {error && <div role="alert" className="alert alert-danger">{error}</div>}
      {saved && <div role="status" className="alert alert-success">{savedNote(app)}</div>}
      <textarea
        className="input font-mono text-xs"
        rows={14}
        value={text}
        readOnly={!canOperate}
        spellCheck={false}
        onChange={(e) => {
          setSaved(false)
          setText(e.target.value)
        }}
      />
      {canOperate && (
        <div className="flex justify-end">
          <button type="button" className="btn-primary" onClick={save}>
            Salvar variáveis
          </button>
        </div>
      )}
    </Card>
  )
}

const providerLabel: Record<string, string> = { github: 'GitHub', gitlab: 'GitLab', gitea: 'Gitea / Forgejo', bitbucket: 'Bitbucket' }

/** What the token needs, per Git host. */
const tokenScopes: Record<string, string> = {
  github: 'token fine-grained com Commit statuses: write e Pull requests: write (além de Contents: read para clonar)',
  gitlab: 'project access token com escopo api (papel Developer ou acima)',
  gitea: 'token com escopos write:repository e write:issue',
  bitbucket: 'app password ou access token com Repositories: write e Pull requests: write',
}

/** Guesses the Git host from the address, as the server does. */
function guessProvider(url = ''): Provider {
  const host = (url.match(/^[\w.-]+@([\w.-]+):/)?.[1] || url.match(/^\w+:\/\/(?:[^@/]+@)?([^/:]+)/)?.[1] || '').toLowerCase()
  if (host.includes('github')) return 'github'
  if (host.includes('gitlab')) return 'gitlab'
  if (host.includes('bitbucket')) return 'bitbucket'
  if (host.includes('gitea') || host.includes('forgejo') || host.includes('codeberg')) return 'gitea'
  return ''
}

function CommitStatus({ app, onChanged }: { app: App; onChanged: () => void }) {
  const canOperate = useCanOperate()
  const [on, setOn] = useState(!!app.repo.reportStatus)
  const [provider, setProvider] = useState<Provider>(app.repo.provider || '')
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null)
  const [saving, setSaving] = useState(false)
  const guessed = guessProvider(app.repo.url)
  const effective = provider || guessed
  const ssh = !/^https?:\/\//i.test(app.repo.url || '')
  const dirty = on !== !!app.repo.reportStatus || provider !== (app.repo.provider || '')

  async function save() {
    setSaving(true)
    setMsg(null)
    try {
      await cicd.update(app.id, { repo: { reportStatus: on, provider } })
      setMsg({ ok: true, text: on ? 'Salvo: o próximo deploy aparece no commit.' : 'Salvo: o Dockpilot não publica mais no commit.' })
      onChanged()
    } catch (e: any) {
      setMsg({ ok: false, text: e.message })
    } finally {
      setSaving(false)
    }
  }

  return (
    <Card className="p-5 space-y-4">
      <div>
        <div className="font-semibold text-sm text-text">Status no commit e preview no PR</div>
        <p className="text-xs text-text-muted mt-1 max-w-3xl">
          Cada deploy aparece no commit como <span className="font-mono">dockpilot/{app.name}</span> (em andamento, publicado ou falhou, com o link da execução), e cada
          pull request com preview recebe um comentário com o endereço, atualizado a cada push. Em repositório público o status é visível para todos: ele mostra só a
          etapa que falhou, nunca o erro.
        </p>
      </div>
      {msg && <div role={msg.ok ? 'status' : 'alert'} className={`alert ${msg.ok ? 'alert-success' : 'alert-danger'}`}>{msg.text}</div>}
      <fieldset disabled={!canOperate} className="grid md:grid-cols-2 gap-4">
        <div className="md:col-span-2">
          <Toggle checked={on} onChange={setOn} disabled={!canOperate} label="Publicar o deploy no commit e comentar o preview no PR" />
        </div>
        <Field label="Provedor" hint={!provider && !guessed ? 'Não dá para saber pelo endereço: escolha, ou o primeiro webhook recebido define.' : undefined}>
          <select className="input" value={provider} onChange={(e) => setProvider(e.target.value as Provider)}>
            <option value="">{guessed ? `detectar (${providerLabel[guessed]})` : 'detectar'}</option>
            {Object.entries(providerLabel).map(([k, label]) => (
              <option key={k} value={k}>{label}</option>
            ))}
          </select>
        </Field>
        <Field label="Permissão do token">
          <div className="text-xs text-text-secondary pt-2 leading-snug">{effective ? tokenScopes[effective] : 'escolha o provedor para ver o que o token precisa'}</div>
        </Field>
      </fieldset>
      {on && !app.hasCredential && (
        <div className="alert alert-warning">Falta o token: grave-o como credencial do repositório na aba Configuração (o mesmo token clona e publica o status).</div>
      )}
      {on && app.hasCredential && ssh && (
        <div className="alert alert-warning">O repositório usa SSH: o status precisa de um token, então use o endereço https:// com um token como credencial.</div>
      )}
      {canOperate && (
        <div className="flex justify-end">
          <button type="button" className="btn-primary btn-sm" disabled={saving || !dirty} onClick={save}>
            {saving ? 'Salvando…' : 'Salvar'}
          </button>
        </div>
      )}
    </Card>
  )
}

const deliveryAction: Record<string, { cls: string; label: string }> = {
  deploy: { cls: 'badge-ok', label: 'deploy' },
  preview: { cls: 'badge-brand', label: 'preview' },
  'preview-removed': { cls: 'badge-neutral', label: 'preview removido' },
  ignored: { cls: 'badge-neutral', label: 'ignorado' },
  pong: { cls: 'badge-neutral', label: 'ping' },
  rejected: { cls: 'badge-critical', label: 'recusado' },
  error: { cls: 'badge-critical', label: 'erro' },
}
const deliverySource: Record<string, string> = { ...providerLabel, gitea: 'Gitea', hook: 'Deploy hook', desconhecido: '?' }
const deliveryEvent: Record<string, string> = { push: 'push', pr: 'pull request', ping: 'ping', other: 'outro evento', deploy: 'deploy' }

/** The latest calls to the webhook and the deploy hook: why a push did, or did not, deploy. */
function Deliveries({ app, onOpenRun }: { app: App; onOpenRun: (id: string) => void }) {
  const [list, setList] = useState<Delivery[] | null>(null)
  const [error, setError] = useState('')
  const load = useCallback(() => {
    cicd
      .deliveries(app.id)
      .then((r) => {
        setList(r.deliveries || [])
        setError('')
      })
      .catch((e: Error) => setError(e.message))
  }, [app.id])
  usePoll(load, [load], 10_000)
  return (
    <Card className="overflow-hidden">
      <div className="px-5 py-3 border-b border-border bg-panel2">
        <div className="text-sm font-semibold">Entregas recentes</div>
        <div className="text-xs text-text-muted">As últimas 30 chamadas do webhook e do deploy hook, com o motivo de cada uma ter virado deploy ou não.</div>
      </div>
      {error && <div className="px-5 py-3 text-sm text-tone-danger">{error}</div>}
      <table className="data-table">
        <thead>
          <tr>
            <th>Quando</th>
            <th>Origem</th>
            <th>Ref</th>
            <th>Resultado</th>
          </tr>
        </thead>
        <tbody>
          {(list || []).map((d, i) => {
            const act = deliveryAction[d.action] || { cls: 'badge-neutral', label: d.action }
            return (
              <tr key={`${d.at}-${i}`}>
                <td className="text-xs text-text-muted whitespace-nowrap" title={new Date(d.at).toLocaleString('pt-BR')}>{ago(d.at)}</td>
                <td className="text-xs">
                  {deliverySource[d.source] || d.source}
                  {d.event ? <span className="text-text-faint"> · {deliveryEvent[d.event] || d.event}</span> : null}
                </td>
                <td className="text-xs max-w-[260px]">
                  {d.ref && <span className="font-mono truncate inline-block max-w-[220px] align-bottom" title={d.ref}>{d.ref}</span>}
                  {d.commit && <span className="font-mono text-text-faint"> {shortSha(d.commit)}</span>}
                </td>
                <td className="text-xs">
                  <span className={act.cls}>{act.label}</span>
                  {d.runId && (
                    <button type="button" className="link ml-2" onClick={() => onOpenRun(d.runId!)}>
                      #{d.number}
                    </button>
                  )}
                  {d.reason && <div className={`mt-0.5 ${d.action === 'rejected' || d.action === 'error' ? 'text-tone-danger' : 'text-text-muted'}`}>{d.reason}</div>}
                </td>
              </tr>
            )
          })}
          {list && list.length === 0 && (
            <tr>
              <td colSpan={4} className="text-text-muted">Nenhuma chamada ainda. Configure o webhook no Git e faça um push.</td>
            </tr>
          )}
          {!list && !error && (
            <tr>
              <td colSpan={4} className="text-text-muted">Carregando…</td>
            </tr>
          )}
        </tbody>
      </table>
    </Card>
  )
}

function Integrations({ app, onChanged, onOpenRun }: { app: App; onChanged: () => void; onOpenRun: (id: string) => void }) {
  const canOperate = useCanOperate()
  const [secret, setSecret] = useState('')
  const [token, setToken] = useState('')
  const [error, setError] = useState('')
  const [snippet, setSnippet] = useState<'github' | 'gitlab' | 'curl'>('github')
  const snippets = hookSnippets(app.id, app.build.type === 'image' ? app.build.image : undefined)

  async function rotateSecret() {
    if (app.hasWebhookSecret && !confirm('Gerar outro segredo? O webhook atual para de funcionar até você atualizar no provedor.')) return
    try {
      const res = await cicd.rotateWebhook(app.id)
      setSecret(res.webhookSecret)
      onChanged()
    } catch (e: any) {
      setError(e.message)
    }
  }
  async function rotateToken() {
    if (app.hasDeployToken && !confirm('Gerar outro token? O atual deixa de valer na hora.')) return
    try {
      const res = await cicd.rotateToken(app.id)
      setToken(res.token)
      onChanged()
    } catch (e: any) {
      setError(e.message)
    }
  }
  async function revokeToken() {
    if (!confirm('Revogar o token? Chamadas do CI passam a receber 401.')) return
    try {
      await cicd.revokeToken(app.id)
      setToken('')
      onChanged()
    } catch (e: any) {
      setError(e.message)
    }
  }

  return (
    <div className="space-y-5">
      {error && <div role="alert" className="alert alert-danger">{error}</div>}
      {app.build.type !== 'image' && (
        <>
          <WebhookHelp appId={app.id} secret={secret} preview={app.preview?.enabled} />
          {canOperate && (
            <div className="-mt-2">
              <button type="button" className="btn-outline btn-sm" onClick={rotateSecret}>
                Gerar novo segredo do webhook
              </button>
            </div>
          )}
        </>
      )}
      <Card className="p-5 space-y-4">
        <div>
          <div className="font-semibold text-sm text-text">Deploy hook · para o seu CI</div>
          <p className="text-xs text-text-muted mt-1 max-w-3xl">
            Seu pipeline (GitHub Actions, GitLab CI, Jenkins…) chama esta URL depois dos testes. Com <span className="font-mono">?wait=1</span> a resposta traz o log ao vivo
            e termina com <span className="font-mono">DOCKPILOT_STATUS=success</span> ou <span className="font-mono">failed</span>, então o job falha quando o deploy falha.
            {app.build.type === 'image' ? ' Envie a nova tag em "image".' : ' Envie o "commit" para publicar exatamente o que o CI testou.'}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-3">
          <span className={app.hasDeployToken ? 'badge-ok' : 'badge-neutral'}>{app.hasDeployToken ? 'token ativo' : 'sem token'}</span>
          {canOperate && (
            <>
              <button type="button" className="btn-outline btn-sm" onClick={rotateToken}>
                {app.hasDeployToken ? 'Gerar outro token' : 'Gerar token'}
              </button>
              {app.hasDeployToken && (
                <button type="button" className="btn-ghost btn-sm" onClick={revokeToken}>
                  Revogar
                </button>
              )}
            </>
          )}
        </div>
        {token && <CopyField label="Token (aparece só agora — guarde como segredo DOCKPILOT_TOKEN no CI)" value={token} secret />}
        <div>
          <div className="flex gap-1.5 mb-2">
            {(['github', 'gitlab', 'curl'] as const).map((k) => (
              <button key={k} type="button" onClick={() => setSnippet(k)} className={`btn-outline btn-sm ${snippet === k ? 'ring-1 ring-accent-border bg-gradient-brand-subtle' : ''}`}>
                {k === 'github' ? 'GitHub Actions' : k === 'gitlab' ? 'GitLab CI' : 'curl'}
              </button>
            ))}
            <button type="button" className="btn-ghost btn-sm ml-auto" onClick={() => navigator.clipboard?.writeText(snippets[snippet])}>
              Copiar
            </button>
          </div>
          <pre className="font-mono text-xs text-text-secondary whitespace-pre overflow-x-auto bg-surface rounded-md p-4 border border-border">{snippets[snippet]}</pre>
        </div>
      </Card>
      {app.build.type !== 'image' && <CommitStatus key={app.id} app={app} onChanged={onChanged} />}
      <Deliveries app={app} onOpenRun={onOpenRun} />
    </div>
  )
}

function Previews({ app, onChanged }: { app: App; onChanged: () => void }) {
  const canOperate = useCanOperate()
  const [error, setError] = useState('')
  const list = Object.entries(app.previews || {}).sort((a, b) => Number(b[0]) - Number(a[0]))
  async function remove(pr: number) {
    if (!confirm(`Remover o preview do PR #${pr}?`)) return
    try {
      await cicd.removePreview(app.id, pr)
      onChanged()
    } catch (e: any) {
      setError(e.message)
    }
  }
  if (!app.preview?.enabled) {
    return <EmptyState title="Previews desligados" description="Ligue em Configuração: cada pull request ganha um ambiente próprio em pr-N.<domínio de preview>, removido quando o PR fecha." />
  }
  return (
    <div className="space-y-4">
      {error && <div role="alert" className="alert alert-danger">{error}</div>}
      {list.length === 0 && <EmptyState title="Nenhum preview ativo" description={`Abra um pull request contra ${app.repo.branch}: o webhook cria o ambiente em pr-N.${app.preview.domain}.`} />}
      <div className="grid md:grid-cols-2 gap-4">
        {list.map(([pr, rel]) => (
          <Card key={pr} className="p-5">
            <div className="flex items-start justify-between gap-3">
              <div className="min-w-0">
                <div className="font-semibold">PR #{pr}{rel.title ? ` · ${rel.title}` : ''}</div>
                <div className="text-xs text-text-muted font-mono">{rel.branch} · {shortSha(rel.commit)} · {ago(rel.at)}</div>
              </div>
              {canOperate && (
                <button type="button" className="btn-ghost btn-sm" onClick={() => remove(Number(pr))}>
                  Remover
                </button>
              )}
            </div>
            {rel.url && (
              <a className="link text-sm mt-2 inline-block break-all" href={rel.url} target="_blank" rel="noreferrer noopener">
                {rel.url} ↗
              </a>
            )}
          </Card>
        ))}
      </div>
    </div>
  )
}

export default function AppDetail() {
  const { id = '' } = useParams()
  const [params, setParams] = useSearchParams()
  const canOperate = useCanOperate()
  const [app, setApp] = useState<App | null>(null)
  const [proxy, setProxy] = useState<ProxySettings | null>(null)
  const [runs, setRuns] = useState<Run[]>([])
  const [error, setError] = useState('')
  const [busy, setBusy] = useState('')
  const [actionError, setActionError] = useState('')
  const [peers, setPeers] = useState<App[]>([])

  const runId = params.get('run') || ''
  const jobRunId = params.get('job') || ''
  const tab = ((params.get('tab') as Tab) || (runId ? 'deploys' : jobRunId ? 'jobs' : 'overview')) as Tab

  const load = useCallback(() => {
    Promise.all([cicd.app(id), cicd.runs(id, 50)])
      .then(([a, r]) => {
        setApp(a.app)
        setProxy(a.proxy)
        setRuns(r.runs || [])
        setError('')
      })
      .catch((e: Error) => setError(e.message))
  }, [id])
  usePoll(load, [load], 5000)

  // The other apps decide whether promotion is offered: once per app is enough,
  // the panel itself reads them again when it opens.
  useEffect(() => {
    if (!canOperate) return
    let alive = true
    cicd
      .apps()
      .then((r) => alive && setPeers(r.apps || []))
      .catch(() => alive && setPeers([]))
    return () => {
      alive = false
    }
  }, [id, canOperate])

  function go(next: Tab, run?: string, job?: string) {
    const p = new URLSearchParams()
    if (next !== 'overview') p.set('tab', next)
    if (run) p.set('run', run)
    if (job) p.set('job', job)
    setParams(p, { replace: false })
  }
  const openRun = (rid: string) => go('deploys', rid)

  async function deploy() {
    if (!app) return
    setBusy('deploy')
    setActionError('')
    try {
      const res = await cicd.deploy(app.id)
      openRun(res.run.id)
      load()
    } catch (e: any) {
      setActionError(e.message)
    } finally {
      setBusy('')
    }
  }

  async function deployPinned() {
    if (!app) return
    const isImage = app.build.type === 'image'
    const value = prompt(isImage ? 'Imagem (mesmo repositório, outra tag):' : 'SHA do commit para publicar:', isImage ? app.build.image : '')
    if (!value) return
    setBusy('deploy')
    setActionError('')
    try {
      const res = await cicd.deploy(app.id, isImage ? { image: value.trim() } : { commit: value.trim() })
      openRun(res.run.id)
      load()
    } catch (e: any) {
      setActionError(e.message)
    } finally {
      setBusy('')
    }
  }

  async function applyConfig() {
    if (!app) return
    setBusy('apply')
    setActionError('')
    try {
      const res = await cicd.apply(app.id)
      if (res.runs?.length) openRun(res.runs[0].id)
      load()
    } catch (e: any) {
      setActionError(e.message)
    } finally {
      setBusy('')
    }
  }

  async function control(action: 'start' | 'stop' | 'restart') {
    if (!app) return
    if (action === 'stop' && !confirm(`Parar ${app.name}? O domínio deixa de responder até você iniciar de novo.`)) return
    setBusy(action)
    setActionError('')
    try {
      await cicd.control(app.id, action)
      load()
    } catch (e: any) {
      setActionError(e.message)
    } finally {
      setBusy('')
    }
  }

  if (error && !app) return <BackendError page message={error} hint="A app pode ter sido apagada ou pertencer a outra organização." />
  if (!app) return <LoadingState label="Carregando a app…" />

  const state = appState(app)
  const running = runs.some((r) => !isDone(r.status) && !r.preview)
  const tabs: Tab[] = [
    'overview',
    'deploys',
    'logs',
    ...(app.build.type !== 'compose' ? (['jobs'] as Tab[]) : []),
    'config',
    'env',
    'integrations',
    ...(app.preview?.enabled || Object.keys(app.previews || {}).length ? (['previews'] as Tab[]) : []),
  ]
  const liveUrl = app.current?.url
  const targets = canOperate ? promoteTargets(peers, app) : []
  const pending = configPending(app)
  const applying = runs.find((r) => r.trigger === 'config' && !isDone(r.status))

  return (
    <PageShell>
      <PageInner wide>
        <div className="mb-6">
          <Link to="/apps" className="text-xs text-text-muted hover:text-text">← Apps</Link>
          <div className="flex flex-wrap items-start justify-between gap-4 mt-2">
            <div className="min-w-0">
              <div className="flex flex-wrap items-center gap-3">
                <h1 className="font-display font-bold tracking-tight text-text text-3xl">{app.name}</h1>
                <span className={state.cls}>{state.label}</span>
              </div>
              {app.description && <p className="text-sm text-text-secondary mt-1">{app.description}</p>}
              {liveUrl && (
                <a href={liveUrl} target="_blank" rel="noreferrer noopener" className="link text-sm mt-1 inline-block">
                  {liveUrl.replace(/^https?:\/\//, '')} ↗
                </a>
              )}
            </div>
            {canOperate && (
              <div className="flex flex-wrap gap-2">
                <button type="button" className="btn-primary" disabled={busy !== ''} onClick={deploy} title={running ? 'Entra na fila depois do que está rodando' : ''}>
                  {busy === 'deploy' ? 'Enfileirando…' : 'Deploy agora'}
                </button>
                <button type="button" className="btn-outline" disabled={busy !== ''} onClick={deployPinned}>
                  {app.build.type === 'image' ? 'Deploy de outra tag' : 'Deploy de um commit'}
                </button>
                {app.current && (
                  <>
                    <button type="button" className="btn-outline" disabled={busy !== '' || app.stopped} onClick={() => control('restart')}>
                      {busy === 'restart' ? 'Reiniciando…' : 'Reiniciar'}
                    </button>
                    {app.stopped ? (
                      <button type="button" className="btn-outline" disabled={busy !== ''} onClick={() => control('start')}>
                        {busy === 'start' ? 'Iniciando…' : 'Iniciar'}
                      </button>
                    ) : (
                      <button type="button" className="btn-outline" disabled={busy !== ''} onClick={() => control('stop')}>
                        {busy === 'stop' ? 'Parando…' : 'Parar'}
                      </button>
                    )}
                  </>
                )}
              </div>
            )}
          </div>
        </div>

        {actionError && <div role="alert" className="alert alert-danger mb-4">{actionError}</div>}
        {pending && (
          <div className="alert alert-warning mb-4 flex flex-wrap items-center justify-between gap-3">
            <span>
              {app.build.type === 'compose'
                ? 'A configuração mudou depois da release no ar: apps compose a aplicam no próximo deploy.'
                : applying
                  ? 'Aplicando a configuração nova: mesma imagem, containers novos.'
                  : `A configuração mudou depois da release #${app.current?.number}: os containers no ar ainda usam a anterior.`}
            </span>
            {canOperate &&
              (app.build.type === 'compose' ? (
                <button type="button" className="btn-outline btn-sm" disabled={busy !== ''} onClick={deploy}>
                  Deploy agora
                </button>
              ) : applying ? (
                <button type="button" className="btn-outline btn-sm" onClick={() => openRun(applying.id)}>
                  Acompanhar
                </button>
              ) : (
                <button
                  type="button"
                  className="btn-primary btn-sm"
                  disabled={busy !== ''}
                  onClick={applyConfig}
                  title="Recria os containers com a mesma imagem e a configuração de agora, sem build. Se o healthcheck falhar, a versão atual continua."
                >
                  {busy === 'apply' ? 'Aplicando…' : 'Aplicar agora'}
                </button>
              ))}
          </div>
        )}
        {app.envLocked && tab !== 'env' && (
          <div className="alert alert-warning mb-4">
            As variáveis desta app estão cifradas com outra chave do cofre e os deploys não rodam até isso ser resolvido.{' '}
            <button type="button" className="link" onClick={() => go('env')}>
              Ver variáveis
            </button>
          </div>
        )}

        <div className="flex flex-wrap gap-1 border-b border-border mb-6">
          {tabs.map((t) => (
            <button
              key={t}
              type="button"
              onClick={() => go(t)}
              className={`px-3.5 py-2 text-sm font-medium -mb-px border-b-2 transition-colors ${
                t === tab ? 'border-brand text-text' : 'border-transparent text-text-muted hover:text-text'
              }`}
            >
              {tabLabels[t]}
              {t === 'deploys' && running ? <span className="live-dot w-1.5 h-1.5 inline-block ml-1.5 align-middle" /> : null}
            </button>
          ))}
        </div>

        {tab === 'overview' && <Overview key={app.id} app={app} runs={runs} onOpenRun={openRun} canPull={targets.some((t) => t.current)} onChanged={load} />}
        {tab === 'deploys' && <Deploys key={app.id} app={app} runs={runs} runId={runId} onOpenRun={openRun} onChanged={load} canPush={targets.length > 0} />}
        {tab === 'logs' && <Logs app={app} />}
        {tab === 'jobs' && (
          <Jobs app={app} runId={jobRunId} onOpenRun={(rid) => go('jobs', undefined, rid)} onCloseRun={() => go('jobs')} onSaved={(a) => setApp(a)} />
        )}
        {tab === 'config' && <Config app={app} proxy={proxy} onSaved={(a) => setApp(a)} onChanged={load} />}
        {tab === 'env' && <Variables app={app} onSaved={(a) => setApp(a)} />}
        {tab === 'integrations' && <Integrations app={app} onChanged={load} onOpenRun={openRun} />}
        {tab === 'previews' && <Previews app={app} onChanged={load} />}
      </PageInner>
    </PageShell>
  )
}
