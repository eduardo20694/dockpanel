import { ReactNode, useEffect, useId, useRef } from 'react'
import { createPortal } from 'react-dom'
import { IconClose } from './icons'
import { useDialogFocus } from '../lib/useDialogFocus'

export function PageShell({ children }: { children: ReactNode }) {
  return <div className="page-shell">{children}</div>
}

export function PageInner({ children, wide }: { children: ReactNode; wide?: boolean }) {
  return <div className={`page-inner ${wide ? 'max-w-[1360px]' : ''}`}>{children}</div>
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
    <header className="mb-9">
      <div className="flex flex-col gap-5 md:flex-row md:items-end md:justify-between">
        <div className="min-w-0">
          {eyebrow && <div className="eyebrow">{eyebrow}</div>}
          <div className="flex flex-wrap items-center gap-3">
            <h1 className={`font-display font-semibold tracking-tight text-text ${large ? 'text-[34px] sm:text-[40px] leading-[1.05]' : 'text-[28px] sm:text-[32px] leading-tight'}`}>
              {title}
            </h1>
            {badge}
          </div>
          {description && (
            <p className="mt-3 text-[15px] text-text-muted leading-relaxed max-w-2xl">{description}</p>
          )}
        </div>
        {action && <div className="shrink-0">{action}</div>}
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
    <div
      className={`${base} ${onClick ? 'cursor-pointer focus-ring' : ''} ${className}`}
      onClick={onClick}
      role={onClick ? 'button' : undefined}
      tabIndex={onClick ? 0 : undefined}
      onKeyDown={
        onClick
          ? (e) => {
              if (e.target !== e.currentTarget || (e.key !== 'Enter' && e.key !== ' ')) return
              e.preventDefault()
              onClick()
            }
          : undefined
      }
    >
      {children}
    </div>
  )
}

type Tone = 'default' | 'success' | 'warning' | 'danger' | 'brand'

const toneValue: Record<Tone, string> = {
  default: 'text-text',
  success: 'text-tone-success',
  warning: 'text-tone-warning',
  danger: 'text-tone-danger',
  brand: 'text-gradient',
}

const toneIcon: Record<Tone, string> = {
  default: 'bg-overlay text-text-muted ring-1 ring-border',
  success: 'bg-success-muted text-tone-success ring-1 ring-success-border',
  warning: 'bg-warning-muted text-tone-warning ring-1 ring-warning-border',
  danger: 'bg-danger-muted text-tone-danger ring-1 ring-danger-border',
  brand: 'bg-accent-muted text-tone-brand-strong ring-1 ring-accent-border',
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
  tone?: Tone
  icon?: ReactNode
  sub?: string
}) {
  return (
    <div className="metric-card group" data-tone={tone}>
      <div className="relative flex items-start justify-between gap-3">
        <div className="min-w-0">
          <div className="metric-label">{label}</div>
          <div className={`metric-value ${toneValue[tone]}`}>{value}</div>
          {sub && <div className="text-xs text-text-faint mt-2.5 truncate">{sub}</div>}
        </div>
        {icon && <div className={`metric-icon ${toneIcon[tone]}`}>{icon}</div>}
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
    critical: 'crítico',
    warning: 'atenção',
    ok: 'saudável',
  }
  const cls = map[severity] || 'badge-neutral'
  return (
    <span className={cls}>
      <span className="w-1.5 h-1.5 rounded-full bg-current" />
      {labels[severity] || severity}
    </span>
  )
}

export function Btn({
  label,
  onClick,
  variant = 'outline',
  size = 'md',
  disabled,
  type = 'button',
  className = '',
  icon,
}: {
  label: string
  onClick?: () => void
  variant?: 'ghost' | 'primary' | 'outline' | 'danger'
  size?: 'sm' | 'md'
  disabled?: boolean
  type?: 'button' | 'submit'
  className?: string
  icon?: ReactNode
}) {
  const cls =
    variant === 'primary' ? 'btn-primary' : variant === 'danger' ? 'btn-danger' : variant === 'ghost' ? 'btn-ghost' : 'btn-outline'
  const sizeCls = size === 'sm' ? 'btn-sm' : ''
  return (
    <button type={type} onClick={onClick} disabled={disabled} className={`${cls} ${sizeCls} ${className}`.trim()}>
      {icon}
      {label}
    </button>
  )
}

