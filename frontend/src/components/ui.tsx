import { ReactNode } from 'react'

export function PageShell({ children }: { children: ReactNode }) {
  return <div className="page-shell">{children}</div>
}

export function PageInner({ children, wide }: { children: ReactNode; wide?: boolean }) {
  return (
    <div className={`page-inner ${wide ? 'max-w-[1320px]' : ''}`}>{children}</div>
  )
}

export function PageHeader({
  title,
  description,
  badge,
  action,
  large,
  eyebrow,
}: {
  title: string
  eyebrow?: string
  description?: string
  badge?: ReactNode
  action?: ReactNode
  large?: boolean
}) {
  return (
    <header className="mb-8">
      <div className="flex items-start justify-between gap-4">
        <div>
          {eyebrow && <div className="eyebrow">{eyebrow}</div>}
          <div className="flex items-center gap-3 mb-2">
            <h1 className={`font-display font-bold tracking-tight text-text ${large ? 'text-4xl' : 'text-3xl'}`}>
              {title}
            </h1>
            {badge}
          </div>
          {description && (
            <p className="text-[15px] font-medium text-text-secondary leading-relaxed max-w-2xl">{description}</p>
          )}
        </div>
        {action}
      </div>
    </header>
  )
}

export function Card({
  children,
  className = '',
  hover,
  glow,
  bordered = true,
  onClick,
}: {
  children: ReactNode
  className?: string
  hover?: boolean
  glow?: boolean
  bordered?: boolean
  onClick?: () => void
}) {
  const base = glow ? 'card-glow' : hover ? 'card-hover' : bordered ? 'card-bordered' : 'card'
  return (
    <div className={`${base} ${className}`} onClick={onClick} role={onClick ? 'button' : undefined}>
      {children}
    </div>
  )
}

export function MetricCard({
  label,
  value,
  tone = 'default',
  icon,
  sub,
}: {
  label: string
  value: number | string
  tone?: 'default' | 'success' | 'warning' | 'danger' | 'brand'
  icon?: ReactNode
  sub?: string
}) {
  const valueCls = {
    default: 'text-text',
    success: 'text-tone-success',
    warning: 'text-tone-warning',
    danger: 'text-tone-danger',
    brand: 'text-tone-brand-strong',
  }[tone]

  const iconCls = {
    default: 'bg-overlay text-text-muted ring-1 ring-border',
    success: 'bg-success-muted text-tone-success ring-1 ring-success-border',
    warning: 'bg-warning-muted text-tone-warning ring-1 ring-warning-border',
    danger: 'bg-danger-muted text-tone-danger ring-1 ring-danger-border',
    brand: 'bg-accent-muted text-tone-brand-strong ring-1 ring-accent-border',
  }[tone]

  return (
    <div className="metric-card group">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <div className="text-[11px] font-bold uppercase tracking-wider text-text-muted mb-2">{label}</div>
          <div className={`text-3xl font-display font-bold tabular-nums tracking-tight ${valueCls}`}>{value}</div>
          {sub && <div className="text-xs text-text-faint mt-1">{sub}</div>}
        </div>
        {icon && <div className={`metric-icon ${iconCls}`}>{icon}</div>}
      </div>
    </div>
  )
}

export function StatCard(props: Parameters<typeof MetricCard>[0]) {
  return <MetricCard {...props} />
}

export function SeverityBadge({ severity }: { severity: string }) {
  const map: Record<string, string> = {
    critical: 'badge-critical',
    warning: 'badge-warning',
    ok: 'badge-ok',
  }
  const labels: Record<string, string> = {
    critical: 'critical',
    warning: 'atenção',
    ok: 'saudável',
  }
  const cls = map[severity] || 'badge-neutral'
  const label = labels[severity] || severity
  return <span className={cls}>{label}</span>
}

export function Btn({
  label,
  onClick,
  variant = 'outline',
  size = 'md',
  disabled,
  type = 'button',
  className = '',
}: {
  label: string
  onClick?: () => void
  variant?: 'ghost' | 'primary' | 'outline' | 'danger'
  size?: 'sm' | 'md'
  disabled?: boolean
  type?: 'button' | 'submit'
  className?: string
}) {
  const cls =
    variant === 'primary' ? 'btn-primary' : variant === 'danger' ? 'btn-danger' : variant === 'ghost' ? 'btn-ghost' : 'btn-outline'
  const sizeCls = size === 'sm' ? 'btn-sm' : ''
  return (
    <button type={type} onClick={onClick} disabled={disabled} className={`${cls} ${sizeCls} ${className}`.trim()}>
      {label}
    </button>
  )
}

