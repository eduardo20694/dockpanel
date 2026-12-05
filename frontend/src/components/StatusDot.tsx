export default function StatusDot({ state }: { state: string }) {
  const map: Record<string, { cls: string; label: string }> = {
    running: { cls: 'pill-ok', label: 'Rodando' },
    exited: { cls: 'pill-idle', label: 'Parado' },
    created: { cls: 'pill-idle', label: 'Criado' },
    paused: { cls: 'pill-warn', label: 'Pausado' },
    restarting: { cls: 'pill-warn pill-pulse', label: 'Reiniciando' },
    dead: { cls: 'pill-bad', label: 'Falhou' },
  }
  const s = map[state] || { cls: 'pill-idle', label: state }
  return (
    <span className={`pill ${s.cls}`}>
      <span className={`pill-dot ${state === 'restarting' ? 'animate-pulse-soft' : ''}`} />
      {s.label}
    </span>
  )
}