export function EmptyState({ title, description, action }: { title: string; description?: string; action?: ReactNode }) {
  return (
    <div className="card relative overflow-hidden px-8 py-16 text-center">
      <div className="pointer-events-none absolute inset-0" style={{ background: 'radial-gradient(28rem 14rem at 50% 0%, var(--c-accent-muted), transparent 70%)' }} />
      <div className="relative">
        <div className="mx-auto mb-6 w-14 h-14 rounded-2xl brand-mark !w-14 !h-14 opacity-90">
          <svg viewBox="0 0 24 24" className="w-6 h-6 text-white" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden>
            <path d="M12 5v14M5 12h14" />
          </svg>
        </div>
        <div className="font-display font-semibold text-xl tracking-tight text-text mb-2">{title}</div>
        {description && <div className="text-sm text-text-muted max-w-md mx-auto leading-relaxed">{description}</div>}
        {action && <div className="mt-7 flex justify-center">{action}</div>}
      </div>
    </div>
  )
}

export function Section({ title, children, className = '', action }: { title: string; children: ReactNode; className?: string; action?: ReactNode }) {
  return (
    <section className={`mb-9 ${className}`}>
      <div className="flex items-center justify-between gap-3 mb-3.5">
        <h2 className="section-title mb-0">{title}</h2>
        {action}
      </div>
      {children}
    </section>
  )
}

export function DataTableWrap({ children, title }: { children: ReactNode; title?: string }) {
  return (
    <Card bordered className="overflow-hidden">
      {title && (
        <div className="px-5 py-3.5 border-b border-border">
          <span className="text-sm font-semibold text-text">{title}</span>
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
  return <Card bordered className={`overflow-hidden ${className}`}>{children}</Card>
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
    <div className="toggle-row" onClick={() => onChange(!checked)}>
      <span className="min-w-0">
        <span className="block text-[13px] font-semibold text-text">{label}</span>
        {hint && <span className="block text-xs text-text-faint mt-0.5 leading-snug">{hint}</span>}
      </span>
      <button
        type="button"
        role="switch"
        aria-checked={checked}
        aria-label={label}
        className="toggle"
        onClick={(e) => {
          e.stopPropagation()
          onChange(!checked)
        }}
      >
        <span className="toggle-thumb" />
      </button>
    </div>
  )
}

export function Tabs<T extends string>({ value, onChange, items }: { value: T; onChange: (v: T) => void; items: { id: T; label: string; count?: number }[] }) {
  return (
    <div className="tabs" role="tablist">
      {items.map((it) => (
        <button key={it.id} type="button" role="tab" aria-selected={value === it.id} className="tab" onClick={() => onChange(it.id)}>
          {it.label}
          {it.count !== undefined && <span className="tab-count">{it.count}</span>}
        </button>
      ))}
    </div>
  )
}

export function Modal({ title, onClose, children, wide }: { title: string; onClose: () => void; children: ReactNode; wide?: boolean }) {
  const panel = useRef<HTMLDivElement>(null)
  const titleId = useId()
  useDialogFocus(panel, onClose)
  return createPortal(
    <div className="modal-root" role="dialog" aria-modal="true" aria-labelledby={titleId}>
      <div className="modal-scrim" aria-hidden onClick={onClose} />
      <div ref={panel} className={`modal-panel ${wide ? 'max-w-3xl' : 'max-w-lg'}`}>
        <div className="flex items-center justify-between gap-4 mb-6">
          <h2 id={titleId} className="font-display text-xl font-semibold tracking-tight text-text">{title}</h2>
          <button type="button" className="icon-btn -mr-2" onClick={onClose} aria-label="Fechar">
            <IconClose size={16} />
          </button>
        </div>
        {children}
      </div>
    </div>,
    document.body,
  )
}

export function Notice({ tone = 'info', children }: { tone?: 'info' | 'success' | 'warning' | 'danger'; children: ReactNode }) {
  const cls = tone === 'success' ? 'alert-success' : tone === 'warning' ? 'alert-warning' : tone === 'danger' ? 'alert-danger' : 'alert-info'
  return <div className={cls}>{children}</div>
}
