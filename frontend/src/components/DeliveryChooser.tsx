import { useEffect, useRef, useState } from 'react'
import { useLocation } from 'react-router-dom'
import type { DeliveryMode } from '../api/client'
import { useDelivery } from '../context/DeliveryContext'
import { useIsAdmin } from '../lib/roles'
import { Btn, Card, Section } from './ui'

const options: { mode: DeliveryMode; title: string; text: string }[] = [
  {
    mode: 'apps',
    title: 'Apps',
    text: 'O repositório vira uma app: build, domínio, HTTPS, health check e rollback em um clique. Bom para quem só quer o deploy pronto.',
  },
  {
    mode: 'pipelines',
    title: 'Pipelines',
    text: 'Passos em YAML com aprovação, cache e matriz; o deploy vai para compose, stack do Swarm (com o node no compose) ou serviço.',
  },
  {
    mode: 'both',
    title: 'As duas',
    text: 'Cada time usa o que preferir. O menu, a paleta e o MCP mostram as duas.',
  },
]

const sources = { env: 'fixado por DOCKERPILOT_DELIVERY', saved: 'escolhido no painel', auto: 'automático (pelo que já existe)' }

/** Organização → Entrega: which CI/CD the panel and the MCP offer. */
export default function DeliveryChooser() {
  const delivery = useDelivery()
  const admin = useIsAdmin()
  const location = useLocation()
  const ref = useRef<HTMLDivElement>(null)
  const [choice, setChoice] = useState<DeliveryMode>(delivery.mode)
  const [saving, setSaving] = useState(false)
  const [message, setMessage] = useState<{ ok: boolean; text: string } | null>(null)
  const st = delivery.state

  useEffect(() => setChoice(delivery.mode), [delivery.mode])
  useEffect(() => {
    if (location.hash === '#entrega') ref.current?.scrollIntoView({ block: 'start' })
  }, [location.hash])

  const locked = !!st?.locked
  const canEdit = admin && !locked && !!st
  const turningOff = [
    choice === 'pipelines' && delivery.apps && (st?.apps || 0) > 0 ? `${st?.apps} app(s) param de receber deploy` : '',
    choice === 'apps' && delivery.pipelines && (st?.pipelines || 0) > 0 ? `${st?.pipelines} pipeline(s) param de rodar` : '',
  ].filter(Boolean)

  async function save() {
    setSaving(true)
    setMessage(null)
    try {
      const next = await delivery.setMode(choice)
      const name = options.find((o) => o.mode === next.mode)?.title || next.mode
      setMessage({ ok: true, text: `Entrega salva: ${name}. O menu e o MCP já mostram só o que está ligado.` })
    } catch (e: any) {
      setMessage({ ok: false, text: e?.message || 'Não deu para salvar a entrega.' })
    } finally {
      setSaving(false)
    }
  }

  return (
    <div id="entrega" ref={ref} className="scroll-mt-6">
      <Section title="Entrega (CI/CD)">
        <Card className="p-5">
          <fieldset disabled={!canEdit || saving}>
            <legend className="text-sm text-text-muted mb-4 leading-relaxed">
              Qual CI/CD este painel oferece. Vale para todo mundo: menu, paleta de comandos, webhooks e as ferramentas do MCP.
              {st ? ` Hoje: ${sources[st.source] || st.source}.` : ''}
            </legend>
            <div className="grid md:grid-cols-3 gap-3">
              {options.map((o) => {
                const count =
                  o.mode === 'apps' ? st?.apps : o.mode === 'pipelines' ? st?.pipelines : st ? st.apps + st.pipelines : undefined
                const unit = o.mode === 'apps' ? 'app(s)' : o.mode === 'pipelines' ? 'pipeline(s)' : 'no total'
                const selected = choice === o.mode
                return (
                  <label
                    key={o.mode}
                    className={`relative block rounded-xl border p-4 cursor-pointer transition-colors focus-within:ring-2 focus-within:ring-accent ${
                      selected ? 'border-accent bg-accent-muted' : 'border-border hover:border-border-strong'
                    } ${!canEdit ? 'cursor-default' : ''}`}
                  >
                    <input
                      type="radio"
                      name="delivery-mode"
                      value={o.mode}
                      checked={selected}
                      onChange={() => setChoice(o.mode)}
                      className="sr-only"
                      aria-describedby={`delivery-${o.mode}-text`}
                    />
                    <span className="flex items-center justify-between gap-2">
                      <span className="font-medium text-text">{o.title}</span>
                      <span
                        aria-hidden
                        className={`w-4 h-4 rounded-full border-2 ${selected ? 'border-accent bg-accent shadow-[inset_0_0_0_3px_var(--c-surface)]' : 'border-border-strong'}`}
                      />
                    </span>
                    <span id={`delivery-${o.mode}-text`} className="block text-xs text-text-muted mt-2 leading-relaxed">
                      {o.text}
                      {count !== undefined && <span className="block mt-2 text-text-faint tabular-nums">{count} {unit}</span>}
                    </span>
                  </label>
                )
              })}
            </div>
          </fieldset>

          {turningOff.length > 0 && choice !== delivery.mode && (
            <p className="mt-4 text-sm text-tone-warning" role="note">
              Atenção: {turningOff.join(' e ')}. Nada é apagado; ao ligar de novo, tudo volta como estava.
            </p>
          )}

          <div className="mt-5 flex flex-wrap items-center gap-3">
            {canEdit && (
              <Btn label={saving ? 'Salvando…' : 'Salvar entrega'} variant="primary" onClick={save} disabled={saving || choice === delivery.mode} />
            )}
            {locked && (
              <span className="text-sm text-text-muted">
                Fixado por <code className="font-mono text-xs">DOCKERPILOT_DELIVERY</code> no ambiente do servidor. Tire a variável para escolher aqui.
              </span>
            )}
            {!admin && !locked && <span className="text-sm text-text-muted">Só admins trocam a entrega.</span>}
            {!st && !delivery.loading && <span className="text-sm text-text-muted">Este servidor não tem a escolha de entrega: as duas ficam ligadas.</span>}
            {st?.updatedBy && st.source === 'saved' && (
              <span className="text-xs text-text-faint">
                Última troca: {st.updatedBy}
                {st.updatedAt ? ` · ${new Date(st.updatedAt).toLocaleString('pt-BR')}` : ''}
              </span>
            )}
          </div>
          <p aria-live="polite" className={`text-sm mt-3 min-h-[1.25rem] ${message?.ok ? 'text-tone-success' : 'text-tone-danger'}`}>
            {message?.text}
          </p>
        </Card>
      </Section>
    </div>
  )
}
