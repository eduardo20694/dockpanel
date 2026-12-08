import { createContext, useContext, useEffect, useMemo, useRef, useState, ReactNode } from 'react'
import { useNavigate } from 'react-router-dom'
import { useDelivery } from '../context/DeliveryContext'
import { useTheme } from '../context/ThemeContext'
import type { Theme } from '../lib/theme'
import { findNav, navIcon } from '../lib/nav'
import { IconArrowRight, IconMoon, IconSearch, IconSun } from './icons'
import { useDialogFocus } from '../lib/useDialogFocus'

type PaletteItem = {
  id: string
  label: string
  hint: string
  to?: string
  theme?: Theme
  /** Only when this CI/CD is on (Organização → Entrega). */
  delivery?: 'apps' | 'pipelines'
}

const routes: PaletteItem[] = [
  { id: 'home', to: '/', label: 'Painel', hint: 'Visão da infraestrutura' },
  { id: 'apps', delivery: 'apps', to: '/apps', label: 'Apps', hint: 'CI/CD: repo → build → deploy' },
  { id: 'app-new', delivery: 'apps', to: '/apps/new', label: 'Nova app', hint: 'Conectar repositório ou imagem' },
  { id: 'deploys', delivery: 'apps', to: '/deploys', label: 'Deploys', hint: 'Execuções do CI/CD ao vivo' },
  { id: 'broke', to: '/broke', label: 'Algo quebrou', hint: 'Último ship e o que fazer' },
  { id: 'problems', to: '/problems', label: 'Erros', hint: 'Crash loop, OOM, exit code' },
  { id: 'containers', to: '/containers', label: 'Containers', hint: 'Start, stop, logs, terminal' },
  { id: 'stacks', to: '/stacks', label: 'Stacks', hint: 'Projetos compose' },
  { id: 'swarm', to: '/swarm', label: 'Swarm', hint: 'Serviços, nós e stacks' },
  { id: 'kubernetes', to: '/kubernetes', label: 'Kubernetes', hint: 'Workloads e pods' },
  { id: 'identity', to: '/identidade', label: 'Identidade', hint: 'OIDC, LDAP, TOTP e passkey' },
  { id: 'agents', to: '/agentes', label: 'Agentes', hint: 'Túnel de saída' },
  { id: 'observe', to: '/observabilidade', label: 'Observabilidade', hint: 'Prometheus e Grafana' },
  { id: 'notify', to: '/notificacoes', label: 'Notificações', hint: 'Slack, Teams, PagerDuty' },
  { id: 'editor', to: '/editor', label: 'Editor', hint: 'Compose visual' },
  { id: 'files', to: '/arquivos', label: 'Arquivos', hint: 'Container e volume' },
  { id: 'investigate', to: '/investigate/demo', label: 'Investigar', hint: 'Diagnóstico de um container' },
  { id: 'security', to: '/security', label: 'Segurança', hint: 'Auditoria de configuração' },
  { id: 'logs', to: '/logs', label: 'Log Center', hint: 'Busca e incidentes' },
  { id: 'alerts', to: '/alerts', label: 'Alertas', hint: 'Histórico e canais' },
  { id: 'deploy', to: '/deploy', label: 'Compose', hint: 'Compose up e drift' },
  { id: 'settings', to: '/settings', label: 'Organização', hint: 'Usuários, times, entrega (CI/CD), auditoria' },
  { id: 'keys', to: '/chaves', label: 'Chaves de API', hint: 'Claude e Cursor' },
  { id: 'cicd', delivery: 'pipelines', to: '/cicd', label: 'Pipelines', hint: 'CI/CD com YAML: testes, build, deploy, DORA' },
  { id: 'cicd-new', delivery: 'pipelines', to: '/cicd/pipelines/novo', label: 'Novo pipeline', hint: 'Teste, build e deploy a cada push' },
  { id: 'git', delivery: 'pipelines', to: '/git', label: 'Repositórios', hint: 'Git: commits, arquivos e webhooks' },
  { id: 'gitops', to: '/gitops', label: 'GitOps', hint: 'Repo, webhook e diff' },
  { id: 'secrets', to: '/segredos', label: 'Segredos', hint: 'Cofre da stack' },
  { id: 'updates', to: '/atualizacoes', label: 'Atualizações', hint: 'Tag e digest' },
  { id: 'access', to: '/acesso', label: 'Acesso temporário', hint: 'Consultor por horas' },
  { id: 'templates', to: '/templates', label: 'Templates', hint: 'Postgres, Redis, n8n' },
  { id: 'report', to: '/relatorio', label: 'Relatório', hint: 'PDF do atendimento' },
  { id: 'images', to: '/images', label: 'Imagens', hint: 'Registry e CVE' },
  { id: 'volumes', to: '/volumes', label: 'Volumes', hint: 'Backup e limpeza' },
  { id: 'networks', to: '/networks', label: 'Redes', hint: 'Inspect' },
  { id: 'cleanup', to: '/cleanup', label: 'Limpeza', hint: 'Safe prune' },
  { id: 'metrics', to: '/metrics', label: 'Métricas', hint: 'CPU e memória' },
]

interface PaletteApi {
  open: () => void
}

const Ctx = createContext<PaletteApi>({ open: () => {} })

export function useCommandPalette() {
  return useContext(Ctx)
}

