import { useLocation } from 'react-router-dom'
import { useHost } from '../context/HostContext'
import { useNav } from '../context/NavContext'
import ThemeToggle from './ThemeToggle'
import { DEMO } from '../lib/demo'
import HostSwitcher from './HostSwitcher'
import { useCommandPalette } from './CommandPalette'
import { findNav } from '../lib/nav'
import { IconAlert, IconMenu, IconSearch } from './icons'
import { BrandMark } from './Sidebar'

export default function TopBar() {
  const location = useLocation()
  const { hosts, hostId, hostKind, hostRole, hostDetail } = useHost()
  const { toggle, open } = useNav()
  const palette = useCommandPalette()
  const found = findNav(location.pathname)
  const current = hosts.find((h) => h.id === hostId)
  const offline = current?.status === 'offline'
  const worker = hostKind === 'swarm' && hostRole === 'worker'
  const detail = current?.detail || hostDetail

  return (
    <>
      <header className="topbar">
        <div className="flex items-center gap-3 min-w-0">
          <button
            type="button"
            className="lg:hidden icon-btn"
            onClick={toggle}
            aria-label={open ? 'Fechar menu' : 'Abrir menu'}
            aria-expanded={open}
          >
            <IconMenu size={18} />
          </button>
          <span className="sm:hidden" aria-hidden>
            <BrandMark size={30} />
          </span>
          <nav className="crumb hidden sm:flex" aria-label="Você está em">
            {found && <span className="hidden sm:inline text-text-faint whitespace-nowrap">{found.group.label}</span>}
            {found && <span className="hidden sm:inline text-text-faint/60">/</span>}
            <span className="font-semibold text-text truncate whitespace-nowrap">{found?.item.label || 'Dockpilot'}</span>
          </nav>
        </div>
        <div className="flex items-center gap-2 sm:gap-2.5 shrink-0">
          {DEMO && (
            <span className="pill pill-live hidden xl:inline-flex" title="Dados de exemplo: nada aqui fala com um Docker de verdade">
              <span className="pill-dot" />
              Demonstração
            </span>
          )}
          <button type="button" className="icon-btn md:hidden" onClick={palette.open} aria-label="Buscar">
            <IconSearch size={17} />
          </button>
          <button type="button" className="hidden md:inline-flex nav-search !w-44 xl:!w-56" onClick={palette.open}>
            <IconSearch size={15} />
            <span className="flex-1 text-left">Buscar</span>
            <span className="kbd">⌘K</span>
          </button>
          <HostSwitcher />
          <ThemeToggle />
        </div>
      </header>
      {(offline || worker) && detail && (
        <div className={`host-banner ${offline ? 'host-banner-danger' : 'host-banner-warning'}`} role="status">
          <IconAlert size={15} />
          <span className="min-w-0">
            <strong className="font-semibold">{current?.label}</strong>
            <span className="mx-1.5 opacity-60">·</span>
            {detail}
          </span>
        </div>
      )}
    </>
  )
}
