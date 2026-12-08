import { useEffect, useMemo, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { cicd, type App, type Run } from '../../api/cicd'
import { ago, promoteTargets, shortSha } from '../../lib/cicd'
import { Card } from '../ui'

function version(r: { commit?: string; image?: string }) {
  if (r.commit) return `commit ${shortSha(r.commit)}`
  return r.image || ''
}

/**
 * Publishes a release in another app without a build: the same image that
 * passed tests, scan and health checks there. With `run`, that release of
 * `app` goes out to an app picked here; without it, `app` takes the release
 * in the air of an app picked here (staging → production).
 */
export default function PromotePanel({ app, run, onClose, onDone }: { app: App; run?: Run; onClose: () => void; onDone: () => void }) {
  const navigate = useNavigate()
  const [apps, setApps] = useState<App[] | null>(null)
  const [pick, setPick] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    let alive = true
    cicd
      .apps()
      .then((r) => alive && setApps(r.apps || []))
      .catch((e: Error) => alive && setError(e.message))
    return () => {
      alive = false
    }
  }, [app.id])

  // Pushing: any app with the same source. Pulling: those with something in the air.
  const options = useMemo(() => {
    const peers = promoteTargets(apps || [], app)
    return run ? peers : peers.filter((a) => a.current?.runId)
  }, [apps, app, run])
  useEffect(() => {
    if (options.length && !options.some((a) => a.id === pick)) setPick(options[0].id)
  }, [options, pick])

  const chosen = options.find((a) => a.id === pick)
  const target = run ? chosen : app
  const source = run ? { app, number: run.number, runId: run.id, at: run.createdAt, commit: run.commit, image: run.image } : chosen?.current && { app: chosen, ...chosen.current }

  async function promote() {
    if (!target || !source) return
    setBusy(true)
    setError('')
    try {
      const res = await cicd.promote(target.id, source.runId)
      onDone()
      onClose()
      navigate(`/apps/${target.id}?run=${res.run.id}`)
    } catch (e: any) {
      setError(e.message)
    } finally {
      setBusy(false)
    }
  }

  const kind = app.build.type === 'image' ? 'a mesma imagem' : 'o mesmo repositório'
  return (
    <Card className="p-5 space-y-4 border-accent-border">
      <div className="flex items-start justify-between gap-3">
        <div>
          <div className="font-semibold text-sm text-text">{run ? `Promover a #${run.number} de ${app.name}` : `Promover para ${app.name}`}</div>
          <p className="text-xs text-text-muted mt-1 max-w-3xl">
            {run
              ? 'A imagem desta release, que já passou por build, testes e healthcheck, vai para a app escolhida sem build. Lá ela sobe com as variáveis, os domínios e os limites de lá, depois do comando pré-deploy de lá. Se o healthcheck falhar, a versão no ar de lá continua.'
              : `A imagem que está no ar na app escolhida vem para ${app.name} sem build, já testada. Aqui ela sobe com as variáveis, os domínios e os limites desta app, depois do comando pré-deploy desta app. Se o healthcheck falhar, a versão no ar continua.`}
          </p>
        </div>
        <button type="button" className="btn-ghost btn-sm shrink-0" onClick={onClose}>
          Fechar
        </button>
      </div>
      {error && <div role="alert" className="alert alert-danger">{error}</div>}
      {apps === null && !error && <div className="text-sm text-text-muted">Carregando as apps…</div>}
      {apps !== null && options.length === 0 && (
        <div className="text-sm text-text-muted">
          {run
            ? `Nenhuma outra app usa ${kind}. Crie, por exemplo, ${app.name}-prod com a mesma origem para promover entre ambientes.`
            : `Nenhuma outra app com ${kind} tem uma release no ar.`}
        </div>
      )}
      {options.length > 0 && (
        <div className="flex flex-wrap items-end gap-3">
          <label className="block text-xs font-medium text-text-secondary">
            {run ? 'Para a app' : 'Da app'}
            <select className="input mt-1 min-w-[220px]" value={pick} onChange={(e) => setPick(e.target.value)}>
              {options.map((a) => (
                <option key={a.id} value={a.id}>
                  {run ? a.name : `${a.name} · #${a.current!.number} · ${ago(a.current!.at)}`}
                </option>
              ))}
            </select>
          </label>
          {source && target && (
            <div className="text-xs text-text-muted pb-2.5 min-w-0 break-all">
              {source.app.name} #{source.number}
              {version(source) ? <span className="font-mono"> · {version(source)}</span> : null} → {target.name}
              {target.deploy.preDeployCmd ? (
                <span>
                  {' '}
                  · antes roda <span className="font-mono">{target.deploy.preDeployCmd}</span>
                </span>
              ) : null}
            </div>
          )}
          <button type="button" className="btn-primary btn-sm ml-auto" disabled={busy || !source || !target} onClick={promote}>
            {busy ? 'Promovendo…' : 'Promover'}
          </button>
        </div>
      )}
    </Card>
  )
}
