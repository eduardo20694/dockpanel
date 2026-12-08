import { useEffect, useRef, useState } from 'react'
import { NavLink, useLocation } from 'react-router-dom'
import { useDelivery } from '../context/DeliveryContext'
import { useHost } from '../context/HostContext'
import { useNav } from '../context/NavContext'
import { useAuth } from '../context/AuthContext'
import { useCommandPalette } from './CommandPalette'
import { navGroups, isActivePath, type NavItem } from '../lib/nav'
import { prefGet, prefSet } from '../lib/prefs'
import { IconChevron, IconClose, IconLogout, IconSearch } from './icons'
import { useDialogFocus } from '../lib/useDialogFocus'

export function BrandMark({ size = 36 }: { size?: number }) {
  return (
    <span className="brand-mark" style={{ width: size, height: size }}>
      <svg viewBox="0 0 24 24" width={size * 0.56} height={size * 0.56} aria-hidden>
        <rect x="3" y="3" width="8" height="8" rx="2.2" fill="white" />
        <rect x="13" y="3" width="8" height="8" rx="2.2" fill="white" fillOpacity="0.55" />
        <rect x="3" y="13" width="8" height="8" rx="2.2" fill="white" fillOpacity="0.55" />
        <path d="M14.2 13.6l6 3.4-6 3.4z" fill="white" />
      </svg>
    </span>
  )
}

function useCollapsed() {
  const [collapsed, setCollapsed] = useState<Record<string, boolean>>(() => {
    try {
      return JSON.parse(prefGet('nav-collapsed') || '{}')
    } catch {
      return {}
    }
  })
  function toggle(id: string) {
    setCollapsed((c) => {
      const next = { ...c, [id]: !c[id] }
      prefSet('nav-collapsed', JSON.stringify(next))
      return next
    })
  }
  return { collapsed, toggle }
}

