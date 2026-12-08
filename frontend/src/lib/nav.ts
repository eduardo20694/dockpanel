import {
  IconActivity, IconAlert, IconArrowUp, IconBell, IconBox, IconBuilding, IconCode, IconDisk, IconFingerprint,
  IconFolder, IconGitBranch, IconGrid, IconImage, IconKey, IconLayers, IconLock, IconLogs, IconMegaphone,
  IconNetwork, IconClock, IconRepo, IconReport, IconRocket, IconSatellite, IconShield, IconSwarm, IconSync, IconKube, IconHistory, IconCompose,
  IconTelescope, IconTemplate, IconTrash, IconZap, type Icon,
} from '../components/icons'

export interface NavItem {
  to: string
  label: string
  icon: Icon
  /** Only for a Swarm manager. */
  swarm?: boolean
  /** Only when a Kubernetes cluster is configured. */
  kube?: boolean
  /** Only when this CI/CD is on (Organização → Entrega). */
  delivery?: 'apps' | 'pipelines'
}

export interface NavGroup {
  id: string
  label: string
  items: NavItem[]
}

export const navGroups: NavGroup[] = [
  {
    id: 'overview',
    label: 'Visão geral',
    items: [
      { to: '/', label: 'Painel', icon: IconGrid },
      { to: '/broke', label: 'Algo quebrou', icon: IconZap },
      { to: '/problems', label: 'Erros', icon: IconAlert },
      { to: '/metrics', label: 'Métricas', icon: IconActivity },
      { to: '/logs', label: 'Logs', icon: IconLogs },
      { to: '/alerts', label: 'Alertas', icon: IconBell },
    ],
  },
  {
    id: 'delivery',
    label: 'Entrega',
    items: [
      { to: '/apps', label: 'Apps', icon: IconRocket, delivery: 'apps' },
      { to: '/deploys', label: 'Deploys', icon: IconHistory, delivery: 'apps' },
      { to: '/cicd', label: 'Pipelines', icon: IconGitBranch, delivery: 'pipelines' },
      { to: '/git', label: 'Repositórios', icon: IconRepo, delivery: 'pipelines' },
      { to: '/deploy', label: 'Compose', icon: IconCompose },
      { to: '/stacks', label: 'Stacks', icon: IconLayers },
      { to: '/swarm', label: 'Swarm', icon: IconSwarm, swarm: true },
      { to: '/kubernetes', label: 'Kubernetes', icon: IconKube, kube: true },
      { to: '/gitops', label: 'GitOps', icon: IconSync },
      { to: '/templates', label: 'Templates', icon: IconTemplate },
      { to: '/atualizacoes', label: 'Atualizações', icon: IconArrowUp },
      { to: '/editor', label: 'Editor', icon: IconCode },
    ],
  },
  {
    id: 'infra',
    label: 'Infraestrutura',
    items: [
      { to: '/containers', label: 'Containers', icon: IconBox },
      { to: '/images', label: 'Imagens', icon: IconImage },
      { to: '/volumes', label: 'Volumes', icon: IconDisk },
      { to: '/networks', label: 'Redes', icon: IconNetwork },
      { to: '/arquivos', label: 'Arquivos', icon: IconFolder },
      { to: '/cleanup', label: 'Limpeza', icon: IconTrash },
      { to: '/agentes', label: 'Agentes', icon: IconSatellite },
    ],
  },
  {
    id: 'security',
    label: 'Segurança',
    items: [
      { to: '/security', label: 'Auditoria', icon: IconShield },
      { to: '/segredos', label: 'Segredos', icon: IconLock },
      { to: '/chaves', label: 'Chaves de API', icon: IconKey },
      { to: '/acesso', label: 'Acesso temporário', icon: IconClock },
      { to: '/identidade', label: 'Identidade', icon: IconFingerprint },
    ],
  },
  {
    id: 'org',
    label: 'Organização',
    items: [
      { to: '/settings', label: 'Pessoas e times', icon: IconBuilding },
      { to: '/notificacoes', label: 'Notificações', icon: IconMegaphone },
      { to: '/observabilidade', label: 'Observabilidade', icon: IconTelescope },
      { to: '/relatorio', label: 'Relatório', icon: IconReport },
    ],
  },
]

export function isActivePath(to: string, path: string) {
  if (to === '/') return path === '/'
  // A delivery opens at /runs/:id; it belongs to the Deploys list.
  if (to === '/deploys' && path.startsWith('/runs/')) return true
  return path === to || path.startsWith(to + '/')
}

/** The nav item and group that own a path, for the top bar and the palette. */
export function findNav(path: string): { group: NavGroup; item: NavItem } | undefined {
  if (path.startsWith('/investigate/')) {
    const g = navGroups.find((x) => x.id === 'infra')!
    return { group: g, item: { to: path, label: 'Investigação', icon: IconBox } }
  }
  for (const group of navGroups) {
    for (const item of group.items) {
      if (isActivePath(item.to, path)) return { group, item }
    }
  }
  return undefined
}

export function navIcon(to: string): Icon | undefined {
  for (const g of navGroups) for (const it of g.items) if (it.to === to) return it.icon
  return undefined
}
