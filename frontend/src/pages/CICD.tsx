import { useCallback, useEffect, useRef, useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { api } from '../api/client'
import type { CIEnvironment, CIMetrics, CIOverview, Pipeline, PreviewEnv, ScheduleView } from '../api/pipelineTypes'
import { PageShell, PageInner, PageHeader, Card, Btn, Section, Modal, Field, MetricCard, EmptyState } from '../components/ui'
import { RunsTable, StatusGlyph } from '../components/pipelines'
import PreviewList from '../components/PreviewList'
import { useLiveStream } from '../lib/useLiveStream'
import { ago, duration, parseVars, refLabel, runStatusLabel } from '../lib/pipelines'
import { DeployBars, DoraGrid, EnvironmentList, ScheduleList } from '../components/devops'

const emptyOverview: CIOverview = {
  repos: 0, pipelines: 0, running: 0, queued: 0, waitingApproval: 0, runs24h: 0,
  success24h: 0, failed24h: 0, successRate: 0, avgDurationSeconds: 0, deploys24h: 0, recent: [],
}

export default function CICD() {
  const [ov, setOv] = useState<CIOverview>(emptyOverview)
  const [pipes, setPipes] = useState<Pipeline[]>([])
  const [error, setError] = useState('')
  const [loaded, setLoaded] = useState(false)
  const [runFor, setRunFor] = useState<Pipeline | null>(null)
  const [previews, setPreviews] = useState<PreviewEnv[]>([])
  const [metrics, setMetrics] = useState<CIMetrics | null>(null)
  const [envs, setEnvs] = useState<CIEnvironment[]>([])
  const [schedules, setSchedules] = useState<ScheduleView[]>([])

  const loadPipes = useCallback(() => {
    api.cicd
      .pipelines()
      .then((p) => {
        setPipes(p || [])
        setError('')
      })
      .catch((e: Error) => setError(e.message))
      .finally(() => setLoaded(true))
    api.cicd
      .previews()
      .then((p) => setPreviews(p || []))
      .catch(() => {})
    api.cicd.metrics(30).then(setMetrics).catch(() => {})
    api.cicd.environments().then((e) => setEnvs(e || [])).catch(() => {})
    api.cicd.schedules().then((s) => setSchedules(s || [])).catch(() => {})
  }, [])
  useEffect(loadPipes, [loadPipes])

  // The overview arrives over the event stream as runs change; the pipeline
  // list (with each last run) is refreshed at most every 2 s behind it.
  const pending = useRef<ReturnType<typeof setTimeout>>()
  useEffect(() => () => clearTimeout(pending.current), [])
  const live = useLiveStream(
    '/cicd/events',
    (event, data) => {
      if (event !== 'overview') return
      setOv(JSON.parse(data))
      setLoaded(true)
      if (!pending.current) {
        pending.current = setTimeout(() => {
          pending.current = undefined
          loadPipes()
        }, 2000)
      }
    },
    () => {
      api.cicd.overview().then(setOv).catch((e: Error) => setError(e.message))
      loadPipes()
    },
  )

  const active = ov.running + ov.queued + ov.waitingApproval
  const rate = ov.runs24h ? `${Math.round(ov.successRate * 100)}%` : '—'

  return (
    <PageShell>
      <PageInner wide>
        <PageHeader
          large
          eyebrow="Entrega contínua"
          title="Pipelines"
          description="Do push ao deploy: testes em contêiner, build da imagem e deploy em Docker ou Swarm, com health check e rollback automático."
          badge={
            active > 0 || live ? (
              <span className="flex flex-wrap gap-2">
                {active > 0 && <span className="pill pill-live"><span className="pill-dot" />{active} ativa{active > 1 ? 's' : ''}</span>}
                {live && <span className="pill pill-idle" title="A tela atualiza sozinha quando uma execução muda"><span className="pill-dot" />tempo real</span>}
              </span>
            ) : undefined
          }
          action={
            <div className="flex flex-wrap gap-2">
              <Link to="/cicd/metrics" className="btn-outline">Métricas</Link>
              <Link to="/git" className="btn-outline">Repositórios</Link>
              <Link to="/cicd/pipelines/novo" className="btn-primary">Novo pipeline</Link>
            </div>
          }
        />
        {error && <div role="alert" className="alert-danger mb-6">{error}</div>}

        <div className="grid grid-cols-2 lg:grid-cols-4 gap-4 mb-10">
          <MetricCard label="Execuções 24h" value={ov.runs24h} sub={`${ov.success24h} ok · ${ov.failed24h} com falha`} tone="brand" />
          <MetricCard label="Taxa de sucesso" value={rate} tone={ov.runs24h && ov.successRate < 0.8 ? 'warning' : 'success'} sub="últimas 24 horas" />
          <MetricCard label="Duração média" value={duration(ov.avgDurationSeconds)} sub="execuções concluídas" />
          <MetricCard label="Deploys 24h" value={ov.deploys24h} sub={`${ov.running} rodando · ${ov.queued} na fila`} tone={ov.waitingApproval ? 'warning' : 'default'} />
        </div>

        {ov.waitingApproval > 0 && (
          <div className="alert-warning mb-8">
            <span><strong>{ov.waitingApproval}</strong> execução(ões) aguardando aprovação para o deploy.</span>
          </div>
        )}

        {metrics && metrics.runs > 0 && (
          <Section
            title="Entrega · últimos 30 dias"
            action={<Link to="/cicd/metrics" className="text-xs text-text-muted hover:text-text">Métricas completas →</Link>}
          >
            <DoraGrid m={metrics} />
            <Card className="px-5 pt-4 pb-3 mt-4">
              <DeployBars series={metrics.series || []} height={72} />
            </Card>
          </Section>
        )}

        <Section title="Suas pipelines" action={<span className="text-xs text-text-faint">{pipes.length} no total · {ov.repos} repositório(s)</span>}>
          {loaded && pipes.length === 0 ? (
            <EmptyState
              title="Nenhum pipeline ainda"
              description="Conecte um repositório git e crie um pipeline. Cada push, tag ou pull request pode testar, gerar a imagem e fazer o deploy."
              action={<Link to={ov.repos ? '/cicd/pipelines/novo' : '/git'} className="btn-primary">{ov.repos ? 'Criar pipeline' : 'Conectar repositório'}</Link>}
            />
          ) : (
            <div className="grid md:grid-cols-2 xl:grid-cols-3 gap-4">
              {pipes.map((p) => (
                <PipelineCard key={p.id} p={p} onRun={() => setRunFor(p)} />
              ))}
            </div>
          )}
        </Section>

        {(envs.length > 0 || pipes.length > 0) && (
          <Section
            title="Ambientes"
            action={<span className="text-xs text-text-faint">o que está no ar em cada alvo · rollback em um clique</span>}
          >
            <EnvironmentList envs={envs} onChange={loadPipes} />
          </Section>
        )}

        {schedules.length > 0 && (
          <Section title="Agendamentos" action={<span className="text-xs text-text-faint">{schedules.filter((s) => s.enabled).length} ligado(s)</span>}>
            <ScheduleList schedules={schedules} />
          </Section>
        )}

        {(previews.length > 0 || pipes.some((p) => p.previews)) && (
          <Section
            title="Previews de pull request"
            action={<span className="text-xs text-text-faint">{previews.filter((p) => p.status !== 'removed').length} no ar · somem quando o PR fecha</span>}
          >
            <PreviewList previews={previews} onChange={loadPipes} />
          </Section>
        )}

        <Section title="Execuções recentes">
          <Card className="overflow-hidden">
            <RunsTable runs={ov.recent || []} />
          </Card>
        </Section>
      </PageInner>
      {runFor && <RunDialog pipeline={runFor} onClose={() => setRunFor(null)} />}
    </PageShell>
  )
}

function PipelineCard({ p, onRun }: { p: Pipeline; onRun: () => void }) {
  const last = p.lastRun
  return (
    <Card hover className="p-5 flex flex-col gap-4">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <Link to={`/cicd/pipelines/${p.id}`} className="font-display text-[15px] font-semibold tracking-tight text-text hover:underline underline-offset-4">
            {p.name}
          </Link>
          <div className="text-xs text-text-faint truncate mt-0.5 font-mono">{p.repoName || p.repoUrl}</div>
        </div>
        {!p.enabled ? <span className="pill pill-idle">pausado</span> : last ? <StatusGlyph status={last.status} /> : <span className="pill pill-idle">novo</span>}
      </div>
      <div className="flex flex-wrap gap-1.5">
        {(p.branches || []).slice(0, 3).map((b) => <span key={b} className="ref-chip">{b}</span>)}
        {p.tags && <span className="ref-chip">tags {p.tags}</span>}
        {p.pullRequests && <span className="ref-chip">PRs</span>}
        {p.previews && <span className="ref-chip">previews</span>}
        {p.hostId && <span className="ref-chip ref-chip-host">→ {p.hostId}</span>}
        {p.requireApproval && <span className="ref-chip">aprovação</span>}
      </div>
      <div className="mt-auto flex items-center justify-between gap-3 pt-3 border-t border-border-subtle">
        {last ? (
          <Link to={`/cicd/runs/${last.id}`} className="min-w-0 text-xs text-text-muted hover:text-text">
            <span className="font-semibold text-text-secondary">#{last.number}</span> {runStatusLabel[last.status] || last.status} · {refLabel(last)} · {ago(last.createdAt)}
          </Link>
        ) : (
          <span className="text-xs text-text-faint">Ainda não executou</span>
        )}
        <Btn label="Executar" size="sm" variant="primary" onClick={onRun} disabled={!p.enabled} />
      </div>
    </Card>
  )
}

function RunDialog({ pipeline, onClose }: { pipeline: Pipeline; onClose: () => void }) {
  const navigate = useNavigate()
  const [ref, setRef] = useState(pipeline.branches?.[0] || 'main')
  const [refType, setRefType] = useState('branch')
  const [commit, setCommit] = useState('')
  const [varsText, setVarsText] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  async function submit(e: React.FormEvent) {
    e.preventDefault()
    const { vars, error: varsError } = parseVars(varsText)
    if (varsError) {
      setError(varsError)
      return
    }
    setBusy(true)
    setError('')
    try {
      const run = await api.cicd.run(pipeline.id, { ref, refType, commit: commit.trim() || undefined, vars: Object.keys(vars).length ? vars : undefined })
      navigate(`/cicd/runs/${run.id}`)
    } catch (err: any) {
      setError(err.message)
      setBusy(false)
    }
  }

  return (
    <Modal title={`Executar ${pipeline.name}`} onClose={onClose}>
      <form onSubmit={submit} className="space-y-4">
        <div className="grid grid-cols-3 gap-3">
          <Field label="Tipo">
            <select className="input" value={refType} onChange={(e) => setRefType(e.target.value)}>
              <option value="branch">branch</option>
              <option value="tag">tag</option>
            </select>
          </Field>
          <Field label={refType === 'tag' ? 'Tag' : 'Branch'} className="col-span-2">
            <input className="input" value={ref} onChange={(e) => setRef(e.target.value)} required />
          </Field>
        </div>
        <Field label="Commit (opcional)" hint="Em branco usa o último commit da ref.">
          <input className="input" value={commit} onChange={(e) => setCommit(e.target.value)} placeholder="sha completo" />
        </Field>
        <Field label="Variáveis (opcional)" hint="Uma por linha, NOME=valor. Viram ambiente dos passos e {{var.NOME}}. Segredos vão no cofre.">
          <textarea className="input font-mono text-[12.5px] min-h-[76px]" value={varsText} onChange={(e) => setVarsText(e.target.value)} placeholder={'TARGET=staging\nSUITE=smoke'} spellCheck={false} />
        </Field>
        {error && <div role="alert" className="alert-danger">{error}</div>}
        <div className="flex justify-end gap-2 pt-2">
          <Btn label="Cancelar" variant="ghost" onClick={onClose} />
          <Btn label={busy ? 'Enfileirando…' : 'Executar agora'} variant="primary" type="submit" disabled={busy} />
        </div>
      </form>
    </Modal>
  )
}