export default function Sidebar() {
  const { hosts, hostKind, hostRole } = useHost()
  const { open, close } = useNav()
  const { user, authEnabled, logout } = useAuth()
  const palette = useCommandPalette()
  const location = useLocation()
  const { collapsed, toggle } = useCollapsed()
  const manager = hosts.some((h) => h.kind === 'swarm' && h.role === 'manager') || (hostKind === 'swarm' && hostRole === 'manager')

  const kube = hosts.some((h) => h.kind === 'kubernetes' || h.kind === 'k8s')
  const delivery = useDelivery()
  const visible = (items: NavItem[]) =>
    items.filter((it) => (!it.swarm || manager) && (!it.kube || kube) && (!it.delivery || delivery[it.delivery]))

  // The closed drawer stays in the page for its slide animation: inert keeps
  // its links out of Tab and of screen readers until it opens.
  const drawer = useRef<HTMLDivElement>(null)
  const drawerPanel = useRef<HTMLElement>(null)
  useEffect(() => {
    drawer.current?.toggleAttribute('inert', !open)
  }, [open])
  useDialogFocus(drawerPanel, close, open)

  // Keep the current screen in view. Runs again when the Swarm entry appears,
  // since it shifts everything below it once the host list arrives.
  useEffect(() => {
    // Scrolls the menu itself: scrollIntoView would also move where Chrome
    // starts the next Tab, and the first Tab would skip "Pular para o conteúdo".
    const id = requestAnimationFrame(() =>
      document.querySelectorAll<HTMLElement>('.sidebar .nav-item-active').forEach((el) => {
        const nav = el.closest('nav')
        if (!nav) return
        const box = nav.getBoundingClientRect()
        const r = el.getBoundingClientRect()
        if (r.top < box.top) nav.scrollTop -= box.top - r.top
        else if (r.bottom > box.bottom) nav.scrollTop += r.bottom - box.bottom
      }),
    )
    return () => cancelAnimationFrame(id)
  }, [location.pathname, manager, kube, delivery.apps, delivery.pipelines])

  const panel = (
    <div className="sidebar">
      <div className="h-16 flex items-center justify-between gap-3 px-5 shrink-0">
        <NavLink to="/" className="flex items-center gap-3 min-w-0 focus-ring rounded-xl" onClick={close}>
          <BrandMark />
          <div className="min-w-0 leading-tight">
            <div className="font-display font-semibold text-[15px] tracking-tight text-text">Dockpilot</div>
            <div className="text-[10.5px] text-text-faint font-medium">Docker · Swarm · CI/CD</div>
          </div>
        </NavLink>
        <button type="button" className="lg:hidden icon-btn" onClick={close} aria-label="Fechar menu">
          <IconClose size={16} />
        </button>
      </div>

      <div className="px-3 pb-3 shrink-0">
        <button
          type="button"
          className="nav-search"
          onClick={() => {
            close()
            palette.open()
          }}
        >
          <IconSearch size={15} />
          <span className="flex-1 text-left">Buscar…</span>
          <span className="kbd">⌘K</span>
        </button>
      </div>

      <nav className="flex-1 overflow-y-auto px-3 pb-4 space-y-4" aria-label="Navegação">
        {navGroups.map((g) => {
          const items = visible(g.items)
          if (items.length === 0) return null
          const hasActive = items.some((it) => isActivePath(it.to, location.pathname))
          const isCollapsed = collapsed[g.id] && !hasActive
          return (
            <div key={g.id}>
              <button type="button" className="nav-group-label" onClick={() => toggle(g.id)} aria-expanded={!isCollapsed}>
                {g.label}
                <IconChevron size={12} className={`transition-transform duration-200 ${isCollapsed ? '' : 'rotate-90'}`} />
              </button>
              {!isCollapsed && (
                <div className="mt-1 space-y-0.5">
                  {items.map((it) => {
                    const active = isActivePath(it.to, location.pathname)
                    const Icon = it.icon
                    return (
                      <NavLink
                        key={it.to}
                        to={it.to}
                        end={it.to === '/'}
                        onClick={close}
                        className={`nav-item ${active ? 'nav-item-active' : 'nav-item-inactive'}`}
                      >
                        <Icon size={17} className={active ? 'nav-icon-active' : 'nav-icon-inactive'} />
                        <span className="truncate">{it.label}</span>
                      </NavLink>
                    )
                  })}
                </div>
              )}
            </div>
          )
        })}
      </nav>

      {authEnabled && user && (
        <div className="p-3 shrink-0 border-t border-border">
          <div className="flex items-center gap-3 rounded-xl px-2 py-1.5">
            <span className="avatar">{initials(user.name || user.email)}</span>
            <div className="min-w-0 flex-1 leading-tight">
              <div className="text-[13px] font-semibold text-text truncate">{user.name}</div>
              <div className="text-[11px] text-text-faint truncate">{user.email}</div>
            </div>
            <button type="button" className="icon-btn !w-8 !h-8" onClick={() => logout()} aria-label="Sair" title="Sair">
              <IconLogout size={16} />
            </button>
          </div>
        </div>
      )}
    </div>
  )

  return (
    <>
      <aside className="hidden lg:block w-[264px] shrink-0 h-full">{panel}</aside>

      <div
        ref={drawer}
        className={`fixed inset-0 z-40 lg:hidden transition-opacity duration-200 ${open ? 'opacity-100 pointer-events-auto' : 'opacity-0 pointer-events-none'}`}
      >
        <div className="absolute inset-0 modal-backdrop" onClick={close} aria-hidden />
        <aside
          ref={drawerPanel}
          role="dialog"
          aria-modal="true"
          aria-label="Menu"
          className={`absolute inset-y-0 left-0 w-[min(288px,88vw)] shadow-elevated transition-transform duration-300 ease-out ${open ? 'translate-x-0' : '-translate-x-full'}`}
        >
          {panel}
        </aside>
      </div>
    </>
  )
}

function initials(name: string) {
  const parts = name.replace(/@.*/, '').split(/[\s._-]+/).filter(Boolean)
  return ((parts[0]?.[0] || '') + (parts[1]?.[0] || '')).toUpperCase() || 'DP'
}
