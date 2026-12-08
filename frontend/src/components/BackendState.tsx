export function LoadingState({ label = 'Carregando…' }: { label?: string }) {
  return (
    <div className="page-inner flex items-center justify-center min-h-[50vh]" role="status" aria-live="polite">
      <div className="flex flex-col items-center gap-5">
        <div className="relative w-12 h-12" aria-hidden>
          <div className="absolute inset-0 rounded-full" style={{ boxShadow: 'inset 0 0 0 2px var(--c-border-strong)' }} />
          <div className="absolute inset-0 rounded-full glyph-spin !inset-0" />
          <div className="absolute inset-[14px] rounded-full bg-gradient-brand opacity-80 animate-pulse-soft" />
        </div>
        <span className="text-sm text-text-muted font-medium">{label}</span>
      </div>
    </div>
  )
}

export function BackendError({
  message,
  hint,
  page,
}: {
  message: string
  hint?: string
  /** Shown instead of the whole screen: the title is then the page's h1. */
  page?: boolean
}) {
  const Title = page ? 'h1' : 'h2'
  const lower = (message || '').toLowerCase()
  const autoHint =
    hint ||
    (lower.includes('não permitido') || lower.includes('host')
      ? 'Escolha um ambiente válido no topo (DOCKERPILOT_HOSTS: socket local ou ssh://).'
      : lower.includes('docker')
        ? 'O Docker não respondeu neste ambiente. Confira o socket local ou o acesso SSH em DOCKERPILOT_HOSTS.'
        : 'Reinicie o backend e confira se o host Docker está acessível.')

  return (
    <div className="page-inner flex items-start justify-center pt-16">
      <div className="card max-w-lg w-full p-7 animate-slide-up" role="alert">
        <span className="glyph glyph-bad w-11 h-11 mb-5" aria-hidden>
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round"><path d="M12 8v5M12 16.5h.01" /></svg>
        </span>
        <Title className="font-display text-lg font-semibold text-text mb-2">Não deu para carregar</Title>
        <div className="text-[13px] text-tone-danger font-mono mb-4 break-all rounded-xl px-3 py-2.5" style={{ background: 'var(--c-danger-muted)', border: '1px solid var(--c-danger-border)' }}>{message}</div>
        <div className="text-sm text-text-muted leading-relaxed">{autoHint}</div>
      </div>
    </div>
  )
}
