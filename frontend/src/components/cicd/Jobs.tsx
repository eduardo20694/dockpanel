import { useCallback, useEffect, useRef, useState } from 'react'
import { cicd, type App, type Job, type JobInfo, type JobRun } from '../../api/cicd'
import { ago, cronPresets, describeCron, duration, isDone, statusBadge, statusLabel, until } from '../../lib/cicd'
import { useCanOperate } from '../../lib/roles'
import { usePoll } from '../../lib/usePoll'
import { Card, EmptyState } from '../ui'
import { Field, Toggle } from './AppForm'

const MAX_JOBS = 20
// eslint-disable-next-line no-control-regex
const ANSI = /\x1b\[[0-9;?]*[ -/]*[@-~]/g

const timeoutOptions: [string, string][] = [
  ['', '10 minutos (padrão)'],
  ['60', '1 minuto'],
  ['300', '5 minutos'],
  ['1800', '30 minutos'],
  ['3600', '1 hora'],
  ['7200', '2 horas'],
  ['21600', '6 horas'],
]

interface JobDraft {
  id?: string
  name: string
  schedule: string
  tz: string
  command: string
  timeout: string
  enabled: boolean
}

function browserZone() {
  try {
    const z = Intl.DateTimeFormat().resolvedOptions().timeZone || ''
    return z === 'UTC' || z === 'Etc/UTC' ? '' : z
  } catch {
    return ''
  }
}

let zones: string[] | null = null

/** The zones the browser knows, for the time zone suggestions. */
function timeZones() {
  if (zones) return zones
  let list: string[] = []
  try {
    list = (Intl as unknown as { supportedValuesOf(key: string): string[] }).supportedValuesOf('timeZone')
  } catch {
    list = ['America/Sao_Paulo', 'America/Manaus', 'America/New_York', 'Europe/Lisbon', 'Europe/London', 'Europe/Berlin', 'Asia/Tokyo']
  }
  zones = ['UTC', ...list.filter((z) => z !== 'UTC')]
  return zones
}

function draftFor(j?: Job): JobDraft {
  if (!j) return { name: '', schedule: '0 3 * * *', tz: browserZone(), command: '', timeout: '', enabled: true }
  return { id: j.id, name: j.name, schedule: j.schedule, tz: j.tz || '', command: j.command, timeout: j.timeout ? String(j.timeout) : '', enabled: j.enabled }
}

/** What the API stores for a job: the listing adds fields of its own. */
function plain(j: Job): Job {
  return { id: j.id, name: j.name, schedule: j.schedule, command: j.command, tz: j.tz || undefined, timeout: j.timeout || undefined, enabled: j.enabled }
}

function jobFromDraft(d: JobDraft): { job: Job; error?: string } {
  const job: Job = {
    id: d.id,
    name: d.name.trim(),
    schedule: d.schedule.trim().replace(/\s+/g, ' '),
    tz: d.tz.trim() || undefined,
    command: d.command.trim(),
    timeout: d.timeout ? Number(d.timeout) : undefined,
    enabled: d.enabled,
  }
  if (!job.name) return { job, error: 'Dê um nome à tarefa' }
  if (!job.schedule) return { job, error: 'Informe quando ela roda' }
  if (!job.command) return { job, error: 'Informe o comando' }
  return { job }
}

function JobEditor({
  draft,
  onChange,
  saving,
  error,
  onSave,
  onCancel,
  onRemove,
}: {
  draft: JobDraft
  onChange: (d: JobDraft) => void
  saving: boolean
  error: string
  onSave: () => void
  onCancel: () => void
  onRemove?: () => void
}) {
  const set = <K extends keyof JobDraft>(key: K, value: JobDraft[K]) => onChange({ ...draft, [key]: value })
  const words = describeCron(draft.schedule)
  return (
    <Card className="p-5 space-y-4">
      <div className="font-semibold text-sm text-text">{draft.id ? 'Editar tarefa' : 'Nova tarefa'}</div>
      <div className="grid md:grid-cols-2 gap-4">
        <Field label="Nome" hint="Aparece no histórico e nos alertas.">
          <input className="input" value={draft.name} maxLength={60} placeholder="backup do banco" onChange={(e) => set('name', e.target.value)} autoFocus />
        </Field>
        <Field label="Fuso horário" hint="O horário do agendamento vale neste fuso. Vazio: UTC.">
          <input className="input font-mono" list="dp-job-zones" value={draft.tz} placeholder="UTC" onChange={(e) => set('tz', e.target.value)} />
        </Field>
        <Field
          label="Quando roda (cron)"
          wide
          hint={words ? `→ ${words} (${draft.tz.trim() || 'UTC'})` : 'minuto hora dia-do-mês mês dia-da-semana, ou @hourly, @daily, @weekly, @monthly.'}
        >
          <input className="input font-mono" value={draft.schedule} placeholder="0 3 * * *" onChange={(e) => set('schedule', e.target.value)} />
        </Field>
        <div className="md:col-span-2 -mt-2 flex flex-wrap gap-1.5">
          {cronPresets.map(([spec, label]) => (
            <button
              key={spec}
              type="button"
              className={`btn-outline btn-sm !text-[11px] ${draft.schedule.trim() === spec ? 'ring-1 ring-accent-border bg-gradient-brand-subtle' : ''}`}
              onClick={() => set('schedule', spec)}
            >
              {label}
            </button>
          ))}
        </div>
        <Field
          label="Comando"
          wide
          hint="Roda com sh -c num container novo da imagem da release no ar, com as variáveis e os segredos da produção. Cada execução começa do zero: só fica o que for gravado num volume da app."
        >
          <input className="input font-mono" value={draft.command} maxLength={2000} placeholder="node scripts/limpar-sessoes.js" onChange={(e) => set('command', e.target.value)} />
        </Field>
        <Field label="Tempo máximo" hint="Passou disso, o container é parado e a execução conta como falha.">
          <select className="input" value={draft.timeout} onChange={(e) => set('timeout', e.target.value)}>
            {timeoutOptions.map(([v, label]) => (
              <option key={v} value={v}>{label}</option>
            ))}
            {!timeoutOptions.some(([v]) => v === draft.timeout) && <option value={draft.timeout}>{draft.timeout} s</option>}
          </select>
        </Field>
        <div className="flex items-end pb-1">
          <Toggle checked={draft.enabled} onChange={(v) => set('enabled', v)} label="Ativa" hint="Pausada, ela só roda quando alguém clicar em Rodar agora." />
        </div>
      </div>
      <datalist id="dp-job-zones">
        {timeZones().map((z) => (
          <option key={z} value={z} />
        ))}
      </datalist>
      {error && <div role="alert" className="alert alert-danger">{error}</div>}
      <div className="flex flex-wrap gap-2">
        <button type="button" className="btn-primary" disabled={saving} onClick={onSave}>
          {saving ? 'Salvando…' : 'Salvar tarefa'}
        </button>
        <button type="button" className="btn-ghost" disabled={saving} onClick={onCancel}>
          Cancelar
        </button>
        {onRemove && (
          <button type="button" className="btn-danger ml-auto" disabled={saving} onClick={onRemove}>
            Remover tarefa
          </button>
        )}
      </div>
    </Card>
  )
}

function lineClass(line: string) {
  if (line.startsWith('Dockpilot ·')) return 'text-tone-brand-strong font-semibold'
  if (line.startsWith('$ ')) return 'text-text font-semibold'
  if (line.startsWith('✔')) return 'text-tone-success'
  if (line.startsWith('✖')) return 'text-tone-danger'
  if (line.startsWith('■')) return 'text-tone-warning'
  return ''
}

function origin(r: JobRun) {
  return r.trigger === 'manual' ? 'manual' : 'agendada'
}

/** One execution and what it printed; follows it while it runs. */
function JobLog({ app, runId, onClose, onFinished }: { app: App; runId: string; onClose: () => void; onFinished: () => void }) {
  const canOperate = useCanOperate()
  const [run, setRun] = useState<JobRun | null>(null)
  const [log, setLog] = useState('')
  const [error, setError] = useState('')
  const [cancelling, setCancelling] = useState(false)
  const box = useRef<HTMLPreElement>(null)
  const follow = useRef(true)
  const finished = useRef(onFinished)
  finished.current = onFinished
  // An execution that is gone (the history keeps 100) is not asked for again.
  const done = run ? isDone(run.status) : error !== ''

  const load = useCallback(() => {
    cicd
      .jobLog(app.id, runId)
      .then((r) => {
        setRun(r.run)
        setLog((r.log || '').replace(ANSI, ''))
        setError('')
      })
      .catch((e: Error) => setError(e.message))
  }, [app.id, runId])

  useEffect(() => {
    load()
  }, [load])
  useEffect(() => {
    if (done) return
    const id = setInterval(load, 2000)
    return () => clearInterval(id)
  }, [done, load])
  // The list learns that the execution ended without waiting for its own poll.
  const wasRunning = useRef(false)
  useEffect(() => {
    if (!run) return
    if (!isDone(run.status)) wasRunning.current = true
    else if (wasRunning.current) {
      wasRunning.current = false
      finished.current()
    }
  }, [run])
  useEffect(() => {
    const el = box.current
    if (el && follow.current) el.scrollTop = el.scrollHeight
  }, [log])

  async function cancel() {
    if (!run || !confirm(`Cancelar a execução de ${run.job}? O container é parado na hora.`)) return
    setCancelling(true)
    try {
      await cicd.cancelJob(app.id, run.id)
      load()
    } catch (e: any) {
      setError(e.message)
    } finally {
      setCancelling(false)
    }
  }

  return (
    <Card className="overflow-hidden">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2 px-4 py-2.5 border-b border-border bg-panel2">
        <span className="text-sm font-semibold">{run ? run.job : 'Execução'}</span>
        {run && (
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-text-muted">
            <span className={statusBadge(run.status)}>{statusLabel[run.status] || run.status}</span>
            <span>{origin(run)}{run.trigger === 'manual' && run.actor ? ` · ${run.actor}` : ''}</span>
            {run.release ? <span>release #{run.release}</span> : null}
            {run.status !== 'skipped' && <span className="tabular-nums">{duration(run.startedAt, run.endedAt)}</span>}
            {typeof run.exitCode === 'number' && <span>código de saída {run.exitCode}</span>}
            <span title={new Date(run.startedAt).toLocaleString('pt-BR')}>{ago(run.startedAt)}</span>
          </div>
        )}
        <div className="ml-auto flex gap-2">
          {canOperate && run?.status === 'running' && (
            <button type="button" className="btn-outline btn-sm" disabled={cancelling} onClick={cancel}>
              {cancelling ? 'Cancelando…' : 'Cancelar'}
            </button>
          )}
          <button type="button" className="btn-ghost btn-sm" onClick={onClose}>
            Fechar
          </button>
        </div>
      </div>
      {error && <div className="px-4 py-2 text-sm text-tone-danger">{error}</div>}
      {run?.error && <div className={`px-4 py-2 text-xs border-b border-border ${run.status === 'failed' ? 'text-tone-danger' : 'text-text-muted'}`}>{run.error}</div>}
      <pre
        ref={box}
        onScroll={(e) => {
          const el = e.currentTarget
          follow.current = el.scrollHeight - el.scrollTop - el.clientHeight < 40
        }}
        className="font-mono text-xs text-text-secondary whitespace-pre-wrap break-all max-h-[55vh] overflow-y-auto bg-surface p-4"
      >
        {log
          ? log.split('\n').map((line, i) => (
              <div key={i} className={lineClass(line)}>
                {line || ' '}
              </div>
            ))
          : run?.status === 'skipped'
            ? 'Esta vez não rodou: veja o motivo acima.'
            : run && !done
              ? 'Iniciando o container…'
              : 'Sem saída.'}
      </pre>
    </Card>
  )
}

/** Scheduled jobs of an app: what runs when, the latest executions and their output. */
export default function Jobs({
  app,
  runId,
  onOpenRun,
  onCloseRun,
  onSaved,
}: {
  app: App
  runId: string
  onOpenRun: (id: string) => void
  onCloseRun: () => void
  onSaved: (a: App) => void
}) {
  const canOperate = useCanOperate()
  const [jobs, setJobs] = useState<JobInfo[] | null>(null)
  const [runs, setRuns] = useState<JobRun[]>([])
  const [error, setError] = useState('')
  const [actionError, setActionError] = useState('')
  const [draft, setDraft] = useState<JobDraft | null>(null)
  const [saving, setSaving] = useState(false)
  const [busy, setBusy] = useState('')
  const [filter, setFilter] = useState('')

  const load = useCallback(() => {
    cicd
      .jobs(app.id)
      .then((r) => {
        setJobs(r.jobs || [])
        setRuns(r.runs || [])
        setError('')
      })
      .catch((e: Error) => setError(e.message))
  }, [app.id])
  usePoll(load, [load], 5000)

  if (app.build.type === 'compose') {
    return <EmptyState title="Sem tarefas agendadas em compose" description="Em apps Docker Compose, rode o agendador como um serviço do próprio compose." />
  }

  async function store(next: Job[]) {
    const res = await cicd.update(app.id, { jobs: next.map(plain) })
    onSaved(res.app)
    load()
  }

  async function save() {
    if (!draft) return
    const { job, error: invalid } = jobFromDraft(draft)
    if (invalid) {
      setActionError(invalid)
      return
    }
    const base = app.jobs || []
    const exists = !!job.id && base.some((j) => j.id === job.id)
    setSaving(true)
    setActionError('')
    try {
      await store(exists ? base.map((j) => (j.id === job.id ? job : j)) : [...base, job])
      setDraft(null)
    } catch (e: any) {
      setActionError(e.message)
    } finally {
      setSaving(false)
    }
  }

  async function remove() {
    if (!draft?.id) return
    if (!confirm(`Remover a tarefa ${draft.name}? As execuções que já aconteceram continuam no histórico.`)) return
    setSaving(true)
    setActionError('')
    try {
      await store((app.jobs || []).filter((j) => j.id !== draft.id))
      setDraft(null)
    } catch (e: any) {
      setActionError(e.message)
    } finally {
      setSaving(false)
    }
  }

  async function runNow(j: JobInfo) {
    setBusy(j.id)
    setActionError('')
    try {
      const res = await cicd.runJob(app.id, j.id)
      onOpenRun(res.run.id)
      load()
    } catch (e: any) {
      setActionError(e.message)
    } finally {
      setBusy('')
    }
  }

  function edit(j?: Job) {
    setActionError('')
    setDraft(draftFor(j))
  }

  const list = jobs || []
  // A job removed meanwhile drops out of the filter.
  const only = list.some((j) => j.id === filter) ? filter : ''
  const shown = only ? runs.filter((r) => r.jobId === only) : runs
  return (
    <div className="space-y-5">
      <Card className="p-5">
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div className="flex-1 min-w-[280px] max-w-2xl">
            <div className="font-semibold text-sm text-text">Tarefas agendadas</div>
            <p className="text-xs text-text-muted mt-1">
              Cada execução roda num container novo da imagem que está no ar, com as variáveis e os segredos da produção, e é removida quando termina. Uma tarefa
              nunca roda duas vezes ao mesmo tempo: se ela ainda estiver rodando na hora marcada, aquela vez é pulada. Falhas viram alerta.
            </p>
          </div>
          {canOperate && !draft && list.length < MAX_JOBS && (
            <button type="button" className="btn-primary btn-sm shrink-0" onClick={() => edit()}>
              Nova tarefa
            </button>
          )}
        </div>
        {!app.current && <div className="text-xs text-tone-warning mt-3">Nada publicado ainda: as tarefas passam a rodar depois do primeiro deploy.</div>}
        {app.current && app.stopped && <div className="text-xs text-tone-warning mt-3">A app está parada: as tarefas ficam suspensas até ela ser iniciada.</div>}
      </Card>

      {draft && (
        <JobEditor
          draft={draft}
          onChange={setDraft}
          saving={saving}
          error={actionError}
          onSave={save}
          onCancel={() => {
            setDraft(null)
            setActionError('')
          }}
          onRemove={draft.id ? remove : undefined}
        />
      )}
      {actionError && !draft && <div role="alert" className="alert alert-danger">{actionError}</div>}
      {runId && <JobLog key={runId} app={app} runId={runId} onClose={onCloseRun} onFinished={load} />}

      {error && <div role="alert" className="alert alert-danger">{error}</div>}
      {jobs && list.length === 0 && !draft && (
        <EmptyState
          title="Nenhuma tarefa agendada"
          description="Limpeza de sessões, relatórios, backups: um comando que roda na imagem da app no horário que você escolher, com histórico e log de cada execução."
        />
      )}
      {list.length > 0 && (
        <Card className="overflow-hidden">
          <table className="data-table">
            <thead>
              <tr>
                <th>Tarefa</th>
                <th>Quando roda</th>
                <th>Próxima</th>
                <th>Última</th>
                <th></th>
              </tr>
            </thead>
            <tbody>
              {list.map((j) => {
                const last = runs.find((r) => r.jobId === j.id)
                const words = describeCron(j.schedule)
                return (
                  <tr key={j.id}>
                    <td className="max-w-[280px]">
                      <div className="font-semibold">{j.name}</div>
                      <div className="font-mono text-[11px] text-text-faint truncate" title={j.command}>$ {j.command}</div>
                    </td>
                    <td className="text-xs">
                      <div>{words || <span className="font-mono">{j.schedule}</span>}</div>
                      <div className="text-text-faint">
                        {words ? <span className="font-mono">{j.schedule} · </span> : null}
                        {j.tz || 'UTC'}
                      </div>
                    </td>
                    <td className="text-xs">
                      {!j.enabled ? (
                        <span className="badge-neutral">pausada</span>
                      ) : j.next ? (
                        <span title={new Date(j.next).toLocaleString('pt-BR')}>{until(j.next)}</span>
                      ) : (
                        '—'
                      )}
                    </td>
                    <td className="text-xs">
                      {j.running ? (
                        <button type="button" className="badge-brand" onClick={() => onOpenRun(j.running!)}>
                          rodando · ver
                        </button>
                      ) : last ? (
                        <button type="button" className="text-left" onClick={() => onOpenRun(last.id)}>
                          <span className={statusBadge(last.status)}>{statusLabel[last.status] || last.status}</span>
                          <span className="block text-text-faint mt-0.5">{ago(last.startedAt)}</span>
                        </button>
                      ) : (
                        <span className="text-text-faint">nunca rodou</span>
                      )}
                    </td>
                    <td className="text-right whitespace-nowrap">
                      {canOperate && (
                        <div className="inline-flex gap-1.5">
                          <button
                            type="button"
                            className="btn-outline btn-sm"
                            disabled={!!j.running || busy !== '' || !app.current}
                            title={!app.current ? 'Faça um deploy primeiro' : j.running ? 'Já está rodando' : ''}
                            onClick={() => runNow(j)}
                          >
                            {busy === j.id ? 'Iniciando…' : 'Rodar agora'}
                          </button>
                          <button type="button" className="btn-ghost btn-sm" onClick={() => edit(j)}>
                            Editar
                          </button>
                        </div>
                      )}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </Card>
      )}

      {(runs.length > 0 || list.length > 0) && (
        <Card className="overflow-hidden">
          <div className="flex flex-wrap items-center gap-3 px-5 py-3 border-b border-border bg-panel2">
            <div>
              <div className="text-sm font-semibold">Execuções</div>
              <div className="text-xs text-text-muted">As últimas 100, com a saída de cada uma.</div>
            </div>
            {list.length > 1 && (
              <select className="input !w-auto !py-1 text-xs ml-auto" value={only} onChange={(e) => setFilter(e.target.value)} aria-label="Filtrar por tarefa">
                <option value="">todas as tarefas</option>
                {list.map((j) => (
                  <option key={j.id} value={j.id}>{j.name}</option>
                ))}
              </select>
            )}
          </div>
          <table className="data-table">
            <thead>
              <tr>
                <th>Tarefa</th>
                <th>Resultado</th>
                <th>Origem</th>
                <th>Release</th>
                <th>Duração</th>
                <th>Quando</th>
              </tr>
            </thead>
            <tbody>
              {shown.map((r) => (
                <tr key={r.id} className={r.id === runId ? 'bg-overlay-hover' : ''}>
                  <td className="font-medium">
                    <button type="button" className="link" onClick={() => onOpenRun(r.id)}>
                      {r.job}
                    </button>
                  </td>
                  <td className="text-xs max-w-[340px]">
                    <span className={statusBadge(r.status)}>{statusLabel[r.status] || r.status}</span>
                    {r.status === 'skipped' && (r.skipped || 0) > 1 && <span className="text-text-faint ml-1.5">{r.skipped} vezes seguidas</span>}
                    {r.status !== 'skipped' && (r.skipped || 0) > 0 && (
                      <div className="text-text-faint mt-0.5">
                        {r.skipped === 1 ? '1 agendamento pulado' : `${r.skipped} agendamentos pulados`} enquanto rodava
                      </div>
                    )}
                    {r.error && (
                      <div className={`mt-0.5 truncate ${r.status === 'failed' ? 'text-tone-danger' : 'text-text-muted'}`} title={r.error}>
                        {r.error}
                      </div>
                    )}
                  </td>
                  <td className="text-xs">
                    {origin(r)}
                    {r.trigger === 'manual' && r.actor ? <div className="text-text-faint truncate max-w-[180px]">{r.actor}</div> : null}
                  </td>
                  <td className="text-xs">{r.release ? `#${r.release}` : '—'}</td>
                  <td className="text-xs tabular-nums">{r.status === 'skipped' ? '—' : duration(r.startedAt, r.endedAt)}</td>
                  <td className="text-xs text-text-muted" title={new Date(r.startedAt).toLocaleString('pt-BR')}>
                    {ago(r.startedAt)}
                  </td>
                </tr>
              ))}
              {shown.length === 0 && (
                <tr>
                  <td colSpan={6} className="text-text-muted">Nenhuma execução ainda.</td>
                </tr>
              )}
            </tbody>
          </table>
        </Card>
      )}
    </div>
  )
}
