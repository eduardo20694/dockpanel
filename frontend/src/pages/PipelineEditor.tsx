import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router-dom'
import { api } from '../api/client'
import type { CIRun, GitRepo, Pipeline, PipelineInput, PipelineSuggestion, SpecIssue, SpecPreview } from '../api/pipelineTypes'
import { useHost } from '../context/HostContext'
import { PageShell, PageInner, PageHeader, Card, Btn, Section, Field, Toggle, Tabs } from '../components/ui'
import { ScheduleEditor } from '../components/devops'
import { RunsTable } from '../components/pipelines'
import { LoadingState } from '../components/BackendState'
import PipelineGraph from '../components/PipelineGraph'
import { IconCheck, IconSparkles } from '../components/icons'
import { readSteps } from '../lib/specLite'

// CodeMirror is only downloaded when a pipeline editor opens.
const YamlEditor = lazy(() => import('../components/YamlEditor'))

type Form = {
  name: string
  repoId: string
  enabled: boolean
  hostId: string
  branches: string
  tags: string
  pullRequests: boolean
  previews: boolean
  previewBaseUrl: string
  previewTtlHours: number
  pollSeconds: number
  configPath: string
  specYaml: string
  requireApproval: boolean
  autoRollback: boolean
  reportStatus: boolean
  notify: boolean
  secretsFrom: string
}

const blank: Form = {
  name: '', repoId: '', enabled: true, hostId: '', branches: 'main', tags: '', pullRequests: false, previews: false, previewBaseUrl: '', previewTtlHours: 168, pollSeconds: 0,
  configPath: '.dockpilot.yml', specYaml: '', requireApproval: false, autoRollback: true, reportStatus: true, notify: true, secretsFrom: '',
}

function toForm(p: Pipeline): Form {
  return {
    name: p.name, repoId: p.repoId, enabled: p.enabled, hostId: p.hostId || '', branches: (p.branches || []).join(', '),
    tags: p.tags || '', pullRequests: p.pullRequests, previews: !!p.previews, previewBaseUrl: p.previewBaseUrl || '',
    previewTtlHours: p.previewTtlHours || 168, pollSeconds: p.pollSeconds, configPath: p.configPath,
    specYaml: p.specYaml || '', requireApproval: p.requireApproval, autoRollback: p.autoRollback,
    reportStatus: p.reportStatus, notify: p.notify, secretsFrom: p.secretsFrom || '',
  }
}

function toInput(f: Form): PipelineInput {
  return {
    name: f.name.trim(), repoId: f.repoId, enabled: f.enabled, hostId: f.hostId,
    branches: f.branches.split(',').map((b) => b.trim()).filter(Boolean), tags: f.tags.trim(),
    pullRequests: f.pullRequests, previews: f.previews, previewBaseUrl: f.previewBaseUrl.trim(),
    previewTtlHours: Number(f.previewTtlHours) || 0, pollSeconds: Number(f.pollSeconds) || 0, configPath: f.configPath.trim(),
    specYaml: f.specYaml, requireApproval: f.requireApproval, autoRollback: f.autoRollback,
    reportStatus: f.reportStatus, notify: f.notify, secretsFrom: f.secretsFrom.trim(),
  }
}

