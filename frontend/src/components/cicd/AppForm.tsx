import { ReactNode, useState } from 'react'
import type { App, AppInput, BuildType, Plan, Volume } from '../../api/cicd'
import { formatEnv, parseEnv, splitList } from '../../lib/cicd'

/** Everything the forms edit, as strings, so inputs stay controlled. */
export interface Draft {
  name: string
  description: string
  hostId: string
  source: 'repo' | 'image'
  repoUrl: string
  branch: string
  path: string
  credential: string
  clearCredential: boolean
  buildType: BuildType
  image: string
  dockerfile: string
  composeFile: string
  target: string
  installCmd: string
  buildCmd: string
  startCmd: string
  testCmd: string
  scan: '' | 'report' | 'high' | 'critical'
  buildArgs: string
  port: string
  domains: string
  publishPort: string
  healthPath: string
  healthTimeout: string
  strategy: '' | 'rolling' | 'recreate'
  memory: string
  cpus: string
  keepImages: string
  service: string
  volumes: string
  /** Post-deploy guard: '' = default, '-1' = off, else seconds. */
  watchSeconds: string
  preDeployCmd: string
  /** Watch paths, one per line. */
  watchPaths: string
  previewEnabled: boolean
  previewDomain: string
  allowForks: boolean
  autoDeploy: boolean
  env: string
  /** The proxy asks for a password: nowhere, on previews, or on the app too. */
  accessPassword: '' | 'previews' | 'all'
  accessUser: string
  /** Addresses or ranges let through, one per line. */
  allowIps: string
  uptimeOff: boolean
}

export function emptyDraft(hostId = ''): Draft {
  return {
    name: '', description: '', hostId, source: 'repo', repoUrl: '', branch: 'main', path: '', credential: '', clearCredential: false,
    buildType: 'auto', image: '', dockerfile: '', composeFile: '', target: '', installCmd: '', buildCmd: '', startCmd: '', testCmd: '',
    scan: '', buildArgs: '', port: '', domains: '', publishPort: '', healthPath: '', healthTimeout: '', strategy: '', memory: '', cpus: '',
    keepImages: '', service: '', volumes: '', watchSeconds: '', preDeployCmd: '', watchPaths: '', previewEnabled: false, previewDomain: '',
    allowForks: false, autoDeploy: true, env: '', accessPassword: '', accessUser: '', allowIps: '', uptimeOff: false,
  }
}

const num = (n?: number) => (n ? String(n) : '')

export function draftFromApp(a: App): Draft {
  return {
    name: a.name,
    description: a.description || '',
    hostId: a.hostId || '',
    source: a.build.type === 'image' ? 'image' : 'repo',
    repoUrl: a.repo.url || '',
    branch: a.repo.branch || 'main',
    path: a.repo.path || '',
    credential: '',
    clearCredential: false,
    buildType: a.build.type,
    image: a.build.image || '',
    dockerfile: a.build.dockerfile || '',
    composeFile: a.build.composeFile || '',
    target: a.build.target || '',
    installCmd: a.build.installCmd || '',
    buildCmd: a.build.buildCmd || '',
    startCmd: a.build.startCmd || '',
    testCmd: a.build.testCmd || '',
    scan: a.build.scan || '',
    buildArgs: formatEnv(a.build.args),
    port: num(a.deploy.port),
    domains: (a.deploy.domains || []).join('\n'),
    publishPort: num(a.deploy.publishPort),
    healthPath: a.deploy.healthPath || '',
    healthTimeout: num(a.deploy.healthTimeout),
    strategy: a.deploy.strategy || '',
    memory: a.deploy.memory || '',
    cpus: a.deploy.cpus || '',
    keepImages: num(a.deploy.keepImages),
    service: a.deploy.service || '',
    volumes: (a.deploy.volumes || []).map((v) => `${v.name}:${v.path}`).join('\n'),
    watchSeconds: a.deploy.watchSeconds ? String(a.deploy.watchSeconds) : '',
    preDeployCmd: a.deploy.preDeployCmd || '',
    watchPaths: (a.repo.watchPaths || []).join('\n'),
    previewEnabled: a.preview?.enabled || false,
    previewDomain: a.preview?.domain || '',
    allowForks: a.preview?.allowForks || false,
    autoDeploy: a.autoDeploy,
    env: formatEnv(a.env),
    accessPassword: a.access?.password || '',
    accessUser: a.access?.user || '',
    allowIps: (a.access?.allowIps || []).join('\n'),
    uptimeOff: !!a.deploy.uptimeOff,
  }
}

