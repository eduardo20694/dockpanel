import { useEffect, useState } from 'react'
import { cicd, type App } from '../../api/cicd'
import { accessSummary } from '../../lib/cicd'
import { useCanOperate } from '../../lib/roles'
import { Card } from '../ui'
import { CopyField } from './WebhookHelp'

/**
 * The password the proxy asks for. The panel generates it and keeps it
 * sealed; seeing it or replacing it is an operator's call and lands in the
 * audit log.
 */
export default function AccessCard({ app, onChanged }: { app: App; onChanged: () => void }) {
  const canOperate = useCanOperate()
  const [cred, setCred] = useState<{ user: string; password: string } | null>(null)
  const [rotated, setRotated] = useState(false)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    setCred(null)
    setRotated(false)
  }, [app.id])

  const mode = app.access?.password
  const summary = accessSummary(app.access)
  const applyWhen = app.build.type === 'compose' ? 'no próximo deploy' : 'quando você aplicar a configuração'

  async function reveal() {
    setBusy(true)
    setError('')
    try {
      setCred(await cicd.revealAccess(app.id))
    } catch (e: any) {
      setError(e.message)
    } finally {
      setBusy(false)
    }
  }
  async function rotate() {
    if (!confirm(`Gerar outra senha? A nova passa a valer ${applyWhen}; até lá, a atual continua abrindo a app.`)) return
    setBusy(true)
    setError('')
    try {
      setCred(await cicd.rotateAccess(app.id))
      setRotated(true)
      onChanged()
    } catch (e: any) {
      setError(e.message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <Card className="p-5 space-y-4">
      <div>
        <div className="font-semibold text-sm text-text">Senha de acesso</div>
        <p className="text-xs text-text-muted mt-1 max-w-3xl">
          O painel gerou a senha e a guarda cifrada; o proxy de borda a pede antes de a requisição chegar na app. Cada vez que alguém a vê ou troca, isso fica
          registrado na auditoria.
        </p>
      </div>
      <div className="text-sm">{summary ? <span className="badge-brand">{summary}</span> : <span className="text-text-muted">Aberta: quem tiver o endereço acessa.</span>}</div>
      {error && <div role="alert" className="alert alert-danger">{error}</div>}
      {mode && app.hasAccessPassword && (
        <>
          <div className="text-xs text-text-muted">
            Usuário <span className="font-mono text-text">{app.access?.user || 'dockpilot'}</span>
            {mode === 'previews' ? ' · o navegador pede a senha só nos previews' : ' · o navegador pede a senha no app e nos previews'}
          </div>
          {canOperate ? (
            <div className="flex flex-wrap gap-2">
              {!cred && (
                <button type="button" className="btn-outline btn-sm" disabled={busy} onClick={reveal}>
                  Mostrar a senha
                </button>
              )}
              <button type="button" className="btn-ghost btn-sm" disabled={busy} onClick={rotate}>
                Gerar outra senha
              </button>
              {cred && (
                <button type="button" className="btn-ghost btn-sm" onClick={() => setCred(null)}>
                  Esconder
                </button>
              )}
            </div>
          ) : (
            <div className="text-xs text-text-faint">Só operadores veem a senha.</div>
          )}
          {cred && (
            <div className="grid md:grid-cols-2 gap-3">
              <CopyField label="Usuário" value={cred.user} />
              <CopyField label="Senha" value={cred.password} secret />
            </div>
          )}
          {rotated && (
            <div className="alert alert-warning">A senha nova passa a valer {applyWhen}. Até lá, a anterior continua abrindo a app.</div>
          )}
        </>
      )}
    </Card>
  )
}
