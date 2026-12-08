import { useCallback, useRef, useState } from 'react'
import { cicd, type ProxyStatus } from '../../api/cicd'
import { useHost } from '../../context/HostContext'
import { useCanOperate } from '../../lib/roles'
import { usePoll } from '../../lib/usePoll'

export function proxyRunning(p?: ProxyStatus) {
  return p?.state === 'running'
}

/** Edge proxy per Docker host: Traefik on 80/443 with Let's Encrypt. */
export default function EdgePanel({ onChange }: { onChange?: (proxies: ProxyStatus[]) => void }) {
  const { hosts } = useHost()
  const canOperate = useCanOperate()
  const [proxies, setProxies] = useState<ProxyStatus[]>([])
  const [loaded, setLoaded] = useState(false)
  const [emails, setEmails] = useState<Record<string, string>>({})
  const [busy, setBusy] = useState('')
  const [log, setLog] = useState<{ host: string; text: string; ok: boolean } | null>(null)
  const [error, setError] = useState('')

  const changed = useRef(onChange)
  changed.current = onChange

  const load = useCallback(() => {
    cicd
      .edge()
      .then((r) => {
        setProxies(r.proxies || [])
        changed.current?.(r.proxies || [])
        setError('')
      })
      .catch((e: Error) => setError(e.message))
      .finally(() => setLoaded(true))
  }, [])
  usePoll(load, [load], 30_000)

  const label = (id: string) => hosts.find((h) => h.id === id)?.label || id || 'host padrão'

  async function install(p: ProxyStatus) {
    const email = (emails[p.hostId] ?? p.settings.email ?? '').trim()
    setBusy(p.hostId)
    setLog(null)
    setError('')
    try {
      const res = await cicd.installEdge(p.hostId, email)
      setLog({ host: p.hostId, text: res.log, ok: true })
      load()
    } catch (e: any) {
      setLog({ host: p.hostId, text: e.message, ok: false })
    } finally {
      setBusy('')
    }
  }

  async function remove(p: ProxyStatus) {
    if (!confirm(`Remover o proxy de ${label(p.hostId)}? Os domínios das apps deste host param de responder.`)) return
    setBusy(p.hostId)
    try {
      await cicd.removeEdge(p.hostId)
      load()
    } catch (e: any) {
      setError(e.message)
    } finally {
      setBusy('')
    }
  }

  return (
    <div className="card-bordered overflow-hidden">
      <div className="px-5 py-4 border-b border-border bg-panel2">
        <div className="font-semibold text-sm text-text">Proxy de borda · domínios e HTTPS</div>
        <p className="text-xs text-text-muted mt-1 max-w-3xl leading-relaxed">
          Um Traefik por host recebe as portas 80 e 443 e entrega cada domínio à app certa, com certificado Let's Encrypt automático quando
          você informa um e-mail. Ele lê o Docker por um socket-proxy só de leitura, numa rede interna que nenhuma app alcança. Sem o proxy,
          as apps rodam, mas os domínios não respondem.
        </p>
      </div>
      {error && <div className="px-5 py-3 text-sm text-tone-danger">{error}</div>}
      <div className="divide-y divide-border-subtle">
        {!loaded && <div className="px-5 py-4 text-sm text-text-muted">Verificando os hosts…</div>}
        {loaded && proxies.length === 0 && !error && <div className="px-5 py-4 text-sm text-text-muted">Nenhum host Docker configurado.</div>}
        {proxies.map((p) => {
          const running = proxyRunning(p)
          return (
            <div key={p.hostId} className="px-5 py-4 flex flex-col lg:flex-row lg:items-center gap-3">
              <div className="min-w-0 lg:w-64">
                <div className="font-medium text-sm text-text truncate">{label(p.hostId)}</div>
                <div className="flex flex-wrap items-center gap-2 mt-1">
                  <span className={running ? 'badge-ok' : p.state === 'ausente' ? 'badge-neutral' : 'badge-warning'}>
                    {running ? 'rodando' : p.state === 'ausente' ? 'não instalado' : p.state}
                  </span>
                  {running && <span className={p.settings.https ? 'badge-ok' : 'badge-warning'}>{p.settings.https ? 'HTTPS' : 'só HTTP'}</span>}
                </div>
                {p.error && <div className="text-xs text-tone-danger mt-1 break-words">{p.error}</div>}
              </div>
              {canOperate && (
                <div className="flex flex-1 flex-wrap items-center gap-2">
                  <input
                    className="input max-w-xs"
                    type="email"
                    placeholder="e-mail para o Let's Encrypt"
                    value={emails[p.hostId] ?? p.settings.email ?? ''}
                    onChange={(e) => setEmails({ ...emails, [p.hostId]: e.target.value })}
                  />
                  <button type="button" className="btn-primary btn-sm" disabled={busy !== ''} onClick={() => install(p)}>
                    {busy === p.hostId ? 'Instalando…' : running ? 'Reinstalar' : 'Instalar'}
                  </button>
                  {running && (
                    <button type="button" className="btn-outline btn-sm" disabled={busy !== ''} onClick={() => remove(p)}>
                      Remover
                    </button>
                  )}
                </div>
              )}
            </div>
          )
        })}
      </div>
      {log && (
        <div className="px-5 pb-5">
          <div className={`text-xs font-semibold mb-1 ${log.ok ? 'text-tone-success' : 'text-tone-danger'}`}>
            {log.ok ? `Proxy pronto em ${label(log.host)}` : `Falhou em ${label(log.host)}`}
          </div>
          <pre className="font-mono text-xs text-text-muted whitespace-pre-wrap break-all max-h-64 overflow-y-auto bg-surface rounded-md p-3 border border-border">
            {log.text || '(sem saída)'}
          </pre>
        </div>
      )}
    </div>
  )
}