/** Applies what the repository detection found. */
export function applyPlan(d: Draft, plan: Plan): Draft {
  return {
    ...d,
    buildType: plan.buildType === 'compose' ? 'compose' : d.buildType === 'compose' ? 'auto' : d.buildType,
    composeFile: plan.composeFile || d.composeFile,
    dockerfile: plan.dockerfile && plan.dockerfile !== 'Dockerfile' ? plan.dockerfile : d.dockerfile,
    port: plan.port ? String(plan.port) : d.port,
    service: plan.services?.length && !d.service ? plan.services[0] : d.service,
  }
}

function toInt(label: string, v: string, errors: string[]) {
  if (!v.trim()) return undefined
  const n = Number(v)
  if (!Number.isInteger(n) || n < 0) {
    errors.push(`${label}: número inválido`)
    return undefined
  }
  return n
}

/** Builds the API body. Errors are what the browser can tell before asking the server. */
export function inputFromDraft(d: Draft, mode: 'create' | 'update'): { input: AppInput; errors: string[] } {
  const errors: string[] = []
  const image = d.source === 'image'
  const env = parseEnv(d.env)
  if (env.error) errors.push(`Variáveis: ${env.error}`)
  const args = parseEnv(d.buildArgs)
  if (args.error) errors.push(`Build args: ${args.error}`)
  const volumes: Volume[] = []
  for (const line of d.volumes.split('\n').map((l) => l.trim()).filter(Boolean)) {
    const i = line.indexOf(':')
    if (i <= 0) {
      errors.push(`Volume "${line}": use nome:/caminho`)
      continue
    }
    volumes.push({ name: line.slice(0, i).trim(), path: line.slice(i + 1).trim() })
  }
  const input: AppInput = {
    description: d.description.trim(),
    build: {
      type: image ? 'image' : d.buildType,
      image: image ? d.image.trim() : undefined,
      dockerfile: d.dockerfile.trim() || undefined,
      composeFile: d.composeFile.trim() || undefined,
      target: d.target.trim() || undefined,
      installCmd: d.installCmd.trim() || undefined,
      buildCmd: d.buildCmd.trim() || undefined,
      startCmd: d.startCmd.trim() || undefined,
      testCmd: d.testCmd.trim() || undefined,
      scan: d.scan,
      args: Object.keys(args.env).length ? args.env : undefined,
    },
    deploy: {
      port: toInt('Porta', d.port, errors),
      domains: splitList(d.domains),
      publishPort: toInt('Porta publicada', d.publishPort, errors),
      healthPath: d.healthPath.trim() || undefined,
      healthTimeout: toInt('Timeout do healthcheck', d.healthTimeout, errors),
      strategy: d.strategy,
      memory: d.memory.trim() || undefined,
      cpus: d.cpus.trim() || undefined,
      keepImages: toInt('Imagens guardadas', d.keepImages, errors),
      service: d.service.trim() || undefined,
      volumes,
      // The whole deploy block is replaced on save: always send it.
      watchSeconds: d.watchSeconds ? Number(d.watchSeconds) : 0,
      preDeployCmd: d.preDeployCmd.trim() || undefined,
      uptimeOff: d.uptimeOff || undefined,
    },
    preview: { enabled: d.previewEnabled, domain: d.previewDomain.trim() || undefined, allowForks: d.allowForks },
    access: {
      password: d.accessPassword,
      user: d.accessPassword ? d.accessUser.trim() || undefined : undefined,
      allowIps: splitList(d.allowIps),
    },
    autoDeploy: d.autoDeploy,
  }
  // Settings the server refuses for this kind of app are hidden in the form;
  // drop what an earlier choice left behind.
  if (image || d.buildType === 'compose') input.preview = { enabled: false, domain: input.preview!.domain }
  if (!image && d.buildType === 'compose') {
    input.build = { ...input.build!, testCmd: undefined, scan: '', target: undefined, args: undefined }
    input.deploy = { ...input.deploy!, memory: undefined, cpus: undefined, publishPort: undefined, volumes: [], healthPath: undefined, preDeployCmd: undefined }
  }
  if (!image) {
    if (!d.repoUrl.trim()) errors.push('Informe o repositório')
    input.repo = {
      url: d.repoUrl.trim(),
      branch: d.branch.trim() || 'main',
      path: d.path.trim(),
      watchPaths: d.watchPaths.split('\n').map((l) => l.trim()).filter(Boolean),
    }
    if (d.credential.trim()) input.repo.credential = d.credential.trim()
    else if (d.clearCredential) input.repo.credential = ''
  } else if (!d.image.trim()) {
    errors.push('Informe a imagem')
  }
  if (mode === 'create') {
    input.name = d.name.trim()
    input.hostId = d.hostId || undefined
    input.env = env.env
    if (!input.name) errors.push('Dê um nome à app')
  }
  return { input, errors }
}

