import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { api } from '../api/client'
import type { CIMetrics, Pipeline } from '../api/pipelineTypes'
import { Card, MetricCard, PageHeader, PageInner, PageShell, Section, Tabs } from '../components/ui'
import { DeployBars, DoraGrid, StepTable } from '../components/devops'
import { StatusGlyph } from '../components/pipelines'
import { LoadingState, BackendError } from '../components/BackendState'
import { doraLevelLabel, humanSpan, shortSha } from '../lib/pipelines'

type Period = '7' | '30' | '90'

export default function CIMetricsPage() {
  const [days, setDays] = useState<Period>('30')
  const [pipeline, setPipeline] = useState('')
  const [pipes, setPipes] = useState<Pipeline[]>([])
  const [m, setM] = useState<CIMetrics | null>(null)
  const [error, setError] = useState('')

  useEffect(() => {
    api.cicd.pipelines().then((p) => setPipes(p || [])).catch(() => {})
  }, [])
  useEffect(() => {
    let stop = false
    api.cicd
      .metrics(Number(days), pipeline)
      .then((x) => {
        if (!stop) {
          setM(x)
          setError('')
        }
      })
      .catch((e: Error) => !stop && setError(e.message))
    return () => {
      stop = true
    }
  }, [days, pipeline])

  if (error && !m) return <BackendError page message={error} />
  if (!m) return <LoadingState label="Calculando métricas…" />
  const d = m.dora

  return (
    <PageShell>
      <PageInner wide>
        <div className="mb-4 text-xs text-text-faint">
          <Link to="/cicd" className="hover:text-text">Pipelines</Link>
          <span className="mx-1.5">/</span>
          <span className="text-text-muted">Métricas</span>
        </div>
        <PageHeader
          large
          eyebrow="Entrega"
          title="Métricas DORA"
          description="As quatro métricas de entrega de software: quantas vezes você coloca código em produção, quanto demora do commit ao ar, quantas mudanças quebram e quanto tempo leva para recuperar."
          badge={d.overall ? <span className="dora-level" data-level={d.overall}>nível {doraLevelLabel[d.overall]}</span> : undefined}
          action={
            <div className="flex flex-wrap items-center gap-2">
              <select className="input !w-auto" value={pipeline} onChange={(e) => setPipeline(e.target.value)} aria-label="Pipeline">
                <option value="">Todas as pipelines</option>
                {pipes.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
              </select>
              <Tabs<Period> value={days} onChange={setDays} items={[{ id: '7', label: '7 dias' }, { id: '30', label: '30 dias' }, { id: '90', label: '90 dias' }]} />
            </div>
          }
        />
        {error && <div role="alert" className="alert-danger mb-6">{error}</div>}

        <div className="mb-8"><DoraGrid m={m} /></div>

        <Card className="p-5 mb-9">
          <div className="flex items-center justify-between gap-3 mb-3">
            <div className="section-title mb-0">Deploys por dia</div>
            <div className="flex items-center gap-4 text-[11px] text-text-faint">
              <span className="flex items-center gap-1.5"><span className="w-2.5 h-2.5 rounded-sm" style={{ background: 'var(--c-success)' }} />com sucesso</span>
              <span className="flex items-center gap-1.5"><span className="w-2.5 h-2.5 rounded-sm" style={{ background: 'var(--c-danger)' }} />com falha</span>
            </div>
          </div>
          <DeployBars series={m.series || []} height={120} />
          <div className="flex justify-between text-[11px] text-text-faint mt-2 tabular-nums">
            <span>{m.series?.[0]?.day.split('-').reverse().slice(0, 2).join('/')}</span>
            <span>hoje</span>
          </div>
        </Card>

        <div className="grid grid-cols-2 lg:grid-cols-4 gap-4 mb-9">
          <MetricCard label="Execuções" value={m.runs} sub={`${m.days} dias`} tone="brand" />
          <MetricCard label="Sucesso" value={m.runs ? `${Math.round(m.successRate * 100)}%` : '—'} tone={m.runs && m.successRate < 0.8 ? 'warning' : 'success'} sub="das execuções concluídas" />
          <MetricCard label="Duração" value={humanSpan(m.durationP50Seconds)} sub={`p50 · p95 ${humanSpan(m.durationP95Seconds)}`} />
          <MetricCard label="Fila" value={humanSpan(m.queueP50Seconds)} sub={`espera p50 · p95 ${humanSpan(m.queueP95Seconds)}`} />
        </div>

        <Section title="Por pipeline">
          <Card className="overflow-x-auto">
            <table className="data-table w-full">
              <thead>
                <tr>
                  <th>Pipeline</th>
                  <th className="text-right">Execuções</th>
                  <th className="text-right">Sucesso</th>
                  <th className="text-right">Duração p50</th>
                  <th className="text-right">Deploys</th>
                  <th className="text-right">Lead time</th>
                  <th className="text-right">Falha</th>
                </tr>
              </thead>
              <tbody>
                {m.pipelines.map((p) => (
                  <tr key={p.pipelineId}>
                    <td>
                      <span className="flex items-center gap-2.5">
                        {p.lastStatus && <StatusGlyph status={p.lastStatus} size="sm" />}
                        <Link to={`/cicd/pipelines/${p.pipelineId}`} className="font-semibold text-text hover:underline underline-offset-4">{p.pipelineName}</Link>
                      </span>
                    </td>
                    <td className="text-right tabular-nums">{p.runs}</td>
                    <td className="text-right tabular-nums">{Math.round(p.successRate * 100)}%</td>
                    <td className="text-right tabular-nums">{humanSpan(p.durationP50Seconds)}</td>
                    <td className="text-right tabular-nums">{p.deploys}</td>
                    <td className="text-right tabular-nums">{humanSpan(p.leadTimeP50Seconds)}</td>
                    <td className={`text-right tabular-nums ${p.changeFailureRate > 0.15 ? 'text-tone-danger' : ''}`}>{p.deploys ? `${Math.round(p.changeFailureRate * 100)}%` : '—'}</td>
                  </tr>
                ))}
                {m.pipelines.length === 0 && (
                  <tr><td colSpan={7} className="text-center text-text-faint py-8">Nenhuma execução no período.</td></tr>
                )}
              </tbody>
            </table>
          </Card>
        </Section>

        <div className="grid lg:grid-cols-2 gap-4 mb-9">
          <StepTable title="Passos mais lentos" rows={m.slowSteps} mode="slow" />
          <StepTable title="Passos que mais falham" rows={m.failingSteps} mode="fail" />
        </div>

        <Section title="Testes instáveis (flaky)" action={<span className="text-xs text-text-faint">falharam e passaram no mesmo commit</span>}>
          {m.flaky.length === 0 ? (
            <Card className="px-6 py-6 text-sm text-text-muted">Nenhum commit falhou e passou no mesmo código neste período.</Card>
          ) : (
            <Card className="overflow-hidden">
              <ul className="divide-y divide-border-subtle">
                {m.flaky.map((f) => (
                  <li key={f.pipelineId + f.commit} className="flex flex-wrap items-center gap-3 px-5 py-3.5 text-[13px]">
                    <span className="pill pill-warn">{f.failures} falha(s) em {f.attempts}</span>
                    <span className="font-semibold text-text">{f.pipelineName}</span>
                    <span className="font-mono text-xs text-text-muted">{shortSha(f.commit)}</span>
                    <span className="ref-chip">{f.ref}</span>
                    <span className="text-text-secondary">{f.failedSteps.join(', ')}</span>
                    <Link to={`/cicd/runs/${f.lastRunId}`} className="ml-auto text-xs text-text-muted hover:text-text">última execução →</Link>
                  </li>
                ))}
              </ul>
            </Card>
          )}
        </Section>

        <Card className="p-5 text-xs text-text-muted leading-relaxed">
          <div className="section-title">Como ler</div>
          <ul className="space-y-1">
            {(['elite', 'high', 'medium', 'low'] as const).map((l) => (
              <li key={l}><span className="dora-level mr-2" data-level={l}>{doraLevelLabel[l]}</span>{m.levels[l]}</li>
            ))}
          </ul>
          <p className="mt-3">
            Contam só deploys de produção (previews de PR ficam fora). Lead time vai da data do commit ao deploy saudável. Recuperação: até o rollback automático, ou até o próximo deploy bom quando nada voltou sozinho.
          </p>
        </Card>
      </PageInner>
    </PageShell>
  )
}