export function CommandPaletteProvider({ children }: { children: ReactNode }) {
  const [open, setOpen] = useState(false)
  const [q, setQ] = useState('')
  const [active, setActive] = useState(0)
  const navigate = useNavigate()
  const { theme, setTheme } = useTheme()
  const delivery = useDelivery()

  const items = useMemo<PaletteItem[]>(() => [
    ...routes.filter((r) => !r.delivery || delivery[r.delivery]),
    { id: 'theme-light', theme: 'light', label: 'Tema Dia', hint: theme === 'light' ? 'Ativo agora' : 'Fundo claro' },
    { id: 'theme-dark', theme: 'dark', label: 'Tema Noite', hint: theme === 'dark' ? 'Ativo agora' : 'Fundo escuro' },
  ], [theme, delivery])

  const filtered = useMemo(() => {
    const n = q.trim().toLowerCase()
    if (!n) return items
    return items.filter((it) => (it.label + ' ' + it.hint).toLowerCase().includes(n))
  }, [q, items])

  useEffect(() => {
    function onKey(e: KeyboardEvent) {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault()
        setOpen((v) => !v)
        setQ('')
        setActive(0)
      } else if (e.key === 'Escape') {
        setOpen(false)
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])


  const box = useRef<HTMLDivElement>(null)
  useDialogFocus(box, () => setOpen(false), open)

  function choose(item: PaletteItem) {
    setOpen(false)
    if (item.theme) {
      setTheme(item.theme)
      return
    }
    if (item.to) navigate(item.to)
  }

  const grouped = useMemo(() => {
    const out: { label: string; items: { it: PaletteItem; idx: number }[] }[] = []
    filtered.forEach((it, idx) => {
      const label = it.theme ? 'Tema' : findNav(it.to || '')?.group.label || 'Telas'
      let g = out.find((x) => x.label === label)
      if (!g) {
        g = { label, items: [] }
        out.push(g)
      }
      g.items.push({ it, idx })
    })
    return out
  }, [filtered])

  // Groups reorder the list: keyboard order follows what is on screen.
  const order = useMemo(() => grouped.flatMap((g) => g.items.map((x) => x.idx)), [grouped])
  useEffect(() => {
    setActive(order[0] ?? 0)
  }, [order])
  // Arrow keys move past the visible part of the list: keep the active item in view.
  const activeId = filtered[active]?.id
  useEffect(() => {
    if (open && activeId) document.getElementById(`cmdk-${activeId}`)?.scrollIntoView({ block: 'nearest' })
  }, [open, activeId])

  return (
    <Ctx.Provider value={{ open: () => { setOpen(true); setQ(''); setActive(0) } }}>
      {children}
      {open && (
        <div className="cmdk-backdrop" onClick={() => setOpen(false)}>
          <div ref={box} className="cmdk" role="dialog" aria-modal="true" aria-label="Paleta de comandos" onClick={(e) => e.stopPropagation()}>
            <div className="cmdk-input-row">
              <IconSearch size={18} className="text-text-faint shrink-0" />
              <input
                autoFocus
                placeholder="Ir para uma tela ou trocar o tema…"
                value={q}
                aria-label="Buscar tela"
                role="combobox"
                aria-expanded="true"
                aria-controls="cmdk-list"
                aria-autocomplete="list"
                aria-activedescendant={filtered[active] ? `cmdk-${filtered[active].id}` : undefined}
                onChange={(e) => setQ(e.target.value)}
                onKeyDown={(e) => {
                  const pos = order.indexOf(active)
                  if (e.key === 'ArrowDown') {
                    e.preventDefault()
                    setActive(order[Math.min(order.length - 1, pos + 1)] ?? 0)
                  } else if (e.key === 'ArrowUp') {
                    e.preventDefault()
                    setActive(order[Math.max(0, pos - 1)] ?? 0)
                  } else if (e.key === 'Enter' && filtered[active]) {
                    choose(filtered[active])
                  }
                }}
              />
              <span className="kbd" aria-hidden>esc</span>
            </div>
            <div className="cmdk-list" id="cmdk-list" role="listbox" aria-label="Telas e ações">
              {filtered.length === 0 && (
                <div className="px-4 py-12 text-sm text-text-muted text-center" role="status">Nenhuma tela com esse nome.</div>
              )}
              {grouped.map((g) => (
                <div key={g.label} role="group" aria-labelledby={`cmdk-group-${g.label}`}>
                  <div className="cmdk-group" id={`cmdk-group-${g.label}`}>{g.label}</div>
                  {g.items.map(({ it, idx }) => {
                    const Icon = it.theme === 'light' ? IconSun : it.theme === 'dark' ? IconMoon : navIcon(it.to || '') || IconArrowRight
                    return (
                      <button
                        key={it.id}
                        id={`cmdk-${it.id}`}
                        type="button"
                        role="option"
                        aria-selected={idx === active}
                        tabIndex={-1}
                        className="cmdk-item"
                        data-active={idx === active}
                        onMouseEnter={() => setActive(idx)}
                        onClick={() => choose(it)}
                      >
                        <span className="cmdk-item-icon" aria-hidden><Icon size={16} /></span>
                        <span className="flex-1 min-w-0 truncate font-medium">{it.label}</span>
                        <span className="text-xs text-text-faint truncate max-w-[45%]">{it.hint}</span>
                      </button>
                    )
                  })}
                </div>
              ))}
            </div>
            <div className="cmdk-foot" aria-hidden>
              <span className="flex items-center gap-1.5"><span className="kbd">↑</span><span className="kbd">↓</span> navegar</span>
              <span className="flex items-center gap-1.5"><span className="kbd">enter</span> abrir</span>
              <span className="ml-auto flex items-center gap-1.5"><span className="kbd">⌘K</span> abre e fecha</span>
            </div>
          </div>
        </div>
      )}
    </Ctx.Provider>
  )
}