// ---------------------------------------------------------------------------
// Field helpers

export function Field({ label, hint, children, wide }: { label: string; hint?: ReactNode; children: ReactNode; wide?: boolean }) {
  return (
    <label className={`block text-xs font-medium text-text-secondary ${wide ? 'md:col-span-2' : ''}`}>
      {label}
      <div className="mt-1">{children}</div>
      {hint && <div className="mt-1 text-[11px] font-normal text-text-faint leading-snug">{hint}</div>}
    </label>
  )
}

export function Toggle({ checked, onChange, label, hint, disabled }: { checked: boolean; onChange: (v: boolean) => void; label: string; hint?: string; disabled?: boolean }) {
  return (
    <label className={`flex items-start gap-3 text-sm ${disabled ? 'opacity-60' : 'cursor-pointer'}`}>
      <input type="checkbox" className="mt-1 accent-current" checked={checked} disabled={disabled} onChange={(e) => onChange(e.target.checked)} />
      <span>
        <span className="font-medium text-text">{label}</span>
        {hint && <span className="block text-xs text-text-muted">{hint}</span>}
      </span>
    </label>
  )
}

type Set = <K extends keyof Draft>(key: K, value: Draft[K]) => void

const watchOptions: [string, string][] = [
  ['', 'vigiar 2 minutos (padrão)'],
  ['60', 'vigiar 1 minuto'],
  ['300', 'vigiar 5 minutos'],
  ['600', 'vigiar 10 minutos'],
  ['1800', 'vigiar 30 minutos'],
  ['-1', 'desligada'],
]

