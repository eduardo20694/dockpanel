import { useEffect, useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { cicd, type App, type Plan } from '../api/cicd'
import { kindLabel, repoName, webhookUrl } from '../lib/cicd'
import { useCanOperate } from '../lib/roles'
import { useHost } from '../context/HostContext'
import { PageShell, PageInner, PageHeader, Card } from '../components/ui'
import { applyPlan, ConfigFields, emptyDraft, Field, inputFromDraft, type Draft } from '../components/cicd/AppForm'
import WebhookHelp from '../components/cicd/WebhookHelp'

const steps = ['Origem', 'Configuração', 'Integração']

function imageName(ref: string) {
  const base = ref.trim().split('@')[0].split('/').pop() || ''
  return base.split(':')[0].toLowerCase().replace(/[^a-z0-9-]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 40)
}

export default function AppNew() {
  const navigate = useNavigate()
  const canOperate = useCanOperate()
  const { hosts, hostId } = useHost()
  const dockerHosts = hosts.filter((h) => h.kind !== 'kubernetes' && h.kind !== 'k8s')
  const [step, setStep] = useState(0)
  const [d, setD] = useState<Draft>(() => emptyDraft())
  const [plan, setPlan] = useState<Plan | null>(null)
  const [detecting, setDetecting] = useState(false)
  const [detectError, setDetectError] = useState('')
  const [errors, setErrors] = useState<string[]>([])
  const [saving, setSaving] = useState(false)
  const [created, setCreated] = useState<{ app: App; secret: string } | null>(null)
  const [deploying, setDeploying] = useState(false)

  const set = <K extends keyof Draft>(key: K, value: Draft[K]) => setD((prev) => ({ ...prev, [key]: value }))

  useEffect(() => {
    if (!d.hostId && dockerHosts.length) {
      const pick = dockerHosts.find((h) => h.id === hostId) || dockerHosts[0]
      set('hostId', pick.id)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hosts, hostId])

  async function detect() {
    setDetecting(true)
    setDetectError('')
    setPlan(null)
    try {
      const res = await cicd.detect({ url: d.repoUrl.trim(), branch: d.branch.trim() || 'main', path: d.path.trim(), credential: d.credential.trim() || undefined })
      setPlan(res.plan)
      setD((prev) => applyPlan({ ...prev, name: prev.name || repoName(prev.repoUrl) }, res.plan))
    } catch (e: any) {
      setDetectError(e.message)
    } finally {
      setDetecting(false)
    }
  }

  function next() {
    if (step === 0) {
      const errs: string[] = []
      if (d.source === 'repo' && !d.repoUrl.trim()) errs.push('Informe a URL do repositório')
      if (d.source === 'image' && !d.image.trim()) errs.push('Informe a imagem')
      setErrors(errs)
      if (errs.length) return
      setD((prev) => ({
        ...prev,
        name: prev.name || (prev.source === 'image' ? imageName(prev.image) : repoName(prev.repoUrl)),
        autoDeploy: prev.source === 'image' ? false : prev.autoDeploy,
      }))
    }
    setStep(step + 1)
  }

  async function create() {
    const { input, errors: errs } = inputFromDraft(d, 'create')
    setErrors(errs)
    if (errs.length) return
    setSaving(true)
    try {
      const res = await cicd.create(input)
      setCreated({ app: res.app, secret: res.webhookSecret })
      setStep(2)
    } catch (e: any) {
      setErrors([e.message])
    } finally {
      setSaving(false)
    }
  }

  async function firstDeploy() {
    if (!created) return
    setDeploying(true)
    try {
      const res = await cicd.deploy(created.app.id)
      navigate(`/apps/${created.app.id}?run=${res.run.id}`)
    } catch (e: any) {
      setErrors([e.message])
      setDeploying(false)
    }
  }

  if (!canOperate) {
    return (
      <PageShell>
        <PageInner>
          <PageHeader title="Nova app" description="Criar apps exige o papel de operador." />
        </PageInner>
      </PageShell>
    )
  }

  return (
    <PageShell>
      <PageInner wide>
        <PageHeader
          title="Nova app"
          description="Conecte um repositório ou uma imagem. O Dockpilot detecta a stack, gera o Dockerfile quando não existe e publica com HTTPS."
          action={<Link to="/apps" className="btn-ghost">Cancelar</Link>}
        />

        <ol className="flex flex-wrap gap-2 mb-6">
          {steps.map((s, i) => (
            <li
              key={s}
              className={`px-3 py-1.5 rounded-full text-xs font-semibold ring-1 ${
                i === step ? 'bg-gradient-brand-subtle ring-accent-border text-tone-brand-strong' : i < step ? 'ring-success-border text-tone-success' : 'ring-border text-text-faint'
              }`}
            >
              {i < step ? '✔' : i + 1}. {s}
            </li>
          ))}
        </ol>

        {errors.length > 0 && (
          <div className="alert alert-danger mb-5">
            {errors.map((e) => (
              <div key={e}>{e}</div>
            ))}
          </div>
        )}

        {step === 0 && (
          <Card className="p-6">
            <div className="flex gap-2 mb-5">
              {(['repo', 'image'] as const).map((src) => (
                <button
                  key={src}
                  type="button"
                  onClick={() => {
                    set('source', src)
                    setPlan(null)
                  }}
                  className={`btn-outline ${d.source === src ? 'ring-1 ring-accent-border bg-gradient-brand-subtle' : ''}`}
                >
                  {src === 'repo' ? 'Repositório Git' : 'Imagem pronta'}
                </button>
              ))}
            </div>

            {d.source === 'repo' ? (
              <div className="grid md:grid-cols-2 gap-4">
                <Field label="URL do repositório" hint="HTTPS (https://github.com/acme/api.git) ou SSH (git@github.com:acme/api.git)." wide>
                  <input className="input font-mono" value={d.repoUrl} autoFocus placeholder="https://github.com/acme/api.git" onChange={(e) => set('repoUrl', e.target.value)} />
                </Field>
                <Field label="Branch de produção">
                  <input className="input font-mono" value={d.branch} onChange={(e) => set('branch', e.target.value)} />
                </Field>
                <Field label="Pasta da app" hint="Para monorepos: o caminho dentro do repositório. Vazio = raiz.">
                  <input className="input font-mono" value={d.path} placeholder="apps/api" onChange={(e) => set('path', e.target.value)} />
                </Field>
                <Field
                  label="Credencial (repositório privado)"
                  hint="Token de acesso só leitura (GitHub fine-grained, GitLab deploy token) ou chave SSH privada de deploy. Fica cifrada no cofre e nunca volta pela API."
                  wide
                >
                  <textarea className="input font-mono" rows={d.credential.includes('PRIVATE KEY') ? 5 : 1} value={d.credential} placeholder="ghp_… ou -----BEGIN OPENSSH PRIVATE KEY-----" onChange={(e) => set('credential', e.target.value)} />
                </Field>
                <div className="md:col-span-2 flex flex-wrap items-center gap-3">
                  <button type="button" className="btn-outline" disabled={!d.repoUrl.trim() || detecting} onClick={detect}>
                    {detecting ? 'Clonando e analisando…' : 'Detectar a stack'}
                  </button>
                  <span className="text-xs text-text-muted">Opcional: clona o repositório e diz como ele vai ser construído.</span>
                </div>
                {detectError && <div className="md:col-span-2 text-sm text-tone-danger break-words">{detectError}</div>}
                {plan && (
                  <div className="md:col-span-2 rounded-lg border border-success-border bg-success-muted p-4 text-sm">
                    <div className="font-semibold text-tone-success mb-1">
                      {kindLabel[plan.kind] || plan.kind}
                      {plan.port ? ` · porta ${plan.port}` : ''}
                      {plan.services?.length ? ` · serviços: ${plan.services.join(', ')}` : ''}
                    </div>
                    {plan.notes?.map((n) => (
                      <div key={n} className="text-text-secondary text-xs mt-0.5">• {n}</div>
                    ))}
                  </div>
                )}
              </div>
            ) : (
              <div className="grid md:grid-cols-2 gap-4">
                <Field label="Imagem" hint="Registry público ou privado já logado no host. Novas tags chegam pelo deploy hook do seu CI." wide>
                  <input className="input font-mono" value={d.image} autoFocus placeholder="ghcr.io/acme/api:1.4.0" onChange={(e) => set('image', e.target.value)} />
                </Field>
                <Field label="Porta do container">
                  <input className="input font-mono" inputMode="numeric" value={d.port} placeholder="8080" onChange={(e) => set('port', e.target.value)} />
                </Field>
              </div>
            )}
            <div className="flex justify-end mt-6">
              <button type="button" className="btn-primary" onClick={next}>
                Continuar
              </button>
            </div>
          </Card>
        )}

        {step === 1 && (
          <Card className="p-6">
            <div className="grid md:grid-cols-2 gap-4 mb-6">
              <Field label="Nome da app" hint="Minúsculas, números e hífen. Vira o nome dos containers e o alias na rede.">
                <input className="input font-mono" value={d.name} onChange={(e) => set('name', e.target.value.toLowerCase())} />
              </Field>
              <Field label="Host" hint={dockerHosts.length ? 'Onde a app é construída e roda (local, ssh:// ou agente).' : 'Nenhum host Docker configurado: usa o padrão.'}>
                <select className="input" value={d.hostId} onChange={(e) => set('hostId', e.target.value)}>
                  {dockerHosts.length === 0 && <option value="">host padrão</option>}
                  {dockerHosts.map((h) => (
                    <option key={h.id} value={h.id}>{h.label || h.id}</option>
                  ))}
                </select>
              </Field>
            </div>
            <ConfigFields d={d} set={set} plan={plan} />
            <div className="mt-6">
              <Field label="Variáveis de ambiente" hint="CHAVE=valor por linha. Ficam no servidor, chegam ao container por arquivo (nunca na linha de comando) e aparecem mascaradas para quem só lê. Segredos compartilhados podem vir do cofre (stack com o nome da app).">
                <textarea className="input font-mono" rows={5} value={d.env} placeholder={'DATABASE_URL=postgres://…\nNODE_ENV=production'} onChange={(e) => set('env', e.target.value)} />
              </Field>
            </div>
            <div className="flex justify-between mt-6">
              <button type="button" className="btn-ghost" onClick={() => setStep(0)}>
                Voltar
              </button>
              <button type="button" className="btn-primary" disabled={saving} onClick={create}>
                {saving ? 'Criando…' : 'Criar app'}
              </button>
            </div>
          </Card>
        )}

        {step === 2 && created && (
          <div className="space-y-5">
            <div className="alert alert-success">
              <b>{created.app.name}</b> criada. {created.app.build.type === 'image' ? 'Agora é só publicar.' : 'Falta ligar o webhook para cada push virar deploy.'}
            </div>
            {created.app.build.type !== 'image' && (
              <WebhookHelp appId={created.app.id} secret={created.secret} preview={created.app.preview?.enabled} />
            )}
            <Card className="p-5 flex flex-wrap items-center justify-between gap-3">
              <div className="text-sm text-text-secondary">
                O primeiro deploy {created.app.build.type === 'image' ? 'baixa a imagem' : 'clona, constrói'} e publica {created.app.deploy.domains?.[0] ? <b>{created.app.deploy.domains[0]}</b> : 'a app'}.
                Você acompanha o log ao vivo.
              </div>
              <div className="flex gap-2">
                <Link to={`/apps/${created.app.id}`} className="btn-outline">Ir para a app</Link>
                <button type="button" className="btn-primary" disabled={deploying} onClick={firstDeploy}>
                  {deploying ? 'Iniciando…' : 'Fazer o primeiro deploy'}
                </button>
              </div>
            </Card>
            <p className="text-xs text-text-faint">Webhook: {webhookUrl(created.app.id)}</p>
          </div>
        )}
      </PageInner>
    </PageShell>
  )
}