export function EmptyState({ title, description, action }: { title: string; description?: string; action?: ReactNode }) {
  return (
    <Card className="px-8 py-20 text-center">
      <div className="mx-auto mb-5 h-px w-10 bg-border-strong" />
      <div className="font-display font-medium text-lg tracking-tight text-text mb-2">{title}</div>
      {description && <div className="text-sm text-text-muted max-w-md mx-auto leading-relaxed">{description}</div>}
      {action && <div className="mt-6 flex justify-center">{action}</div>}
    </Card>
  )
}

export function Section({ title, children, className = '', action }: { title: string; children: ReactNode; className?: string; action?: ReactNode }) {
  return (
    <div className={`mb-7 ${className}`}>
      <div className="flex items-center justify-between mb-3">
        <h2 className="section-title mb-0">{title}</h2>
        {action}
      </div>
      {children}
    </div>
  )
}

export function DataTableWrap({ children, title }: { children: ReactNode; title?: string }) {
  return (
    <Card bordered className="overflow-hidden">
      {title && (
        <div className="px-5 py-3.5 border-b border-border-strong bg-panel2">
          <span className="text-sm font-semibold text-text-secondary">{title}</span>
        </div>
      )}
      <div className="overflow-x-auto">{children}</div>
    </Card>
  )
}

export function Panel({ title, children, className = '' }: { title: string; children: ReactNode; className?: string }) {
  return (
    <Card glow className={`p-5 mb-4 ${className}`}>
      <h2 className="section-title">{title}</h2>
      {children}
    </Card>
  )
}

export function ListPanel({ children, className = '' }: { children: ReactNode; className?: string }) {
  return <Card bordered className={`overflow-hidden divide-y divide-border-subtle ${className}`}>{children}</Card>
}

export function Field({ label, hint, children, className = '' }: { label: string; hint?: string; children: ReactNode; className?: string }) {
  return (
    <label className={`field ${className}`}>
      <span className="field-label">{label}</span>
      {children}
      {hint && <span className="field-hint">{hint}</span>}
    </label>
  )
}

export function Toggle({ label, checked, onChange, hint }: { label: string; checked: boolean; onChange: (v: boolean) => void; hint?: string }) {
  return (
    <label className="toggle-row">
      <span className="min-w-0">
        <span className="block text-[13px] font-semibold text-text">{label}</span>
        {hint && <span className="block text-xs text-text-faint mt-0.5">{hint}</span>}
      </span>
      <button type="button" role="switch" aria-checked={checked} aria-label={label} className="toggle" onClick={() => onChange(!checked)}>
        <span className="toggle-thumb" />
      </button>
    </label>
  )
}

export function Tabs<T extends string>({ value, onChange, items }: { value: T; onChange: (v: T) => void; items: { id: T; label: string; count?: number }[] }) {
  return (
    <div className="tabs" role="tablist">
      {items.map((it) => (
        <button
          key={it.id}
          type="button"
          role="tab"
          aria-selected={value === it.id}
          className="tab"
          onClick={() => onChange(it.id)}
        >
          {it.label}
          {it.count !== undefined && <span className="tab-count">{it.count}</span>}
        </button>
      ))}
    </div>
  )
}

export function Modal({ title, onClose, children, wide }: { title: string; onClose: () => void; children: ReactNode; wide?: boolean }) {
  return (
    <div className="modal-root" role="dialog" aria-modal="true" aria-label={title}>
      <button type="button" className="modal-scrim" aria-label="Fechar" onClick={onClose} />
      <div className={`modal-panel ${wide ? 'max-w-3xl' : 'max-w-lg'}`}>
        <div className="flex items-center justify-between gap-4 mb-5">
          <h2 className="font-display text-lg font-semibold tracking-tight text-text">{title}</h2>
          <button type="button" className="icon-btn" onClick={onClose} aria-label="Fechar">
            <svg className="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2"><path d="M6 6l12 12M18 6L6 18" strokeLinecap="round" /></svg>
          </button>
        </div>
        {children}
      </div>
    </div>
  )
}

export function Notice({ tone = 'info', children }: { tone?: 'info' | 'success' | 'warning' | 'danger'; children: ReactNode }) {
  const cls = tone === 'success' ? 'alert-success' : tone === 'warning' ? 'alert-warning' : tone === 'danger' ? 'alert-danger' : 'alert-info'
  return <div className={cls}>{children}</div>
}