/** Build, deploy and preview settings: the same fields on create and on edit. */
export function ConfigFields({ d, set, plan, readOnly, deployed }: { d: Draft; set: Set; plan?: Plan | null; readOnly?: boolean; deployed?: boolean }) {
  const [advanced, setAdvanced] = useState(false)
  const image = d.source === 'image'
  const compose = !image && d.buildType === 'compose'
  const generated = !image && d.buildType === 'auto' && plan && !['dockerfile', 'compose'].includes(plan.kind)
  const dis = { disabled: readOnly }
  return (
    <fieldset disabled={readOnly} className="space-y-6">
      {!image && (
        <div className="grid md:grid-cols-2 gap-4">
          <Field label="Como construir" hint={compose ? 'O compose do repositório sobe todos os serviços; um deles recebe o domínio.' : 'Automático usa o Dockerfile do repositório ou gera um para Node, Go, Python e sites estáticos.'}>
            <select className="input" value={d.buildType} disabled={readOnly || (deployed && (d.buildType === 'compose'))} onChange={(e) => set('buildType', e.target.value as BuildType)}>
              <option value="auto">Automático (detectar)</option>
              <option value="dockerfile">Dockerfile</option>
              <option value="compose" disabled={deployed}>Docker Compose</option>
            </select>
          </Field>
          {compose ? (
            <Field label="Arquivo compose" hint="Vazio procura compose.yaml / docker-compose.yml.">
              <input className="input font-mono" value={d.composeFile} placeholder="docker-compose.yml" onChange={(e) => set('composeFile', e.target.value)} {...dis} />
            </Field>
          ) : (
            <Field label="Dockerfile" hint="Caminho relativo à pasta da app. Vazio usa Dockerfile.">
              <input className="input font-mono" value={d.dockerfile} placeholder="Dockerfile" onChange={(e) => set('dockerfile', e.target.value)} {...dis} />
            </Field>
          )}
          {compose && (
            <Field label="Serviço que recebe o domínio" hint={plan?.services?.length ? `Serviços: ${plan.services.join(', ')}` : 'Vazio: o primeiro serviço com porta.'}>
              {plan?.services?.length ? (
                <select className="input" value={d.service} onChange={(e) => set('service', e.target.value)}>
                  <option value="">automático</option>
                  {plan.services.map((s) => <option key={s} value={s}>{s}</option>)}
                </select>
              ) : (
                <input className="input font-mono" value={d.service} onChange={(e) => set('service', e.target.value)} {...dis} />
              )}
            </Field>
          )}
          {!compose && (
            <Field label="Comando de testes" hint="Roda dentro da imagem recém-construída; se falhar, nada vai para o ar.">
              <input className="input font-mono" value={d.testCmd} placeholder="npm test" onChange={(e) => set('testCmd', e.target.value)} {...dis} />
            </Field>
          )}
          {!compose && (
            <Field label="Scan de vulnerabilidades (Trivy)" hint="Bloquear impede o deploy quando a imagem tem CVEs daquele nível.">
              <select className="input" value={d.scan} onChange={(e) => set('scan', e.target.value as Draft['scan'])} {...dis}>
                <option value="">desligado</option>
                <option value="report">só relatar</option>
                <option value="high">bloquear HIGH e CRITICAL</option>
                <option value="critical">bloquear CRITICAL</option>
              </select>
            </Field>
          )}
        </div>
      )}

      <div className="grid md:grid-cols-2 gap-4">
        <Field
          label={compose ? 'Porta do serviço que recebe o domínio' : 'Porta do container'}
          hint={plan?.port ? `Detectada: ${plan.port}` : compose ? 'Obrigatória quando há domínio.' : 'A porta em que a app escuta dentro do container.'}
        >
          <input className="input font-mono" inputMode="numeric" value={d.port} placeholder={compose ? '8080' : '3000'} onChange={(e) => set('port', e.target.value)} {...dis} />
        </Field>
        <Field label="Domínios" hint="Um por linha. Aponte o DNS (registro A) para o host; o HTTPS sai sozinho com o proxy de borda.">
          <textarea className="input font-mono min-h-[42px]" rows={2} value={d.domains} placeholder="app.exemplo.com" onChange={(e) => set('domains', e.target.value)} {...dis} />
        </Field>
        {!compose && (
          <Field label="Healthcheck HTTP" hint="Caminho que responde 2xx quando a app está pronta. Vazio: só verifica que o container fica de pé.">
            <input className="input font-mono" value={d.healthPath} placeholder="/health" onChange={(e) => set('healthPath', e.target.value)} {...dis} />
          </Field>
        )}
        {!compose && (
          <Field
            label="Comando pré-deploy"
            hint="Roda na imagem nova antes de trocar o tráfego, com as variáveis e segredos da app (migrações, por exemplo). Se falhar, a versão no ar continua. Não roda em previews nem em rollbacks."
          >
            <input className="input font-mono" value={d.preDeployCmd} placeholder="npm run migrate" onChange={(e) => set('preDeployCmd', e.target.value)} {...dis} />
          </Field>
        )}
        {!compose && (
          <Field label="Guarda pós-deploy" hint="Vigia a versão nova depois do deploy: se ela estourar a memória, reiniciar em loop ou ficar unhealthy, a anterior volta sozinha.">
            <select className="input" value={d.watchSeconds} onChange={(e) => set('watchSeconds', e.target.value)} {...dis}>
              {watchOptions.map(([v, label]) => (
                <option key={v} value={v}>{label}</option>
              ))}
              {!watchOptions.some(([v]) => v === d.watchSeconds) && <option value={d.watchSeconds}>{d.watchSeconds} s</option>}
            </select>
          </Field>
        )}
        <div className="space-y-3 md:col-span-2">
          <Toggle checked={d.autoDeploy} onChange={(v) => set('autoDeploy', v)} disabled={readOnly} label="Deploy automático a cada push" hint={image ? 'Para imagens, o deploy vem do deploy hook do seu CI (nova tag).' : `Push na branch ${d.branch || 'main'} dispara build e deploy.`} />
          {!image && d.autoDeploy && (
            <div className="pl-7 space-y-1">
              <Field
                label="Só fazer deploy quando o push mexer em"
                hint={
                  <>
                    Para monorepos: um padrão por linha, como no .gitignore (<span className="font-mono">apps/web/**</span>,{' '}
                    <span className="font-mono">packages/ui</span>, <span className="font-mono">!**/*.md</span>). Vazio: todo push faz deploy.
                  </>
                }
              >
                <textarea className="input font-mono" rows={2} value={d.watchPaths} placeholder="apps/web/**" onChange={(e) => set('watchPaths', e.target.value)} {...dis} />
              </Field>
              {d.path.trim() && !d.watchPaths.trim() && !readOnly && (
                <button type="button" className="link text-[11px]" onClick={() => set('watchPaths', `${d.path.trim().replace(/^(\.?\/)+|\/+$/g, '')}/**`)}>
                  Usar a pasta da app ({d.path.trim()})
                </button>
              )}
            </div>
          )}
          {d.domains.trim() && (
            <Toggle
              checked={!d.uptimeOff}
              onChange={(v) => set('uptimeOff', !v)}
              disabled={readOnly}
              label="Vigiar a disponibilidade"
              hint="O painel acessa o endereço da app a cada minuto, guarda 24 h de histórico e avisa nos canais de alerta quando ela cai, quando volta e antes de o certificado HTTPS vencer."
            />
          )}
          {!image && !compose && (
            <Toggle checked={d.previewEnabled} onChange={(v) => set('previewEnabled', v)} disabled={readOnly} label="Preview por pull request" hint="Cada PR ganha um ambiente em pr-N.<domínio de preview>, removido quando o PR fecha." />
          )}
        </div>
        {d.previewEnabled && !image && !compose && (
          <>
            <Field label="Domínio dos previews" hint="Precisa de DNS curinga: *.preview.exemplo.com apontando para o host.">
              <input className="input font-mono" value={d.previewDomain} placeholder="preview.exemplo.com" onChange={(e) => set('previewDomain', e.target.value)} {...dis} />
            </Field>
            <div className="flex items-end">
              <Toggle checked={d.allowForks} onChange={(v) => set('allowForks', v)} disabled={readOnly} label="Aceitar PRs de forks" hint="Código de terceiros roda no seu host: deixe desligado em repositórios públicos." />
            </div>
          </>
        )}
      </div>

      <AccessFields d={d} set={set} readOnly={readOnly} image={image} compose={compose} />

      <div>
        <button type="button" className="btn-ghost btn-sm" onClick={() => setAdvanced(!advanced)}>
          {advanced ? '▾' : '▸'} Avançado
        </button>
        {advanced && (
          <div className="grid md:grid-cols-2 gap-4 mt-3">
            {generated && (
              <>
                <Field label="Instalar dependências" hint="Sobrescreve o comando detectado.">
                  <input className="input font-mono" value={d.installCmd} placeholder="npm ci" onChange={(e) => set('installCmd', e.target.value)} />
                </Field>
                <Field label="Build">
                  <input className="input font-mono" value={d.buildCmd} placeholder="npm run build" onChange={(e) => set('buildCmd', e.target.value)} />
                </Field>
                <Field label="Comando de start">
                  <input className="input font-mono" value={d.startCmd} placeholder="node server.js" onChange={(e) => set('startCmd', e.target.value)} />
                </Field>
              </>
            )}
            {!image && !compose && (
              <>
                <Field label="Target (multi-stage)">
                  <input className="input font-mono" value={d.target} placeholder="runtime" onChange={(e) => set('target', e.target.value)} />
                </Field>
                <Field label="Build args" hint="CHAVE=valor por linha. Ficam no histórico da imagem: não use para segredos." wide>
                  <textarea className="input font-mono" rows={3} value={d.buildArgs} onChange={(e) => set('buildArgs', e.target.value)} />
                </Field>
              </>
            )}
            {!compose && (
              <>
                <Field label="Estratégia" hint="Rolling sobe a versão nova antes de tirar a antiga (sem downtime). Apps com volume ou porta publicada usam recreate.">
                  <select className="input" value={d.strategy} onChange={(e) => set('strategy', e.target.value as Draft['strategy'])}>
                    <option value="">automática</option>
                    <option value="rolling">rolling (sem downtime)</option>
                    <option value="recreate">recreate</option>
                  </select>
                </Field>
                <Field label="Timeout do healthcheck (s)">
                  <input className="input font-mono" inputMode="numeric" value={d.healthTimeout} placeholder="90" onChange={(e) => set('healthTimeout', e.target.value)} />
                </Field>
                <Field label="Memória" hint="Ex.: 512m, 1g">
                  <input className="input font-mono" value={d.memory} placeholder="512m" onChange={(e) => set('memory', e.target.value)} />
                </Field>
                <Field label="CPUs" hint="Ex.: 0.5, 2">
                  <input className="input font-mono" value={d.cpus} placeholder="1" onChange={(e) => set('cpus', e.target.value)} />
                </Field>
                <Field label="Publicar porta no host" hint="Só se precisar acessar sem domínio (ex.: TCP). Desliga o rolling.">
                  <input className="input font-mono" inputMode="numeric" value={d.publishPort} placeholder="" onChange={(e) => set('publishPort', e.target.value)} />
                </Field>
                <Field label="Volumes" hint="nome:/caminho/no/container, um por linha. Os dados sobrevivem aos deploys.">
                  <textarea className="input font-mono" rows={2} value={d.volumes} placeholder="dados:/app/data" onChange={(e) => set('volumes', e.target.value)} />
                </Field>
              </>
            )}
            <Field label="Imagens guardadas para rollback">
              <input className="input font-mono" inputMode="numeric" value={d.keepImages} placeholder="5" onChange={(e) => set('keepImages', e.target.value)} />
            </Field>
            <Field label="Descrição">
              <input className="input" value={d.description} onChange={(e) => set('description', e.target.value)} />
            </Field>
          </div>
        )}
      </div>
    </fieldset>
  )
}