export default function PipelineEditor() {
  const { id = 'novo' } = useParams()
  const isNew = id === 'novo'
  const [search] = useSearchParams()
  const wantRepo = search.get('repo') || ''
  const navigate = useNavigate()
  const { hosts } = useHost()
  const [form, setForm] = useState<Form>(blank)
  const [pipe, setPipe] = useState<Pipeline | null>(null)
  const [repos, setRepos] = useState<GitRepo[]>([])
  const [runs, setRuns] = useState<CIRun[]>([])
  const [loading, setLoading] = useState(!isNew)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState('')
  const [tab, setTab] = useState<'config' | 'spec' | 'runs' | 'schedules'>('config')
  const [check, setCheck] = useState<{ valid: boolean; issues: SpecIssue[] } | null>(null)
  const [preview, setPreview] = useState<SpecPreview | null>(null)
  const [previewRef, setPreviewRef] = useState('')
  const [suggestion, setSuggestion] = useState<(PipelineSuggestion & { repo: string }) | null>(null)
  const [suggesting, setSuggesting] = useState(false)
  const [focusLine, setFocusLine] = useState<{ line: number; at: number } | undefined>()
  // The YAML the last generation wrote: a new repo choice regenerates it
  // only while nobody has edited it.
  const generated = useRef<{ repo: string; yaml: string; name: string } | null>(null)
  const autoTried = useRef<Set<string>>(new Set())

  useEffect(() => {
    api.cicd.repos().then((r) => {
      setRepos(r || [])
      if (isNew && r?.length) {
        const pick = r.find((x) => x.id === wantRepo) || r[0]
        setForm((f) => (f.repoId ? f : { ...f, repoId: pick.id, branches: pick.defaultBranch || 'main' }))
      }
    }).catch((e: Error) => setError(e.message))
    if (isNew) {
      setPipe(null)
      setForm((f) => ({ ...blank, repoId: f.repoId }))
      setLoading(false)
      return
    }
    setLoading(true)
    Promise.all([api.cicd.pipeline(id), api.cicd.runs({ pipeline: id, limit: 30 })])
      .then(([p, r]) => {
        setPipe(p)
        setForm(toForm(p))
        setRuns(r || [])
      })
      .catch((e: Error) => setError(e.message))
      .finally(() => setLoading(false))
  }, [id, isNew, wantRepo])

  function set<K extends keyof Form>(k: K, v: Form[K]) {
    setForm((f) => ({ ...f, [k]: v }))
    setSaved('')
  }

  async function save(e?: React.FormEvent) {
    e?.preventDefault()
    setSaving(true)
    setError('')
    try {
      if (isNew) {
        const p = await api.cicd.createPipeline(toInput(form))
        navigate(`/cicd/pipelines/${p.id}`, { replace: true })
      } else {
        const p = await api.cicd.updatePipeline(id, toInput(form))
        setPipe(p)
        setForm(toForm(p))
        setSaved('Salvo.')
      }
    } catch (err: any) {
      setError(err.message)
    } finally {
      setSaving(false)
    }
  }

  async function remove() {
    if (!pipe || !confirm(`Apagar o pipeline ${pipe.name}? O histórico de execuções some junto.`)) return
    try {
      await api.cicd.deletePipeline(pipe.id)
      navigate('/cicd')
    } catch (e: any) {
      setError(e.message)
    }
  }

  async function example() {
    const { yaml } = await api.cicd.example()
    set('specYaml', yaml)
    setSuggestion(null)
    generated.current = null
  }

  const generate = useCallback(
    async (repoId: string, auto = false) => {
      if (!repoId) return
      setSuggesting(true)
      if (!auto) setError('')
      try {
        const sg = await api.cicd.suggest(repoId)
        const repoName = repos.find((r) => r.id === repoId)?.name || ''
        setSuggestion({ ...sg, repo: repoName })
        const prevName = generated.current?.name
        generated.current = { repo: repoId, yaml: sg.yaml, name: sg.name }
        setForm((f) => ({
          ...f,
          specYaml: sg.yaml,
          // Keep a name someone typed; replace one the last generation wrote.
          name: !f.name || f.name === prevName ? sg.name : f.name,
          branches: isNew && sg.branches?.length ? sg.branches.join(', ') : f.branches,
        }))
        setSaved('')
      } catch (e: any) {
        if (!auto) setError(`Não consegui ler o repositório: ${e.message}`)
      } finally {
        setSuggesting(false)
      }
    },
    [repos, isNew],
  )

  // A new pipeline starts with the steps written from its repository.
  useEffect(() => {
    if (!isNew || !form.repoId || repos.length === 0) return
    const untouched = !form.specYaml.trim() || (generated.current && generated.current.yaml === form.specYaml && generated.current.repo !== form.repoId)
    if (!untouched || autoTried.current.has(form.repoId)) return
    autoTried.current.add(form.repoId)
    generate(form.repoId, true)
  }, [isNew, form.repoId, form.specYaml, repos.length, generate])

  const lint = useCallback(async (doc: string) => {
    if (!doc.trim()) {
      setCheck(null)
      return []
    }
    const r = await api.cicd.validate(doc)
    const issues = r.issues?.length ? r.issues : r.valid ? [] : (r.errors || []).map((message) => ({ message }))
    setCheck({ valid: r.valid, issues })
    return issues
  }, [])

  const steps = useMemo(() => readSteps(form.specYaml), [form.specYaml])
  const jump = (line?: number) => line && setFocusLine({ line, at: Date.now() })

  async function loadPreview() {
    if (!pipe) return
    setPreview(null)
    try {
      setPreview(await api.cicd.spec(pipe.id, previewRef))
    } catch (e: any) {
      setPreview({ source: 'erro', yaml: '', errors: [e.message] })
    }
  }

  async function runNow() {
    if (!pipe) return
    try {
      const r = await api.cicd.run(pipe.id, {})
      navigate(`/cicd/runs/${r.id}`)
    } catch (e: any) {
      setError(e.message)
    }
  }

  if (loading) return <LoadingState label="Carregando pipeline…" />

  const repo = repos.find((r) => r.id === form.repoId)

  return (
    <PageShell>
      <PageInner wide>
        <div className="mb-4 text-xs text-text-faint">
          <Link to="/cicd" className="hover:text-text">Pipelines</Link>
          <span className="mx-1.5">/</span>
          <span className="text-text-muted">{isNew ? 'novo pipeline' : pipe?.name}</span>
        </div>
        <PageHeader
          title={isNew ? 'Novo pipeline' : pipe?.name || 'Pipeline'}
          description={isNew ? 'Escolha o repositório, quando disparar e onde fazer o deploy. O Dockpilot lê o repositório e escreve os passos abaixo; o .dockpilot.yml do repositório, se existir, tem prioridade.' : repo ? `${repo.name} · ${repo.url}` : undefined}
          badge={!isNew && pipe ? <span className={`pill ${pipe.enabled ? 'pill-ok' : 'pill-idle'}`}><span className="pill-dot" />{pipe.enabled ? 'ativo' : 'pausado'}</span> : undefined}
          action={
            !isNew && pipe ? (
              <div className="flex gap-2">
                <Btn label="Executar" variant="primary" onClick={runNow} disabled={!pipe.enabled} />
              </div>
            ) : undefined
          }
        />
        {error && <div role="alert" className="alert-danger mb-6">{error}</div>}
        {repos.length === 0 && (
          <div className="alert-warning mb-6">
            <span>Nenhum repositório conectado. <Link to="/git" className="link">Conecte um repositório</Link> antes de criar o pipeline.</span>
          </div>
        )}

        {!isNew && (
          <div className="mb-6">
            <Tabs value={tab} onChange={setTab} items={[{ id: 'config', label: 'Configuração' }, { id: 'spec', label: 'Passos' }, { id: 'schedules', label: 'Agendamentos', count: pipe?.schedules?.length || undefined }, { id: 'runs', label: 'Execuções', count: runs.length }]} />
          </div>
        )}

        {(isNew || tab === 'config' || tab === 'spec') && (
          <form onSubmit={save}>
            {(isNew || tab === 'config') && (
              <div className="grid xl:grid-cols-2 gap-6 mb-6">
                <Card className="p-6 space-y-4">
                  <div className="section-title">Origem</div>
                  <Field label="Nome">
                    <input className="input" value={form.name} onChange={(e) => set('name', e.target.value)} placeholder="api" required maxLength={80} />
                  </Field>
                  <Field label="Repositório">
                    <select className="input" value={form.repoId} onChange={(e) => set('repoId', e.target.value)} required>
                      {repos.map((r) => <option key={r.id} value={r.id}>{r.name} — {r.url}</option>)}
                    </select>
                  </Field>
                  <div className="grid sm:grid-cols-2 gap-4">
                    <Field label="Branches" hint="Separadas por vírgula. Aceita glob: release/*">
                      <input className="input" value={form.branches} onChange={(e) => set('branches', e.target.value)} />
                    </Field>
                    <Field label="Tags" hint="Glob, ex.: v*. Em branco não dispara por tag.">
                      <input className="input" value={form.tags} onChange={(e) => set('tags', e.target.value)} placeholder="v*" />
                    </Field>
                  </div>
                  <div className="grid sm:grid-cols-2 gap-4">
                    <Field label="Arquivo de passos" hint="Lido no commit da execução.">
                      <input className="input" value={form.configPath} onChange={(e) => set('configPath', e.target.value)} />
                    </Field>
                    <Field label="Polling (segundos)" hint="0 = só webhook. Mínimo 30.">
                      <input className="input" type="number" min={0} value={form.pollSeconds} onChange={(e) => set('pollSeconds', Number(e.target.value))} />
                    </Field>
                  </div>
                  <div className="divide-y divide-border-subtle">
                    <Toggle label="Pull requests" hint="Testa PRs que apontam para as branches acima (sem deploy), inclusive de fork." checked={form.pullRequests} onChange={(v) => set('pullRequests', v)} />
                    <Toggle
                      label="Ambientes de preview por PR"
                      hint="Cada PR do próprio repositório sobe num compose ou stack só dele, com portas aleatórias e sem tocar em produção. Sai quando o PR fecha."
                      checked={form.previews}
                      onChange={(v) => set('previews', v)}
                    />
                  </div>
                  {form.previews && (
                    <div className="grid sm:grid-cols-[1fr_180px] gap-4">
                      <Field label="Endereço dos previews" hint="Início dos links, ex. http://preview.empresa.com. Vazio usa o host do deploy.">
                        <input className="input" value={form.previewBaseUrl} onChange={(e) => set('previewBaseUrl', e.target.value)} placeholder="http://preview.empresa.com" />
                      </Field>
                      <Field label="Remover sem uso após (h)" hint="Padrão 168 (7 dias).">
                        <input className="input" type="number" min={1} max={2160} value={form.previewTtlHours} onChange={(e) => set('previewTtlHours', Number(e.target.value))} />
                      </Field>
                    </div>
                  )}
                </Card>

                <Card className="p-6 space-y-4">
                  <div className="section-title">Deploy</div>
                  <Field label="Host Docker" hint="Onde rodam os passos e o deploy.">
                    <select className="input" value={form.hostId} onChange={(e) => set('hostId', e.target.value)}>
                      <option value="">host padrão</option>
                      {hosts.map((h) => <option key={h.id} value={h.id}>{h.label}{h.kind === 'swarm' ? ` · Swarm ${h.role || ''}` : ''}</option>)}
                    </select>
                  </Field>
                  <Field label="Grupo de segredos" hint="Vira variável de ambiente nos passos. REGISTRY_USERNAME/PASSWORD fazem o login no registry.">
                    <input className="input" value={form.secretsFrom} onChange={(e) => set('secretsFrom', e.target.value)} placeholder="ci-api" />
                  </Field>
                  <div className="divide-y divide-border-subtle">
                    <Toggle label="Pipeline ativo" checked={form.enabled} onChange={(v) => set('enabled', v)} />
                    <Toggle label="Aprovação antes do deploy" hint="Testes e build rodam; o deploy espera alguém aprovar." checked={form.requireApproval} onChange={(v) => set('requireApproval', v)} />
                    <Toggle label="Rollback automático" hint="Se o health check falhar, volta para a versão anterior." checked={form.autoRollback} onChange={(v) => set('autoRollback', v)} />
                    <Toggle label="Status no commit" hint="Publica o resultado no GitHub, GitLab ou Gitea." checked={form.reportStatus} onChange={(v) => set('reportStatus', v)} />
                    <Toggle label="Notificações" hint="Avisa nos canais configurados quando falhar ou voltar." checked={form.notify} onChange={(v) => set('notify', v)} />
                  </div>
                </Card>
              </div>
            )}

            {(isNew || tab === 'spec') && (
              <Card className="p-6 mb-6">
                <div className="flex flex-wrap items-start justify-between gap-3 mb-4">
                  <div>
                    <div className="section-title mb-1">Passos</div>
                    <p className="text-xs text-text-faint max-w-2xl">
                      Usados quando o repositório não tem <span className="font-mono">{form.configPath || '.dockpilot.yml'}</span> (o arquivo do repositório sempre ganha).
                      Ctrl+Espaço sugere campos, imagens e variáveis.
                    </p>
                  </div>
                  <div className="flex flex-wrap gap-2">
                    <Btn
                      label={suggesting ? 'Lendo o repositório…' : 'Gerar a partir do repositório'}
                      size="sm"
                      variant="primary"
                      icon={<IconSparkles size={14} />}
                      onClick={() => generate(form.repoId)}
                      disabled={suggesting || !form.repoId}
                    />
                    <Btn label="Usar exemplo" size="sm" onClick={example} />
                  </div>
                </div>

                {suggestion && suggestion.yaml === form.specYaml && (
                  <div className="rounded-2xl p-4 mb-4" style={{ background: 'var(--c-gradient-brand-subtle)', border: '1px solid var(--c-accent-border)' }}>
                    <div className="flex flex-wrap items-center gap-2 text-[13px] text-text-secondary">
                      <IconSparkles size={15} className="text-brand-text" />
                      <span>
                        Gerada a partir de <strong className="text-text">{suggestion.repo || 'repositório'}</strong>
                        {suggestion.commit && <> em <span className="font-mono">{suggestion.commit.slice(0, 7)}</span></>}
                      </span>
                    </div>
                    {suggestion.detected.length > 0 && (
                      <div className="flex flex-wrap gap-1.5 mt-3">
                        {suggestion.detected.map((d) => <span key={d} className="chip-detect">{d}</span>)}
                      </div>
                    )}
                    {suggestion.notes.length > 0 && (
                      <ul className="mt-3 space-y-1 text-xs text-text-muted list-disc pl-4">
                        {suggestion.notes.map((n) => <li key={n}>{n}</li>)}
                      </ul>
                    )}
                  </div>
                )}

                <Suspense fallback={<div className="yaml-editor animate-pulse" style={{ minHeight: 380 }} />}>
                  <YamlEditor
                    value={form.specYaml}
                    onChange={(v) => set('specYaml', v)}
                    lint={lint}
                    minHeight={380}
                    focusLine={focusLine}
                    ariaLabel="YAML dos passos"
                    placeholder={'steps:\n  - name: testes\n    image: node:22-alpine\n    run: npm ci && npm test'}
                  />
                </Suspense>

                <div className="mt-3 min-h-[24px]">
                  {check && check.valid && (
                    <span className="inline-flex items-center gap-1.5 text-xs font-semibold text-tone-success">
                      <IconCheck size={14} /> YAML válido · {steps.length} passo{steps.length === 1 ? '' : 's'}
                    </span>
                  )}
                  {check && !check.valid && (
                    <div className="alert-danger">
                      <ul className="space-y-0.5">
                        {check.issues.map((is, i) => (
                          <li key={i}>
                            {is.line ? (
                              <button type="button" className="font-mono text-[11px] underline decoration-dotted mr-2" onClick={() => jump(is.line)}>
                                linha {is.line}
                              </button>
                            ) : null}
                            {is.message}
                          </li>
                        ))}
                      </ul>
                    </div>
                  )}
                </div>

                <div className="mt-5">
                  <div className="text-[11px] font-semibold uppercase tracking-[0.08em] text-text-faint mb-3">Fluxo</div>
                  <div className="overflow-x-auto pb-1">
                    <PipelineGraph steps={steps} requireApproval={form.requireApproval} onPick={jump} />
                  </div>
                </div>

                {!isNew && pipe && (
                  <div className="mt-6 pt-6 border-t border-border-subtle">
                    <div className="flex flex-wrap items-end gap-3 mb-3">
                      <Field label="Spec efetiva na ref" className="w-60">
                        <input className="input" value={previewRef} onChange={(e) => setPreviewRef(e.target.value)} placeholder={pipe.branches?.[0] || 'main'} />
                      </Field>
                      <Btn label="Ver o que vai rodar" size="sm" onClick={loadPreview} />
                    </div>
                    {preview && (
                      <div>
                        <div className="text-xs text-text-faint mb-2">
                          Fonte: <strong className="text-text-secondary">{preview.source === 'repo' ? `repositório (${preview.path})` : preview.source}</strong>
                          {preview.commit && <> · commit <span className="font-mono">{preview.commit.slice(0, 7)}</span></>}
                        </div>
                        {(preview.errors?.length || 0) > 0 && <div role="alert" className="alert-danger mb-3"><ul className="list-disc pl-4">{preview.errors!.map((e) => <li key={e}>{e}</li>)}</ul></div>}
                        {preview.yaml && <pre className="code-block">{preview.yaml}</pre>}
                      </div>
                    )}
                  </div>
                )}
              </Card>
            )}

            <div className="flex flex-wrap items-center gap-3">
              <Btn label={saving ? 'Salvando…' : isNew ? 'Criar pipeline' : 'Salvar alterações'} variant="primary" type="submit" disabled={saving || repos.length === 0} />
              {saved && <span className="text-sm text-tone-success font-semibold">{saved}</span>}
              {!isNew && <Btn label="Apagar pipeline" variant="danger" className="ml-auto" onClick={remove} />}
            </div>
          </form>
        )}

        {!isNew && tab === 'schedules' && pipe && <ScheduleEditor pipelineId={pipe.id} defaultRef={pipe.branches?.[0]} />}

        {!isNew && tab === 'runs' && (
          <Section title="Histórico">
            <Card className="overflow-hidden">
              <RunsTable runs={runs} showPipeline={false} />
            </Card>
          </Section>
        )}
      </PageInner>
    </PageShell>
  )
}