/** Who gets through the proxy: a password the panel generates and an IP allowlist. */
function AccessFields({ d, set, readOnly, image, compose }: { d: Draft; set: Set; readOnly?: boolean; image: boolean; compose: boolean }) {
  const dis = { disabled: readOnly }
  const previews = !image && !compose && d.previewEnabled
  const bypass = (d.accessPassword === 'all' || d.allowIps.trim() !== '') && d.publishPort.trim() !== '' && d.publishPort.trim() !== '0' && !compose
  return (
    <div className="rounded-lg border border-border p-4 space-y-4">
      <div>
        <div className="text-sm font-semibold text-text">Proteção de acesso</div>
        <div className="text-xs text-text-muted mt-0.5">
          O proxy de borda confere antes de a requisição chegar na app (vale para os domínios). A senha é gerada pelo painel: depois de salvar, veja ou troque nesta aba.
        </div>
      </div>
      <div className="grid md:grid-cols-2 gap-4">
        <Field label="Senha">
          <select className="input" value={d.accessPassword} onChange={(e) => set('accessPassword', e.target.value as Draft['accessPassword'])} {...dis}>
            <option value="">sem senha</option>
            {(previews || d.accessPassword === 'previews') && <option value="previews">só nos previews</option>}
            <option value="all">{previews ? 'na app e nos previews' : 'na app'}</option>
          </select>
        </Field>
        {d.accessPassword && (
          <Field label="Usuário" hint="Letras, números, ponto, hífen ou sublinhado.">
            <input className="input font-mono" value={d.accessUser} placeholder="dockpilot" onChange={(e) => set('accessUser', e.target.value)} {...dis} />
          </Field>
        )}
        <Field label="IPs liberados" hint="Endereços ou faixas CIDR, um por linha (203.0.113.7, 10.0.0.0/8). Vazio: qualquer IP. Os demais recebem 403, na app e nos previews." wide>
          <textarea className="input font-mono" rows={2} value={d.allowIps} placeholder="203.0.113.7" onChange={(e) => set('allowIps', e.target.value)} {...dis} />
        </Field>
      </div>
      {bypass && <div className="text-xs text-tone-warning">A porta publicada no host não passa pelo proxy: remova-a (Avançado) para a proteção valer.</div>}
    </div>
  )
}
